package hub

// Tests for the launch hardening: per-IP limits, lookup oracle, queue byte
// bound, replay/resume limits, stroke budget, custom-prompt visibility.

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"inkalibi/internal/ai"
	"inkalibi/internal/game"
	"inkalibi/internal/proto"
)

func wsURL(srv *httptest.Server) string { return "ws" + strings.TrimPrefix(srv.URL, "http") }

func TestPerIPConnectionCap(t *testing.T) {
	_, srv := newTestHubCfg(t, Config{MaxConnsPerIP: 2, ConnPerSec: 1000, ConnBurst: 1000})
	dial(t, srv)
	dial(t, srv)
	c := dial(t, srv)
	c.expectError(proto.ErrRateLimited)
	c.expectClosed()
}

func TestPerIPConnectionRate(t *testing.T) {
	_, srv := newTestHubCfg(t, Config{ConnPerSec: 0.001, ConnBurst: 2})
	dial(t, srv)
	dial(t, srv)
	_, resp, err := websocket.DefaultDialer.Dial(wsURL(srv), http.Header{"Origin": {srv.URL}})
	if err == nil || resp == nil || resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("third upgrade: err=%v resp=%v, want 429", err, resp)
	}
}

func TestRoomsPerIP(t *testing.T) {
	_, srv := newTestHubCfg(t, Config{MaxRoomsPerIP: 2, ConnPerSec: 1000, ConnBurst: 1000})
	hello(dial(t, srv), "create", "", "A", "")
	hello(dial(t, srv), "create", "", "B", "")
	helloErr(dial(t, srv), "create", "", "C", proto.ErrTooManyRooms)
}

// Resume answers session_expired for an unknown room and for a bad token
// alike, and failed lookups are rate limited per IP.
func TestLookupNoOracleAndLimit(t *testing.T) {
	_, srv := newTestHubCfg(t, Config{LookupPerSec: 0.001, LookupBurst: 3, ConnPerSec: 1000, ConnBurst: 1000})
	w := hello(dial(t, srv), "create", "", "Host", "")
	other := "ZZZZ"
	if w.Code == other {
		other = "YYYY"
	}
	resume := func(code, want string) {
		t.Helper()
		c := dial(t, srv)
		c.sendJSON(map[string]any{"t": "hello", "v": 1, "action": "resume", "code": code, "token": newToken()})
		c.expectError(want)
		c.expectClosed()
	}
	resume(other, proto.ErrSessionExpired)  // missing room
	resume(w.Code, proto.ErrSessionExpired) // existing room, bad token
	helloErr(dial(t, srv), "join", other, "X", proto.ErrRoomNotFound)
	// Budget used up: even a valid code is refused now.
	helloErr(dial(t, srv), "join", w.Code, "Y", proto.ErrRateLimited)
	resume(w.Code, proto.ErrRateLimited)
}

func TestResumeReplacedByeAndRateLimit(t *testing.T) {
	_, srv := newTestHub(t)
	host := dial(t, srv)
	w := hello(host, "create", "", "Host", "")
	prev := host
	for i := range 3 {
		c := dial(t, srv)
		hello(c, "resume", w.Code, "", w.Token)
		m := prev.nextType("bye")
		if m.raw["reason"] != "replaced" {
			t.Fatalf("resume %d: bye %v", i, m.raw)
		}
		prev.expectClosed()
		prev = c
	}
	c := dial(t, srv)
	c.sendJSON(map[string]any{"t": "hello", "v": 1, "action": "resume", "code": w.Code, "token": w.Token})
	c.expectError(proto.ErrRateLimited)
}

func TestUnknownTypeAndControlFlood(t *testing.T) {
	_, srv := newTestHub(t)
	c := dial(t, srv)
	hello(c, "create", "", "Host", "")
	c.sendJSON(map[string]any{"t": "bogus"})
	c.expectError(proto.ErrBadRequest)
	// Flood well past the control bucket: at most one rate_limited per second.
	for range 200 {
		c.sendJSON(map[string]any{"t": "bogus"})
	}
	time.Sleep(300 * time.Millisecond)
	var rl, bad int
	for len(c.in) > 0 {
		m := <-c.in
		if m.t == "error" {
			switch m.raw["code"] {
			case proto.ErrRateLimited:
				rl++
			case proto.ErrBadRequest:
				bad++
			}
		}
	}
	if rl != 1 || bad > controlBurst {
		t.Fatalf("rate_limited=%d bad_request=%d", rl, bad)
	}
	c.sendJSON(map[string]any{"t": "ping"}) // ping is exempt
	c.nextType("pong")
}

func TestReplayPerPlayerLimit(t *testing.T) {
	h, srv := newTestHub(t)
	code, cs := threePlayers(t, srv)
	for _, a := range []string{"start", "end"} {
		if err := h.Act(code, AdminAction{Type: a}); err != nil {
			t.Fatal(err)
		}
	}
	c := cs[1]
	c.nextState("gameover", 5*time.Second, func(v game.RoomView) bool { return v.Phase == game.PhaseGameOver })
	for range replayBurst {
		c.sendJSON(map[string]any{"t": "replay", "round": 1})
		c.next("replay log", 5*time.Second, func(m wsMsg) bool { return m.binary && m.data[0] == proto.OpLog })
	}
	c.sendJSON(map[string]any{"t": "replay", "round": 1})
	c.expectError(proto.ErrRateLimited)
}

func TestCustomPromptsOnlyForHost(t *testing.T) {
	_, srv := newTestHub(t)
	_, cs := threePlayers(t, srv)
	s := game.DefaultSettings("en")
	s.CustomOnly = true
	s.Custom = []string{"red apple", "blue whale", "green frog", "yellow sun", "purple grape"}
	cs[0].sendJSON(map[string]any{"t": "settings", "settings": s})
	v := cs[0].nextState("host settings", 5*time.Second, func(v game.RoomView) bool { return v.Settings.CustomOnly })
	if len(v.Settings.Custom) != 5 {
		t.Fatalf("host sees %v", v.Settings.Custom)
	}
	v = cs[1].nextState("player settings", 5*time.Second, func(v game.RoomView) bool { return v.Settings.CustomOnly })
	if v.Settings.Custom == nil || len(v.Settings.Custom) != 0 {
		t.Fatalf("non-host sees custom prompts %v", v.Settings.Custom)
	}
}

func TestLobbyGraceExtendedAtStart(t *testing.T) {
	h, srv := newTestHub(t)
	code, cs := threePlayers(t, srv)
	d := dial(t, srv)
	wd := hello(d, "join", code, "Four", "")
	_ = d.conn.Close()
	cs[0].nextState("four gone", 5*time.Second, func(v game.RoomView) bool {
		for _, p := range v.Players {
			if p.ID == wd.You {
				return !p.Connected
			}
		}
		return false
	})
	if err := h.Act(code, AdminAction{Type: "start"}); err != nil {
		t.Fatal(err)
	}
	var left time.Duration
	if err := h.lookup(code).call(func(r *room, now time.Time) error {
		left = r.players[wd.You].graceUntil.Sub(now)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if left < gameGrace-5*time.Second {
		t.Fatalf("grace left after start %v, want ~%v", left, gameGrace)
	}
}

func TestAIPerIPLimit(t *testing.T) {
	var calls atomic.Int32
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		http.Error(w, "nope", http.StatusInternalServerError)
	}))
	defer fake.Close()
	h, srv := newTestHubAI(t, ai.New("k", "m", fake.URL, fake.Client()))
	_, cs := threePlayers(t, srv)
	now := time.Now()
	for h.aiLimit.allow("127.0.0.1", now) {
	}
	s := game.DefaultSettings("en")
	s.AI, s.AITheme = true, "pirates"
	cs[0].sendJSON(map[string]any{"t": "settings", "settings": s})
	cs[0].expectError(proto.ErrRateLimited)
	if n := calls.Load(); n != 0 {
		t.Fatalf("generator called %d times", n)
	}
}

// A client whose queue holds more than maxQueuedBytes is dropped.
func TestQueuedBytesBound(t *testing.T) {
	h, _ := newTestHub(t)
	conns := make(chan *websocket.Conn, 1)
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err == nil {
			conns <- c
		}
	}))
	defer srv.Close()
	cc, _, err := websocket.DefaultDialer.Dial(wsURL(srv), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cc.Close()
	c := newClient(h, <-conns, "1.2.3.4", false) // no writer: nothing drains
	big := make([]byte, 3<<20)
	for i := range 2 {
		if !c.sendBinary(big) {
			t.Fatalf("send %d refused", i)
		}
	}
	if c.sendBinary(big) {
		t.Fatal("third 3 MiB message accepted over the 8 MiB bound")
	}
	select {
	case <-c.done:
	default:
		t.Fatal("client not killed")
	}
}

func TestStrokeBudget(t *testing.T) {
	var budget atomic.Int64
	end := relay(t, proto.Frame{Op: proto.OpEnd})
	size := proto.LogEntrySize(len(end))
	mk := func() *strokeStore {
		s := newStrokeStore(1<<20, 1<<20)
		s.budget, s.budgetCap = &budget, int64(10*size)
		s.startRound(1)
		return s
	}
	a, b := mk(), mk()
	for range 6 {
		if !a.add(1, end) {
			t.Fatal("a refused under budget")
		}
	}
	n := 0
	for b.add(1, end) {
		n++
	}
	if n != 4 || budget.Load() != int64(10*size) {
		t.Fatalf("b stored %d, budget %d", n, budget.Load())
	}
	a.reset()
	if !b.add(1, end) || budget.Load() != int64(5*size) {
		t.Fatalf("budget after reset %d", budget.Load())
	}
	b.startRound(1) // replacing a round returns its bytes
	if budget.Load() != 0 {
		t.Fatalf("budget %d after replacing the round", budget.Load())
	}
}

func TestReplayCacheInvalidation(t *testing.T) {
	s := newStrokeStore(1<<20, 1<<20)
	s.startRound(1)
	end := relay(t, proto.Frame{Op: proto.OpEnd})
	s.add(5, end)
	a := s.encode(proto.LogReplay, 1, 0)
	if b := s.encode(proto.LogReplay, 1, 0); &a[0] != &b[0] {
		t.Fatal("replay not shared")
	}
	s.add(6, end)
	l, err := proto.DecodeLog(s.encode(proto.LogReplay, 1, 0))
	if err != nil || len(l.Entries) != 2 || l.Entries[1].T != 6 {
		t.Fatalf("stale replay after add: %+v %v", l, err)
	}
	// Snapshots are never cached and carry the caller's duration.
	l, _ = proto.DecodeLog(s.encode(proto.LogSnapshot, 1, 9999))
	if l.DurationMs != 9999 || l.Kind != proto.LogSnapshot {
		t.Fatalf("snapshot %+v", l)
	}
}

// A party behind one public IP: with the production defaults (zero Config
// limits), a full 30-player admin event room fills from a single IP within
// a few seconds, and the 30 sockets fit under the per-IP connection cap.
func TestEventRoomFillsFromOneIP(t *testing.T) {
	h, srv := newTestHubCfg(t, Config{})
	if h.cfg.MaxConnsPerIP < maxPlayersPerRoom+5 || h.cfg.ConnBurst < 40 {
		t.Fatalf("defaults too low for one shared network: conns/IP %d, burst %v", h.cfg.MaxConnsPerIP, h.cfg.ConnBurst)
	}
	s := game.DefaultSettings("en")
	s.MaxPlayers = maxPlayersPerRoom
	code, err := h.CreateRoom(&s, false)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	for i := range maxPlayersPerRoom {
		hello(dial(t, srv), "join", code, "P"+strings.Repeat("x", i%3)+string(rune('A'+i)), "")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("30 joins took %v", d)
	}
	// The room is full now: a 31st join is refused with an error, not left hanging.
	helloErr(dial(t, srv), "join", code, "Late", proto.ErrRoomFull)
}
