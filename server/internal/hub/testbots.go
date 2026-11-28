package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"inkalibi/internal/aidraw"
	"inkalibi/internal/auth"
	"inkalibi/internal/game"
	"inkalibi/internal/proto"
)

// Test bots: the admin console can fill any room (or a fresh admin-hosted
// "test lobby") with server-side bots that play like real players. They join
// over a loopback WebSocket to this very server (Config.SelfURL), so they go
// through exactly the same hello / validation / relay path as browsers. When
// they may draw, each bot asks the Workers AI sketcher (the admin "Draw with
// AI" model and prompt) to doodle its word — impostors bluff with the
// category — and sends the humanised strokes live. Without Cloudflare
// credentials (or when the model fails) they draw the built-in stub doodle.

// MaxTestBots caps the bots in one room.
const MaxTestBots = 12

// TestBotOps is the admin console's test bot API (implemented by *Hub).
type TestBotOps interface {
	TestBots(code string) int
	AddTestBots(code string, n int) (int, error)
	RemoveTestBots(code string) int
	CreateTestLobby(n int, lang string) (string, error)
}

var _ TestBotOps = (*Hub)(nil)

// ErrTestBotsUnavailable: the hub does not know its own address.
const ErrTestBotsUnavailable = "testbots_unavailable"

type testBots struct {
	once   sync.Once
	ctx    context.Context
	cancel context.CancelFunc
	mu     sync.Mutex
	rooms  map[string][]*testBot
	seq    atomic.Int64
}

func (h *Hub) bots() *testBots {
	tb := &h.testBots
	tb.once.Do(func() {
		tb.ctx, tb.cancel = context.WithCancel(context.Background())
		tb.rooms = map[string][]*testBot{}
	})
	return tb
}

// stopTestBots ends every bot (hub shutdown).
func (h *Hub) stopTestBots() {
	tb := h.bots()
	tb.cancel()
}

// TestBots implements TestBotOps.
func (h *Hub) TestBots(code string) int {
	code, _ = normalizeCode(code)
	tb := h.bots()
	tb.mu.Lock()
	defer tb.mu.Unlock()
	return len(tb.rooms[code])
}

// RemoveTestBots implements TestBotOps: every bot leaves the room.
func (h *Hub) RemoveTestBots(code string) int {
	code, _ = normalizeCode(code)
	tb := h.bots()
	tb.mu.Lock()
	bs := tb.rooms[code]
	delete(tb.rooms, code)
	tb.mu.Unlock()
	for _, b := range bs {
		b.quit()
	}
	return len(bs)
}

// CreateTestLobby implements TestBotOps: an admin-hosted room with n bots.
func (h *Hub) CreateTestLobby(n int, lang string) (string, error) {
	if h.cfg.SelfURL == "" {
		return "", badAction(ErrTestBotsUnavailable)
	}
	if lang != "ka" {
		lang = "en"
	}
	s := game.DefaultSettings(lang)
	s.MaxPlayers = maxPlayersPerRoom
	code, err := h.CreateRoom(&s, false)
	if err != nil {
		return "", err
	}
	if _, err := h.AddTestBots(code, n); err != nil {
		return code, err
	}
	return code, nil
}

// AddTestBots implements TestBotOps. It returns the room's bot count.
func (h *Hub) AddTestBots(code string, n int) (int, error) {
	if h.cfg.SelfURL == "" {
		return 0, badAction(ErrTestBotsUnavailable)
	}
	code, ok := normalizeCode(code)
	if !ok || h.lookup(code) == nil {
		return 0, ErrNoRoom
	}
	tb := h.bots()
	tb.mu.Lock()
	have := len(tb.rooms[code])
	n = min(n, MaxTestBots-have)
	if n < 1 {
		tb.mu.Unlock()
		return have, badAction(proto.ErrBadRequest)
	}
	var added []*testBot
	for range n {
		i := int(tb.seq.Add(1))
		b := &testBot{h: h, code: code, n: i, name: botName(i), avatar: botSeed()}
		b.ctx, b.cancel = context.WithCancel(tb.ctx)
		tb.rooms[code] = append(tb.rooms[code], b)
		added = append(added, b)
	}
	total := len(tb.rooms[code])
	tb.mu.Unlock()
	go func() {
		for i, b := range added {
			if i > 0 {
				select {
				case <-b.ctx.Done():
					return
				case <-time.After(300 * time.Millisecond):
				}
			}
			go b.run()
		}
	}()
	h.log.Info("admin added test bots", "room", code, "n", n)
	return total, nil
}

func (h *Hub) forgetBot(b *testBot) {
	tb := h.bots()
	tb.mu.Lock()
	defer tb.mu.Unlock()
	bs := tb.rooms[b.code]
	for i, x := range bs {
		if x == b {
			bs = append(bs[:i], bs[i+1:]...)
			break
		}
	}
	if len(bs) == 0 {
		delete(tb.rooms, b.code)
	} else {
		tb.rooms[b.code] = bs
	}
}

var botNames = []string{
	"Nino", "Gio", "Ana", "Luka", "Mariam", "Dato", "Tako", "Saba", "Elene", "Levan",
	"Keti", "Nika", "Salome", "Irakli", "Tamar", "Sandro", "Lizi", "Beka", "Natia", "Zura",
}

func botName(i int) string {
	n := "Bot " + botNames[(i-1)%len(botNames)]
	if r := (i - 1) / len(botNames); r > 0 {
		n += fmt.Sprintf(" %d", r+1)
	}
	return n
}

func botSeed() string {
	const abc = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, 10)
	for i := range b {
		b[i] = abc[rand.IntN(len(abc))]
	}
	return string(b)
}

// ---- one bot ---------------------------------------------------------------

type testBot struct {
	h            *Hub
	code         string
	n            int
	name, avatar string
	ctx          context.Context
	cancel       context.CancelFunc

	wmu  sync.Mutex
	conn *websocket.Conn

	offsetMs atomic.Int64 // server now - local now

	smu      sync.Mutex
	room     *game.RoomView
	phaseKey string
	drawKey  string
	drawDone string
	drawing  bool
}

func (b *testBot) quit() {
	b.send(map[string]string{"t": proto.TypeLeave})
	time.AfterFunc(300*time.Millisecond, b.cancel)
}

func (b *testBot) send(v any) bool {
	data, _ := json.Marshal(v)
	return b.write(websocket.TextMessage, data)
}

func (b *testBot) write(typ int, data []byte) bool {
	b.wmu.Lock()
	defer b.wmu.Unlock()
	if b.conn == nil {
		return false
	}
	_ = b.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return b.conn.WriteMessage(typ, data) == nil
}

func (b *testBot) dial() (*websocket.Conn, error) {
	u, err := url.Parse(b.h.cfg.SelfURL)
	if err != nil {
		return nil, err
	}
	scheme := "http"
	if u.Scheme == "wss" {
		scheme = "https"
	}
	hdr := http.Header{}
	hdr.Set("Origin", scheme+"://"+u.Host)
	if name := auth.ClientIPHeader(); name != "" {
		hdr.Set(name, fmt.Sprintf("127.0.%d.%d", 10+b.n/250, 1+b.n%250))
	}
	d := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
	c, _, err := d.DialContext(b.ctx, b.h.cfg.SelfURL, hdr)
	if err != nil {
		return nil, err
	}
	hello := map[string]any{"t": proto.TypeHello, "v": 1, "action": "join", "code": b.code, "name": b.name, "avatar": b.avatar}
	data, _ := json.Marshal(hello)
	if err := c.WriteMessage(websocket.TextMessage, data); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func (b *testBot) run() {
	defer b.h.forgetBot(b)
	defer b.cancel()
	var c *websocket.Conn
	for try := 0; ; try++ {
		var err error
		if c, err = b.dial(); err == nil {
			break
		}
		if try >= 3 || b.ctx.Err() != nil {
			b.h.log.Warn("test bot could not join", "room", b.code, "bot", b.name, "err", err)
			return
		}
		time.Sleep(time.Second)
	}
	b.wmu.Lock()
	b.conn = c
	b.wmu.Unlock()
	go func() {
		<-b.ctx.Done()
		b.wmu.Lock()
		_ = c.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
		b.wmu.Unlock()
		c.Close()
	}()
	go func() { // heartbeat
		t := time.NewTicker(20 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-b.ctx.Done():
				return
			case <-t.C:
				b.send(map[string]string{"t": "ping"})
			}
		}
	}()
	c.SetPingHandler(func(s string) error {
		b.wmu.Lock()
		defer b.wmu.Unlock()
		err := c.WriteControl(websocket.PongMessage, []byte(s), time.Now().Add(5*time.Second))
		if errors.Is(err, websocket.ErrCloseSent) {
			return nil
		}
		return err
	})
	for {
		typ, data, err := c.ReadMessage()
		if err != nil {
			return
		}
		if typ != websocket.TextMessage {
			continue
		}
		var m struct {
			T      string         `json:"t"`
			Code   string         `json:"code"`
			Now    int64          `json:"now"`
			Room   *game.RoomView `json:"room"`
			Reason string         `json:"reason"`
		}
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		switch m.T {
		case "state":
			if m.Room != nil {
				b.offsetMs.Store(m.Now - time.Now().UnixMilli())
				b.onState(m.Room)
			}
		case "kicked", "bye":
			return
		case "error":
			if m.Code == proto.ErrNameTaken {
				b.h.log.Info("test bot name taken", "bot", b.name)
				return
			}
		}
	}
}

func (b *testBot) serverNow() int64 { return time.Now().UnixMilli() + b.offsetMs.Load() }

func (b *testBot) currentKey() string {
	b.smu.Lock()
	defer b.smu.Unlock()
	return b.phaseKey
}

// later runs fn after d unless the phase moved on.
func (b *testBot) later(d time.Duration, key string, fn func(r *game.RoomView)) {
	time.AfterFunc(d, func() {
		if b.ctx.Err() != nil || b.currentKey() != key {
			return
		}
		b.smu.Lock()
		r := b.room
		b.smu.Unlock()
		if r != nil {
			fn(r)
		}
	})
}

func jitter(minMs, maxMs int) time.Duration {
	return time.Duration(minMs+rand.IntN(maxMs-minMs+1)) * time.Millisecond
}

func findPlayer(r *game.RoomView, id string) *game.PlayerView {
	for i := range r.Players {
		if r.Players[i].ID == id {
			return &r.Players[i]
		}
	}
	return nil
}

func (b *testBot) onState(r *game.RoomView) {
	key := fmt.Sprintf("%s/%d", r.Phase, r.Round)
	me := findPlayer(r, r.Me.ID)
	alive := me != nil && me.Alive && !me.Spectator

	b.smu.Lock()
	changed := key != b.phaseKey
	b.room, b.phaseKey = r, key
	if r.Phase == game.PhaseLobby || r.Phase == game.PhaseGameOver {
		b.drawDone = ""
	}
	dk := ""
	if r.Phase == game.PhaseDrawing {
		dk = fmt.Sprintf("r%d", r.Round)
		if r.Turn != nil {
			dk = fmt.Sprintf("r%d/t%d", r.Round, r.Turn.Index)
		}
	}
	b.drawKey = dk
	startDraw := dk != "" && r.Me.CanDraw && b.drawDone != dk && !b.drawing
	if startDraw {
		b.drawing = true
	}
	b.smu.Unlock()

	if startDraw {
		deadline := r.Deadline
		if r.Turn != nil && r.Turn.Deadline > 0 {
			deadline = r.Turn.Deadline
		}
		go b.draw(dk, r, deadline)
	}
	if !changed || !alive {
		return
	}
	switch r.Phase {
	case game.PhaseVoting:
		if r.Me.Vote == "" {
			b.later(jitter(3000, 10000), key, b.vote)
		}
	case game.PhaseNight:
		if r.Me.Role == game.RoleImpostor && r.Me.NightPick == "" {
			b.later(jitter(2000, 5000), key, b.nightPick)
		}
	}
}

func (b *testBot) vote(r *game.RoomView) {
	var cands []string
	for _, p := range r.Players {
		if p.Alive && !p.Spectator && p.ID != r.Me.ID {
			cands = append(cands, p.ID)
		}
	}
	target := "skip"
	if len(cands) > 0 && rand.IntN(5) != 0 {
		target = cands[rand.IntN(len(cands))]
	}
	b.send(map[string]string{"t": proto.TypeVote, "target": target})
}

func (b *testBot) nightPick(r *game.RoomView) {
	var cands []string
	for _, p := range r.Players {
		if p.Alive && !p.Spectator && p.ID != r.Me.ID && p.Role != game.RoleImpostor {
			cands = append(cands, p.ID)
		}
	}
	if len(cands) > 0 {
		b.send(map[string]string{"t": proto.TypeNight, "target": cands[rand.IntN(len(cands))]})
	}
}

// draw asks the AI for a sketch and sends it, paced, while the bot may draw.
func (b *testBot) draw(dk string, r *game.RoomView, deadline int64) {
	defer func() {
		b.smu.Lock()
		b.drawing = false
		b.smu.Unlock()
	}()
	still := func() bool {
		if b.ctx.Err() != nil {
			return false
		}
		b.smu.Lock()
		defer b.smu.Unlock()
		return b.drawKey == dk && b.room != nil && b.room.Me.CanDraw
	}
	left := func() time.Duration {
		return time.Duration(deadline-b.serverNow())*time.Millisecond - aiDrawSafety
	}
	if left() < aiDrawMinBudget {
		return
	}
	subject := r.Me.Prompt
	if subject == "" && r.Me.Category != "" {
		subject = "something vague that could fit the category \"" + r.Me.Category + "\""
	}
	if subject == "" {
		subject = "a doodle"
	}
	gen, ready := b.h.aiDrawGen()
	if !ready {
		gen = aidraw.Stub{}
	}
	s := b.h.config().AIDraw
	model := s.Model
	if model == "" {
		model = aidraw.DefaultModel
	}
	hint := min(aiDrawMaxBudget, max(aiDrawMinBudget, left()-aiDrawThinkGuess))
	ctx, cancel := context.WithTimeout(b.ctx, max(left()-aiDrawMinBudget/2, time.Second))
	strokes, err := gen.Draw(ctx, aidraw.Request{Model: model, System: s.SystemPrompt, Subject: subject, Budget: hint, Lang: r.Settings.Lang})
	cancel()
	if err != nil || len(strokes) == 0 {
		if b.ctx.Err() != nil {
			return
		}
		b.h.log.Info("test bot AI drawing failed, using stub", "bot", b.name, "err", err)
		strokes, _ = aidraw.Stub{}.Draw(b.ctx, aidraw.Request{})
	}
	if !still() {
		return
	}
	budget := min(aiDrawMaxBudget, left())
	if budget < time.Second {
		return
	}
	rng := rand.New(rand.NewPCG(rand.Uint64(), rand.Uint64()))
	plan := aidraw.Humanize(strokes, budget, rng)
	start := time.Now()
	open := false
	for _, a := range plan {
		if d := time.Until(start.Add(a.At)); d > 0 {
			select {
			case <-b.ctx.Done():
				return
			case <-time.After(d):
			}
		}
		if a.Frame.Op != proto.OpEnd && !still() {
			break
		}
		frame, err := proto.EncodeClientFrame(a.Frame)
		if err != nil {
			continue
		}
		if !b.write(websocket.BinaryMessage, frame) {
			return
		}
		open = a.Frame.Op != proto.OpEnd
	}
	if open {
		if f, err := proto.EncodeClientFrame(proto.Frame{Op: proto.OpEnd}); err == nil {
			b.write(websocket.BinaryMessage, f)
		}
	}
	b.smu.Lock()
	b.drawDone = dk
	b.smu.Unlock()
}
