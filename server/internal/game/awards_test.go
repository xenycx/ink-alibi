package game

import (
	"reflect"
	"testing"
)

// ap describes a player of a hand-built finished match.
type ap struct {
	id    string
	slot  int
	role  Role
	dead  int // round of death, 0 = alive at the end
	infec bool
}

func awardsFor(players []ap, votes []voteRec, rounds int) []Award {
	g := &Game{byID: map[string]*player{}, round: rounds}
	for _, a := range players {
		p := &player{Player: Player{ID: a.id, Slot: a.slot}, role: a.role, alive: a.dead == 0, diedRound: a.dead, infected: a.infec}
		g.players = append(g.players, p)
		g.byID[a.id] = p
	}
	g.voteLog = votes
	return g.computeAwards()
}

func vr(round int, voter, target string, role Role) voteRec {
	return voteRec{round: round, voter: voter, target: target, targetRole: role}
}

func TestAwardsTable(t *testing.T) {
	C, I := RoleCrew, RoleImpostor
	// Players listed out of slot order on purpose: ties must go to the lower slot.
	base := []ap{{id: "d", slot: 3, role: C}, {id: "a", slot: 0, role: C}, {id: "b", slot: 1, role: C}, {id: "c", slot: 2, role: C}, {id: "x", slot: 4, role: I}}
	tests := []struct {
		name    string
		players []ap
		votes   []voteRec
		rounds  int
		want    []Award
	}{
		{
			name:    "no votes: bluffer lowest-slot alive impostor, survivor lowest-slot crew",
			players: base, rounds: 2,
			want: []Award{{AwardMasterBluffer, "x", 0}, {AwardSurvivor, "a", 2}},
		},
		{
			name:    "sharpest eye counts only votes on then-impostors; most suspected crew only",
			players: base, rounds: 3,
			votes: []voteRec{
				vr(1, "b", "x", I), vr(1, "c", "x", I), vr(1, "a", "d", C), vr(1, "x", "d", C),
				vr(2, "b", "x", I), vr(2, "d", "a", C),
			},
			want: []Award{
				{AwardSharpestEye, "b", 2}, {AwardMostSuspected, "d", 2},
				{AwardMasterBluffer, "x", 3},
				// a and d were voted; b is the lowest-slot unvoted living crew member
				{AwardSurvivor, "b", 3},
			},
		},
		{
			name:    "ties go to the lower slot",
			players: base, rounds: 1,
			votes: []voteRec{vr(1, "d", "x", I), vr(1, "b", "x", I), vr(1, "x", "c", C), vr(1, "a", "b", C)},
			want: []Award{
				{AwardSharpestEye, "b", 1}, {AwardMostSuspected, "b", 1},
				{AwardMasterBluffer, "x", 2}, {AwardSurvivor, "a", 1},
			},
		},
		{
			name: "bluffer: fewest votes among living impostors; dead impostor excluded",
			players: []ap{
				{id: "a", slot: 0, role: C}, {id: "b", slot: 1, role: C}, {id: "c", slot: 2, role: C, dead: 1},
				{id: "i1", slot: 5, role: I}, {id: "i2", slot: 6, role: I}, {id: "i3", slot: 7, role: I, dead: 2},
			},
			rounds: 2,
			votes:  []voteRec{vr(1, "a", "i1", I), vr(1, "b", "i1", I), vr(2, "a", "i2", I), vr(2, "b", "i3", I), vr(2, "i1", "i3", I)},
			want: []Award{
				{AwardSharpestEye, "a", 2}, {AwardMasterBluffer, "i2", 1}, {AwardSurvivor, "a", 2},
			},
		},
		{
			name: "bluffer when no impostor is alive: latest death wins, then lower slot",
			players: []ap{
				{id: "a", slot: 0, role: C}, {id: "b", slot: 1, role: C},
				{id: "i1", slot: 2, role: I, dead: 1}, {id: "i2", slot: 3, role: I, dead: 3}, {id: "i3", slot: 4, role: I, dead: 3},
			},
			rounds: 3,
			votes:  []voteRec{vr(1, "a", "i1", I), vr(3, "a", "i3", I), vr(3, "b", "i3", I), vr(3, "a", "i2", I)},
			want: []Award{
				{AwardSharpestEye, "a", 3}, {AwardMasterBluffer, "i2", 1}, {AwardSurvivor, "a", 3},
			},
		},
		{
			name: "infection: votes on a crew member before infection are neither eye hits nor bluff votes",
			players: []ap{
				{id: "a", slot: 0, role: C}, {id: "b", slot: 1, role: C}, {id: "c", slot: 2, role: C},
				{id: "inf", slot: 3, role: I, infec: true}, {id: "x", slot: 4, role: I},
			},
			rounds: 2,
			votes: []voteRec{
				// round 1: inf was crew and got infected by the ejection
				vr(1, "a", "inf", C), vr(1, "b", "inf", C), vr(1, "c", "inf", C), vr(1, "x", "inf", C),
				// round 2: inf is an impostor now
				vr(2, "a", "inf", I), vr(2, "b", "x", I), vr(2, "c", "x", I),
			},
			want: []Award{
				// infected players are not crew members: most suspected stays empty
				{AwardSharpestEye, "a", 1}, // a, b and c each hit once: lowest slot
				{AwardMasterBluffer, "inf", 1},
				// every crew member is unvoted; a is the lowest slot
				{AwardSurvivor, "a", 2},
			},
		},
		{
			name: "infected player cannot win sharpest eye even with hits before infection",
			players: []ap{
				{id: "a", slot: 0, role: C}, {id: "inf", slot: 1, role: I, infec: true}, {id: "x", slot: 2, role: I},
				{id: "b", slot: 3, role: C, dead: 2},
			},
			rounds: 2,
			votes:  []voteRec{vr(1, "inf", "x", I), vr(1, "inf", "x", I), vr(2, "a", "b", C)},
			want: []Award{
				{AwardMostSuspected, "b", 1}, {AwardMasterBluffer, "inf", 0}, {AwardSurvivor, "a", 2},
			},
		},
		{
			name:    "survivor absent when every living crew member was voted",
			players: []ap{{id: "a", slot: 0, role: C}, {id: "b", slot: 1, role: C, dead: 1}, {id: "x", slot: 2, role: I}},
			rounds:  1,
			votes:   []voteRec{vr(1, "x", "a", C)},
			want:    []Award{{AwardMostSuspected, "a", 1}, {AwardMasterBluffer, "x", 0}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := awardsFor(tc.players, tc.votes, tc.rounds)
			if got == nil {
				t.Fatal("awards must never be nil")
			}
			if len(got) == 0 && len(tc.want) == 0 {
				return
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got  %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

func TestAwardsEmptyMatchNonNil(t *testing.T) {
	if got := awardsFor(nil, nil, 0); got == nil || len(got) != 0 {
		t.Fatalf("got %#v", got)
	}
}

// End-to-end through the real state machine: classic vote on the impostor.
func TestAwardsClassicGame(t *testing.T) {
	g := newGame(t, ModeClassic, 5, 21, func(s *Settings) { s.Impostors = 1 })
	toPhase(t, g, PhaseVoting)
	imp := ids(g, RoleImpostor, true)[0]
	crew := ids(g, RoleCrew, true)
	now := g.Deadline().Add(-sec(10))
	for _, id := range aliveIDs(g) {
		target := imp
		if id == imp {
			target = crew[0]
		}
		if err := g.Vote(id, target, now); err != nil {
			t.Fatal(err)
		}
	}
	step(t, g) // result -> win check -> gameover
	mustPhase(t, g, PhaseGameOver)
	end := view(g, crew[0]).End
	byID := map[string]Award{}
	for _, a := range end.Awards {
		byID[a.ID] = a
	}
	slotOf := map[string]int{}
	for _, p := range g.Players() {
		slotOf[p.ID] = p.Slot
	}
	lowest := ""
	for _, c := range crew {
		if lowest == "" || slotOf[c] < slotOf[lowest] {
			lowest = c
		}
	}
	if a := byID[AwardSharpestEye]; a.Player != lowest || a.Value != 1 {
		t.Fatalf("sharpest eye %+v", a)
	}
	if a := byID[AwardMostSuspected]; a.Player != crew[0] || a.Value != 1 {
		t.Fatalf("most suspected %+v", a)
	}
	// the only impostor died: still the bluffer, with 4 votes
	if a := byID[AwardMasterBluffer]; a.Player != imp || a.Value != 4 {
		t.Fatalf("bluffer %+v", a)
	}
	if a, ok := byID[AwardSurvivor]; !ok || a.Player == crew[0] || a.Value != 1 {
		t.Fatalf("survivor %+v", a)
	}
}

// Infection: an ejected crew member is infected; those votes were on crew.
func TestAwardsInfectionGame(t *testing.T) {
	g := newGame(t, ModeInfection, 5, 8, func(s *Settings) { s.Impostors = 1 })
	toPhase(t, g, PhaseVoting)
	imp := ids(g, RoleImpostor, true)[0]
	crew := ids(g, RoleCrew, true)
	now := g.Deadline().Add(-sec(10))
	for _, id := range aliveIDs(g) {
		target := crew[0]
		if id == crew[0] {
			target = SkipTarget
		}
		if err := g.Vote(id, target, now); err != nil {
			t.Fatal(err)
		}
	}
	mustPhase(t, g, PhaseResult)
	g.ForceEnd(now.Add(sec(1)))
	end := view(g, "").End
	for _, a := range end.Awards {
		switch a.ID {
		case AwardSharpestEye:
			t.Fatalf("no vote hit an impostor: %+v", a)
		case AwardMostSuspected:
			t.Fatalf("the voted player is infected, not crew: %+v", a)
		case AwardMasterBluffer:
			// both impostors are alive with 0 votes as impostors: lower slot
			want := imp
			if slot(g, crew[0]) < slot(g, imp) {
				want = crew[0]
			}
			if a.Player != want || a.Value != 0 {
				t.Fatalf("bluffer %+v want %s", a, want)
			}
		case AwardSurvivor:
			if a.Player == crew[0] || a.Player == imp || a.Value != 1 {
				t.Fatalf("survivor %+v", a)
			}
		}
	}
	if len(end.Awards) != 2 {
		t.Fatalf("awards %+v", end.Awards)
	}
}

// Twins: the twin is crew and eligible for crew awards; awards present.
func TestAwardsTwinsGame(t *testing.T) {
	g := newGame(t, ModeTwins, 6, 3, func(s *Settings) { s.Impostors = 1 })
	twin := g.Twin()
	if twin == "" {
		t.Fatal("no twin")
	}
	toPhase(t, g, PhaseVoting)
	imp := ids(g, RoleImpostor, true)[0]
	now := g.Deadline().Add(-sec(10))
	// everyone suspects the twin (a crew member with a different prompt); twin votes the impostor
	for _, id := range aliveIDs(g) {
		target := twin
		if id == twin {
			target = imp
		}
		if err := g.Vote(id, target, now); err != nil {
			t.Fatal(err)
		}
	}
	mustPhase(t, g, PhaseResult)
	g.ForceEnd(now.Add(sec(1)))
	got := view(g, imp).End.Awards
	want := map[string]Award{
		AwardSharpestEye:   {AwardSharpestEye, twin, 1},
		AwardMostSuspected: {AwardMostSuspected, twin, 5},
		AwardMasterBluffer: {AwardMasterBluffer, imp, 1},
	}
	for _, a := range got {
		if w, ok := want[a.ID]; ok && a != w {
			t.Fatalf("%s = %+v want %+v", a.ID, a, w)
		}
		if a.ID == AwardSurvivor && (a.Player == twin || a.Player == imp || a.Value != 1) {
			t.Fatalf("survivor %+v", a)
		}
	}
}

func slot(g *Game, id string) int {
	for _, p := range g.Players() {
		if p.ID == id {
			return p.Slot
		}
	}
	return -1
}
