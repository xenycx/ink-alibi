package hub

import (
	"strings"
	"testing"
	"time"

	"inkalibi/internal/aidraw"
	"inkalibi/internal/game"
)

func TestTestBotsJoinDrawAndLeave(t *testing.T) {
	h, srv := newTestHubCfg(t, Config{AIDraw: aidraw.Stub{Delay: 50 * time.Millisecond}})
	h.cfg.SelfURL = "ws" + strings.TrimPrefix(srv.URL, "http")

	code, err := h.CreateTestLobby(3, "en")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, func() bool {
		d, ok := h.Room(code)
		return ok && len(d.Players) == 3
	})
	s := game.DefaultSettings("en")
	s.RevealSec, s.DrawSec = 3, 20
	if err := h.Act(code, AdminAction{Type: "settings", Settings: &s}); err != nil {
		t.Fatal(err)
	}
	if err := h.Act(code, AdminAction{Type: "start"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 15*time.Second, func() bool { return h.strokeBytes.Load() > 0 })

	if n := h.RemoveTestBots(code); n != 3 {
		t.Fatalf("removed %d bots, want 3", n)
	}
	waitFor(t, 5*time.Second, func() bool {
		d, ok := h.Room(code)
		if !ok {
			return true
		}
		for _, p := range d.Players {
			if p.Connected {
				return false
			}
		}
		return true
	})
}

func waitFor(t *testing.T, d time.Duration, ok func() bool) {
	t.Helper()
	end := time.Now().Add(d)
	for !ok() {
		if time.Now().After(end) {
			t.Fatal("timed out")
		}
		time.Sleep(50 * time.Millisecond)
	}
}
