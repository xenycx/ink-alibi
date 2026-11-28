package hub

import (
	"testing"
	"time"

	"inkalibi/internal/game"
)

// A player who leaves mid-game stays in everyone's player list (disconnected,
// eliminated) until the lobby, shows up in the gameover role reveal, and is
// recorded in match history as left and never a winner.
func TestDepartedPlayerListedAndNeverWins(t *testing.T) {
	h, srv := newTestHub(t)
	code, cs := threePlayers(t, srv)
	d := dial(t, srv)
	wd := hello(d, "join", code, "Four", "")
	// Four must be crew: an impostor leaving ends the game at once (crew wins),
	// which would leave nothing for the admin "end" below. Roles are random, so
	// restart until Four is crew.
	for try := 0; ; try++ {
		if err := h.Act(code, AdminAction{Type: "start"}); err != nil {
			t.Fatal(err)
		}
		det, _ := h.Room(code)
		crew := false
		for _, p := range det.Players {
			if p.ID == wd.You {
				crew = p.Role != game.RoleImpostor
			}
		}
		if crew {
			break
		}
		if try == 50 {
			t.Fatal("Four never drew crew")
		}
		if err := h.Act(code, AdminAction{Type: "end"}); err != nil {
			t.Fatal(err)
		}
		if err := h.Act(code, AdminAction{Type: "again"}); err != nil {
			t.Fatal(err)
		}
	}
	d.sendJSON(map[string]any{"t": "leave"})

	find := func(v game.RoomView) *game.PlayerView {
		for i := range v.Players {
			if v.Players[i].ID == wd.You {
				return &v.Players[i]
			}
		}
		return nil
	}
	v := cs[0].nextState("departed still listed", 5*time.Second, func(v game.RoomView) bool {
		p := find(v)
		return p != nil && !p.Connected && !p.Alive
	})
	if p := find(v); p.Name != "Four" {
		t.Fatalf("departed player name = %q", p.Name)
	}

	if err := h.Act(code, AdminAction{Type: "end"}); err != nil {
		t.Fatal(err)
	}
	cs[0].nextState("gameover reveals departed role", 5*time.Second, func(v game.RoomView) bool {
		p := find(v)
		return v.Phase == game.PhaseGameOver && p != nil && p.Role != ""
	})

	// Back in the lobby the departed player is gone.
	if err := h.Act(code, AdminAction{Type: "again"}); err != nil {
		t.Fatal(err)
	}
	cs[0].nextState("lobby without departed", 5*time.Second, func(v game.RoomView) bool {
		return v.Phase == game.PhaseLobby && find(v) == nil
	})

	// History: the departed player is marked left and did not win.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, m := range h.cfg.Store.Matches(10) {
			if m.Code != code {
				continue
			}
			for _, p := range m.Players {
				// Records of restarted attempts (Four drew impostor) have
				// Four present and not left; skip them.
				if p.Name == "Four" && p.Left {
					if p.Won {
						t.Fatalf("departed player record: %+v", p)
					}
					return
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("match record with departed player not found")
}
