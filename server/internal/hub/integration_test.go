package hub

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"inkalibi/internal/ai"
	"inkalibi/internal/game"
	"inkalibi/internal/prompts"
	"inkalibi/internal/proto"
	"inkalibi/internal/store"
)

type wsMsg struct {
	binary bool
	data   []byte
	t      string
	raw    map[string]any
}

type testClient struct {
	t    *testing.T
	conn *websocket.Conn
	in   chan wsMsg
}

func newTestHub(t *testing.T) (*Hub, *httptest.Server) {
	t.Helper()
	return newTestHubAI(t, nil)
}

func newTestHubAI(t *testing.T, gen *ai.Generator) (*Hub, *httptest.Server) {
	t.Helper()
	lib, err := prompts.Load()
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return newTestHubCfg(t, Config{
		Lib:    lib,
		AI:     gen,
		Store:  st,
		Dev:    true,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		// Every test socket comes from 127.0.0.1: lift the per-IP limits
		// (tests of those limits use newTestHubCfg with their own values).
		MaxConnsPerIP: 1000,
		MaxRoomsPerIP: 1000,
		ConnPerSec:    1000,
		ConnBurst:     1000,
		LookupPerSec:  1000,
		LookupBurst:   1000,
	})
}

func newTestHubCfg(t *testing.T, cfg Config) (*Hub, *httptest.Server) {
	t.Helper()
	if cfg.Lib == nil {
		lib, err := prompts.Load()
		if err != nil {
			t.Fatal(err)
		}
		cfg.Lib = lib
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	cfg.Dev = true
	h := New(cfg)
	srv := httptest.NewServer(http.HandlerFunc(h.ServeWS))
	t.Cleanup(func() {
		srv.Close()
		_ = h.Shutdown(t.Context())
	})
	return h, srv
}

func dial(t *testing.T, srv *httptest.Server) *testClient {
	t.Helper()
	url := "ws" + strings.TrimPrefix(srv.URL, "http")
	hdr := http.Header{"Origin": {srv.URL}}
	conn, _, err := websocket.DefaultDialer.Dial(url, hdr)
	if err != nil {
		t.Fatal(err)
	}
	c := &testClient{t: t, conn: conn, in: make(chan wsMsg, 4096)}
	go func() {
		defer close(c.in)
		for {
			typ, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			m := wsMsg{binary: typ == websocket.BinaryMessage, data: data}
			if !m.binary {
				_ = json.Unmarshal(data, &m.raw)
				m.t, _ = m.raw["t"].(string)
			}
			c.in <- m
		}
	}()
	t.Cleanup(func() { _ = conn.Close() })
	return c
}

func (c *testClient) sendJSON(v any) {
	c.t.Helper()
	if err := c.conn.WriteJSON(v); err != nil {
		c.t.Fatal(err)
	}
}

func (c *testClient) sendBin(b []byte) {
	c.t.Helper()
	if err := c.conn.WriteMessage(websocket.BinaryMessage, b); err != nil {
		c.t.Fatal(err)
	}
}

// next returns the next message matching pred, skipping others.
func (c *testClient) next(what string, timeout time.Duration, pred func(wsMsg) bool) wsMsg {
	c.t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case m, ok := <-c.in:
			if !ok {
				c.t.Fatalf("connection closed while waiting for %s", what)
			}
			if pred(m) {
				return m
			}
		case <-deadline:
			c.t.Fatalf("timeout waiting for %s", what)
		}
	}
}

func (c *testClient) nextType(typ string) wsMsg {
	c.t.Helper()
	return c.next(typ, 5*time.Second, func(m wsMsg) bool { return m.t == typ })
}

// nextState returns the next state whose room satisfies pred.
func (c *testClient) nextState(what string, timeout time.Duration, pred func(game.RoomView) bool) game.RoomView {
	c.t.Helper()
	var v game.RoomView
	c.next(what, timeout, func(m wsMsg) bool {
		if m.t != "state" {
			return false
		}
		var s struct {
			Room game.RoomView `json:"room"`
		}
		if err := json.Unmarshal(m.data, &s); err != nil {
			c.t.Fatal(err)
		}
		v = s.Room
		return pred(v)
	})
	return v
}

func (c *testClient) expectError(code string) {
	c.t.Helper()
	m := c.nextType("error")
	if m.raw["code"] != code {
		c.t.Fatalf("error code %v, want %s", m.raw["code"], code)
	}
}

// expectNoBinary asserts no binary frame arrives within d.
func (c *testClient) expectNoBinary(d time.Duration) {
	c.t.Helper()
	deadline := time.After(d)
	for {
		select {
		case m, ok := <-c.in:
			if !ok {
				return
			}
			if m.binary {
				c.t.Fatalf("unexpected binary frame op=%d", m.data[0])
			}
		case <-deadline:
			return
		}
	}
}

func (c *testClient) expectClosed() {
	c.t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case _, ok := <-c.in:
			if !ok {
				return
			}
		case <-deadline:
			c.t.Fatal("socket not closed")
		}
	}
}

type welcome struct {
	You, Token, Code string
	Slot             int
}

func hello(c *testClient, action, code, name, token string) welcome {
	c.t.Helper()
	c.sendJSON(map[string]any{"t": "hello", "v": 1, "action": action, "code": code, "name": name, "token": token})
	m := c.nextType("welcome")
	var w welcome
	if err := json.Unmarshal(m.data, &w); err != nil {
		c.t.Fatal(err)
	}
	return w
}

func helloErr(c *testClient, action, code, name string, want string) {
	c.t.Helper()
	c.sendJSON(map[string]any{"t": "hello", "v": 1, "action": action, "code": code, "name": name})
	c.expectError(want)
	c.expectClosed()
}

func TestGameFlowRelayAndResume(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test waits for the reveal phase")
	}
	_, srv := newTestHub(t)

	host := dial(t, srv)
	wh := hello(host, "create", "", "Alice", "")
	if wh.Slot != 0 || len(wh.Code) != 4 || len(wh.You) != 8 || len(wh.Token) != 32 {
		t.Fatalf("welcome %+v", wh)
	}
	v := host.nextState("lobby state", 5*time.Second, func(game.RoomView) bool { return true })
	if v.Phase != game.PhaseLobby || v.HostID != wh.You || !v.Me.IsHost || len(v.Categories) == 0 {
		t.Fatalf("lobby view %+v", v)
	}

	names := []string{"Bob", "Carol", "Dave"}
	clients := []*testClient{host}
	wels := []welcome{wh}
	for _, n := range names {
		c := dial(t, srv)
		w := hello(c, "join", strings.ToLower(wh.Code), n, "")
		clients = append(clients, c)
		wels = append(wels, w)
	}
	// Duplicate (case-insensitive) name and bad names are refused.
	helloErr(dial(t, srv), "join", wh.Code, "bob", proto.ErrNameTaken)
	helloErr(dial(t, srv), "join", wh.Code, "   ", proto.ErrBadName)
	helloErr(dial(t, srv), "join", "ZZZZ", "Eve", proto.ErrRoomNotFound)
	helloErr(dial(t, srv), "observe", wh.Code, "", proto.ErrNotAdmin)

	// Non-host cannot start; host shortens the reveal.
	clients[1].sendJSON(map[string]any{"t": "start"})
	clients[1].expectError(proto.ErrNotHost)
	s := game.DefaultSettings("en")
	s.RevealSec = 3
	host.sendJSON(map[string]any{"t": "settings", "settings": s})
	host.nextState("settings applied", 5*time.Second, func(v game.RoomView) bool { return v.Settings.RevealSec == 3 })
	host.sendJSON(map[string]any{"t": "start"})

	for _, c := range clients {
		c.nextState("reveal", 5*time.Second, func(v game.RoomView) bool { return v.Phase == game.PhaseReveal && v.Round == 1 })
	}
	for _, c := range clients {
		v := c.nextState("drawing", 8*time.Second, func(v game.RoomView) bool { return v.Phase == game.PhaseDrawing })
		if !v.Me.CanDraw {
			t.Fatal("player cannot draw in drawing phase")
		}
	}

	// Host draws a stroke.
	begin, _ := proto.EncodeClientFrame(proto.Frame{Op: proto.OpBegin, Color: 1, Size: 1, Points: []proto.Point{{X: 10, Y: 20}}})
	pts, _ := proto.EncodeClientFrame(proto.Frame{Op: proto.OpPoints, Points: []proto.Point{{X: 11, Y: 21}, {X: 12, Y: 22}}})
	end, _ := proto.EncodeClientFrame(proto.Frame{Op: proto.OpEnd})
	host.sendBin(begin)
	host.sendBin(pts)
	host.sendBin([]byte{proto.OpPoints, 0}) // malformed: dropped
	host.sendBin(end)
	host.sendBin([]byte{proto.OpEnd}) // END without open stroke: dropped

	isBin := func(m wsMsg) bool { return m.binary }
	for i, c := range clients[1:] {
		for j, wantOp := range []byte{proto.OpBegin, proto.OpPoints, proto.OpEnd} {
			m := c.next("relay", 5*time.Second, isBin)
			f, canvas, author, err := proto.DecodeRelay(m.data)
			if err != nil || f.Op != wantOp || canvas != byte(wels[0].Slot) || author != byte(wels[0].Slot) {
				t.Fatalf("client %d frame %d: op=%d canvas=%d author=%d err=%v", i+1, j, f.Op, canvas, author, err)
			}
		}
	}
	host.expectNoBinary(300 * time.Millisecond)

	// v2: a styled pressure stroke, a mismatched POINTS (dropped) and fills
	// up to the per-round cap.
	begin2, _ := proto.EncodeClientFrame(proto.Frame{Op: proto.OpBegin2, Kind: proto.KindMarker, Flags: proto.FlagPressure, Size: 30, RGBA: [4]byte{1, 2, 3, 200}, Points: []proto.Point{{X: 100, Y: 100}}})
	pts2, _ := proto.EncodeClientFrame(proto.Frame{Op: proto.OpPoints2, Points: []proto.Point{{X: 110, Y: 110}}, Pressure: []byte{128}})
	fill, _ := proto.EncodeClientFrame(proto.Frame{Op: proto.OpFill, RGBA: [4]byte{9, 9, 9, 255}, Tol: 20, Points: []proto.Point{{X: 500, Y: 500}}})
	host.sendBin(begin2)
	host.sendBin(pts) // legacy POINTS into a pressure stroke: dropped
	host.sendBin(pts2)
	host.sendBin(end)
	const fillsSent = maxFillsPerAuthor + 2
	for range fillsSent {
		host.sendBin(fill)
	}
	v2Ops := []byte{proto.OpBegin2, proto.OpPoints2, proto.OpEnd}
	for range maxFillsPerAuthor {
		v2Ops = append(v2Ops, proto.OpFill)
	}
	for i, c := range clients[1:] {
		for j, wantOp := range v2Ops {
			m := c.next("relay v2", 5*time.Second, isBin)
			f, _, _, err := proto.DecodeRelay(m.data)
			if err != nil || f.Op != wantOp {
				t.Fatalf("client %d v2 frame %d: op=%d want %d err=%v", i+1, j, f.Op, wantOp, err)
			}
		}
		c.expectNoBinary(300 * time.Millisecond)
	}

	// Bob drops and resumes: he gets welcome (same id), state and a snapshot
	// containing the host's stroke.
	bob := clients[1]
	_ = bob.conn.Close()
	bob.expectClosed()
	host.nextState("bob disconnected", 5*time.Second, func(v game.RoomView) bool {
		for _, p := range v.Players {
			if p.ID == wels[1].You {
				return !p.Connected
			}
		}
		return false
	})
	bob2 := dial(t, srv)
	w := hello(bob2, "resume", wh.Code, "", wels[1].Token)
	if w.You != wels[1].You || w.Slot != wels[1].Slot {
		t.Fatalf("resume gave %+v, want %+v", w, wels[1])
	}
	bv := bob2.nextState("resume state", 5*time.Second, func(game.RoomView) bool { return true })
	if bv.Phase != game.PhaseDrawing || bv.Me.ID != w.You {
		t.Fatalf("resume view %+v", bv.Me)
	}
	snap := bob2.next("snapshot", 5*time.Second, isBin)
	l, err := proto.DecodeLog(snap.data)
	if err != nil || l.Kind != proto.LogSnapshot || l.Round != 1 || len(l.Entries) != 3+len(v2Ops) {
		t.Fatalf("snapshot: %+v err=%v", l, err)
	}
	for i, wantOp := range []byte{proto.OpBegin, proto.OpPoints, proto.OpEnd} {
		if l.Entries[i].Frame[0] != wantOp {
			t.Fatalf("snapshot entry %d op %d", i, l.Entries[i].Frame[0])
		}
	}
	// A wrong token is refused.
	c := dial(t, srv)
	c.sendJSON(map[string]any{"t": "hello", "v": 1, "action": "resume", "code": wh.Code, "token": strings.Repeat("0", 32)})
	c.expectError(proto.ErrSessionExpired)

	// Joining mid-game makes a spectator.
	eve := dial(t, srv)
	hello(eve, "join", wh.Code, "Eve", "")
	ev := eve.nextState("spectator state", 5*time.Second, func(game.RoomView) bool { return true })
	for _, p := range ev.Players {
		if p.Name == "Eve" && (!p.Spectator || p.Alive) {
			t.Fatalf("Eve should be a dead spectator: %+v", p)
		}
	}
	if ev.Me.CanDraw {
		t.Fatal("spectator can draw")
	}
	// Spectator chat in "all" during drawing goes to the ghost channel.
	eve.sendJSON(map[string]any{"t": "chat", "text": "boo", "channel": "all"})
	m := eve.nextType("chat")
	if m.raw["channel"] != "ghost" || m.raw["text"] != "boo" {
		t.Fatalf("ghost chat %v", m.raw)
	}

	// Leave invalidates the token.
	clients[2].sendJSON(map[string]any{"t": "leave"})
	clients[2].expectClosed()
	c = dial(t, srv)
	c.sendJSON(map[string]any{"t": "hello", "v": 1, "action": "resume", "code": wh.Code, "token": wels[2].Token})
	c.expectError(proto.ErrSessionExpired)
}

func TestAdminOps(t *testing.T) {
	h, srv := newTestHub(t)

	code, err := h.CreateRoom(nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if rs := h.Rooms(); len(rs) != 1 || rs[0].Code != code || !rs[0].AdminHosted {
		t.Fatalf("rooms %+v", rs)
	}
	a := dial(t, srv)
	wa := hello(a, "join", code, "Ann", "")
	va := a.nextState("state", 5*time.Second, func(game.RoomView) bool { return true })
	if va.HostID != "" || va.Me.IsHost || !va.AdminHosted {
		t.Fatalf("admin-hosted room has a host: %+v", va)
	}
	// Players cannot act as host in admin-hosted rooms.
	a.sendJSON(map[string]any{"t": "start"})
	a.expectError(proto.ErrNotHost)

	if err := h.Act(code, AdminAction{Type: "start"}); !errors.Is(err, ErrBadAction) {
		t.Fatalf("start with 1 player: %v", err)
	} else {
		var ae interface{ Code() string }
		if !errors.As(err, &ae) || ae.Code() != proto.ErrNotEnoughPlayers {
			t.Fatalf("code %v", err)
		}
	}
	if err := h.Act("QQQQ", AdminAction{Type: "lock"}); !errors.Is(err, ErrNoRoom) {
		t.Fatalf("missing room: %v", err)
	}
	if err := h.Act(code, AdminAction{Type: "host", Player: wa.You}); !errors.Is(err, ErrBadAction) {
		t.Fatal("host action allowed in admin-hosted room")
	}

	// Lock blocks joins.
	if err := h.Act(code, AdminAction{Type: "lock"}); err != nil {
		t.Fatal(err)
	}
	helloErr(dial(t, srv), "join", code, "Ben", proto.ErrRoomLocked)
	if err := h.Act(code, AdminAction{Type: "unlock"}); err != nil {
		t.Fatal(err)
	}

	// Mute.
	if err := h.Act(code, AdminAction{Type: "mute", Player: wa.You}); err != nil {
		t.Fatal(err)
	}
	a.sendJSON(map[string]any{"t": "chat", "text": "hi", "channel": "all"})
	a.expectError(proto.ErrMuted)
	if err := h.Act(code, AdminAction{Type: "unmute", Player: wa.You}); err != nil {
		t.Fatal(err)
	}
	a.sendJSON(map[string]any{"t": "chat", "text": "hi", "channel": "all"})
	a.nextType("chat")

	// Rename + notice.
	if err := h.Act(code, AdminAction{Type: "rename", Player: wa.You, Text: "  "}); !errors.Is(err, ErrBadAction) {
		t.Fatal("blank rename accepted")
	}
	if err := h.Act(code, AdminAction{Type: "rename", Player: wa.You, Text: "Annie"}); err != nil {
		t.Fatal(err)
	}
	if err := h.Act(code, AdminAction{Type: "notice", Text: "hello all"}); err != nil {
		t.Fatal(err)
	}
	n := a.nextType("notice")
	if n.raw["key"] != "admin_message" {
		t.Fatalf("notice %v", n.raw)
	}

	d, ok := h.Room(code)
	if !ok || len(d.Players) != 1 || d.Players[0].Name != "Annie" || len(d.Chat) != 1 || !d.View.Me.Observer {
		t.Fatalf("detail %+v", d)
	}

	// Announce reaches every socket.
	h.Announce("Giveaway at 8!")
	if m := a.nextType("announce"); m.raw["text"] != "Giveaway at 8!" {
		t.Fatalf("announce %v", m.raw)
	}
	if st := h.Stats(); st.Rooms != 1 || st.Players != 1 || st.Announcement != "Giveaway at 8!" || st.Connections < 1 {
		t.Fatalf("stats %+v", st)
	}

	// Ban kicks and blocks the name.
	if err := h.Act(code, AdminAction{Type: "ban", Player: wa.You, Minutes: 5, Text: "spam"}); err != nil {
		t.Fatal(err)
	}
	a.nextType("kicked")
	a.expectClosed()
	if bans := h.Bans(); len(bans) != 1 || bans[0].Name != "annie" {
		t.Fatalf("bans %+v", bans)
	}
	helloErr(dial(t, srv), "join", code, "ANNIE", proto.ErrBanned)
	id := h.Bans()[0].ID
	if !h.RemoveBan(id) || h.RemoveBan(id) {
		t.Fatal("remove ban")
	}

	// Creation can be closed.
	closed := false
	h.SetConfig(&closed, nil)
	helloErr(dial(t, srv), "create", "", "Zed", proto.ErrCreationClosed)
	open := true
	h.SetConfig(&open, nil)

	// Close sends bye{closed} and deletes the room.
	b := dial(t, srv)
	hello(b, "join", code, "Bea", "")
	if err := h.Act(code, AdminAction{Type: "close"}); err != nil {
		t.Fatal(err)
	}
	if m := b.nextType("bye"); m.raw["reason"] != "closed" {
		t.Fatalf("bye %v", m.raw)
	}
	b.expectClosed()
	deadline := time.Now().Add(2 * time.Second)
	for len(h.Rooms()) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("room not deleted")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestShutdownSendsBye(t *testing.T) {
	h, srv := newTestHub(t)
	c := dial(t, srv)
	hello(c, "create", "", "Sam", "")
	if err := h.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	if m := c.nextType("bye"); m.raw["reason"] != "restart" {
		t.Fatalf("bye %v", m.raw)
	}
	c.expectClosed()
}

func TestHelloTimeoutAndBadHello(t *testing.T) {
	_, srv := newTestHub(t)
	c := dial(t, srv)
	c.sendJSON(map[string]any{"t": "chat", "text": "x"})
	c.expectError(proto.ErrBadRequest)
	c.expectClosed()

	c = dial(t, srv)
	c.sendJSON(map[string]any{"t": "hello", "v": 2, "action": "create", "name": "A"})
	c.expectError(proto.ErrBadRequest)
	c.expectClosed()
}

func TestCreateRateLimit(t *testing.T) {
	_, srv := newTestHub(t)
	for i := range createPerMinute {
		c := dial(t, srv)
		hello(c, "create", "", "P"+string(rune('a'+i)), "")
	}
	helloErr(dial(t, srv), "create", "", "Late", proto.ErrRateLimited)
}

// threePlayers creates a room with a host and two more players.
func threePlayers(t *testing.T, srv *httptest.Server) (string, []*testClient) {
	t.Helper()
	host := dial(t, srv)
	w := hello(host, "create", "", "Host", "")
	cs := []*testClient{host}
	for _, n := range []string{"Two", "Three"} {
		c := dial(t, srv)
		hello(c, "join", w.Code, n, "")
		cs = append(cs, c)
	}
	return w.Code, cs
}

func TestAIPrompts(t *testing.T) {
	var calls atomic.Int32
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		prompts := []string{"ship", "treasure", "parrot", "compass", "map", "anchor", "island", "flag"}
		content, _ := json.Marshal(map[string]any{
			"prompts": prompts,
			"twins":   [][2]string{{"hat", "helmet"}, {"ship", "boat"}, {"coin", "button"}, {"parrot", "toucan"}},
		})
		resp, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": string(content)}}}})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(resp)
	}))
	defer fake.Close()
	gen := ai.New("test-key", "deepseek-chat", fake.URL, fake.Client())
	_, srv := newTestHubAI(t, gen)
	_, cs := threePlayers(t, srv)
	host := cs[0]

	s := game.DefaultSettings("en")
	s.AI, s.AITheme = true, "Pirates"
	host.sendJSON(map[string]any{"t": "settings", "settings": s})
	v := host.nextState("ai ready", 10*time.Second, func(v game.RoomView) bool { return v.AI.Status == aiReady })
	if !v.AI.Available || v.AI.Count < 5 || v.AI.Theme != "Pirates" {
		t.Fatalf("ai view %+v", v.AI)
	}
	// Same (lang, theme) again: nothing new is generated.
	s.AITheme = "pirates"
	host.sendJSON(map[string]any{"t": "settings", "settings": s})
	host.nextState("settings", 5*time.Second, func(v game.RoomView) bool { return v.Settings.AITheme == "pirates" })
	if n := calls.Load(); n != 1 {
		t.Fatalf("generator called %d times", n)
	}
	host.sendJSON(map[string]any{"t": "start"})
	v = host.nextState("reveal", 5*time.Second, func(v game.RoomView) bool { return v.Phase == game.PhaseReveal })
	if v.Me.Category != aiCategoryName {
		t.Fatalf("category %q, want AI prompts", v.Me.Category)
	}
}

func TestAIFallback(t *testing.T) {
	_, srv := newTestHub(t) // no generator
	_, cs := threePlayers(t, srv)
	host := cs[0]
	s := game.DefaultSettings("en")
	s.AI = true
	host.sendJSON(map[string]any{"t": "settings", "settings": s})
	v := host.nextState("settings", 5*time.Second, func(v game.RoomView) bool { return v.Settings.AI })
	if v.AI.Available || v.AI.Status != aiIdle {
		t.Fatalf("ai view %+v", v.AI)
	}
	host.sendJSON(map[string]any{"t": "start"})
	if m := cs[1].nextType("notice"); m.raw["key"] != "ai_fallback" {
		t.Fatalf("notice %v", m.raw)
	}
	cs[1].nextState("reveal", 5*time.Second, func(v game.RoomView) bool { return v.Phase == game.PhaseReveal })
}

func TestSettingsValidation(t *testing.T) {
	_, srv := newTestHub(t)
	_, cs := threePlayers(t, srv)
	host := cs[0]
	s := game.DefaultSettings("en")
	s.Custom = make([]string, 501)
	host.sendJSON(map[string]any{"t": "settings", "settings": s})
	host.expectError(proto.ErrBadRequest)
	host.sendJSON(map[string]any{"t": "settings", "settings": map[string]any{"mode": "nope"}})
	host.expectError(proto.ErrBadRequest)
	s = game.DefaultSettings("en")
	s.CustomOnly = true
	s.Custom = []string{"one", "two"}
	host.sendJSON(map[string]any{"t": "settings", "settings": s})
	host.nextState("settings", 5*time.Second, func(v game.RoomView) bool { return v.Settings.CustomOnly })
	host.sendJSON(map[string]any{"t": "start"})
	host.expectError(proto.ErrNotEnoughPrompts)
	host.sendJSON(map[string]any{"t": "kick", "id": "nobody"})
	host.expectError(proto.ErrBadTarget)
	// Kick: the kicked player is told and disconnected.
	v := cs[1].nextState("state", 5*time.Second, func(game.RoomView) bool { return true })
	host.sendJSON(map[string]any{"t": "kick", "id": v.Me.ID})
	cs[1].nextType("kicked")
	cs[1].expectClosed()
	host.nextState("kicked gone", 5*time.Second, func(v game.RoomView) bool { return len(v.Players) == 2 })
}

func TestRoomPanicIsContained(t *testing.T) {
	h, srv := newTestHub(t)
	c := dial(t, srv)
	w := hello(c, "create", "", "Pat", "")
	r := h.lookup(w.Code)
	if r == nil {
		t.Fatal("room missing")
	}
	err := r.call(func(*room, time.Time) error { panic("boom") })
	if !errors.Is(err, ErrNoRoom) {
		t.Fatalf("call after panic: %v", err)
	}
	if m := c.nextType("bye"); m.raw["reason"] != "closed" {
		t.Fatalf("bye %v", m.raw)
	}
	c.expectClosed()
	if h.lookup(w.Code) != nil {
		t.Fatal("panicked room still registered")
	}
	// The hub keeps working.
	c2 := dial(t, srv)
	hello(c2, "create", "", "Pat", "")
}
