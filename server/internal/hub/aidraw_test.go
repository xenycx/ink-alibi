package hub

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math/rand/v2"
	"testing"
	"time"

	"inkalibi/internal/aidraw"
	"inkalibi/internal/game"
	"inkalibi/internal/proto"
	"inkalibi/internal/store"
)

// quickGen returns two short strokes at once.
type quickGen struct{ got chan aidraw.Request }

func (g quickGen) Draw(_ context.Context, req aidraw.Request) ([]aidraw.Stroke, error) {
	if g.got != nil {
		g.got <- req
	}
	return aidraw.Parse(`{"strokes":[{"c":"black","s":1,"p":[[300,300],[400,320],[500,300]]},{"c":"red","s":1,"p":[[350,400],[450,410]]}]}`)
}

func actionCode(err error) string {
	var ae *ActionError
	if errors.As(err, &ae) {
		return ae.Code()
	}
	return ""
}

func TestAIDrawAdminOnly(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test waits for the drawing phase")
	}
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan aidraw.Request, 4)
	h, srv := newTestHubCfg(t, Config{
		Store: st, AIDraw: quickGen{got: got}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		MaxConnsPerIP: 1000, MaxRoomsPerIP: 1000, ConnPerSec: 1000, ConnBurst: 1000, LookupPerSec: 1000, LookupBurst: 1000,
	})
	code, cs := threePlayers(t, srv)
	host, other := cs[0], cs[1]
	hostView := host.nextState("lobby", 5*time.Second, func(game.RoomView) bool { return true })
	hostID := hostView.Me.ID
	if hostID == "" {
		for _, p := range hostView.Players {
			if p.Slot == 0 {
				hostID = p.ID
			}
		}
	}

	if _, err := h.AIDrawStart(code, AIDrawRequest{Player: hostID}); actionCode(err) != proto.ErrBadPhase {
		t.Fatalf("lobby start: %v", err)
	}

	s := game.DefaultSettings("en")
	s.RevealSec = 3
	host.sendJSON(map[string]any{"t": "settings", "settings": s})
	host.nextState("settings", 5*time.Second, func(v game.RoomView) bool { return v.Settings.RevealSec == 3 })
	host.sendJSON(map[string]any{"t": "start"})
	for _, c := range cs {
		c.nextState("drawing", 10*time.Second, func(v game.RoomView) bool { return v.Phase == game.PhaseDrawing })
	}

	// Nobody in the room has an admin session: refused, nothing is drawn.
	if _, err := h.AIDrawStart(code, AIDrawRequest{Player: hostID, Subject: "cat"}); actionCode(err) != proto.ErrNotAdmin {
		t.Fatalf("non-admin player: %v", err)
	}
	if _, err := h.AIDrawStart(code, AIDrawRequest{Subject: "cat"}); actionCode(err) != proto.ErrNotAdmin {
		t.Fatalf("no admin in room: %v", err)
	}
	select {
	case <-got:
		t.Fatal("model called for a non-admin")
	default:
	}
	other.expectNoBinary(200 * time.Millisecond)

	// The host's socket now carries an admin session.
	r := h.lookup(code)
	if err := r.call(func(r *room, _ time.Time) error {
		r.players[hostID].client.admin = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	v, err := h.AIDrawStart(code, AIDrawRequest{}) // only admin player, own word
	if err != nil {
		t.Fatal(err)
	}
	if v.Player != hostID || len(v.Candidates) != 1 || v.Candidates[0].ID != hostID {
		t.Fatalf("view %+v", v)
	}
	req := <-got
	if req.Subject == "" || req.Model != aidraw.DefaultModel || req.Budget <= 0 {
		t.Fatalf("request %+v", req)
	}

	// Another player sees the strokes as the host's, frame by frame.
	isBin := func(m wsMsg) bool { return m.binary }
	ops := map[byte]int{}
	for ops[proto.OpEnd] < 2 {
		m := other.next("relay", 10*time.Second, isBin)
		f, canvas, author, err := proto.DecodeRelay(m.data)
		if err != nil || author != 0 || canvas != 0 {
			t.Fatalf("relay op=%d canvas=%d author=%d err=%v", f.Op, canvas, author, err)
		}
		ops[f.Op]++
	}
	if ops[proto.OpBegin] != 2 || ops[proto.OpPoints] == 0 {
		t.Fatalf("ops %v", ops)
	}
	// The admin's own board gets them too.
	if m := host.next("own relay", 5*time.Second, isBin); m.data[0] != proto.OpBegin {
		t.Fatalf("own first frame op %d", m.data[0])
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		v, err := h.AIDrawStatus(code)
		if err != nil {
			t.Fatal(err)
		}
		if v.Status == aiDrawDone {
			if v.Progress != 1 {
				t.Fatalf("progress %v", v.Progress)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("status %+v", v)
		}
		time.Sleep(50 * time.Millisecond)
	}
	// Logged for snapshots and replays like the player's own strokes.
	var n int
	_ = r.call(func(r *room, _ time.Time) error { n = r.strokes.count(r.seenRound); return nil })
	if n < 6 {
		t.Fatalf("round log has %d frames", n)
	}

	// Stop on an idle job is harmless; a bad model is refused.
	if _, err := h.AIDrawStop(code); err != nil {
		t.Fatal(err)
	}
	if _, err := h.AIDrawStart(code, AIDrawRequest{Model: "gpt"}); actionCode(err) != ErrAIDrawBadModel {
		t.Fatalf("bad model: %v", err)
	}
	if _, err := h.AIDrawStatus("QQQQ"); !errors.Is(err, ErrNoRoom) {
		t.Fatalf("missing room: %v", err)
	}
}

func TestAIDrawSettings(t *testing.T) {
	h, _ := newTestHub(t)
	if err := h.SetAIDrawSettings("not a model", ""); actionCode(err) != ErrAIDrawBadModel {
		t.Fatalf("bad model: %v", err)
	}
	if err := h.SetAIDrawSettings(aidraw.Models[1].ID, "  Draw like a toddler.  "); err != nil {
		t.Fatal(err)
	}
	info := h.AIDrawSettings()
	if info.Model != aidraw.Models[1].ID || info.SystemPrompt != "Draw like a toddler." || info.DefaultPrompt == "" {
		t.Fatalf("info %+v", info)
	}
	// Saving the defaults stores "" (follow future default changes).
	if err := h.SetAIDrawSettings(aidraw.DefaultModel, aidraw.DefaultSystemPrompt); err != nil {
		t.Fatal(err)
	}
	if info := h.AIDrawSettings(); info.Model != "" || info.SystemPrompt != "" {
		t.Fatalf("defaults not cleared: %+v", info)
	}
}

// The humanised plan passes the per-client stroke limiter that guards real
// sockets, frame by frame at its scheduled times.
func TestAIDrawPlanPassesStrokeLimiter(t *testing.T) {
	ss, err := aidraw.Parse(aidraw.StubJSON)
	if err != nil {
		t.Fatal(err)
	}
	for seed := range uint64(10) {
		for _, budget := range []time.Duration{6 * time.Second, 30 * time.Second} {
			plan := aidraw.Humanize(ss, budget, rand.New(rand.NewPCG(seed, 99)))
			l := newStrokeLimiter()
			t0 := time.Unix(1000, 0)
			pts := 0
			for i, a := range plan {
				if !l.allow(t0.Add(a.At), len(a.Frame.Points)) {
					t.Fatalf("seed %d budget %v: frame %d at %v rate limited", seed, budget, i, a.At)
				}
				if a.Frame.Op != proto.OpEnd {
					pts += len(a.Frame.Points)
				}
			}
			if pts > maxPointsPerAuthor {
				t.Fatalf("%d points", pts)
			}
		}
	}
}
