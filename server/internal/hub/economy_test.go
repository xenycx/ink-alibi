package hub

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"testing"
	"time"

	"inkalibi/internal/economy"
	"inkalibi/internal/game"
	"inkalibi/internal/proto"
)

func newEconHub(t *testing.T) (*Hub, *httptest.Server, *economy.Service) {
	t.Helper()
	econ, err := economy.Open(t.TempDir(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { econ.Close() })
	h, srv := newTestHubCfg(t, Config{
		Economy:       econ,
		MaxConnsPerIP: 1000, MaxRoomsPerIP: 1000, ConnPerSec: 1000, ConnBurst: 1000, LookupPerSec: 1000, LookupBurst: 1000,
	})
	econ.OnLookChange = h.ProfileLookChanged
	return h, srv, econ
}

func helloProfile(c *testClient, action, code, name, cred string) welcome {
	c.t.Helper()
	c.sendJSON(map[string]any{"t": "hello", "v": 1, "action": action, "code": code, "name": name, "profile": cred})
	m := c.nextType("welcome")
	var w welcome
	if err := json.Unmarshal(m.data, &w); err != nil {
		c.t.Fatal(err)
	}
	return w
}

func reward(t *testing.T, m wsMsg) economy.Summary {
	t.Helper()
	var r struct {
		Reward economy.Summary `json:"reward"`
	}
	if err := json.Unmarshal(m.data, &r); err != nil {
		t.Fatal(err)
	}
	return r.Reward
}

func TestEconomyMatchPayoutStampsAndReactions(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test waits for the reveal phase")
	}
	h, srv, econ := newEconHub(t)
	ctx := context.Background()

	names := []string{"Ann", "Ben", "Cat", "Dan"}
	creds := make([]string, 3) // Dan plays as a guest
	for i := range creds {
		c, err := econ.Create(ctx)
		if err != nil {
			t.Fatal(err)
		}
		creds[i] = c
	}
	// Ann owns and wears a paper, so she shows cosmetics in the view.
	annID, _ := econ.Authenticate(ctx, creds[0])
	if _, err := econ.Grant(ctx, annID, 1000, 0, "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := econ.Buy(ctx, annID, "paper.grid"); err != nil {
		t.Fatal(err)
	}
	if _, err := econ.Equip(ctx, annID, "paper.grid"); err != nil {
		t.Fatal(err)
	}

	clients := make([]*testClient, 4)
	wels := make([]welcome, 4)
	clients[0] = dial(t, srv)
	wels[0] = helloProfile(clients[0], "create", "", names[0], creds[0])
	for i := 1; i < 4; i++ {
		clients[i] = dial(t, srv)
		cred := ""
		if i < 3 {
			cred = creds[i]
		}
		wels[i] = helloProfile(clients[i], "join", wels[0].Code, names[i], cred)
	}
	// A second tab of Ben's profile plays as a guest.
	dup := dial(t, srv)
	wdup := helloProfile(dup, "join", wels[0].Code, "Ben2", creds[1])

	v := clients[0].nextState("cosmetics", 5*time.Second, func(v game.RoomView) bool { return len(v.Players) == 5 })
	for _, p := range v.Players {
		switch p.ID {
		case wels[0].You:
			if p.Cos == nil || p.Cos.Paper != "paper.grid" {
				t.Fatalf("Ann cos = %+v", p.Cos)
			}
		case wels[3].You:
			if p.Cos != nil {
				t.Fatalf("guest cos = %+v", p.Cos)
			}
		}
	}
	dup.sendJSON(map[string]any{"t": "leave"})
	dup.expectClosed()
	_ = wdup

	s := game.DefaultSettings("en")
	s.RevealSec = 3
	clients[0].sendJSON(map[string]any{"t": "settings", "settings": s})
	clients[0].nextState("settings", 5*time.Second, func(v game.RoomView) bool { return v.Settings.RevealSec == 3 })
	clients[0].sendJSON(map[string]any{"t": "start"})
	for _, c := range clients {
		c.nextState("drawing", 8*time.Second, func(v game.RoomView) bool { return v.Phase == game.PhaseDrawing })
	}

	// A colour from a palette Ann does not wear is dropped; a base colour relays.
	bad, _ := proto.EncodeClientFrame(proto.Frame{Op: proto.OpBegin, Color: economy.BaseColors, Size: 1, Points: []proto.Point{{X: 1, Y: 1}}})
	clients[0].sendBin(bad)
	clients[1].expectNoBinary(300 * time.Millisecond)

	// Everyone with a profile draws enough strokes; Cat draws too few.
	begin, _ := proto.EncodeClientFrame(proto.Frame{Op: proto.OpBegin, Color: 1, Size: 1, Points: []proto.Point{{X: 10, Y: 20}}})
	end, _ := proto.EncodeClientFrame(proto.Frame{Op: proto.OpEnd})
	for i, c := range clients {
		n := economy.MinStrokes
		if i == 2 {
			n = 1
		}
		for range n {
			c.sendBin(begin)
			c.sendBin(end)
		}
	}

	// The strokes travel through each socket's read pump: wait until the room
	// has counted them all before ending the match.
	r := h.lookup(wels[0].Code)
	for deadline := time.Now().Add(5 * time.Second); ; {
		counted := 0
		_ = r.call(func(r *room, _ time.Time) error {
			for _, p := range r.players {
				counted += p.matchStrokes
			}
			return nil
		})
		if counted >= (len(clients)-1)*economy.MinStrokes+1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// End the match with a crew win: eliminate every impostor. Pretend it ran
	// long enough to pay.
	var impostors []string
	err := r.call(func(r *room, now time.Time) error {
		r.matchStart = now.Add(-10 * time.Minute)
		for _, p := range r.g.Players() {
			if p.Role == game.RoleImpostor {
				impostors = append(impostors, p.ID)
			}
		}
		for _, id := range impostors {
			r.g.Eliminate(id, now)
		}
		r.observeGame(now)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	rewards := map[int]economy.Summary{}
	for i := range 3 {
		rewards[i] = reward(t, clients[i].nextType("reward"))
	}
	for i := range 3 {
		rw := rewards[i]
		if rw.Kind != "match" {
			t.Fatalf("%s reward kind %q", names[i], rw.Kind)
		}
		isImp := false
		for _, id := range impostors {
			isImp = isImp || id == wels[i].You
		}
		switch {
		case i == 2 && rw.Ineligible != economy.NoPayStrokes:
			t.Errorf("Cat (1 stroke) ineligible = %q", rw.Ineligible)
		case i != 2 && rw.Ineligible != "":
			t.Errorf("%s ineligible = %q", names[i], rw.Ineligible)
		case i != 2 && rw.Ink < economy.InkFinish:
			t.Errorf("%s ink = %d", names[i], rw.Ink)
		case i != 2 && !isImp && rw.Ink < 2*(economy.InkFinish+economy.InkCrewWin):
			t.Errorf("%s crew win (first of the day) ink = %d", names[i], rw.Ink)
		}
	}
	// The guest gets no reward message.
	for done := time.After(300 * time.Millisecond); ; {
		select {
		case m := <-clients[3].in:
			if m.t == "reward" {
				t.Fatal("guest got a reward")
			}
			continue
		case <-done:
		}
		break
	}

	// Reactions are voting/result only.
	clients[0].sendJSON(map[string]any{"t": "react", "target": wels[1].You, "sticker": "sus"})
	clients[0].expectError(proto.ErrBadPhase)

	// Stamps: everyone stamps Ben's sketch (Ben cannot stamp himself).
	clients[1].sendJSON(map[string]any{"t": "stamp", "kind": "sketch", "target": wels[1].You})
	clients[1].expectError(proto.ErrBadTarget)
	for _, i := range []int{0, 2, 3} {
		clients[i].sendJSON(map[string]any{"t": "stamp", "kind": "sketch", "target": wels[1].You})
	}
	clients[1].nextState("stamps", 5*time.Second, func(v game.RoomView) bool {
		return v.Stamps != nil && len(v.Stamps.Sketch) == 1 && v.Stamps.Sketch[0].Count == 3
	})
	// Again closes the stamp vote: Ann's and Cat's stamps count (profiles),
	// the guest's does not.
	clients[0].sendJSON(map[string]any{"t": "again"})
	rs := reward(t, clients[1].next("stamp reward", 5*time.Second, func(m wsMsg) bool {
		return m.t == "reward" && reward(t, m).Kind == "stamps"
	}))
	if rs.Lines[0].Key != "stamps" || rs.Lines[0].N != 2 {
		t.Fatalf("stamp reward = %+v", rs)
	}

	// Equipping pushes the new look into the live room.
	if _, err := econ.Equip(ctx, annID, "paper.plain"); err != nil {
		t.Fatal(err)
	}
	clients[1].nextState("look update", 5*time.Second, func(v game.RoomView) bool {
		for _, p := range v.Players {
			if p.ID == wels[0].You {
				return p.Cos == nil || p.Cos.Paper == ""
			}
		}
		return false
	})
}

func TestColorAllowed(t *testing.T) {
	guest := &player{}
	neon := &player{prof: &profile{look: economy.Look{Palette: 1}}}
	if !colorAllowed(guest, 15) || colorAllowed(guest, 16) {
		t.Fatal("guest palette")
	}
	if !colorAllowed(neon, 16) || !colorAllowed(neon, 23) || colorAllowed(neon, 24) {
		t.Fatal("block 1 palette")
	}
}
