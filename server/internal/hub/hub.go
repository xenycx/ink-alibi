// Package hub owns every live room and socket. Each room is an actor: one
// goroutine owns all room state and is fed through a bounded channel. Each
// socket has a read pump (the HTTP handler goroutine) and a writer goroutine
// with a bounded outbound queue; a client whose queue overflows is dropped so
// a slow socket can never block a room.
package hub

import (
	"context"
	"errors"
	"inkalibi/internal/aidraw"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"inkalibi/internal/ai"
	"inkalibi/internal/auth"
	"inkalibi/internal/economy"
	"inkalibi/internal/game"
	"inkalibi/internal/look"
	"inkalibi/internal/prompts"
	"inkalibi/internal/proto"
	"inkalibi/internal/store"
)

// Defaults for the optional Config limits.
const (
	DefaultMaxRooms     = 500
	DefaultMaxConns     = 1500
	DefaultAIMaxPerHour = 200
	// A party at one home or office shares one public IP: a full 30-player
	// room plus a few spare sockets (admin view, reconnects) must fit.
	DefaultMaxConnsPerIP = 40
	DefaultMaxRoomsPerIP = 5
	DefaultStrokeBudget  = 48 << 20

	// Per-IP rates (tokens per second, burst).
	connPerSec    = 2.0 // new WebSocket upgrades
	connBurst     = 45  // a whole room joining from one network at once
	lookupPerSec  = 0.2 // failed join/resume/observe lookups (code enumeration)
	lookupBurst   = 10
	aiPerIPPerSec = 5.0 / 3600 // AI generations requested by one host IP
	aiPerIPBurst  = 5

	maxPlayersPerRoom = 30
	createPerMinute   = 5
	devOrigin         = "http://localhost:5173"
)

// Config configures a Hub. Lib is required; every other dependency may be nil
// (no AI, no persistence, no admin observers).
type Config struct {
	Lib            *prompts.Library
	AI             *ai.Generator
	Store          *store.Store
	Auth           *auth.Auth
	Sounds         *look.Packs      // custom sound packs; nil = builtin only
	Economy        *economy.Service // player economy; nil = off (everyone plays as a guest)
	AIDraw         aidraw.Generator // admin "Draw with AI"; nil = Workers AI with the Cloudflare credentials
	AllowedOrigins []string
	// SelfURL is this server's own WebSocket URL on loopback
	// (ws://127.0.0.1:PORT/ws), used by admin test bots; "" = no test bots.
	SelfURL string
	Dev     bool
	Logger  *slog.Logger

	// Optional limits; zero means the default.
	MaxRooms      int
	MaxConns      int
	AIMaxPerHour  int
	MaxConnsPerIP int // concurrent sockets per client IP
	MaxRoomsPerIP int // live rooms created by one IP
	StrokeBudget  int // bytes of stroke logs across all rooms

	// Optional per-IP rate overrides (tests); zero means the default.
	ConnPerSec, ConnBurst     float64
	LookupPerSec, LookupBurst float64
}

// Hub is the room registry and socket manager. It implements AdminOps.
type Hub struct {
	cfg      Config
	log      *slog.Logger
	lib      *prompts.Library
	started  time.Time
	upgrader websocket.Upgrader
	quit     chan struct{} // closed by Shutdown: rooms exit quietly

	mu      sync.Mutex
	rooms   map[string]*room
	clients map[*client]struct{}
	ipConns map[string]int // live sockets per IP
	closing bool

	confMu sync.RWMutex
	conf   store.Config
	bans   []store.Ban
	saveMu sync.Mutex // serialises config/ban persistence

	lookMu    sync.Mutex             // serialises look changes + their broadcast
	lookCache atomic.Pointer[[]byte] // encoded {t:"look"} message

	conns       atomic.Int64
	gamesPlayed atomic.Int64

	createLimit *ipLimiter
	connLimit   *ipLimiter // new upgrades per IP
	lookupLimit *ipLimiter // failed room lookups per IP
	aiLimit     *ipLimiter // AI generations per host IP

	strokeBytes atomic.Int64 // stroke log bytes held by every room
	ai          *aiService
	packs       eventPacks // admin event packs (library extra categories)
	roomWG      sync.WaitGroup
	bg          sync.WaitGroup // background persistence (match records)
	testBots    testBots
}

// New creates a hub.
func New(cfg Config) *Hub {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.MaxRooms <= 0 {
		cfg.MaxRooms = DefaultMaxRooms
	}
	if cfg.MaxConns <= 0 {
		cfg.MaxConns = DefaultMaxConns
	}
	if cfg.AIMaxPerHour <= 0 {
		cfg.AIMaxPerHour = DefaultAIMaxPerHour
	}
	if cfg.MaxConnsPerIP <= 0 {
		cfg.MaxConnsPerIP = DefaultMaxConnsPerIP
	}
	if cfg.MaxRoomsPerIP <= 0 {
		cfg.MaxRoomsPerIP = DefaultMaxRoomsPerIP
	}
	if cfg.StrokeBudget <= 0 {
		cfg.StrokeBudget = DefaultStrokeBudget
	}
	orDefault := func(v *float64, def float64) {
		if *v <= 0 {
			*v = def
		}
	}
	orDefault(&cfg.ConnPerSec, connPerSec)
	orDefault(&cfg.ConnBurst, connBurst)
	orDefault(&cfg.LookupPerSec, lookupPerSec)
	orDefault(&cfg.LookupBurst, lookupBurst)
	h := &Hub{
		cfg:         cfg,
		log:         cfg.Logger,
		lib:         cfg.Lib,
		started:     time.Now(),
		quit:        make(chan struct{}),
		rooms:       make(map[string]*room),
		clients:     make(map[*client]struct{}),
		ipConns:     make(map[string]int),
		conf:        store.DefaultConfig(),
		createLimit: newIPLimiter(createPerMinute/60.0, createPerMinute),
		connLimit:   newIPLimiter(cfg.ConnPerSec, cfg.ConnBurst),
		lookupLimit: newIPLimiter(cfg.LookupPerSec, cfg.LookupBurst),
		aiLimit:     newIPLimiter(aiPerIPPerSec, aiPerIPBurst),
		ai:          newAIService(cfg.AI, cfg.AIMaxPerHour),
	}
	if cfg.Store != nil {
		h.conf = cfg.Store.Config()
		h.bans = cfg.Store.Bans()
	}
	h.refreshLook()
	h.loadEventPacks()
	h.upgrader = websocket.Upgrader{
		HandshakeTimeout:  10 * time.Second,
		ReadBufferSize:    4096,
		WriteBufferSize:   8192,
		CheckOrigin:       h.checkOrigin,
		EnableCompression: false,
	}
	return h
}

// checkOrigin enforces the WebSocket origin rule.
func (h *Hub) checkOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		// Browsers always send Origin on WebSocket upgrades; only test tools
		// omit it, and those are only welcome in development.
		return h.cfg.Dev
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}
	norm := strings.TrimRight(origin, "/")
	for _, a := range h.cfg.AllowedOrigins {
		if a = strings.TrimRight(strings.TrimSpace(a), "/"); a != "" && strings.EqualFold(a, norm) {
			return true
		}
	}
	return h.cfg.Dev && strings.EqualFold(norm, devOrigin)
}

// ServeWS upgrades the request and runs the socket until it closes.
func (h *Hub) ServeWS(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	h.mu.Lock()
	closing := h.closing
	h.mu.Unlock()
	if closing {
		http.Error(w, "shutting down", http.StatusServiceUnavailable)
		return
	}
	// Capture admin status and IP at upgrade time: the hello may come later.
	admin := h.cfg.Auth != nil && h.cfg.Auth.Verify(r)
	ip := auth.ClientIP(r)
	if !h.connLimit.allow(ip, time.Now()) {
		http.Error(w, "too many connections", http.StatusTooManyRequests)
		return
	}
	conn, err := h.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return // the upgrader already replied
	}
	conn.SetReadLimit(maxMessageSize)
	c := newClient(h, conn, ip, admin)
	if code := h.register(c); code != "" {
		_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
		_ = conn.WriteMessage(websocket.TextMessage, proto.ErrorMsg(code))
		_ = conn.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseTryAgainLater, ""), time.Now().Add(time.Second))
		_ = conn.Close()
		return
	}
	defer h.unregister(c)
	go c.writePump()
	c.readPump()
}

// register admits c; it returns "" or the error code to send before closing.
func (h *Hub) register(c *client) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closing || len(h.clients) >= h.cfg.MaxConns {
		return proto.ErrServerFull
	}
	if h.ipConns[c.ip] >= h.cfg.MaxConnsPerIP {
		return proto.ErrRateLimited
	}
	h.clients[c] = struct{}{}
	h.ipConns[c.ip]++
	h.conns.Store(int64(len(h.clients)))
	return ""
}

func (h *Hub) unregister(c *client) {
	h.mu.Lock()
	if _, ok := h.clients[c]; ok {
		delete(h.clients, c)
		if h.ipConns[c.ip]--; h.ipConns[c.ip] <= 0 {
			delete(h.ipConns, c.ip)
		}
	}
	h.conns.Store(int64(len(h.clients)))
	h.mu.Unlock()
}

// lookup returns the live room with the given (normalised) code.
func (h *Hub) lookup(code string) *room {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.rooms[code]
}

var (
	errServerFull = errors.New("hub: room limit reached")
	errClosing    = errors.New("hub: shutting down")
	errIPRooms    = errors.New("hub: too many rooms for this IP")
)

// createRoom registers and starts a new room. creatorIP ("" for admin rooms)
// may own at most MaxRoomsPerIP live rooms.
func (h *Hub) createRoom(adminHosted, locked bool, settings game.Settings, creatorIP string) (*room, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closing {
		return nil, errClosing
	}
	if len(h.rooms) >= h.cfg.MaxRooms {
		return nil, errServerFull
	}
	if creatorIP != "" {
		n := 0
		for _, r := range h.rooms {
			if r.creatorIP == creatorIP {
				n++
			}
		}
		if n >= h.cfg.MaxRoomsPerIP {
			return nil, errIPRooms
		}
	}
	code, err := newCode(func(c string) bool { _, ok := h.rooms[c]; return ok })
	if err != nil {
		return nil, err
	}
	r := newRoom(h, code, adminHosted, locked, settings, time.Now())
	r.creatorIP = creatorIP
	h.rooms[code] = r
	h.roomWG.Add(1)
	go func() {
		defer h.roomWG.Done()
		r.run()
	}()
	return r, nil
}

// removeRoom unregisters r (called by the room goroutine as it exits).
func (h *Hub) removeRoom(r *room) {
	h.mu.Lock()
	if h.rooms[r.code] == r {
		delete(h.rooms, r.code)
	}
	h.mu.Unlock()
}

func (h *Hub) snapshotRooms() []*room {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]*room, 0, len(h.rooms))
	for _, r := range h.rooms {
		out = append(out, r)
	}
	return out
}

// config returns the current admin configuration.
func (h *Hub) config() store.Config {
	h.confMu.RLock()
	defer h.confMu.RUnlock()
	return h.conf
}

// isBanned reports whether ip or the (case-insensitive) name has an active ban.
func (h *Hub) isBanned(ip, name string, now time.Time) bool {
	ms := now.UnixMilli()
	key := nameKey(name)
	h.confMu.RLock()
	defer h.confMu.RUnlock()
	for _, b := range h.bans {
		if b.ExpiresAt <= ms {
			continue
		}
		if b.IP != "" && ip != "" && b.IP == ip {
			return true
		}
		if b.Name != "" && key != "" && nameKey(b.Name) == key {
			return true
		}
	}
	return false
}

// aiAvailable reports whether AI prompt generation can be used right now.
func (h *Hub) aiAvailable() bool {
	return h.ai.available() && h.config().AIEnabled
}

// broadcastAll sends data to every connected socket.
func (h *Hub) broadcastAll(data []byte) {
	h.mu.Lock()
	cs := make([]*client, 0, len(h.clients))
	for c := range h.clients {
		cs = append(cs, c)
	}
	h.mu.Unlock()
	for _, c := range cs {
		c.send(data)
	}
}

// Shutdown stops accepting sockets, sends bye{restart} to every socket and
// closes them, returning when done or when ctx expires.
func (h *Hub) Shutdown(ctx context.Context) error {
	h.mu.Lock()
	if h.closing {
		h.mu.Unlock()
		return nil
	}
	h.closing = true
	cs := make([]*client, 0, len(h.clients))
	for c := range h.clients {
		cs = append(cs, c)
	}
	h.mu.Unlock()

	h.stopTestBots()
	close(h.quit) // rooms exit without sending anything else
	for _, c := range cs {
		c.sendAndClose(proto.ByeRestartMsg)
	}
	var err error
	for _, c := range cs {
		select {
		case <-c.writerDone:
		case <-ctx.Done():
			err = ctx.Err()
		}
		if err != nil {
			break
		}
	}
	for _, c := range cs {
		c.kill()
	}
	roomsDone := make(chan struct{})
	go func() { h.roomWG.Wait(); h.bg.Wait(); close(roomsDone) }()
	select {
	case <-roomsDone:
	case <-ctx.Done():
		if err == nil {
			err = ctx.Err()
		}
	}
	return err
}
