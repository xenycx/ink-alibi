package game

import "testing"

func TestSummaryHandBuilt(t *testing.T) {
	C, I := RoleCrew, RoleImpostor
	g := &Game{byID: map[string]*player{}, round: 3, phase: PhaseGameOver, winner: WinnerCrew}
	add := func(id string, role Role, died int) {
		p := &player{Player: Player{ID: id}, role: role, startRole: role, alive: died == 0, diedRound: died}
		g.players = append(g.players, p)
		g.byID[id] = p
	}
	add("a", C, 0)
	add("b", C, 2)
	add("x", I, 3)
	g.byID["a"].nights = 2
	g.voteLog = []voteRec{vr(1, "a", "x", I), vr(1, "b", "a", C), vr(2, "a", "x", I), vr(3, "a", "x", I), vr(3, "x", "a", C)}
	g.awards = g.computeAwards()
	s := g.Summary()
	if s.Winner != WinnerCrew || s.Rounds != 3 || len(s.Players) != 3 {
		t.Fatalf("summary = %+v", s)
	}
	a, b, x := s.Players[0], s.Players[1], s.Players[2]
	if !a.Won || a.CorrectVotes != 3 || a.VotesCast != 3 || a.VotesReceived != 2 || a.Round1Votes != 1 || a.RoundsSurvived != 3 || a.NightsSurvived != 2 {
		t.Errorf("a = %+v", a)
	}
	if !b.Won || b.Alive || b.RoundsSurvived != 1 || b.CorrectVotes != 0 {
		t.Errorf("b = %+v", b)
	}
	if x.Won || x.Round1Votes != 1 || x.RoundsSurvived != 2 || x.StartRole != I {
		t.Errorf("x = %+v", x)
	}
	found := false
	for _, aw := range a.Awards {
		if aw == AwardSharpestEye {
			found = true
		}
	}
	if !found {
		t.Errorf("a awards = %v", a.Awards)
	}
}

func TestSummaryPlayedGame(t *testing.T) {
	g := newGame(t, ModeInfection, 6, 3, nil)
	start := map[string]Role{}
	for _, p := range g.Players() {
		start[p.ID] = p.Role
	}
	for i := 0; i < 200 && g.Phase() != PhaseGameOver; i++ {
		step(t, g)
	}
	mustPhase(t, g, PhaseGameOver)
	for _, p := range g.Summary().Players {
		if p.StartRole != start[p.ID] {
			t.Errorf("%s start role %s want %s", p.ID, p.StartRole, start[p.ID])
		}
		if p.Won != ((g.Winner() == WinnerCrew && p.Role == RoleCrew) || (g.Winner() == WinnerImpostors && p.Role == RoleImpostor)) {
			t.Errorf("%s won mismatch", p.ID)
		}
	}
}
