package game

import (
	"testing"
	"time"
)

// Edge-case tests: disconnects, leavers and admin actions in every phase.

func crewIDs(g *Game) []string { return ids(g, RoleCrew, true) }
func impIDs(g *Game) []string  { return ids(g, RoleImpostor, true) }

// Everyone disconnects mid-vote: no early end with zero eligible voters; the
// votes already cast are resolved at the deadline.
func TestEdgeAllDisconnectMidVote(t *testing.T) {
	g := newGame(t, ModeClassic, 5, 3, nil)
	now := toPhase(t, g, PhaseVoting)
	crew := crewIDs(g)
	imp := impIDs(g)[0]
	for _, c := range crew[:3] {
		if err := g.Vote(c, imp, now); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range g.Players() {
		g.SetConnected(p.ID, false, now)
	}
	mustPhase(t, g, PhaseVoting)
	g.Advance(g.Deadline())
	mustPhase(t, g, PhaseResult)
	v := view(g, "")
	if v.Result == nil || v.Result.Target != imp {
		t.Fatalf("result %+v", v.Result)
	}
	g.Advance(g.Deadline())
	if g.Phase() != PhaseGameOver || g.Winner() != WinnerCrew || g.Reason() != ReasonCaught {
		t.Fatalf("phase %s winner %s reason %s", g.Phase(), g.Winner(), g.Reason())
	}
}

// Onecanvas: the current drawer leaving or disconnecting passes the turn at
// once; when nobody connected is left, voting starts.
func TestEdgeOneCanvasDrawerLeaves(t *testing.T) {
	g := newGame(t, ModeOneCanvas, 7, 5, func(s *Settings) { s.Impostors = 2 })
	now := toPhase(t, g, PhaseDrawing)
	v := view(g, "")
	if v.Turn == nil {
		t.Fatal("no turn")
	}
	first := v.Turn.ID
	g.Eliminate(first, now.Add(time.Second))
	if g.Phase() == PhaseGameOver {
		t.Skip("seed ended the game")
	}
	v = view(g, "")
	if v.Turn == nil || v.Turn.ID == first || v.Turn.Index != 1 {
		t.Fatalf("turn after leave %+v", v.Turn)
	}
	if !g.CanDraw(v.Turn.ID, now.Add(time.Second)) || g.CanDraw(first, now.Add(time.Second)) {
		t.Fatal("CanDraw wrong after turn passed")
	}
	second := v.Turn.ID
	g.SetConnected(second, false, now.Add(2*time.Second))
	v = view(g, "")
	if v.Turn == nil || v.Turn.ID == second {
		t.Fatalf("turn after disconnect %+v", v.Turn)
	}
	for _, p := range g.Players() {
		g.SetConnected(p.ID, false, now.Add(3*time.Second))
	}
	mustPhase(t, g, PhaseVoting)
	if d := g.Deadline(); !d.Equal(now.Add(3*time.Second + sec(g.cfg.VoteSec))) {
		t.Fatalf("vote deadline %v", d)
	}
}

// Admin skip and end in every phase.
func TestEdgeSkipEndEveryPhase(t *testing.T) {
	for _, mode := range []string{ModeClassic, ModeOneCanvas, ModeTwins, ModeInfection} {
		for _, ph := range []Phase{PhaseReveal, PhaseDrawing, PhaseVoting, PhaseResult, PhaseNight} {
			g := newGame(t, mode, 6, 11, nil)
			now := toPhase(t, g, ph)
			g.Skip(now)
			if g.Phase() == ph && ph != PhaseResult {
				t.Fatalf("%s: skip did not leave %s", mode, ph)
			}
			if g.Phase() != PhaseGameOver && !g.Deadline().After(now.Add(-time.Nanosecond)) {
				t.Fatalf("%s %s: deadline in the past after skip", mode, ph)
			}
			g.ForceEnd(now)
			if g.Phase() != PhaseGameOver || g.Winner() != WinnerNone || g.Reason() != ReasonAdmin {
				t.Fatalf("%s: force end from %s: %s %s", mode, ph, g.Winner(), g.Reason())
			}
			// Idempotent: a second end/skip after gameover changes nothing.
			ended := g.EndedAt()
			g.ForceEnd(now.Add(time.Second))
			g.Skip(now.Add(time.Second))
			if g.Advance(now.Add(time.Hour)) || !g.EndedAt().Equal(ended) || !g.Deadline().IsZero() {
				t.Fatalf("%s: gameover not stable", mode)
			}
			v := view(g, "")
			if v.End == nil || len(v.End.Rounds) != g.Round() {
				t.Fatalf("%s: end view %+v", mode, v.End)
			}
		}
	}
}

// Infection: an infected night victim can flip the majority; an ejected
// impostor dies; crew only wins with zero impostors.
func TestEdgeInfectionEndStates(t *testing.T) {
	// 4 players, 1 impostor: night infection -> 2 vs 2 -> impostors_majority.
	g := newGame(t, ModeInfection, 4, 21, nil)
	now := toPhase(t, g, PhaseVoting)
	for _, p := range g.Players() {
		_ = g.Vote(p.ID, SkipTarget, now)
	}
	mustPhase(t, g, PhaseResult)
	now = g.Deadline()
	g.Advance(now)
	mustPhase(t, g, PhaseNight)
	imp := impIDs(g)[0]
	victim := crewIDs(g)[0]
	if err := g.NightPick(imp, victim, now); err != nil {
		t.Fatal(err)
	}
	mustPhase(t, g, PhaseResult)
	v := view(g, victim)
	if v.Result == nil || !v.Result.Infected || v.Result.Target != victim || v.Result.Role != RoleCrew || v.Me.Role != RoleImpostor {
		t.Fatalf("infection result %+v me %+v", v.Result, v.Me)
	}
	if !g.IsAlive(victim) {
		t.Fatal("infected victim died")
	}
	g.Advance(g.Deadline())
	if g.Phase() != PhaseGameOver || g.Winner() != WinnerImpostors || g.Reason() != ReasonMajority {
		t.Fatalf("got %s %s %s", g.Phase(), g.Winner(), g.Reason())
	}
	ev := view(g, victim).End
	found := false
	for _, r := range ev.Roles {
		if r.ID == victim {
			found = r.Infected && r.Role == RoleImpostor
		}
	}
	if !found {
		t.Fatal("end view does not mark infected victim")
	}

	// Ejecting the only impostor in infection mode: it dies, crew wins.
	g = newGame(t, ModeInfection, 5, 22, nil)
	now = toPhase(t, g, PhaseVoting)
	imp = impIDs(g)[0]
	for _, p := range g.Players() {
		if p.ID != imp {
			_ = g.Vote(p.ID, imp, now)
		} else {
			_ = g.Vote(p.ID, SkipTarget, now)
		}
	}
	if g.IsAlive(imp) {
		t.Fatal("ejected impostor alive")
	}
	g.Advance(g.Deadline())
	if g.Winner() != WinnerCrew {
		t.Fatalf("winner %s", g.Winner())
	}
}

// 30 players: 3 impostors max, onecanvas turn count = laps * alive.
func TestEdgeThirtyPlayers(t *testing.T) {
	g := newGame(t, ModeOneCanvas, 30, 9, func(s *Settings) { s.Impostors = 3; s.Laps = 5; s.TurnSec = 3 })
	if g.Impostors() != 3 || len(impIDs(g)) != 3 {
		t.Fatal("impostor count")
	}
	toPhase(t, g, PhaseDrawing)
	v := view(g, "")
	if v.Turn.Total != 150 || len(v.Turn.Order) != 30 {
		t.Fatalf("turn %+v", v.Turn)
	}
	// Exactly 150 turn deadlines until voting.
	n := 0
	for g.Phase() == PhaseDrawing {
		step(t, g)
		n++
	}
	if n != 150 {
		t.Fatalf("%d turns", n)
	}
}

// Eliminating everyone (all leave) ends the game without panics, also when
// it happens in the middle of onecanvas drawing.
func TestEdgeEveryoneLeaves(t *testing.T) {
	for _, mode := range []string{ModeClassic, ModeOneCanvas, ModeTwins, ModeInfection} {
		for _, ph := range []Phase{PhaseReveal, PhaseDrawing, PhaseVoting, PhaseNight, PhaseResult} {
			g := newGame(t, mode, 8, 4, func(s *Settings) { s.Impostors = 3 })
			now := toPhase(t, g, ph)
			for _, p := range g.Players() {
				g.Eliminate(p.ID, now)
			}
			if g.Phase() != PhaseGameOver {
				t.Fatalf("%s %s: phase %s", mode, ph, g.Phase())
			}
			_ = view(g, "")
		}
	}
}

// Votes on a player who leaves are dropped; the voter must vote again, and an
// early end still happens when the rest have voted.
func TestEdgeVoteTargetLeaves(t *testing.T) {
	g := newGame(t, ModeClassic, 7, 8, func(s *Settings) { s.Impostors = 1 })
	now := toPhase(t, g, PhaseVoting)
	crew := crewIDs(g)
	imp := impIDs(g)[0]
	victim := crew[0]
	if err := g.Vote(crew[1], victim, now); err != nil {
		t.Fatal(err)
	}
	g.Eliminate(victim, now)
	if view(g, crew[1]).Me.Vote != "" {
		t.Fatal("vote on eliminated player kept")
	}
	for _, p := range g.Players() {
		if g.IsAlive(p.ID) {
			_ = g.Vote(p.ID, SkipTarget, now)
		}
	}
	mustPhase(t, g, PhaseResult)
	_ = imp
}
