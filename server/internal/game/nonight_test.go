package game

import "testing"

// With NoNight the vote result goes straight to the next round: no night
// phase ever happens and nobody is eliminated except by the vote.
func TestNoNightSkipsNight(t *testing.T) {
	g := newGame(t, ModeClassic, 6, 3, func(s *Settings) { s.NoNight = true; s.MaxRounds = 3 })
	for i := 0; g.Phase() != PhaseGameOver; i++ {
		if i > 200 {
			t.Fatal("game never ended")
		}
		if g.Phase() == PhaseNight {
			t.Fatal("night phase with NoNight")
		}
		step(t, g)
	}
	if v := view(g, ""); v.End == nil || v.End.Winner != WinnerImpostors {
		t.Fatalf("no votes, no nights: impostors survive the rounds, got %+v", v.End)
	}
}

func TestNightStillDefault(t *testing.T) {
	g := newGame(t, ModeClassic, 6, 3, nil)
	toPhase(t, g, PhaseNight)
}
