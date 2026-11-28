// Command bots joins friendly test bots to an existing Ink Alibi room so a
// single person can play complete games on a local server.
//
// The bots join as regular players (they never start the game and never
// change settings — the human host does that), draw simple recognisable
// doodles while they may draw, vote, pick a victim at night when they are
// impostors and chat a little.
//
// Usage (from server/, with the server running locally):
//
//	go run ./cmd/bots -room ABCD -n 3
//	go run ./cmd/bots -room abcd -n 5 -lang ka -speed 2
//	make bots ROOM=ABCD N=4            (from the project root)
//
// Each bot sends its own X-Real-IP (127.0.10.N) so the server's per-IP limits
// see distinct players — this works when the server trusts that header
// (CLIENT_IP_HEADER=X-Real-IP, as `make run` sets). The Origin header is set to
// the server's own origin, so the origin check passes without DEV=1.
package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"math"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
)

var (
	flagURL   = flag.String("url", "ws://localhost:8080/ws", "server WebSocket URL")
	flagRoom  = flag.String("room", "", "room code to join (required, case-insensitive)")
	flagN     = flag.Int("n", 3, "number of bots (1..29)")
	flagLang  = flag.String("lang", "en", "bot names and chat language: en | ka")
	flagSpeed = flag.Float64("speed", 1.0, "speed multiplier for thinking delays and drawing (2 = twice as fast)")
	flagQuiet = flag.Bool("quiet", false, "only log errors and bot exits")
	flagProf  = flag.Bool("profiles", false, "give each bot an economy profile (so matches pay out, as with real players)")
)

// ---- names, chat lines ------------------------------------------------------

var namesEN = []string{
	"Nino", "Gio", "Ana", "Luka", "Mariam", "Dato", "Tako", "Saba", "Elene", "Levan",
	"Keti", "Nika", "Salome", "Irakli", "Tamar", "Sandro", "Lizi", "Beka", "Natia", "Zura",
	"Maka", "Toko", "Lasha", "Eka", "Vato", "Teo", "Nutsa", "Guga", "Ia", "Rati",
	"Sopo", "Gela", "Dea", "Otar", "Khatia", "Shota",
}

var namesKA = []string{
	"ნინო", "გიო", "ანა", "ლუკა", "მარიამ", "დათო", "თაკო", "საბა", "ელენე", "ლევან",
	"ქეთი", "ნიკა", "სალომე", "ირაკლი", "თამარ", "სანდრო", "ლიზი", "ბექა", "ნათია", "ზურა",
	"მაკა", "თოკო", "ლაშა", "ეკა", "ვატო", "თეო", "ნუცა", "გუგა", "ია", "რატი",
	"სოფო", "გელა", "დეა", "ოთარ", "ხატია", "შოთა",
}

var chatEN = []string{
	"hmm", "that looks sus", "I drew a house!", "not me", "who drew that?",
	"wait what", "trust me", "lol", "I'm crew, promise", "that's clearly a cat",
	"skip?", "I knew it", "ok ok", "nice drawing", "too obvious",
}

var chatKA = []string{
	"ჰმმ", "ეს საეჭვოა", "სახლი დავხატე!", "მე არა", "ეს ვინ დახატა?",
	"მოიცა, რა?", "მენდეთ", "ხახა", "კრუ ვარ, გეფიცებით", "ეს აშკარად კატაა",
	"გამოვტოვოთ?", "ვიცოდი", "კარგი, კარგი", "ლამაზი ნახატია", "ზედმეტად აშკარაა",
}

// namePool hands out unique bot names (with numbered fallbacks once the list
// is exhausted).
type namePool struct {
	mu     sync.Mutex
	prefix string
	names  []string
	next   int
	round  int
}

func newNamePool(lang string) *namePool {
	p := &namePool{prefix: "Bot ", names: append([]string(nil), namesEN...)}
	if lang == "ka" {
		p.prefix, p.names = "ბოტი ", append([]string(nil), namesKA...)
	}
	rand.Shuffle(len(p.names), func(i, j int) { p.names[i], p.names[j] = p.names[j], p.names[i] })
	return p
}

func (p *namePool) take() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.next >= len(p.names) {
		p.next = 0
		p.round++
	}
	n := p.prefix + p.names[p.next]
	p.next++
	if p.round > 0 {
		n = fmt.Sprintf("%s %d", n, p.round+1)
	}
	return n
}

func randomSeed() string {
	const abc = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, 10)
	for i := range b {
		b[i] = abc[rand.IntN(len(abc))]
	}
	return string(b)
}

// ---- protocol types -----------------------------------------------------------

type playerView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Slot      int    `json:"slot"`
	Connected bool   `json:"connected"`
	Alive     bool   `json:"alive"`
	Spectator bool   `json:"spectator"`
	Role      string `json:"role"`
}

type roomView struct {
	Code     string `json:"code"`
	HostID   string `json:"hostId"`
	Phase    string `json:"phase"`
	Deadline int64  `json:"deadline"`
	Round    int    `json:"round"`
	Settings struct {
		Mode string `json:"mode"`
	} `json:"settings"`
	Players []playerView `json:"players"`
	Me      struct {
		ID        string `json:"id"`
		Slot      int    `json:"slot"`
		Role      string `json:"role"`
		Prompt    string `json:"prompt"`
		Hint      string `json:"hint"`
		CanDraw   bool   `json:"canDraw"`
		Vote      string `json:"vote"`
		NightPick string `json:"nightPick"`
	} `json:"me"`
	Turn *struct {
		ID       string `json:"id"`
		Deadline int64  `json:"deadline"`
		Index    int    `json:"index"`
	} `json:"turn"`
	Result *struct {
		Kind     string `json:"kind"`
		Target   string `json:"target"`
		Infected bool   `json:"infected"`
	} `json:"result"`
	End *struct {
		Winner string `json:"winner"`
		Reason string `json:"reason"`
	} `json:"end"`
}

func (r *roomView) player(id string) *playerView {
	for i := range r.Players {
		if r.Players[i].ID == id {
			return &r.Players[i]
		}
	}
	return nil
}

func (r *roomView) nameOf(id string) string {
	if id == "skip" {
		return "skip"
	}
	if p := r.player(id); p != nil {
		return p.Name
	}
	return id
}

type serverMsg struct {
	T      string    `json:"t"`
	You    string    `json:"you"`
	Token  string    `json:"token"`
	Code   string    `json:"code"` // welcome: room code; error: error code
	Slot   int       `json:"slot"`
	Now    int64     `json:"now"`
	Room   *roomView `json:"room"`
	Reason string    `json:"reason"`
}

// helloError is a server error answer to hello.
type helloError struct{ code string }

func (e *helloError) Error() string { return "server error " + e.code }

func errCode(err error) string {
	var he *helloError
	if errors.As(err, &he) {
		return he.code
	}
	return ""
}

// ---- bot ----------------------------------------------------------------------

type bot struct {
	n      int
	name   string
	avatar string
	ip     string
	names  *namePool

	wmu   sync.Mutex // guards conn writes and swaps
	conn  *websocket.Conn
	up    atomic.Bool
	leave atomic.Bool // shutting down on purpose

	id, token, code string
	profile         string // economy credential ("" = guest)

	canDraw  atomic.Bool
	drawing  atomic.Bool
	offsetMs atomic.Int64 // server now - local now

	smu       sync.Mutex // guards the fields below
	room      *roomView
	phaseKey  string // phase/round of the last state
	drawKey   string // current drawing opportunity
	drawDone  string // drawing opportunity already finished
	lastRole  string
	wasAlive  bool
	changed   bool // changed vote this voting phase
	loggedEnd int
}

var (
	ctx, cancel = context.WithCancel(context.Background())
	wg          sync.WaitGroup
	origin      string
)

func (b *bot) logf(format string, a ...any) {
	if *flagQuiet {
		return
	}
	log.Printf("%-14s %s", b.name, fmt.Sprintf(format, a...))
}

func (b *bot) errorf(format string, a ...any) {
	log.Printf("%-14s %s", b.name, fmt.Sprintf(format, a...))
}

func scaled(minMs, maxMs int) time.Duration {
	d := float64(minMs + rand.IntN(maxMs-minMs+1))
	return time.Duration(d / *flagSpeed * float64(time.Millisecond))
}

func (b *bot) serverNow() int64 { return time.Now().UnixMilli() + b.offsetMs.Load() }

func (b *bot) write(typ int, data []byte) bool {
	b.wmu.Lock()
	defer b.wmu.Unlock()
	if b.conn == nil || !b.up.Load() {
		return false
	}
	_ = b.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return b.conn.WriteMessage(typ, data) == nil
}

func (b *bot) send(v any) bool {
	data, _ := json.Marshal(v)
	return b.write(websocket.TextMessage, data)
}

// hello dials, sends hello and waits for welcome.
func (b *bot) hello(action string) (*websocket.Conn, error) {
	d := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
	h := http.Header{}
	h.Set("X-Real-IP", b.ip)
	h.Set("Origin", origin)
	c, resp, err := d.DialContext(ctx, *flagURL, h)
	if err != nil {
		if resp != nil {
			return nil, fmt.Errorf("dial: %w (HTTP %d)", err, resp.StatusCode)
		}
		return nil, fmt.Errorf("dial: %w", err)
	}
	msg := map[string]any{"t": "hello", "v": 1, "action": action}
	if action == "resume" {
		msg["code"], msg["token"] = b.code, b.token
	} else {
		msg["code"], msg["name"], msg["avatar"] = b.code, b.name, b.avatar
		if b.profile != "" {
			msg["profile"] = b.profile
		}
	}
	data, _ := json.Marshal(msg)
	_ = c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if err := c.WriteMessage(websocket.TextMessage, data); err != nil {
		c.Close()
		return nil, err
	}
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	for {
		typ, data, err := c.ReadMessage()
		if err != nil {
			c.Close()
			return nil, err
		}
		if typ != websocket.TextMessage {
			continue
		}
		var m serverMsg
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		switch m.T {
		case "error":
			c.Close()
			return nil, &helloError{m.Code}
		case "welcome":
			b.id, b.token, b.code = m.You, m.Token, m.Code
			return c, nil
		}
	}
}

// join performs the first hello, retrying with another name on name_taken.
func (b *bot) join() (*websocket.Conn, error) {
	for try := 0; ; try++ {
		c, err := b.hello("join")
		if err == nil {
			return c, nil
		}
		if errCode(err) == "name_taken" && try < 10 {
			old := b.name
			b.name = b.names.take()
			b.logf("name %q taken, trying %q", old, b.name)
			continue
		}
		return nil, err
	}
}

// outcome of one connection.
type outcome int

const (
	outDropped outcome = iota // reconnect via resume
	outDone                   // stop this bot
)

// run is the bot's lifecycle: join, play, resume on drops.
func (b *bot) run() {
	defer wg.Done()
	c, err := b.join()
	if err != nil {
		if ctx.Err() == nil {
			b.errorf("could not join %s: %v — bot exits", strings.ToUpper(*flagRoom), err)
		}
		return
	}
	b.logf("joined room %s as %q", b.code, b.name)
	for {
		if b.serve(c) == outDone || ctx.Err() != nil {
			return
		}
		b.logf("connection lost, resuming…")
		c = b.reconnect()
		if c == nil {
			return
		}
		b.logf("resumed")
	}
}

// reconnect resumes with backoff 0.5, 1, 2, 4, 5, 5 … s for up to 90 s.
func (b *bot) reconnect() *websocket.Conn {
	start := time.Now()
	delay := 500 * time.Millisecond
	for time.Since(start) < 90*time.Second {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
		}
		c, err := b.hello("resume")
		if err == nil {
			return c
		}
		switch code := errCode(err); code {
		case "session_expired", "room_not_found", "banned":
			b.errorf("resume failed (%s) — bot exits", code)
			return nil
		}
		delay = min(delay*2, 5*time.Second)
	}
	b.errorf("could not reconnect within 90 s — bot exits")
	return nil
}

// serve owns one connection until it ends.
func (b *bot) serve(c *websocket.Conn) outcome {
	b.wmu.Lock()
	b.conn = c
	b.up.Store(true)
	b.wmu.Unlock()
	done := make(chan struct{})
	defer func() {
		close(done)
		b.wmu.Lock()
		b.up.Store(false)
		b.conn = nil
		b.wmu.Unlock()
		b.canDraw.Store(false)
		c.Close()
	}()

	const readWait = 60 * time.Second
	_ = c.SetReadDeadline(time.Now().Add(readWait))
	c.SetPingHandler(func(s string) error {
		_ = c.SetReadDeadline(time.Now().Add(readWait))
		err := c.WriteControl(websocket.PongMessage, []byte(s), time.Now().Add(5*time.Second))
		if errors.Is(err, websocket.ErrCloseSent) {
			return nil
		}
		return err
	})
	// client heartbeat
	go func() {
		t := time.NewTicker(20 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-t.C:
				b.send(map[string]string{"t": "ping"})
			}
		}
	}()

	for {
		typ, data, err := c.ReadMessage()
		if err != nil {
			if b.leave.Load() || ctx.Err() != nil {
				return outDone
			}
			return outDropped
		}
		_ = c.SetReadDeadline(time.Now().Add(readWait))
		if typ != websocket.TextMessage {
			continue // relay / log frames: nothing to do
		}
		var m serverMsg
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		switch m.T {
		case "state":
			if m.Room != nil {
				b.offsetMs.Store(m.Now - time.Now().UnixMilli())
				b.onState(m.Room)
			}
		case "kicked":
			b.errorf("was kicked — bot exits")
			return outDone
		case "bye":
			if m.Reason == "restart" {
				b.logf("server restarting")
				return outDropped
			}
			b.errorf("bye (%s) — bot exits", m.Reason)
			return outDone
		case "error":
			if m.Code != "rate_limited" {
				b.logf("server error: %s", m.Code)
			}
		}
	}
}

// sendLeave leaves the room permanently (shutdown).
func (b *bot) sendLeave() {
	b.leave.Store(true)
	b.send(map[string]string{"t": "leave"})
	b.wmu.Lock()
	if b.conn != nil {
		_ = b.conn.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
	}
	b.wmu.Unlock()
}

// ---- game behaviour -------------------------------------------------------------

func (b *bot) currentKey() string {
	b.smu.Lock()
	defer b.smu.Unlock()
	return b.phaseKey
}

func (b *bot) currentRoom() *roomView {
	b.smu.Lock()
	defer b.smu.Unlock()
	return b.room
}

// later runs fn after d unless the phase has moved on in the meantime.
func (b *bot) later(d time.Duration, key string, fn func(r *roomView)) {
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(d):
		}
		if b.currentKey() != key || b.leave.Load() {
			return
		}
		if r := b.currentRoom(); r != nil {
			fn(r)
		}
	}()
}

func (b *bot) chatSometimes(key string, p float64) {
	if rand.Float64() >= p {
		return
	}
	lines := chatEN
	if *flagLang == "ka" {
		lines = chatKA
	}
	line := lines[rand.IntN(len(lines))]
	b.later(scaled(1500, 9000), key, func(*roomView) {
		if b.send(map[string]string{"t": "chat", "text": line, "channel": "all"}) {
			b.logf("says %q", line)
		}
	})
}

func (b *bot) onState(r *roomView) {
	b.canDraw.Store(r.Me.CanDraw)
	key := fmt.Sprintf("%s/%d", r.Phase, r.Round)
	me := r.player(r.Me.ID)
	alive := me != nil && me.Alive && !me.Spectator

	b.smu.Lock()
	prevKey := b.phaseKey
	b.room, b.phaseKey = r, key
	changed := key != prevKey
	if changed {
		b.changed = false
	}
	// a new game starts again at round 1: forget the last game's drawing
	if r.Phase == "lobby" || r.Phase == "gameover" {
		b.drawDone = ""
	}
	// drawing opportunity: the round (classic modes) or my turn (onecanvas)
	dk := ""
	if r.Phase == "drawing" {
		dk = fmt.Sprintf("r%d", r.Round)
		if r.Turn != nil {
			dk = fmt.Sprintf("r%d/t%d", r.Round, r.Turn.Index)
		}
	}
	b.drawKey = dk
	startDraw := r.Phase == "drawing" && r.Me.CanDraw && b.drawDone != dk && !b.drawing.Load()
	wasAlive := b.wasAlive
	b.wasAlive = alive
	roleKey := fmt.Sprintf("%d/%s", r.Round, r.Me.Role)
	newRole := r.Round > 0 && r.Me.Role != "" && roleKey != b.lastRole
	if newRole {
		b.lastRole = roleKey
	}
	b.smu.Unlock()

	if newRole && alive && r.Phase != "gameover" {
		what := "prompt " + quote(r.Me.Prompt)
		if r.Me.Role == "impostor" {
			what = "hint " + quote(r.Me.Hint)
		}
		b.logf("role %s in round %d (%s)", r.Me.Role, r.Round, what)
	}
	if wasAlive && !alive && r.Phase != "lobby" && me != nil && !me.Spectator {
		b.logf("eliminated in round %d", r.Round)
	}

	if startDraw {
		deadline := r.Deadline
		if r.Turn != nil && r.Turn.Deadline > 0 {
			deadline = r.Turn.Deadline
		}
		budget := time.Duration(deadline-b.serverNow()) * time.Millisecond
		if budget > 500*time.Millisecond {
			b.drawing.Store(true)
			go b.draw(dk, budget, r.Turn != nil || r.Settings.Mode == "onecanvas")
		}
	}

	if !changed {
		return
	}
	switch r.Phase {
	case "lobby":
		if prevKey != "" && !strings.HasPrefix(prevKey, "lobby") {
			b.logf("back in the lobby")
		}
	case "voting":
		if alive && r.Me.Vote == "" {
			b.later(scaled(3000, 12000), key, b.vote)
		}
		if alive {
			b.chatSometimes(key, 0.35)
		}
	case "night":
		if alive && r.Me.Role == "impostor" && r.Me.NightPick == "" {
			b.later(scaled(2000, 6000), key, b.nightPick)
		}
	case "result":
		b.chatSometimes(key, 0.15)
	case "gameover":
		b.smu.Lock()
		dup := b.loggedEnd == r.Round && r.Round != 0
		b.loggedEnd = r.Round
		b.smu.Unlock()
		if r.End != nil && !dup {
			b.logf("game over: %s won (%s)", r.End.Winner, r.End.Reason)
		}
	}
}

func quote(s string) string {
	if s == "" {
		return `""`
	}
	return fmt.Sprintf("%q", s)
}

func (b *bot) vote(r *roomView) {
	me := r.player(r.Me.ID)
	if me == nil || !me.Alive || r.Me.Vote != "" {
		return
	}
	target := b.pickVote(r, "")
	if b.send(map[string]string{"t": "vote", "target": target}) {
		b.logf("voted %s", r.nameOf(target))
	}
	if rand.IntN(100) < 25 {
		key := fmt.Sprintf("%s/%d", r.Phase, r.Round)
		b.later(scaled(3000, 8000), key, func(r2 *roomView) {
			b.smu.Lock()
			done := b.changed
			b.changed = true
			b.smu.Unlock()
			if done {
				return
			}
			t2 := b.pickVote(r2, target)
			if t2 != target && b.send(map[string]string{"t": "vote", "target": t2}) {
				b.logf("changed vote to %s", r2.nameOf(t2))
			}
		})
	}
}

// pickVote returns a random alive other player (25% skip), avoiding not.
func (b *bot) pickVote(r *roomView, not string) string {
	var cands []string
	for _, p := range r.Players {
		if p.Alive && !p.Spectator && p.ID != r.Me.ID && p.ID != not {
			cands = append(cands, p.ID)
		}
	}
	if len(cands) == 0 || (rand.IntN(4) == 0 && not != "skip") {
		return "skip"
	}
	return cands[rand.IntN(len(cands))]
}

func (b *bot) nightPick(r *roomView) {
	if r.Me.NightPick != "" {
		return
	}
	var cands []string
	for _, p := range r.Players {
		if p.Alive && !p.Spectator && p.ID != r.Me.ID && p.Role != "impostor" {
			cands = append(cands, p.ID)
		}
	}
	if len(cands) == 0 {
		return
	}
	t := cands[rand.IntN(len(cands))]
	if b.send(map[string]string{"t": "night", "target": t}) {
		b.logf("night pick %s", r.nameOf(t))
	}
}

// ---- drawing --------------------------------------------------------------------

type pt struct{ x, y float64 }

type stroke struct {
	color, size int
	pts         []pt
}

// draw plays one doodle as strokes paced over 60–80 % of budget.
func (b *bot) draw(dk string, budget time.Duration, oneCanvas bool) {
	defer b.drawing.Store(false)
	still := func() bool {
		if ctx.Err() != nil || b.leave.Load() || !b.canDraw.Load() {
			return false
		}
		b.smu.Lock()
		defer b.smu.Unlock()
		return b.drawKey == dk
	}
	var name string
	var strokes []stroke
	if oneCanvas {
		name, strokes = makeDoodle(150+rand.Float64()*150, true)
	} else {
		name, strokes = makeDoodle(320+rand.Float64()*230, false)
	}
	frac := (0.6 + rand.Float64()*0.2) * *flagSpeed
	frac = min(frac, 0.92)
	start := time.Duration(float64(budget) * (0.03 + rand.Float64()*0.05))
	active := time.Duration(float64(budget)*frac) - start
	select {
	case <-ctx.Done():
		return
	case <-time.After(start):
	}
	if !still() {
		return
	}
	if !oneCanvas {
		b.logf("drawing a %s", name)
	} else {
		b.logf("my turn: adding a bit of %s", name)
	}

	// pacing: total ticks of 40 ms minus pauses between strokes
	const tick = 40 * time.Millisecond
	total := 0
	for _, s := range strokes {
		total += len(s.pts)
	}
	pauses := make([]time.Duration, len(strokes))
	var pauseSum time.Duration
	for i := 1; i < len(strokes); i++ {
		pauses[i] = time.Duration(150+rand.IntN(450)) * time.Millisecond
		pauseSum += pauses[i]
	}
	if pauseSum > active/3 {
		for i := range pauses {
			pauses[i] = pauses[i] * (active / 3) / pauseSum
		}
		pauseSum = active / 3
	}
	ticks := float64((active - pauseSum) / tick)
	rate := max(float64(total)/max(ticks, 1), 0.5) // points per tick
	rate = min(rate, 64)

	for i, s := range strokes {
		if i > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(pauses[i]):
			}
		}
		if !still() || !b.write(websocket.BinaryMessage, encBegin(s.color, s.size, s.pts[0])) {
			return
		}
		acc := 0.0
		pos := 1
		t := time.NewTicker(tick)
		for pos < len(s.pts) {
			<-t.C
			if !still() {
				t.Stop()
				b.write(websocket.BinaryMessage, []byte{3})
				return
			}
			acc += rate
			k := int(acc)
			if k < 1 {
				continue
			}
			acc -= float64(k)
			end := min(pos+k, len(s.pts))
			b.write(websocket.BinaryMessage, encPoints(s.pts[pos:end]))
			pos = end
		}
		t.Stop()
		b.write(websocket.BinaryMessage, []byte{3})
	}
	b.smu.Lock()
	b.drawDone = dk
	b.smu.Unlock()
}

func clampCoord(v, hi float64) int16 {
	return int16(math.Round(math.Max(0, math.Min(hi, v))))
}

func encBegin(color, size int, p pt) []byte {
	f := []byte{1, byte(color), byte(size), 0, 0, 0, 0}
	binary.LittleEndian.PutUint16(f[3:], uint16(clampCoord(p.x, 1000)))
	binary.LittleEndian.PutUint16(f[5:], uint16(clampCoord(p.y, 750)))
	return f
}

// encPoints encodes ≤ 64 points (callers never pass more).
func encPoints(ps []pt) []byte {
	if len(ps) > 64 {
		ps = ps[:64]
	}
	f := make([]byte, 0, 2+4*len(ps))
	f = append(f, 2, byte(len(ps)))
	for _, p := range ps {
		f = binary.LittleEndian.AppendUint16(f, uint16(clampCoord(p.x, 1000)))
		f = binary.LittleEndian.AppendUint16(f, uint16(clampCoord(p.y, 750)))
	}
	return f
}

// ---- doodle library -----------------------------------------------------------------
//
// Shapes are drawn in a unit box (0..1, y down); makeDoodle scales, places,
// resamples and jitters them. Colours are palette indices (§5.3).

const (
	cBlack  = 1
	cGrey   = 3
	cRed    = 4
	cOrange = 5
	cYellow = 6
	cGreen  = 7
	cDkGrn  = 8
	cTeal   = 9
	cBlue   = 10
	cPurple = 11
	cPink   = 12
	cBrown  = 13
	cNavy   = 15
)

type shapeStroke struct {
	colors []int
	pts    []pt
}

func line(ps ...pt) []pt { return ps }

func ellipse(cx, cy, rx, ry float64, from, to float64) []pt {
	n := 24
	var out []pt
	for i := 0; i <= n; i++ {
		a := from + (to-from)*float64(i)/float64(n)
		out = append(out, pt{cx + rx*math.Cos(a), cy + ry*math.Sin(a)})
	}
	return out
}

func circle(cx, cy, r float64) []pt {
	a := rand.Float64() * 2 * math.Pi
	return ellipse(cx, cy, r, r, a, a+2*math.Pi+0.15)
}

func rect(x0, y0, x1, y1 float64) []pt {
	return line(pt{x0, y0}, pt{x1, y0}, pt{x1, y1}, pt{x0, y1}, pt{x0, y0})
}

func cs(colors ...int) []int { return colors }

var shapes = map[string]func() []shapeStroke{
	"house": func() []shapeStroke {
		return []shapeStroke{
			{cs(cBrown, cRed, cBlack), rect(0.15, 0.45, 0.85, 0.98)},
			{cs(cRed, cBrown), line(pt{0.08, 0.48}, pt{0.5, 0.08}, pt{0.92, 0.48})},
			{cs(cBrown, cBlack), line(pt{0.42, 0.98}, pt{0.42, 0.72}, pt{0.58, 0.72}, pt{0.58, 0.98})},
			{cs(cBlue, cTeal), rect(0.22, 0.56, 0.36, 0.68)},
			{cs(cBlue, cTeal), rect(0.64, 0.56, 0.78, 0.68)},
		}
	},
	"sun": func() []shapeStroke {
		s := []shapeStroke{{cs(cYellow, cOrange), circle(0.5, 0.5, 0.22)}}
		for i := 0; i < 8; i++ {
			a := float64(i) * math.Pi / 4
			s = append(s, shapeStroke{cs(cOrange, cYellow), line(
				pt{0.5 + 0.3*math.Cos(a), 0.5 + 0.3*math.Sin(a)},
				pt{0.5 + 0.46*math.Cos(a), 0.5 + 0.46*math.Sin(a)})})
		}
		return s
	},
	"face": func() []shapeStroke {
		return []shapeStroke{
			{cs(cBlack, cBrown, cNavy), circle(0.5, 0.5, 0.45)},
			{cs(cBlack, cBlue), circle(0.35, 0.38, 0.05)},
			{cs(cBlack, cBlue), circle(0.65, 0.38, 0.05)},
			{cs(cRed, cBlack), ellipse(0.5, 0.55, 0.22, 0.18, 0.2, math.Pi-0.2)},
		}
	},
	"star": func() []shapeStroke {
		var ps []pt
		for i := 0; i <= 5; i++ {
			a := -math.Pi/2 + float64(i*2%5)*2*math.Pi/5
			ps = append(ps, pt{0.5 + 0.48*math.Cos(a), 0.52 + 0.48*math.Sin(a)})
		}
		return []shapeStroke{{cs(cYellow, cOrange, cPurple), ps}}
	},
	"tree": func() []shapeStroke {
		return []shapeStroke{
			{cs(cBrown), line(pt{0.44, 0.98}, pt{0.44, 0.6}, pt{0.56, 0.6}, pt{0.56, 0.98})},
			{cs(cGreen, cDkGrn), circle(0.5, 0.36, 0.3)},
			{cs(cDkGrn, cGreen), ellipse(0.5, 0.36, 0.15, 0.12, 0, 2*math.Pi)},
		}
	},
	"cat": func() []shapeStroke {
		return []shapeStroke{
			{cs(cOrange, cGrey, cBlack), ellipse(0.48, 0.7, 0.3, 0.22, 0, 2*math.Pi)},
			{cs(cOrange, cGrey, cBlack), circle(0.5, 0.32, 0.18)},
			{cs(cOrange, cGrey, cBlack), line(pt{0.36, 0.22}, pt{0.38, 0.06}, pt{0.47, 0.15})},
			{cs(cOrange, cGrey, cBlack), line(pt{0.53, 0.15}, pt{0.62, 0.06}, pt{0.64, 0.22})},
			{cs(cBlack), circle(0.44, 0.3, 0.025)},
			{cs(cBlack), circle(0.56, 0.3, 0.025)},
			{cs(cOrange, cGrey, cBlack), ellipse(0.88, 0.62, 0.1, 0.25, math.Pi/2, 2*math.Pi)},
		}
	},
	"flower": func() []shapeStroke {
		s := []shapeStroke{{cs(cDkGrn, cGreen), line(pt{0.5, 0.42}, pt{0.48, 0.7}, pt{0.5, 0.99})}}
		s = append(s, shapeStroke{cs(cGreen), ellipse(0.62, 0.75, 0.1, 0.05, 0, 2*math.Pi)})
		for i := 0; i < 5; i++ {
			a := float64(i) * 2 * math.Pi / 5
			s = append(s, shapeStroke{cs(cPink, cRed, cPurple), circle(0.5+0.15*math.Cos(a), 0.28+0.15*math.Sin(a), 0.1)})
		}
		s = append(s, shapeStroke{cs(cYellow, cOrange), circle(0.5, 0.28, 0.07)})
		return s
	},
	"car": func() []shapeStroke {
		return []shapeStroke{
			{cs(cRed, cBlue, cTeal), line(pt{0.05, 0.75}, pt{0.05, 0.55}, pt{0.25, 0.52}, pt{0.35, 0.32},
				pt{0.68, 0.32}, pt{0.8, 0.52}, pt{0.95, 0.56}, pt{0.95, 0.75}, pt{0.05, 0.75})},
			{cs(cTeal, cBlue), line(pt{0.38, 0.5}, pt{0.42, 0.37}, pt{0.62, 0.37}, pt{0.72, 0.5}, pt{0.38, 0.5})},
			{cs(cBlack), circle(0.27, 0.78, 0.1)},
			{cs(cBlack), circle(0.73, 0.78, 0.1)},
		}
	},
	"zigzag": func() []shapeStroke {
		var ps []pt
		for i := 0; i <= 8; i++ {
			y := 0.3
			if i%2 == 1 {
				y = 0.7
			}
			ps = append(ps, pt{0.05 + 0.9*float64(i)/8, y})
		}
		return []shapeStroke{{cs(cPurple, cBlue, cRed, cGreen), ps}}
	},
	"spiral": func() []shapeStroke {
		var ps []pt
		for i := 0; i <= 120; i++ {
			a := float64(i) * 0.15
			r := 0.02 + 0.45*float64(i)/120
			ps = append(ps, pt{0.5 + r*math.Cos(a), 0.5 + r*math.Sin(a)})
		}
		return []shapeStroke{{cs(cBlue, cTeal, cPurple, cBlack), ps}}
	},
}

func shapeNames() []string {
	return []string{"house", "sun", "face", "star", "tree", "cat", "flower", "car", "zigzag", "spiral"}
}

// makeDoodle builds a random doodle of about size board units. In fragment
// mode (One Canvas turns) only one or two of its strokes are returned.
func makeDoodle(size float64, fragment bool) (string, []stroke) {
	names := shapeNames()
	name := names[rand.IntN(len(names))]
	src := shapes[name]()
	if fragment {
		k := 1 + rand.IntN(2)
		if k < len(src) {
			off := rand.IntN(len(src) - k + 1)
			src = src[off : off+k]
		}
	}
	// placement: random position inside the board with a small margin
	w, h := size, size*0.85
	ox := 20 + rand.Float64()*math.Max(0, 1000-40-w)
	oy := 20 + rand.Float64()*math.Max(0, 750-40-h)
	tilt := (rand.Float64() - 0.5) * 0.12
	sin, cos := math.Sin(tilt), math.Cos(tilt)
	transform := func(p pt) pt {
		x, y := (p.x-0.5)*w, (p.y-0.5)*h
		x, y = x*cos-y*sin, x*sin+y*cos
		return pt{ox + w/2 + x, oy + h/2 + y}
	}
	sizeIdx := 1
	if size < 250 {
		sizeIdx = rand.IntN(2)
	} else if rand.IntN(4) == 0 {
		sizeIdx = 2
	}
	colorOf := map[string]int{} // keep a part's colour stable within one doodle
	var out []stroke
	for _, ss := range src {
		key := fmt.Sprint(ss.colors)
		c, ok := colorOf[key]
		if !ok {
			c = ss.colors[rand.IntN(len(ss.colors))]
			colorOf[key] = c
		}
		var pts []pt
		for _, p := range ss.pts {
			pts = append(pts, transform(p))
		}
		out = append(out, stroke{color: c, size: sizeIdx, pts: humanize(resample(pts, 7))})
	}
	return name, out
}

// resample walks the polyline and emits a point every step board units.
func resample(ps []pt, step float64) []pt {
	if len(ps) < 2 {
		return ps
	}
	out := []pt{ps[0]}
	carry := 0.0
	for i := 1; i < len(ps); i++ {
		a, b := ps[i-1], ps[i]
		dx, dy := b.x-a.x, b.y-a.y
		seg := math.Hypot(dx, dy)
		d := step - carry
		for d <= seg {
			out = append(out, pt{a.x + dx*d/seg, a.y + dy*d/seg})
			d += step
		}
		carry = seg - (d - step)
	}
	out = append(out, ps[len(ps)-1])
	if len(out) > 1900 { // protocol: strokes stay below 2000 points
		out = out[:1900]
	}
	return out
}

// humanize adds a smooth wobble so lines don't look machine-drawn.
func humanize(ps []pt) []pt {
	var wx, wy float64
	out := make([]pt, len(ps))
	for i, p := range ps {
		wx = wx*0.85 + (rand.Float64()-0.5)*1.6
		wy = wy*0.85 + (rand.Float64()-0.5)*1.6
		out[i] = pt{p.x + wx, p.y + wy}
	}
	return out
}

// ---- main -----------------------------------------------------------------------

func validCode(s string) bool {
	if len(s) != 4 {
		return false
	}
	for _, r := range s {
		if !strings.ContainsRune("ABCDEFGHJKLMNPQRSTUVWXYZ", r) {
			return false
		}
	}
	return true
}

func main() {
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: go run ./cmd/bots -room ABCD [-n 3] [-url ws://localhost:8080/ws] [-lang en|ka] [-speed 1.0] [-quiet] [-profiles]\n\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	log.SetFlags(log.Ltime)
	code := strings.ToUpper(strings.TrimSpace(*flagRoom))
	switch {
	case code == "":
		fmt.Fprintln(os.Stderr, "bots: -room is required")
		flag.Usage()
		os.Exit(2)
	case !validCode(code):
		fmt.Fprintf(os.Stderr, "bots: %q is not a room code (4 letters, no I or O)\n", *flagRoom)
		os.Exit(2)
	case *flagN < 1 || *flagN > 29:
		fmt.Fprintln(os.Stderr, "bots: -n must be 1..29")
		os.Exit(2)
	case *flagLang != "en" && *flagLang != "ka":
		fmt.Fprintln(os.Stderr, "bots: -lang must be en or ka")
		os.Exit(2)
	case *flagSpeed <= 0 || *flagSpeed > 20:
		fmt.Fprintln(os.Stderr, "bots: -speed must be in (0, 20]")
		os.Exit(2)
	}
	u, err := url.Parse(*flagURL)
	if err != nil || (u.Scheme != "ws" && u.Scheme != "wss") || u.Host == "" {
		fmt.Fprintf(os.Stderr, "bots: bad -url %q (want ws://host:port/ws)\n", *flagURL)
		os.Exit(2)
	}
	scheme := "http"
	if u.Scheme == "wss" {
		scheme = "https"
	}
	origin = scheme + "://" + u.Host

	log.Printf("bots: %d bot(s) joining room %s at %s", *flagN, code, *flagURL)
	names := newNamePool(*flagLang)
	bots := make([]*bot, *flagN)
	for i := range bots {
		bots[i] = &bot{n: i, name: names.take(), avatar: randomSeed(), ip: fmt.Sprintf("127.0.10.%d", i+1), names: names, code: code}
		if *flagProf {
			bots[i].profile = newProfile(origin, bots[i].ip)
		}
	}

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	all := make(chan struct{})
	go func() {
		for i, b := range bots {
			if i > 0 {
				select {
				case <-ctx.Done():
				case <-time.After(250 * time.Millisecond):
				}
			}
			if ctx.Err() != nil {
				break
			}
			wg.Add(1)
			go b.run()
		}
		wg.Wait()
		close(all)
	}()

	select {
	case <-all:
		log.Printf("bots: all bots exited")
		return
	case <-sig:
	}
	log.Printf("bots: leaving…")
	for _, b := range bots {
		b.sendLeave()
	}
	time.Sleep(200 * time.Millisecond)
	cancel()
	select {
	case <-all:
	case <-time.After(3 * time.Second):
	}
	log.Printf("bots: bye")
}

// newProfile creates an economy profile (POST /api/profile); "" if that fails.
func newProfile(origin, ip string) string {
	req, err := http.NewRequest(http.MethodPost, origin+"/api/profile", nil)
	if err != nil {
		return ""
	}
	req.Header.Set("X-Real-IP", ip)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		log.Printf("bots: profile: %v", err)
		return ""
	}
	defer resp.Body.Close()
	var r struct {
		Credential string `json:"credential"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&r) != nil {
		log.Printf("bots: profile: HTTP %d", resp.StatusCode)
		return ""
	}
	return r.Credential
}
