package hub

import (
	"testing"
	"time"

	"inkalibi/internal/game"
	"inkalibi/internal/proto"
)

func TestVisibilityHiddenReleasesAtVoting(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test waits for the reveal phase")
	}
	h, srv := newTestHub(t)
	code, cs := threePlayers(t, srv)
	s := game.DefaultSettings("en")
	s.RevealSec, s.Visibility = 3, game.VisHidden
	cs[0].sendJSON(map[string]any{"t": "settings", "settings": s})
	cs[0].nextState("settings", 5*time.Second, func(v game.RoomView) bool { return v.Settings.Visibility == game.VisHidden })
	cs[0].sendJSON(map[string]any{"t": "start"})
	for _, c := range cs {
		c.nextState("drawing", 8*time.Second, func(v game.RoomView) bool { return v.Phase == game.PhaseDrawing })
	}
	begin, _ := proto.EncodeClientFrame(proto.Frame{Op: proto.OpBegin, Color: 1, Size: 1, Points: []proto.Point{{X: 5, Y: 5}}})
	end, _ := proto.EncodeClientFrame(proto.Frame{Op: proto.OpEnd})
	cs[0].sendBin(begin)
	cs[0].sendBin(end)
	// Living players get nothing while drawing.
	cs[1].expectNoBinary(400 * time.Millisecond)

	// A reconnecting player's snapshot holds only their own strokes.
	r := h.lookup(code)
	var snap []byte
	if err := r.call(func(r *room, now time.Time) error {
		var p *player
		for _, q := range r.players {
			if q.slot == 1 {
				p = q
			}
		}
		snap = r.snapshotFor(p, now)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if l, err := proto.DecodeLog(snap); err != nil || len(l.Entries) != 0 {
		t.Fatalf("held snapshot = %+v %v", l, err)
	}

	// Voting releases everything in one batch.
	if err := h.Act(code, AdminAction{Type: "skip"}); err != nil {
		t.Fatal(err)
	}
	m := cs[1].next("batch", 5*time.Second, func(m wsMsg) bool { return m.binary })
	l, err := proto.DecodeLog(m.data)
	if err != nil || l.Kind != proto.LogBatch || len(l.Entries) != 2 {
		t.Fatalf("release = %+v %v", l, err)
	}
	// The author gets no copy of their own strokes.
	cs[0].expectNoBinary(300 * time.Millisecond)
}

func TestVisibilityDelayedBatches(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test waits for the reveal phase and a release")
	}
	_, srv := newTestHub(t)
	_, cs := threePlayers(t, srv)
	s := game.DefaultSettings("en")
	s.RevealSec, s.Visibility = 3, game.VisDelayed
	cs[0].sendJSON(map[string]any{"t": "settings", "settings": s})
	cs[0].nextState("settings", 5*time.Second, func(v game.RoomView) bool { return v.Settings.Visibility == game.VisDelayed })
	cs[0].sendJSON(map[string]any{"t": "start"})
	for _, c := range cs {
		c.nextState("drawing", 8*time.Second, func(v game.RoomView) bool { return v.Phase == game.PhaseDrawing })
	}
	begin, _ := proto.EncodeClientFrame(proto.Frame{Op: proto.OpBegin, Color: 1, Size: 1, Points: []proto.Point{{X: 5, Y: 5}}})
	end, _ := proto.EncodeClientFrame(proto.Frame{Op: proto.OpEnd})
	cs[0].sendBin(begin)
	cs[0].sendBin(end)
	cs[1].expectNoBinary(time.Second)
	m := cs[1].next("delayed batch", 7*time.Second, func(m wsMsg) bool { return m.binary })
	l, err := proto.DecodeLog(m.data)
	if err != nil || l.Kind != proto.LogBatch || len(l.Entries) != 2 {
		t.Fatalf("batch = %+v %v", l, err)
	}
	// Nothing new: the next release sends nothing.
	cs[1].expectNoBinary(5500 * time.Millisecond)
}
