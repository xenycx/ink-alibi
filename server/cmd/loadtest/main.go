// Command loadtest drives Ink Alibi bots against a running server and reports
// stroke relay latency, throughput, disconnects and server RSS/CPU.
//
// The server must run with DEV=1 (bots send no Origin header) and
// CLIENT_IP_HEADER=X-Real-IP: every bot sends its own X-Real-IP (10.x.y.z) so
// the per-IP limits (connections, room creation, lookups) see distinct
// players, as they would in production behind the proxy.
//
// Usage (from server/):
//
//	go run ./cmd/loadtest -url ws://localhost:8091/ws -rooms 1 -players 30 -rounds 2 -pid $(pgrep -n inkalibi)
//	go run ./cmd/loadtest -rooms 10 -players 30 -duration 90s -pid <pid>
//	go run ./cmd/loadtest -players 30 -mode churn -churn 0.2 -duration 150s -pid <pid>
//	go run ./cmd/loadtest -players 30 -mode slow -duration 90s -pid <pid>
//
// Modes: play (default), churn (a fraction of bots repeatedly drop and resume
// via token during drawing), slow (one extra bot stops reading once drawing
// starts; the server must drop it without stalling the others).
//
// Latency method: the first point of every POINTS batch encodes a per-author
// sequence number (x = seq%1000, y = seq/1000%750). The author stores the send
// time in a per-(room, slot) ring indexed by seq; receivers decode the seq from
// the relayed frame and look the send time up. All bots share one process and
// one monotonic clock.
package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
)

var (
	flagURL       = flag.String("url", "ws://localhost:8091/ws", "server WebSocket URL")
	flagRooms     = flag.Int("rooms", 1, "rooms to create")
	flagPlayers   = flag.Int("players", 30, "players per room (host included)")
	flagHz        = flag.Float64("hz", 25, "POINTS batches per second per drawing bot")
	flagPts       = flag.Int("pts", 6, "points per POINTS batch")
	flagStrokeMs  = flag.Int("stroke", 1500, "stroke length in ms (END + new BEGIN after)")
	flagDuration  = flag.Duration("duration", 0, "stop after this long (0 = run until -rounds)")
	flagRounds    = flag.Int("rounds", 0, "stop once every room completed this many rounds (0 = until -duration)")
	flagMode      = flag.String("mode", "play", "play | churn | slow")
	flagChurn     = flag.Float64("churn", 0.2, "churn mode: fraction of bots cycled every -churnevery")
	flagChurnEv   = flag.Duration("churnevery", 5*time.Second, "churn mode: cycle period")
	flagPID       = flag.Int("pid", 0, "server PID for RSS/CPU sampling (0 = off)")
	flagDrawSec   = flag.Int("drawsec", 60, "settings.drawSec")
	flagRevealSec = flag.Int("revealsec", 3, "settings.revealSec")
	flagVoteSec   = flag.Int("votesec", 15, "settings.voteSec")
	flagNightSec  = flag.Int("nightsec", 5, "settings.nightSec")
	flagResultSec = flag.Int("resultsec", 3, "settings.resultSec")
	flagSlowBuf   = flag.Int("slowrcvbuf", 4096, "slow mode: SO_RCVBUF of the slow client")
	flagReport    = flag.Duration("report", 5*time.Second, "interval report period")
	flagRampMs    = flag.Int("ramp", 5, "ms between bot connects")
	flagAdminTok  = flag.String("admintoken", "", "file with the admin token: also sample Go heap via /admin/api/stats")
)

var base = time.Now()

func nowNs() int64 { return int64(time.Since(base)) }

// ---- stats ----------------------------------------------------------------

const (
	histRes     = 50 * time.Microsecond
	histBuckets = 20000 // 1 s
)

type hist struct {
	b    [histBuckets + 1]atomic.Int64
	n    atomic.Int64
	maxN atomic.Int64
}

func (h *hist) add(d time.Duration) {
	i := int(d / histRes)
	if i < 0 {
		i = 0
	}
	if i > histBuckets {
		i = histBuckets
	}
	h.b[i].Add(1)
	h.n.Add(1)
	for {
		m := h.maxN.Load()
		if int64(d) <= m || h.maxN.CompareAndSwap(m, int64(d)) {
			break
		}
	}
}

// snapshot copies the counts (for interval deltas).
func (h *hist) snapshot() []int64 {
	out := make([]int64, histBuckets+1)
	for i := range out {
		out[i] = h.b[i].Load()
	}
	return out
}

func pct(counts []int64, ps ...float64) []time.Duration {
	var total int64
	for _, c := range counts {
		total += c
	}
	out := make([]time.Duration, len(ps))
	if total == 0 {
		return out
	}
	for k, p := range ps {
		target := int64(float64(total) * p)
		var acc int64
		for i, c := range counts {
			acc += c
			if acc > target {
				out[k] = time.Duration(i)*histRes + histRes/2
				break
			}
		}
	}
	return out
}

type stats struct {
	lat          hist
	framesRx     atomic.Int64 // binary relay frames received
	pointsTx     atomic.Int64 // POINTS frames sent
	framesTx     atomic.Int64 // all binary frames sent
	textRx       atomic.Int64
	stateRx      atomic.Int64
	bytesRx      atomic.Int64
	snapshots    atomic.Int64
	unmatched    atomic.Int64
	unexpected   atomic.Int64 // unexpected disconnects
	intentional  atomic.Int64
	resumes      atomic.Int64
	resumeFail   atomic.Int64
	resumeLat    hist
	connected    atomic.Int64
	errMu        sync.Mutex
	errs         map[string]int
	discReasons  map[string]int
	slowDropAt   atomic.Int64 // ns when others saw the slow bot disconnected
	slowStopAt   atomic.Int64 // ns when the slow bot stopped reading
	slowClosedAt atomic.Int64
}

var st = stats{errs: map[string]int{}, discReasons: map[string]int{}}

func (s *stats) err(code string) {
	s.errMu.Lock()
	s.errs[code]++
	s.errMu.Unlock()
}

func (s *stats) disc(reason string) {
	s.errMu.Lock()
	s.discReasons[reason]++
	s.errMu.Unlock()
}

// ---- process sampling ---------------------------------------------------------

type procSample struct {
	rssKB   int64
	cpuPct  float64
	heapMiB float64 // from /admin/api/stats (-admintoken), else 0
}

// heapNow is the last Go HeapAlloc (MiB, ×1000) read from the admin API.
var heapNow atomic.Int64

// sampleHeap logs into the admin API with the token in file and polls
// /admin/api/stats every second.
func sampleHeap(ctx context.Context, file string) {
	tok, err := os.ReadFile(file)
	if err != nil {
		fmt.Fprintln(os.Stderr, "admintoken:", err)
		return
	}
	base := strings.Replace(strings.Replace(*flagURL, "ws://", "http://", 1), "wss://", "https://", 1)
	base = strings.TrimSuffix(base, "/ws")
	jar, _ := cookiejar.New(nil)
	cl := &http.Client{Jar: jar, Timeout: 5 * time.Second}
	body, _ := json.Marshal(map[string]string{"token": strings.TrimSpace(string(tok))})
	req, _ := http.NewRequestWithContext(ctx, "POST", base+"/admin/api/login", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Admin", "1")
	resp, err := cl.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		fmt.Fprintln(os.Stderr, "admin login failed:", err, resp)
		return
	}
	resp.Body.Close()
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		req, _ := http.NewRequestWithContext(ctx, "GET", base+"/admin/api/stats", nil)
		resp, err := cl.Do(req)
		if err != nil {
			continue
		}
		var s struct {
			HeapMiB float64 `json:"heapMiB"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&s)
		resp.Body.Close()
		heapNow.Store(int64(s.HeapMiB * 1000))
	}
}

type procStats struct {
	mu      sync.Mutex
	samples []procSample
}

var proc procStats

func readRSS(pid int) int64 {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return -1
	}
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, "VmRSS:") {
			f := strings.Fields(l)
			if len(f) >= 2 {
				n, _ := strconv.ParseInt(f[1], 10, 64)
				return n
			}
		}
	}
	return -1
}

func readCPUTicks(pid int) int64 {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return -1
	}
	s := string(b)
	// comm may contain spaces; fields after the closing paren.
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return -1
	}
	f := strings.Fields(s[i+2:])
	// f[0] is field 3 (state); utime=field 14, stime=field 15.
	if len(f) < 13 {
		return -1
	}
	u, _ := strconv.ParseInt(f[11], 10, 64)
	sy, _ := strconv.ParseInt(f[12], 10, 64)
	return u + sy
}

func sampleProc(ctx context.Context, pid int) {
	const hz = 100.0 // USER_HZ
	t := time.NewTicker(time.Second)
	defer t.Stop()
	lastT, lastTicks := time.Now(), readCPUTicks(pid)
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			ticks := readCPUTicks(pid)
			rss := readRSS(pid)
			if ticks < 0 || rss < 0 {
				continue
			}
			cpu := float64(ticks-lastTicks) / hz / now.Sub(lastT).Seconds() * 100
			lastT, lastTicks = now, ticks
			proc.mu.Lock()
			proc.samples = append(proc.samples, procSample{rssKB: rss, cpuPct: cpu, heapMiB: float64(heapNow.Load()) / 1000})
			proc.mu.Unlock()
		}
	}
}

// ---- rooms & bots -------------------------------------------------------------

const ringSize = 8192

type ring [ringSize]atomic.Int64

type roomCtl struct {
	idx      int
	ipBase   string       // bots use ipBase + "." + (n+1)
	code     atomic.Value // string
	codeSet  chan struct{}
	rings    [256]*ring
	bots     []*bot
	settings atomic.Bool
	started  atomic.Bool
	rounds   atomic.Int64 // completed rounds
	maxRound atomic.Int64
	games    atomic.Int64
	slowID   atomic.Value // string: id of the slow bot
}

func newRoomCtl(i int) *roomCtl {
	r := &roomCtl{idx: i, ipBase: fmt.Sprintf("10.%d.%d", 77+i/250, i%250), codeSet: make(chan struct{})}
	for k := range r.rings {
		r.rings[k] = new(ring)
	}
	return r
}

type playerView struct {
	ID        string `json:"id"`
	Slot      int    `json:"slot"`
	Connected bool   `json:"connected"`
	Alive     bool   `json:"alive"`
	Spectator bool   `json:"spectator"`
	Role      string `json:"role"`
}

type stateMsg struct {
	T     string `json:"t"`
	Code  string `json:"code"`
	You   string `json:"you"`
	Token string `json:"token"`
	Slot  int    `json:"slot"`
	Room  *struct {
		HostID   string          `json:"hostId"`
		Phase    string          `json:"phase"`
		Round    int             `json:"round"`
		Settings json.RawMessage `json:"settings"`
		Players  []playerView    `json:"players"`
		Me       struct {
			ID        string `json:"id"`
			IsHost    bool   `json:"isHost"`
			Role      string `json:"role"`
			CanDraw   bool   `json:"canDraw"`
			Vote      string `json:"vote"`
			NightPick string `json:"nightPick"`
		} `json:"me"`
	} `json:"room"`
}

type bot struct {
	rc   *roomCtl
	n    int
	name string
	slow bool

	mu    sync.Mutex // guards conn writes and conn swap
	conn  *websocket.Conn
	alive atomic.Bool // connection up
	// intentional is set before the bot closes its own socket.
	intentional atomic.Bool
	stopRead    atomic.Bool

	id, token string
	slot      atomic.Int64
	canDraw   atomic.Bool
	phase     atomic.Value // string
	round     atomic.Int64
	seq       uint32

	voteMu    sync.Mutex
	votedKey  string // phase+round we already acted on
	nightKey  string
	lastPhase string
	lastRound int
}

var (
	ctx, cancel = context.WithCancel(context.Background())
	wg          sync.WaitGroup
)

func dial(b *bot) (*websocket.Conn, error) {
	d := websocket.Dialer{HandshakeTimeout: 10 * time.Second, ReadBufferSize: 4096, WriteBufferSize: 4096}
	if b.slow {
		nd := &net.Dialer{Control: func(_, _ string, c syscall.RawConn) error {
			var serr error
			_ = c.Control(func(fd uintptr) {
				serr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_RCVBUF, *flagSlowBuf)
			})
			return serr
		}}
		d.NetDialContext = nd.DialContext
	}
	h := http.Header{}
	h.Set("X-Real-IP", fmt.Sprintf("%s.%d", b.rc.ipBase, b.n+1))
	c, _, err := d.DialContext(ctx, *flagURL, h)
	return c, err
}

func (b *bot) write(typ int, data []byte) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.conn == nil || !b.alive.Load() {
		return false
	}
	_ = b.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if err := b.conn.WriteMessage(typ, data); err != nil {
		return false
	}
	return true
}

func (b *bot) sendJSON(v any) bool {
	data, _ := json.Marshal(v)
	return b.write(websocket.TextMessage, data)
}

// connect performs hello (create / join / resume) and starts the reader. It
// returns once welcome arrived.
func (b *bot) connect(action string) error {
	t0 := nowNs()
	c, err := dial(b)
	if err != nil {
		return err
	}
	hello := map[string]any{"t": "hello", "v": 1, "action": action, "name": b.name}
	switch action {
	case "join":
		hello["code"] = b.rc.code.Load().(string)
	case "resume":
		hello = map[string]any{"t": "hello", "v": 1, "action": "resume", "code": b.rc.code.Load().(string), "token": b.token}
	}
	data, _ := json.Marshal(hello)
	_ = c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if err := c.WriteMessage(websocket.TextMessage, data); err != nil {
		c.Close()
		return err
	}
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	for {
		typ, msg, err := c.ReadMessage()
		if err != nil {
			c.Close()
			return err
		}
		if typ != websocket.TextMessage {
			continue
		}
		var m stateMsg
		if json.Unmarshal(msg, &m) != nil {
			continue
		}
		if m.T == "error" {
			var e struct{ Code string }
			_ = json.Unmarshal(msg, &e)
			c.Close()
			return fmt.Errorf("hello error %s", e.Code)
		}
		if m.T == "welcome" {
			b.id, b.token = m.You, m.Token
			b.slot.Store(int64(m.Slot))
			if action == "create" {
				b.rc.code.Store(m.Code)
				close(b.rc.codeSet)
			}
			break
		}
	}
	_ = c.SetReadDeadline(time.Time{})
	b.mu.Lock()
	b.conn = c
	b.intentional.Store(false)
	b.alive.Store(true)
	b.mu.Unlock()
	st.connected.Add(1)
	if action == "resume" {
		st.resumeLat.add(time.Duration(nowNs() - t0))
	}
	wg.Add(1)
	go b.readLoop(c)
	return nil
}

func (b *bot) readLoop(c *websocket.Conn) {
	defer wg.Done()
	defer func() {
		b.mu.Lock()
		if b.conn == c {
			b.alive.Store(false)
		}
		b.mu.Unlock()
		st.connected.Add(-1)
		b.canDraw.Store(false)
	}()
	for {
		if b.stopRead.Load() {
			// Slow consumer: never read again; wait until the server gives up
			// (detected by the others) or the run ends.
			<-ctx.Done()
			c.Close()
			return
		}
		typ, data, err := c.ReadMessage()
		if err != nil {
			if b.intentional.Load() || ctx.Err() != nil {
				return
			}
			st.unexpected.Add(1)
			reason := err.Error()
			if ce, ok := err.(*websocket.CloseError); ok {
				reason = fmt.Sprintf("close %d %s", ce.Code, ce.Text)
			}
			st.disc(reason)
			fmt.Fprintf(os.Stderr, "UNEXPECTED disconnect room %d bot %d: %s\n", b.rc.idx, b.n, reason)
			return
		}
		st.bytesRx.Add(int64(len(data)))
		if typ == websocket.BinaryMessage {
			b.onBinary(data)
			continue
		}
		st.textRx.Add(1)
		b.onText(data)
	}
}

func (b *bot) onBinary(d []byte) {
	if len(d) == 0 {
		return
	}
	switch d[0] {
	case 11:
		st.snapshots.Add(1)
		return
	case 2: // POINTS relay: op, canvas, author, n, x, y...
		st.framesRx.Add(1)
		if len(d) < 8 {
			return
		}
		author := d[2]
		x := int64(int16(binary.LittleEndian.Uint16(d[4:])))
		y := int64(int16(binary.LittleEndian.Uint16(d[6:])))
		seq := y*1000 + x
		sent := b.rc.rings[author][seq%ringSize].Load()
		if sent == 0 {
			st.unmatched.Add(1)
			return
		}
		lat := time.Duration(nowNs() - sent)
		if lat < 0 || lat > 60*time.Second {
			st.unmatched.Add(1)
			return
		}
		st.lat.add(lat)
	default:
		st.framesRx.Add(1)
	}
}

func (b *bot) onText(data []byte) {
	var m stateMsg
	if err := json.Unmarshal(data, &m); err != nil {
		st.err("bad_json")
		return
	}
	switch m.T {
	case "error":
		var e struct{ Code string }
		_ = json.Unmarshal(data, &e)
		st.err(e.Code)
		return
	case "kicked", "bye":
		st.err("srv_" + m.T)
		return
	case "state":
	default:
		return
	}
	st.stateRx.Add(1)
	r := m.Room
	if r == nil {
		return
	}
	b.canDraw.Store(r.Me.CanDraw)
	b.phase.Store(r.Phase)
	b.round.Store(int64(r.Round))
	if int64(r.Round) > b.rc.maxRound.Load() {
		b.rc.maxRound.Store(int64(r.Round))
	}
	if sid, _ := b.rc.slowID.Load().(string); sid != "" && !b.slow {
		for _, p := range r.Players {
			if p.ID == sid && !p.Connected && st.slowStopAt.Load() != 0 {
				st.slowDropAt.CompareAndSwap(0, nowNs())
			}
		}
	}

	b.voteMu.Lock()
	defer b.voteMu.Unlock()
	prevPhase, prevRound := b.lastPhase, b.lastRound
	b.lastPhase, b.lastRound = r.Phase, r.Round
	if r.Me.IsHost && (r.Phase != prevPhase || r.Round != prevRound) {
		// Count a round as complete when the next one reveals or the game ends.
		if r.Phase == "reveal" && r.Round > 1 && prevPhase != "reveal" {
			b.rc.rounds.Add(1)
		}
		if r.Phase == "gameover" && prevPhase != "gameover" {
			b.rc.rounds.Add(1)
			b.rc.games.Add(1)
		}
	}
	key := r.Phase + strconv.Itoa(r.Round)
	switch r.Phase {
	case "lobby":
		if r.Me.IsHost {
			b.hostLobby(r.Settings, r.Players)
		}
	case "gameover":
		if r.Me.IsHost && b.votedKey != key {
			b.votedKey = key
			go func() {
				time.Sleep(time.Second)
				b.rc.started.Store(false)
				b.sendJSON(map[string]any{"t": "again"})
			}()
		}
	case "voting":
		if b.votedKey == key || r.Me.Vote != "" || !b.isAlive(r.Players, r.Me.ID) {
			return
		}
		b.votedKey = key
		var cands []string
		for _, p := range r.Players {
			if p.Alive && p.ID != r.Me.ID {
				cands = append(cands, p.ID)
			}
		}
		target := "skip"
		if len(cands) > 0 && rand.IntN(4) > 0 {
			target = cands[rand.IntN(len(cands))]
		}
		go func() {
			time.Sleep(time.Duration(200+rand.IntN(1800)) * time.Millisecond)
			b.sendJSON(map[string]any{"t": "vote", "target": target})
		}()
	case "night":
		if r.Me.Role != "impostor" || b.nightKey == key || r.Me.NightPick != "" || !b.isAlive(r.Players, r.Me.ID) {
			return
		}
		b.nightKey = key
		var cands []string
		for _, p := range r.Players {
			if p.Alive && p.ID != r.Me.ID && p.Role != "impostor" {
				cands = append(cands, p.ID)
			}
		}
		if len(cands) == 0 {
			return
		}
		target := cands[rand.IntN(len(cands))]
		go func() {
			time.Sleep(time.Duration(200+rand.IntN(800)) * time.Millisecond)
			b.sendJSON(map[string]any{"t": "night", "target": target})
		}()
	}
}

func (b *bot) isAlive(ps []playerView, id string) bool {
	for _, p := range ps {
		if p.ID == id {
			return p.Alive
		}
	}
	return false
}

// hostLobby sends settings once, then starts when the room is full.
func (b *bot) hostLobby(raw json.RawMessage, ps []playerView) {
	if !b.rc.settings.Load() {
		var s map[string]any
		if json.Unmarshal(raw, &s) != nil {
			st.err("bad_settings")
			return
		}
		s["drawSec"] = *flagDrawSec
		s["revealSec"] = *flagRevealSec
		s["voteSec"] = *flagVoteSec
		s["nightSec"] = *flagNightSec
		s["resultSec"] = *flagResultSec
		b.rc.settings.Store(true)
		b.sendJSON(map[string]any{"t": "settings", "settings": s})
		return
	}
	want := len(b.rc.bots)
	conn := 0
	for _, p := range ps {
		if p.Connected {
			conn++
		}
	}
	if conn >= want && b.rc.started.CompareAndSwap(false, true) {
		go func() {
			time.Sleep(300 * time.Millisecond)
			b.sendJSON(map[string]any{"t": "start"})
		}()
	}
}

// drawLoop sends continuous strokes whenever the server lets this bot draw.
func (b *bot) drawLoop() {
	defer wg.Done()
	period := time.Duration(float64(time.Second) / *flagHz)
	t := time.NewTicker(period)
	defer t.Stop()
	open := false
	var strokeStart time.Time
	x, y := int16(rand.IntN(1000)), int16(rand.IntN(750))
	buf := make([]byte, 0, 2+4*64)
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			if b.slow && b.stopRead.Load() {
				// keep the TCP connection open but quiet
				continue
			}
			if !b.alive.Load() || !b.canDraw.Load() {
				if open && b.alive.Load() {
					b.write(websocket.BinaryMessage, []byte{3})
				}
				open = false
				continue
			}
			if !open || now.Sub(strokeStart) >= time.Duration(*flagStrokeMs)*time.Millisecond {
				if open {
					if b.write(websocket.BinaryMessage, []byte{3}) {
						st.framesTx.Add(1)
					}
				}
				bg := []byte{1, byte(1 + rand.IntN(15)), byte(rand.IntN(4)), 0, 0, 0, 0}
				binary.LittleEndian.PutUint16(bg[3:], uint16(x))
				binary.LittleEndian.PutUint16(bg[5:], uint16(y))
				if !b.write(websocket.BinaryMessage, bg) {
					continue
				}
				st.framesTx.Add(1)
				open, strokeStart = true, now
				continue
			}
			n := *flagPts
			buf = buf[:0]
			buf = append(buf, 2, byte(n))
			seq := b.seq
			b.seq++
			sx, sy := int16(seq%1000), int16(seq/1000%750)
			buf = binary.LittleEndian.AppendUint16(buf, uint16(sx))
			buf = binary.LittleEndian.AppendUint16(buf, uint16(sy))
			for i := 1; i < n; i++ {
				x = clamp(x+int16(rand.IntN(21)-10), 1000)
				y = clamp(y+int16(rand.IntN(21)-10), 750)
				buf = binary.LittleEndian.AppendUint16(buf, uint16(x))
				buf = binary.LittleEndian.AppendUint16(buf, uint16(y))
			}
			slot := b.slot.Load()
			b.rc.rings[slot][int64(seq%750000)%ringSize].Store(nowNs())
			if b.write(websocket.BinaryMessage, buf) {
				st.framesTx.Add(1)
				st.pointsTx.Add(1)
			}
		}
	}
}

func clamp(v, hi int16) int16 {
	if v < 0 {
		return 0
	}
	if v > hi {
		return hi
	}
	return v
}

// drop closes the bot's socket on purpose (abruptly or with a close frame).
func (b *bot) drop() {
	b.mu.Lock()
	c := b.conn
	b.intentional.Store(true)
	b.alive.Store(false)
	b.mu.Unlock()
	if c == nil {
		return
	}
	st.intentional.Add(1)
	if rand.IntN(2) == 0 {
		_ = c.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseGoingAway, ""), time.Now().Add(time.Second))
	}
	_ = c.Close()
}

func churnLoop(rc *roomCtl) {
	defer wg.Done()
	t := time.NewTicker(*flagChurnEv)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if p, _ := rc.bots[0].phase.Load().(string); p != "drawing" {
			continue
		}
		k := int(float64(len(rc.bots))**flagChurn + 0.5)
		for _, i := range rand.Perm(len(rc.bots))[:k] {
			b := rc.bots[i]
			off := time.Duration(rand.IntN(int(*flagChurnEv/time.Millisecond/2))) * time.Millisecond
			wg.Add(1)
			go func() {
				defer wg.Done()
				select {
				case <-time.After(off):
				case <-ctx.Done():
					return
				}
				if !b.alive.Load() {
					return
				}
				b.drop()
				select {
				case <-time.After(time.Duration(500+rand.IntN(1500)) * time.Millisecond):
				case <-ctx.Done():
					return
				}
				st.resumes.Add(1)
				if err := b.connect("resume"); err != nil && ctx.Err() == nil {
					st.resumeFail.Add(1)
					fmt.Fprintf(os.Stderr, "resume failed room %d bot %d: %v\n", rc.idx, b.n, err)
				}
			}()
		}
	}
}

func slowLoop(rc *roomCtl, b *bot) {
	defer wg.Done()
	for ctx.Err() == nil {
		if p, _ := b.phase.Load().(string); p == "drawing" {
			time.Sleep(2 * time.Second)
			st.slowStopAt.Store(nowNs())
			b.stopRead.Store(true)
			fmt.Printf("slow bot %s stopped reading at t=%.1fs\n", b.id, time.Since(base).Seconds())
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func setupRoom(rc *roomCtl) error {
	n := *flagPlayers
	for i := 0; i < n; i++ {
		rc.bots = append(rc.bots, &bot{rc: rc, n: i, name: fmt.Sprintf("bot%d-%d", rc.idx, i)})
	}
	if *flagMode == "slow" {
		sb := &bot{rc: rc, n: n, name: fmt.Sprintf("slow%d", rc.idx), slow: true}
		rc.bots = append(rc.bots, sb)
	}
	if len(rc.bots) > 30 {
		return fmt.Errorf("room %d: %d bots exceed the 30-player cap", rc.idx, len(rc.bots))
	}
	if err := rc.bots[0].connect("create"); err != nil {
		return fmt.Errorf("room %d create: %w", rc.idx, err)
	}
	for _, b := range rc.bots[1:] {
		time.Sleep(time.Duration(*flagRampMs) * time.Millisecond)
		if err := b.connect("join"); err != nil {
			return fmt.Errorf("room %d join bot %d: %w", rc.idx, b.n, err)
		}
		if b.slow {
			rc.slowID.Store(b.id)
		}
	}
	for _, b := range rc.bots {
		wg.Add(1)
		go b.drawLoop()
	}
	if *flagMode == "churn" {
		wg.Add(1)
		go churnLoop(rc)
	}
	if *flagMode == "slow" {
		wg.Add(1)
		go slowLoop(rc, rc.bots[len(rc.bots)-1])
	}
	return nil
}

func main() {
	flag.Parse()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	go func() { <-sig; cancel() }()

	if *flagPID > 0 {
		go sampleProc(ctx, *flagPID)
	}
	if *flagAdminTok != "" {
		go sampleHeap(ctx, *flagAdminTok)
	}
	fmt.Printf("loadtest: url=%s rooms=%d players=%d hz=%.0f pts=%d mode=%s duration=%s rounds=%d\n",
		*flagURL, *flagRooms, *flagPlayers, *flagHz, *flagPts, *flagMode, *flagDuration, *flagRounds)

	rooms := make([]*roomCtl, *flagRooms)
	var setupWG sync.WaitGroup
	var setupErr atomic.Value
	for i := range rooms {
		rooms[i] = newRoomCtl(i)
		setupWG.Add(1)
		go func(rc *roomCtl) {
			defer setupWG.Done()
			if err := setupRoom(rc); err != nil {
				setupErr.Store(err)
				fmt.Fprintln(os.Stderr, "setup:", err)
			}
		}(rooms[i])
	}
	setupWG.Wait()
	if e := setupErr.Load(); e != nil {
		cancel()
		wg.Wait()
		os.Exit(1)
	}
	fmt.Printf("setup done in %.1fs, %d connections\n", time.Since(base).Seconds(), st.connected.Load())

	start := time.Now()
	var deadline <-chan time.Time
	if *flagDuration > 0 {
		deadline = time.After(*flagDuration)
	}
	rep := time.NewTicker(*flagReport)
	defer rep.Stop()
	lastHist := st.lat.snapshot()
	lastRx, lastT := st.framesRx.Load(), time.Now()
	var peakFPS float64
	var fpsSum float64
	var fpsN int
loop:
	for {
		select {
		case <-ctx.Done():
			break loop
		case <-deadline:
			break loop
		case now := <-rep.C:
			h := st.lat.snapshot()
			d := make([]int64, len(h))
			for i := range h {
				d[i] = h[i] - lastHist[i]
			}
			lastHist = h
			rx := st.framesRx.Load()
			fps := float64(rx-lastRx) / now.Sub(lastT).Seconds()
			lastRx, lastT = rx, now
			if fps > peakFPS {
				peakFPS = fps
			}
			if fps > 0 {
				fpsSum += fps
				fpsN++
			}
			p := pct(d, 0.5, 0.95, 0.99)
			var phases []string
			for _, rc := range rooms {
				ph, _ := rc.bots[0].phase.Load().(string)
				phases = append(phases, fmt.Sprintf("%s/r%d", ph, rc.bots[0].round.Load()))
				if len(phases) >= 3 {
					break
				}
			}
			ps := lastProc()
			fmt.Printf("[%5.0fs] conns=%d rx=%.0f fr/s p50=%s p95=%s p99=%s rss=%.1fMiB heap=%.1fMiB cpu=%.0f%% unexpected=%d rooms=%s\n",
				time.Since(start).Seconds(), st.connected.Load(), fps, ms(p[0]), ms(p[1]), ms(p[2]),
				float64(ps.rssKB)/1024, ps.heapMiB, ps.cpuPct, st.unexpected.Load(), strings.Join(phases, ","))
			if *flagRounds > 0 {
				done := true
				for _, rc := range rooms {
					if rc.rounds.Load() < int64(*flagRounds) {
						done = false
					}
				}
				if done {
					break loop
				}
			}
		}
	}
	elapsed := time.Since(start)
	cancel()
	for _, rc := range rooms {
		for _, b := range rc.bots {
			b.intentional.Store(true)
			b.mu.Lock()
			if b.conn != nil {
				b.conn.Close()
			}
			b.mu.Unlock()
		}
	}
	waitTimeout(&wg, 5*time.Second)
	report(rooms, elapsed, peakFPS, fpsSum, fpsN)
}

func waitTimeout(wg *sync.WaitGroup, d time.Duration) {
	ch := make(chan struct{})
	go func() { wg.Wait(); close(ch) }()
	select {
	case <-ch:
	case <-time.After(d):
	}
}

func lastProc() procSample {
	proc.mu.Lock()
	defer proc.mu.Unlock()
	if len(proc.samples) == 0 {
		return procSample{}
	}
	return proc.samples[len(proc.samples)-1]
}

func ms(d time.Duration) string { return fmt.Sprintf("%.2fms", float64(d)/1e6) }

func report(rooms []*roomCtl, elapsed time.Duration, peakFPS, fpsSum float64, fpsN int) {
	h := st.lat.snapshot()
	p := pct(h, 0.5, 0.95, 0.99, 0.999)
	fmt.Println("==== summary ====")
	fmt.Printf("elapsed            %.1fs\n", elapsed.Seconds())
	var rounds, games, maxRound int64
	for _, rc := range rooms {
		rounds += rc.rounds.Load()
		games += rc.games.Load()
		maxRound = max(maxRound, rc.maxRound.Load())
	}
	fmt.Printf("rounds completed   %d (all rooms), games finished %d, max round seen %d\n", rounds, games, maxRound)
	fmt.Printf("frames sent        %d (POINTS %d)\n", st.framesTx.Load(), st.pointsTx.Load())
	fmt.Printf("frames received    %d  (avg %.0f/s while drawing, peak %.0f/s)\n", st.framesRx.Load(), safeDiv(fpsSum, float64(fpsN)), peakFPS)
	fmt.Printf("latency samples    %d (unmatched %d)\n", st.lat.n.Load(), st.unmatched.Load())
	fmt.Printf("relay latency      p50=%s p95=%s p99=%s p99.9=%s max=%s\n", ms(p[0]), ms(p[1]), ms(p[2]), ms(p[3]), ms(time.Duration(st.lat.maxN.Load())))
	fmt.Printf("text msgs rx       %d (state %d), snapshots %d, bytes rx %.1f MiB\n", st.textRx.Load(), st.stateRx.Load(), st.snapshots.Load(), float64(st.bytesRx.Load())/(1<<20))
	fmt.Printf("disconnects        unexpected=%d intentional=%d\n", st.unexpected.Load(), st.intentional.Load())
	if st.resumes.Load() > 0 {
		rp := pct(st.resumeLat.snapshot(), 0.5, 0.99)
		fmt.Printf("resumes            %d (failed %d) resume RTT p50=%s p99=%s\n", st.resumes.Load(), st.resumeFail.Load(), ms(rp[0]), ms(rp[1]))
	}
	if s := st.slowStopAt.Load(); s != 0 {
		if dr := st.slowDropAt.Load(); dr != 0 {
			fmt.Printf("slow consumer      dropped by server %.1fs after it stopped reading\n", float64(dr-s)/1e9)
		} else {
			fmt.Printf("slow consumer      NOT dropped within the run\n")
		}
	}
	st.errMu.Lock()
	fmt.Printf("server errors      %v\n", st.errs)
	fmt.Printf("disc reasons       %v\n", st.discReasons)
	st.errMu.Unlock()
	proc.mu.Lock()
	defer proc.mu.Unlock()
	if n := len(proc.samples); n > 0 {
		var maxRSS int64
		var sumCPU, maxCPU, maxHeap float64
		cpus := make([]float64, 0, n)
		for _, s := range proc.samples {
			maxRSS = max(maxRSS, s.rssKB)
			maxHeap = max(maxHeap, s.heapMiB)
			sumCPU += s.cpuPct
			maxCPU = max(maxCPU, s.cpuPct)
			cpus = append(cpus, s.cpuPct)
		}
		sort.Float64s(cpus)
		fmt.Printf("server RSS         max %.1f MiB, last %.1f MiB\n", float64(maxRSS)/1024, float64(proc.samples[n-1].rssKB)/1024)
		if maxHeap > 0 {
			fmt.Printf("server Go heap     max %.1f MiB (HeapAlloc, includes garbage not yet collected)\n", maxHeap)
		}
		fmt.Printf("server CPU         avg %.0f%% p50 %.0f%% max %.0f%% (100%% = one core; %d samples)\n", sumCPU/float64(n), cpus[n/2], maxCPU, n)
	}
}

func safeDiv(a, b float64) float64 {
	if b == 0 {
		return 0
	}
	return a / b
}
