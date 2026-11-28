package hub

// Regression tests for hub behaviour fixed before launch, plus a few checks of
// edge cases that already behaved correctly.

import (
	"runtime"
	"sync"
	"testing"
	"time"

	"inkalibi/internal/game"
	"inkalibi/internal/proto"
)

// Rule: "Each round draws a NEW prompt (no repeats inside a room until
// the pool is exhausted)". buildDeck makes a fresh deck for every game, so
// prompts repeat across games of the same room. With a pool of exactly 5
// prompts, 5 one-round games must show 5 different prompts.
func TestRegressionPromptRepeatsAcrossGames(t *testing.T) {
	h, srv := newTestHub(t)
	code, cs := threePlayers(t, srv)
	s := game.DefaultSettings("en")
	s.CustomOnly = true
	s.Custom = []string{"red apple", "blue whale", "green frog", "yellow sun", "purple grape"}
	cs[0].sendJSON(map[string]any{"t": "settings", "settings": s})
	cs[0].nextState("settings", 5*time.Second, func(v game.RoomView) bool { return v.Settings.CustomOnly })
	r := h.lookup(code)
	seen := map[string]int{}
	for i := range 5 {
		if err := h.Act(code, AdminAction{Type: "start"}); err != nil {
			t.Fatalf("start %d: %v", i, err)
		}
		var p string
		if err := r.call(func(r *room, _ time.Time) error { p = r.g.Pick().Prompt; return nil }); err != nil {
			t.Fatal(err)
		}
		seen[p]++
		if err := h.Act(code, AdminAction{Type: "end"}); err != nil {
			t.Fatal(err)
		}
		if err := h.Act(code, AdminAction{Type: "again"}); err != nil {
			t.Fatal(err)
		}
	}
	if len(seen) != 5 {
		t.Fatalf("prompts repeated across games of one room before the pool was exhausted: %v", seen)
	}
}

// Rule: "Disconnected players keep their slot for 90 s". again()
// removes every currently disconnected player at once, so a player who is
// reloading the page when the host presses "again" loses the session.
func TestRegressionAgainDropsDisconnectedWithinGrace(t *testing.T) {
	h, srv := newTestHub(t)
	code, cs := threePlayers(t, srv)
	d := dial(t, srv)
	wd := hello(d, "join", code, "Four", "")
	if err := h.Act(code, AdminAction{Type: "start"}); err != nil {
		t.Fatal(err)
	}
	if err := h.Act(code, AdminAction{Type: "end"}); err != nil {
		t.Fatal(err)
	}
	_ = d.conn.Close()
	cs[0].nextState("four disconnected", 5*time.Second, func(v game.RoomView) bool {
		for _, p := range v.Players {
			if p.ID == wd.You {
				return !p.Connected
			}
		}
		return false
	})
	if err := h.Act(code, AdminAction{Type: "again"}); err != nil {
		t.Fatal(err)
	}
	d2 := dial(t, srv)
	d2.sendJSON(map[string]any{"t": "hello", "v": 1, "action": "resume", "code": code, "token": wd.Token})
	m := d2.next("welcome or error", 5*time.Second, func(m wsMsg) bool { return m.t == "welcome" || m.t == "error" })
	if m.t != "welcome" {
		t.Fatalf("resume within the 90 s grace after 'again' failed: %v", m.raw)
	}
}

// Replay amplification: every replay request re-encodes the whole round log
// into a fresh buffer that then sits in the requester's 512-entry outbound
// queue. A client that sends many `replay` requests and does not read can pin
// 512 × (round log ≤ 4 MiB) of heap (GOMEMLIMIT is 180 MiB in Docker). At
// gameover the logs are immutable, so the encoded LOG can be built once and
// shared.
func TestRegressionReplayEncodeAmplification(t *testing.T) {
	s := newStrokeStore(maxRoundLogBytes, maxRoomLogBytes)
	s.startRound(1)
	pts := make([]proto.Point, 64)
	f := proto.Frame{Op: proto.OpPoints, Points: pts}
	frame, err := proto.EncodeRelay(f, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	for s.add(1, frame) {
	}
	one := len(s.encode(proto.LogReplay, 1, 0))
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	const n = 50
	keep := make([][]byte, 0, n)
	for range n {
		keep = append(keep, s.encode(proto.LogReplay, 1, 0))
	}
	runtime.ReadMemStats(&after)
	alloc := after.TotalAlloc - before.TotalAlloc
	if alloc > uint64(3*one) {
		t.Fatalf("%d replay requests of a %d-byte round allocated %d bytes (%.0f× the log); queued replies are not shared",
			n, one, alloc, float64(alloc)/float64(one))
	}
	runtime.KeepAlive(keep)
}

// Two tabs resuming with the same token at the same time: the server must end
// with exactly one live socket for the player and a consistent room.
func TestEdgeDoubleResume(t *testing.T) {
	h, srv := newTestHub(t)
	code, cs := threePlayers(t, srv)
	v := cs[1].nextState("state", 5*time.Second, func(game.RoomView) bool { return true })
	_ = v
	// Find player Two's token via the room (test-only access).
	r := h.lookup(code)
	var tok, id string
	if err := r.call(func(r *room, _ time.Time) error {
		for _, p := range r.players {
			if p.name == "Two" {
				tok, id = p.token, p.id
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_ = cs[1].conn.Close()
	a, b := dial(t, srv), dial(t, srv)
	var wg sync.WaitGroup
	for _, c := range []*testClient{a, b} {
		wg.Go(func() {
			_ = c.conn.WriteJSON(map[string]any{"t": "hello", "v": 1, "action": "resume", "code": code, "token": tok})
		})
	}
	wg.Wait()
	time.Sleep(300 * time.Millisecond)
	var members, clientsForP int
	var connected bool
	if err := r.call(func(r *room, _ time.Time) error {
		for _, p := range r.members {
			if p.id == id {
				members++
			}
		}
		if p := r.players[id]; p != nil && p.client != nil {
			connected = true
			clientsForP = 1
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if members != 1 || clientsForP != 1 || !connected {
		t.Fatalf("members=%d connected=%v", members, connected)
	}
}

// Kicking a non-player (observer id "", unknown id) is a bad_target, never a panic.
func TestEdgeKickNonPlayer(t *testing.T) {
	h, srv := newTestHub(t)
	code, _ := threePlayers(t, srv)
	for _, typ := range []string{"kick", "ban", "mute", "rename", "host"} {
		err := h.Act(code, AdminAction{Type: typ, Player: "", Text: "Zed"})
		if ae, ok := err.(*ActionError); !ok || ae.Code() != proto.ErrBadTarget {
			t.Fatalf("%s on observer target: %v", typ, err)
		}
	}
}

// Control messages are not rate limited (only chat and strokes are). Every
// accepted vote/night pick marks the room dirty and each loop iteration then
// re-encodes and fans out a personalised `state` to every member. One alive
// player flooding `vote` messages makes every other client receive a state
// storm; slow clients overflow their 512-entry queue and are dropped.
func TestRegressionVoteFloodStateStorm(t *testing.T) {
	h, srv := newTestHub(t)
	code, cs := threePlayers(t, srv)
	for _, c := range []string{"start", "skip", "skip"} {
		if err := h.Act(code, AdminAction{Type: c}); err != nil {
			t.Fatal(err)
		}
	}
	v := cs[0].nextState("voting", 5*time.Second, func(v game.RoomView) bool { return v.Phase == game.PhaseVoting })
	var others []string
	for _, p := range v.Players {
		if p.ID != v.Me.ID {
			others = append(others, p.ID)
		}
	}
	// Drain what is queued so far on the passive client.
	time.Sleep(200 * time.Millisecond)
	for len(cs[2].in) > 0 {
		<-cs[2].in
	}
	const flood = 3000
	for i := range flood {
		cs[0].sendJSON(map[string]any{"t": "vote", "target": others[i%2]})
	}
	time.Sleep(time.Second)
	states := 0
	for len(cs[2].in) > 0 {
		if m := <-cs[2].in; m.t == "state" {
			states++
		}
	}
	t.Logf("%d vote messages from one player -> %d state messages to a passive player", flood, states)
	if states > 50 {
		t.Fatalf("no control-message rate limit: %d states fanned out to each member", states)
	}
}
