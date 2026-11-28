package game

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"inkalibi/internal/prompts"
)

var t0 = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

func sec(n int) time.Duration { return time.Duration(n) * time.Second }

func newRng(seed uint64) *rand.Rand { return rand.New(rand.NewPCG(seed, 77)) }

var testPrompts = []string{"ninja eating a giant pizza", "cat wearing a crown", "sleepy owl", "melting ice cream", "burger tower", "robot dancing", "dragon reading"}

var testPairs = [][2]string{{"hot soup", "cold soup"}, {"big cat", "small cat"}, {"red car", "blue car"}, {"old man", "young man"}}

func testDeck(t *testing.T, twins bool, seed uint64) *prompts.Deck {
	t.Helper()
	var lib prompts.Library
	d, err := lib.NewDeck("en", nil, testPrompts, true, twins, testPairs, "Custom", newRng(seed+1000))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func mkPlayers(n int) []Player {
	ps := make([]Player, n)
	for i := range ps {
		ps[i] = Player{ID: fmt.Sprintf("p%d", i), Name: fmt.Sprintf("Player %d", i), Slot: i}
	}
	return ps
}

// engineTimers pins the phase durations the engine tests were written against
// (reveal 5, draw 60, vote 30, night 15, result 6, turn 5 s), so changing the
// product defaults in DefaultSettings does not ripple through every timing test.
func engineTimers(s *Settings) {
	s.RevealSec, s.DrawSec, s.VoteSec, s.NightSec, s.ResultSec, s.TurnSec = 5, 60, 30, 15, 6, 5
}

func newGame(t *testing.T, mode string, n int, seed uint64, mut func(*Settings)) *Game {
	t.Helper()
	s := DefaultSettings("en")
	engineTimers(&s)
	s.Mode = mode
	if mut != nil {
		mut(&s)
	}
	g, err := New(s, mkPlayers(n), testDeck(t, mode == ModeTwins, seed), newRng(seed), t0)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func ids(g *Game, role Role, alive bool) []string {
	var out []string
	for _, p := range g.Players() {
		if p.Role == role && (!alive || p.Alive) {
			out = append(out, p.ID)
		}
	}
	return out
}

func aliveIDs(g *Game) []string {
	var out []string
	for _, p := range g.Players() {
		if p.Alive {
			out = append(out, p.ID)
		}
	}
	return out
}

// step fires exactly the next deadline.
func step(t *testing.T, g *Game) time.Time {
	t.Helper()
	d := g.Deadline()
	if d.IsZero() {
		t.Fatal("no deadline")
	}
	if !g.Advance(d) {
		t.Fatal("Advance at deadline changed nothing")
	}
	return d
}

func toPhase(t *testing.T, g *Game, ph Phase) time.Time {
	t.Helper()
	var at time.Time
	for i := 0; g.Phase() != ph; i++ {
		if i > 200 || g.Phase() == PhaseGameOver {
			t.Fatalf("never reached %s (at %s)", ph, g.Phase())
		}
		at = step(t, g)
	}
	return at
}

func mustPhase(t *testing.T, g *Game, ph Phase) {
	t.Helper()
	if g.Phase() != ph {
		t.Fatalf("phase = %s, want %s", g.Phase(), ph)
	}
}

func view(g *Game, viewer string) RoomView {
	v := RoomView{}
	for _, p := range g.Players() {
		v.Players = append(v.Players, PlayerView{ID: p.ID, Name: p.Name, Slot: p.Slot, Connected: p.Connected})
	}
	v.Players = append(v.Players, PlayerView{ID: "spec", Name: "Spectator", Slot: 29, Connected: true, Spectator: true})
	v.Me.ID = viewer
	g.Fill(&v, viewer)
	return v
}

func pv(v RoomView, id string) PlayerView {
	for _, p := range v.Players {
		if p.ID == id {
			return p
		}
	}
	panic("no player " + id)
}

// ---------------------------------------------------------------------------

func TestNewErrors(t *testing.T) {
	d := testDeck(t, false, 1)
	if _, err := New(DefaultSettings("en"), mkPlayers(2), d, newRng(1), t0); !errors.Is(err, ErrNotEnoughPlayers) {
		t.Fatalf("2 players: %v", err)
	}
	dup := append(mkPlayers(3), Player{ID: "p0"})
	if _, err := New(DefaultSettings("en"), dup, d, newRng(1), t0); !errors.Is(err, ErrBadPlayers) {
		t.Fatalf("dup: %v", err)
	}
	if _, err := New(DefaultSettings("en"), mkPlayers(3), nil, newRng(1), t0); !errors.Is(err, ErrNoDeck) {
		t.Fatalf("nil deck: %v", err)
	}
	bad := DefaultSettings("en")
	bad.Mode = "chaos"
	if _, err := New(bad, mkPlayers(3), d, newRng(1), t0); !errors.Is(err, ErrBadSettings) {
		t.Fatalf("bad mode: %v", err)
	}
}

func TestRoleCounts(t *testing.T) {
	tests := []struct{ n, want, eff int }{
		{3, 3, 1}, {4, 3, 1}, {5, 1, 1}, {5, 3, 2}, {6, 3, 2}, {7, 3, 3}, {7, 2, 2}, {30, 3, 3}, {3, 0, 1},
	}
	for _, tt := range tests {
		firsts := map[string]bool{}
		for seed := uint64(0); seed < 20; seed++ {
			g := newGame(t, ModeClassic, tt.n, seed, func(s *Settings) { s.Impostors = tt.want })
			imps := ids(g, RoleImpostor, true)
			if len(imps) != tt.eff || g.Impostors() != tt.eff {
				t.Fatalf("n=%d want=%d: %d impostors, want %d", tt.n, tt.want, len(imps), tt.eff)
			}
			if len(ids(g, RoleCrew, true)) != tt.n-tt.eff {
				t.Fatal("crew count")
			}
			firsts[imps[0]] = true
			mustPhase(t, g, PhaseReveal)
			if g.Round() != 1 || !g.StartedAt().Equal(t0) {
				t.Fatal("round/start")
			}
		}
		if len(firsts) < 2 {
			t.Errorf("n=%d: role assignment not random: %v", tt.n, firsts)
		}
	}
}

func TestPhaseSequenceClassic(t *testing.T) {
	g := newGame(t, ModeClassic, 5, 3, nil)
	if !g.RoundStart().IsZero() {
		t.Fatal("RoundStart before drawing")
	}
	if g.Advance(t0.Add(sec(4))) {
		t.Fatal("advance before deadline changed state")
	}
	type ph struct {
		phase Phase
		dur   int
		round int
	}
	seq := []ph{
		{PhaseReveal, 5, 1}, {PhaseDrawing, 60, 1}, {PhaseVoting, 30, 1}, {PhaseResult, 6, 1},
		{PhaseNight, 15, 1}, {PhaseResult, 6, 1}, {PhaseReveal, 5, 2}, {PhaseDrawing, 60, 2},
	}
	at := t0
	for i, s := range seq {
		mustPhase(t, g, s.phase)
		if g.Round() != s.round {
			t.Fatalf("step %d: round %d", i, g.Round())
		}
		if want := at.Add(sec(s.dur)); !g.Deadline().Equal(want) {
			t.Fatalf("step %d (%s): deadline %v, want %v", i, s.phase, g.Deadline(), want)
		}
		v := view(g, "p0")
		if v.Deadline != g.Deadline().UnixMilli() || v.Phase != s.phase || v.Round != s.round {
			t.Fatalf("step %d: view %+v", i, v)
		}
		if s.phase == PhaseDrawing && !g.RoundStart().Equal(at) {
			t.Fatalf("RoundStart = %v, want %v", g.RoundStart(), at)
		}
		if s.phase == PhaseResult {
			if v.Result == nil || v.Result.Target != "" || v.Result.ImpostorsLeft != 1 {
				t.Fatalf("empty result expected: %+v", v.Result)
			}
		}
		at = step(t, g)
	}
	if g.Pick().Prompt == "" || g.Pick().Category != "Custom" {
		t.Fatalf("pick %+v", g.Pick())
	}
}

func TestEarlyEndVoting(t *testing.T) {
	g := newGame(t, ModeClassic, 5, 4, nil)
	toPhase(t, g, PhaseVoting)
	start := g.Deadline().Add(-sec(30))
	now := start.Add(sec(2))
	crew := ids(g, RoleCrew, true)
	imp := ids(g, RoleImpostor, true)[0]
	g.SetConnected(crew[3], false, now)
	for i, id := range []string{crew[0], crew[1], crew[2]} {
		if err := g.Vote(id, imp, now); err != nil {
			t.Fatal(i, err)
		}
	}
	// change vote: crew[0] skips, then back to imp
	if err := g.Vote(crew[0], SkipTarget, now); err != nil {
		t.Fatal(err)
	}
	v := view(g, crew[0])
	if v.Me.Vote != SkipTarget || v.Votes == nil || v.Votes.Cast != 3 || v.Votes.Eligible != 4 {
		t.Fatalf("votes view %+v me %+v", v.Votes, v.Me)
	}
	if b := pv(v, crew[1]).Voted; b == nil || !*b {
		t.Fatal("voted flag")
	}
	if b := pv(v, imp).Voted; b == nil || *b {
		t.Fatal("imp voted flag")
	}
	if pv(v, "spec").Voted != nil {
		t.Fatal("spectator voted flag")
	}
	if err := g.Vote(crew[0], imp, now); err != nil {
		t.Fatal(err)
	}
	mustPhase(t, g, PhaseVoting)
	end := now.Add(sec(1))
	if err := g.Vote(imp, crew[0], end); err != nil {
		t.Fatal(err)
	}
	mustPhase(t, g, PhaseResult)
	if !g.Deadline().Equal(end.Add(sec(6))) {
		t.Fatal("result deadline should start at early end")
	}
	// one impostor ejected -> crew wins after result
	v = view(g, crew[0])
	if v.Result.Target != imp || v.Result.Role != RoleImpostor || v.Result.ImpostorsLeft != 0 || v.Result.Tie {
		t.Fatalf("result %+v", v.Result)
	}
	if pv(v, imp).Role != RoleImpostor || pv(v, imp).Alive {
		t.Fatal("ejected impostor should be dead and revealed")
	}
	step(t, g)
	mustPhase(t, g, PhaseGameOver)
	if g.Winner() != WinnerCrew || g.Reason() != ReasonCaught {
		t.Fatalf("winner %s %s", g.Winner(), g.Reason())
	}
	v = view(g, crew[0])
	if v.Result == nil || v.Result.Target != imp || v.End == nil || v.Deadline != 0 {
		t.Fatal("result must be kept into gameover")
	}
}

func TestVoteTieRules(t *testing.T) {
	// 7 players, 1 impostor: voters v0..v6 alias the Players order.
	type vote struct{ by, target int } // target -1 = skip
	tests := []struct {
		name   string
		votes  []vote
		target int // -1 nobody
		tie    bool
	}{
		{"clear winner", []vote{{0, 1}, {2, 1}, {3, 4}}, 1, false},
		{"tie between players", []vote{{0, 1}, {2, 1}, {3, 4}, {5, 4}}, -1, true},
		{"skip in tie", []vote{{0, 1}, {2, -1}}, -1, true},
		{"skip strictly highest", []vote{{0, -1}, {2, -1}, {3, 4}}, -1, false},
		{"player beats skip", []vote{{0, -1}, {2, 4}, {3, 4}}, 4, false},
		{"no votes", nil, -1, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := newGame(t, ModeClassic, 7, 5, func(s *Settings) { s.Impostors = 1 })
			toPhase(t, g, PhaseVoting)
			ps := g.Players()
			now := g.Deadline().Add(-sec(10))
			for _, v := range tt.votes {
				target := SkipTarget
				if v.target >= 0 {
					target = ps[v.target].ID
				}
				if err := g.Vote(ps[v.by].ID, target, now); err != nil {
					t.Fatal(err)
				}
			}
			step(t, g)
			mustPhase(t, g, PhaseResult)
			r := view(g, "").Result
			want := ""
			if tt.target >= 0 {
				want = ps[tt.target].ID
			}
			if r.Target != want || r.Tie != tt.tie || r.Kind != "vote" {
				t.Fatalf("result %+v, want target %q tie %v", r, want, tt.tie)
			}
			total := 0
			for _, e := range r.Tally {
				total += e.Count
			}
			if total != len(tt.votes) {
				t.Fatalf("tally %+v", r.Tally)
			}
			if want != "" && g.IsAlive(want) {
				t.Fatal("ejected player still alive")
			}
		})
	}
}

func TestVoteValidation(t *testing.T) {
	g := newGame(t, ModeClassic, 5, 6, nil)
	if err := g.Vote("p0", "p1", t0); !errors.Is(err, ErrBadPhase) {
		t.Fatalf("reveal vote: %v", err)
	}
	toPhase(t, g, PhaseVoting)
	now := g.Deadline().Add(-sec(5))
	g.Eliminate("p4", now)
	cases := []struct {
		by, target string
		err        error
	}{
		{"p0", "p0", ErrBadTarget},
		{"p0", "p4", ErrBadTarget},
		{"p0", "nobody", ErrBadTarget},
		{"p4", "p1", ErrNotAllowed},
		{"spec", "p1", ErrNotAllowed},
		{"p0", "p1", nil},
		{"p0", SkipTarget, nil},
	}
	for _, c := range cases {
		if err := g.Vote(c.by, c.target, now); !errors.Is(err, c.err) {
			t.Errorf("Vote(%s,%s) = %v, want %v", c.by, c.target, err, c.err)
		}
	}
	if err := g.Vote("p1", "p0", g.Deadline()); !errors.Is(err, ErrBadPhase) {
		t.Errorf("vote at deadline: %v", err)
	}
	if err := g.NightPick("p0", "p1", now); !errors.Is(err, ErrBadPhase) {
		t.Errorf("night pick while voting: %v", err)
	}
}

func TestNightPickValidationAndEarlyEnd(t *testing.T) {
	g := newGame(t, ModeClassic, 7, 7, func(s *Settings) { s.Impostors = 2 })
	toPhase(t, g, PhaseNight)
	imps := ids(g, RoleImpostor, true)
	crew := ids(g, RoleCrew, true)
	now := g.Deadline().Add(-sec(10))
	cases := []struct {
		by, target string
		err        error
	}{
		{crew[0], crew[1], ErrNotAllowed},
		{imps[0], imps[1], ErrBadTarget},
		{imps[0], imps[0], ErrBadTarget},
		{imps[0], "x", ErrBadTarget},
		{imps[0], SkipTarget, ErrBadTarget},
		{imps[0], crew[0], nil},
		{imps[0], crew[1], nil}, // change
	}
	for _, c := range cases {
		if err := g.NightPick(c.by, c.target, now); !errors.Is(err, c.err) {
			t.Errorf("NightPick(%s,%s) = %v, want %v", c.by, c.target, err, c.err)
		}
	}
	if err := g.Vote(imps[0], crew[0], now); !errors.Is(err, ErrBadPhase) {
		t.Errorf("vote at night: %v", err)
	}
	// night view only for impostors / observer
	if v := view(g, imps[1]); v.Night == nil || len(v.Night.Picks) != 1 || v.Night.Picks[0] != (NightPickView{imps[0], crew[1]}) {
		t.Fatalf("impostor night view %+v", v.Night)
	}
	if v := view(g, imps[0]); v.Me.NightPick != crew[1] {
		t.Fatal("me.nightPick")
	}
	if view(g, crew[0]).Night != nil || view(g, "spec").Night != nil {
		t.Fatal("crew must not see night picks")
	}
	if view(g, "").Night == nil {
		t.Fatal("observer sees night picks")
	}
	// second impostor disconnected -> early end with all connected impostors picked
	g.SetConnected(imps[1], false, now)
	mustPhase(t, g, PhaseResult)
	r := view(g, crew[0]).Result
	if r.Kind != "night" || r.Target != crew[1] || r.Role != RoleCrew || r.ImpostorsLeft != 2 {
		t.Fatalf("night result %+v", r)
	}
	if g.IsAlive(crew[1]) {
		t.Fatal("victim alive")
	}
	if pv(view(g, crew[0]), crew[1]).Role != RoleCrew {
		t.Fatal("night victim role visible")
	}
}

func TestNightTieRandom(t *testing.T) {
	seen := map[int]bool{}
	for seed := uint64(0); seed < 40; seed++ {
		g := newGame(t, ModeClassic, 7, seed, func(s *Settings) { s.Impostors = 2 })
		toPhase(t, g, PhaseNight)
		imps := ids(g, RoleImpostor, true)
		crew := ids(g, RoleCrew, true)
		now := g.Deadline().Add(-sec(10))
		_ = g.NightPick(imps[0], crew[0], now)
		_ = g.NightPick(imps[1], crew[1], now)
		mustPhase(t, g, PhaseResult)
		switch view(g, "").Result.Target {
		case crew[0]:
			seen[0] = true
		case crew[1]:
			seen[1] = true
		default:
			t.Fatal("tie target must be one of the tied")
		}
	}
	if !seen[0] || !seen[1] {
		t.Fatalf("night tie not random: %v", seen)
	}
	// no picks -> nobody
	g := newGame(t, ModeClassic, 5, 1, nil)
	toPhase(t, g, PhaseNight)
	step(t, g)
	if r := view(g, "").Result; r.Kind != "night" || r.Target != "" {
		t.Fatalf("no picks: %+v", r)
	}
}

func TestInfection(t *testing.T) {
	g := newGame(t, ModeInfection, 7, 8, func(s *Settings) { s.Impostors = 1; s.RevealOnEject = false })
	toPhase(t, g, PhaseVoting)
	imp := ids(g, RoleImpostor, true)[0]
	crew := ids(g, RoleCrew, true)
	now := g.Deadline().Add(-sec(20))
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
	r := view(g, crew[1]).Result
	if r.Target != crew[0] || !r.Infected || r.Role != "" || r.ImpostorsLeft != 2 {
		t.Fatalf("infection vote result %+v", r)
	}
	if role, _ := g.RoleOf(crew[0]); role != RoleImpostor || !g.IsAlive(crew[0]) {
		t.Fatal("ejected crew should be an alive impostor")
	}
	// infected sees fellow impostor; original impostor sees infected
	if pv(view(g, crew[0]), imp).Role != RoleImpostor || pv(view(g, imp), crew[0]).Role != RoleImpostor {
		t.Fatal("fellow impostor visibility")
	}
	if pv(view(g, crew[1]), imp).Role != "" {
		t.Fatal("crew must not see the original impostor")
	}
	if v := view(g, crew[0]); v.Me.Role != RoleImpostor || v.Me.Hint == "" || v.Me.Prompt != "" {
		t.Fatalf("infected me %+v", v.Me)
	}
	step(t, g) // -> night
	mustPhase(t, g, PhaseNight)
	now = g.Deadline().Add(-sec(5))
	_ = g.NightPick(imp, crew[1], now)
	_ = g.NightPick(crew[0], crew[1], now)
	mustPhase(t, g, PhaseResult)
	r = view(g, crew[2]).Result
	if r.Target != crew[1] || !r.Infected || r.Role != RoleCrew || r.ImpostorsLeft != 3 {
		t.Fatalf("infection night result %+v", r)
	}
	// 3 impostors vs 4 crew -> game continues; next ejection infects a 4th
	step(t, g)
	mustPhase(t, g, PhaseReveal)
	toPhase(t, g, PhaseVoting)
	now = g.Deadline().Add(-sec(20))
	for _, id := range aliveIDs(g) {
		target := crew[2]
		if id == crew[2] {
			target = SkipTarget
		}
		if err := g.Vote(id, target, now); err != nil {
			t.Fatal(err)
		}
	}
	mustPhase(t, g, PhaseResult)
	step(t, g)
	mustPhase(t, g, PhaseGameOver)
	if g.Winner() != WinnerImpostors || g.Reason() != ReasonMajority {
		t.Fatalf("%s %s", g.Winner(), g.Reason())
	}
	end := view(g, crew[3]).End
	infected := 0
	for _, er := range end.Roles {
		if er.Infected {
			infected++
			if er.Role != RoleImpostor {
				t.Fatal("infected role")
			}
		}
	}
	if infected != 3 {
		t.Fatalf("infected count %d", infected)
	}
	ps := g.Players()
	for _, p := range ps {
		if (p.ID == crew[0] || p.ID == crew[1] || p.ID == crew[2]) != p.Infected {
			t.Fatal("Players().Infected")
		}
	}
}

func TestInfectionEjectedImpostorDies(t *testing.T) {
	g := newGame(t, ModeInfection, 7, 9, func(s *Settings) { s.Impostors = 2 })
	toPhase(t, g, PhaseVoting)
	imps := ids(g, RoleImpostor, true)
	now := g.Deadline().Add(-sec(20))
	for _, id := range aliveIDs(g) {
		target := imps[0]
		if id == imps[0] {
			target = imps[1]
		}
		_ = g.Vote(id, target, now)
	}
	mustPhase(t, g, PhaseResult)
	r := view(g, "").Result
	if r.Target != imps[0] || r.Infected || r.Role != RoleImpostor || g.IsAlive(imps[0]) || r.ImpostorsLeft != 1 {
		t.Fatalf("result %+v", r)
	}
}

func TestTwins(t *testing.T) {
	twinCount := map[string]int{}
	for seed := uint64(0); seed < 10; seed++ {
		g := newGame(t, ModeTwins, 6, seed, func(s *Settings) { s.Impostors = 1 })
		pick := g.Pick()
		if pick.TwinPrompt == "" {
			t.Fatal("twins deck must yield pairs")
		}
		twin := g.Twin()
		if role, _ := g.RoleOf(twin); role != RoleCrew {
			t.Fatalf("twin %q must be crew", twin)
		}
		twinCount[twin]++
		imp := ids(g, RoleImpostor, true)[0]
		for _, id := range ids(g, RoleCrew, true) {
			v := view(g, id)
			want := pick.Prompt
			if id == twin {
				want = pick.TwinPrompt
			}
			if v.Me.Prompt != want || v.Me.Hint != "" || v.Me.Role != RoleCrew {
				t.Fatalf("crew %s me %+v", id, v.Me)
			}
		}
		vi := view(g, imp)
		if vi.Me.Prompt != "" || vi.Me.Hint != prompts.Mask(pick.Prompt, "letters") || vi.Me.Category != "Custom" {
			t.Fatalf("impostor me %+v", vi.Me)
		}
		vo := view(g, "")
		if !vo.Me.Observer || vo.Me.Prompt != pick.Prompt || vo.Me.Hint == "" || vo.Me.CanDraw {
			t.Fatalf("observer me %+v", vo.Me)
		}
		g.ForceEnd(t0.Add(sec(1)))
		end := view(g, imp).End
		if len(end.Rounds) != 1 || end.Rounds[0].TwinPrompt != pick.TwinPrompt || end.Rounds[0].Prompt != pick.Prompt {
			t.Fatalf("end rounds %+v", end.Rounds)
		}
		for _, er := range end.Roles {
			if er.Twin != (er.ID == twin) {
				t.Fatalf("end twin flag %+v", er)
			}
		}
	}
	if len(twinCount) < 2 {
		t.Fatalf("twin choice not random: %v", twinCount)
	}
	// new twin + new pair each round
	g := newGame(t, ModeTwins, 6, 3, func(s *Settings) { s.Impostors = 1 })
	p1 := g.Pick()
	toPhase(t, g, PhaseNight)
	toPhase(t, g, PhaseReveal)
	if g.Round() != 2 || g.Pick() == p1 || g.Twin() == "" {
		t.Fatal("round 2 twin")
	}
}

func TestWinRoundLimitAndCatchUp(t *testing.T) {
	g := newGame(t, ModeClassic, 5, 10, func(s *Settings) { s.MaxRounds = 3 })
	if !g.Advance(t0.Add(time.Hour)) {
		t.Fatal("catch-up changed nothing")
	}
	mustPhase(t, g, PhaseGameOver)
	per := 5 + 60 + 30 + 6 + 15 + 6
	if g.Round() != 3 || g.Winner() != WinnerImpostors || g.Reason() != ReasonRounds {
		t.Fatalf("round %d %s %s", g.Round(), g.Winner(), g.Reason())
	}
	if !g.EndedAt().Equal(t0.Add(sec(3 * per))) {
		t.Fatalf("ended at %v", g.EndedAt())
	}
	if !g.Deadline().IsZero() || g.Advance(t0.Add(2*time.Hour)) {
		t.Fatal("gameover has no deadline")
	}
	v := view(g, "p1")
	if v.Round != 3 || v.Result == nil || v.Result.Kind != "night" || len(v.End.Rounds) != 3 {
		t.Fatalf("gameover view %+v", v)
	}
	for _, p := range v.Players {
		if p.ID != "spec" && p.Role == "" {
			t.Fatal("all roles visible at gameover")
		}
	}
	if pv(v, "spec").Role != "" || pv(v, "spec").Alive {
		t.Fatal("spectator")
	}
	// partial catch-up: lands mid-phase
	g = newGame(t, ModeClassic, 5, 10, nil)
	g.Advance(t0.Add(sec(5 + 60 + 1)))
	mustPhase(t, g, PhaseVoting)
	if !g.Deadline().Equal(t0.Add(sec(5 + 60 + 30))) {
		t.Fatal("catch-up deadline")
	}
}

func TestImpostorsMajorityByNight(t *testing.T) {
	g := newGame(t, ModeClassic, 5, 11, func(s *Settings) { s.Impostors = 2 })
	toPhase(t, g, PhaseNight)
	imps := ids(g, RoleImpostor, true)
	crew := ids(g, RoleCrew, true)
	now := g.Deadline().Add(-sec(10))
	_ = g.NightPick(imps[0], crew[0], now)
	_ = g.NightPick(imps[1], crew[0], now)
	mustPhase(t, g, PhaseResult)
	step(t, g)
	mustPhase(t, g, PhaseGameOver)
	if g.Reason() != ReasonMajority {
		t.Fatal(g.Reason())
	}
}

func TestEliminate(t *testing.T) {
	// mid-vote: the only voter left un-voted leaves -> early end
	g := newGame(t, ModeClassic, 7, 12, func(s *Settings) { s.Impostors = 1 })
	toPhase(t, g, PhaseVoting)
	now := g.Deadline().Add(-sec(20))
	alive := aliveIDs(g)
	crew := ids(g, RoleCrew, true)
	last := crew[len(crew)-1]
	for _, id := range alive {
		if id == last {
			continue
		}
		target := SkipTarget
		if id == crew[0] {
			target = last // vote on the leaving player is dropped
		}
		if err := g.Vote(id, target, now); err != nil {
			t.Fatal(err)
		}
	}
	mustPhase(t, g, PhaseVoting)
	g.Eliminate(last, now)
	// crew[0]'s vote on the eliminated player was dropped: still waiting for it
	mustPhase(t, g, PhaseVoting)
	if v := view(g, crew[0]); v.Me.Vote != "" || v.Votes.Cast != len(alive)-2 || v.Votes.Eligible != len(alive)-1 {
		t.Fatalf("after eliminate: me %+v votes %+v", v.Me, v.Votes)
	}
	if err := g.Vote(crew[0], SkipTarget, now); err != nil {
		t.Fatal(err)
	}
	mustPhase(t, g, PhaseResult)
	r := view(g, "").Result
	if len(r.Tally) != 1 || r.Tally[0] != (TallyEntry{SkipTarget, len(alive) - 1}) {
		t.Fatalf("tally %+v", r.Tally)
	}
	if pv(view(g, crew[0]), last).Role != "" {
		t.Fatal("left player's role must stay hidden")
	}

	// eliminating the last impostor ends the game immediately
	g = newGame(t, ModeClassic, 5, 13, nil)
	g.Eliminate(ids(g, RoleImpostor, true)[0], t0.Add(sec(1)))
	mustPhase(t, g, PhaseGameOver)
	if g.Winner() != WinnerCrew || !g.EndedAt().Equal(t0.Add(sec(1))) {
		t.Fatal("eliminate win")
	}
	// crew leaving can give impostors majority
	g = newGame(t, ModeClassic, 4, 13, nil)
	crew = ids(g, RoleCrew, true)
	g.Eliminate(crew[0], t0)
	mustPhase(t, g, PhaseReveal)
	g.Eliminate(crew[1], t0)
	mustPhase(t, g, PhaseGameOver)
	if g.Reason() != ReasonMajority {
		t.Fatal(g.Reason())
	}
	g.Eliminate(crew[2], t0) // no-op after gameover
	if !g.IsAlive(crew[2]) {
		t.Fatal("eliminate after gameover")
	}

	// mid-night: the only un-picked impostor leaves
	g = newGame(t, ModeClassic, 9, 14, func(s *Settings) { s.Impostors = 2 })
	toPhase(t, g, PhaseNight)
	imps := ids(g, RoleImpostor, true)
	crew = ids(g, RoleCrew, true)
	now = g.Deadline().Add(-sec(5))
	_ = g.NightPick(imps[0], crew[0], now)
	g.Eliminate(imps[1], now)
	mustPhase(t, g, PhaseResult)
	if view(g, "").Result.Target != crew[0] {
		t.Fatal("night after eliminate")
	}
}

func TestOneCanvas(t *testing.T) {
	g := newGame(t, ModeOneCanvas, 4, 15, func(s *Settings) { s.TurnSec = 5; s.Laps = 2 })
	if g.Canvas("p2") != SharedCanvas || g.Canvas("zz") != -1 {
		t.Fatal("canvas")
	}
	start := toPhase(t, g, PhaseDrawing)
	v := view(g, "")
	if v.Turn == nil || v.Turn.Total != 8 || v.Turn.Index != 0 {
		t.Fatalf("turn %+v", v.Turn)
	}
	if v.Deadline != start.Add(sec(40)).UnixMilli() {
		t.Fatal("phase deadline = turnSec*laps*alive")
	}
	order := []string{}
	for i := 0; i < 4; i++ {
		tv := view(g, "").Turn
		if tv.Index != i || tv.Deadline != start.Add(sec(5*(i+1))).UnixMilli() || !g.Deadline().Equal(start.Add(sec(5*(i+1)))) {
			t.Fatalf("turn %d: %+v", i, tv)
		}
		order = append(order, tv.ID)
		now := start.Add(sec(5*i + 1))
		for _, id := range aliveIDs(g) {
			if g.CanDraw(id, now) != (id == tv.ID) {
				t.Fatalf("CanDraw(%s) during turn of %s", id, tv.ID)
			}
			if view(g, id).Me.CanDraw != (id == tv.ID) {
				t.Fatal("me.canDraw")
			}
		}
		step(t, g)
	}
	seen := map[string]bool{}
	for _, id := range order {
		seen[id] = true
	}
	if len(seen) != 4 {
		t.Fatalf("each alive player draws once per lap: %v", order)
	}
	// lap 2 repeats the same order; eliminate the current drawer -> immediate skip
	tv := view(g, "").Turn
	if tv.ID != order[0] || tv.Index != 4 {
		t.Fatalf("lap 2 turn %+v", tv)
	}
	now := start.Add(sec(22))
	victim := tv.ID
	if role, _ := g.RoleOf(victim); role == RoleImpostor {
		// keep the game going: disconnect instead (also skips)
		g.SetConnected(victim, false, now)
	} else {
		g.Eliminate(victim, now)
	}
	mustPhase(t, g, PhaseDrawing)
	tv = view(g, "").Turn
	if tv.ID != order[1] || tv.Index != 5 || tv.Deadline != now.Add(sec(5)).UnixMilli() {
		t.Fatalf("after skip %+v", tv)
	}
	if g.CanDraw(victim, now) {
		t.Fatal("skipped drawer can draw")
	}
	step(t, g)
	step(t, g)
	// index 7 is order[3]; ends at now+15 -> voting
	tv = view(g, "").Turn
	if tv.Index != 7 || tv.ID != order[3] {
		t.Fatalf("last turn %+v", tv)
	}
	end := step(t, g)
	mustPhase(t, g, PhaseVoting)
	if !end.Equal(now.Add(sec(15))) || view(g, "").Turn != nil {
		t.Fatal("drawing end")
	}
}

func TestOneCanvasSkipsDeadAtRoundStart(t *testing.T) {
	g := newGame(t, ModeOneCanvas, 7, 16, func(s *Settings) { s.Impostors = 1; s.Laps = 1 })
	toPhase(t, g, PhaseVoting)
	crew := ids(g, RoleCrew, true)
	now := g.Deadline().Add(-sec(20))
	for _, id := range aliveIDs(g) {
		target := crew[0]
		if id == crew[0] {
			target = crew[1]
		}
		_ = g.Vote(id, target, now)
	}
	toPhase(t, g, PhaseDrawing)
	v := view(g, "")
	if v.Turn.Total != 6 {
		t.Fatalf("total after death = %d", v.Turn.Total)
	}
	// all remaining drawers disconnect -> drawing ends immediately
	at := time.UnixMilli(v.Turn.Deadline).Add(-sec(2))
	for _, id := range aliveIDs(g) {
		g.SetConnected(id, false, at)
	}
	mustPhase(t, g, PhaseVoting)
	if !g.Deadline().Equal(at.Add(sec(30))) {
		t.Fatal("voting deadline after skip")
	}
	// nobody connected: voting does not end early
	if g.Advance(at.Add(sec(29))) {
		t.Fatal("no early end without connected voters")
	}
}

func TestCanDrawClassic(t *testing.T) {
	g := newGame(t, ModeClassic, 3, 17, nil)
	if g.CanDraw("p0", t0) || view(g, "p0").Me.CanDraw {
		t.Fatal("reveal")
	}
	start := toPhase(t, g, PhaseDrawing)
	if !g.CanDraw("p0", start) || !g.CanDraw("p1", start.Add(sec(59))) || g.CanDraw("p1", start.Add(sec(60))) {
		t.Fatal("drawing window")
	}
	if g.CanDraw("spec", start) || g.Canvas("p2") != 2 {
		t.Fatal("spectator/canvas")
	}
	if !view(g, "p0").Me.CanDraw || view(g, "").Me.CanDraw || view(g, "spec").Me.CanDraw {
		t.Fatal("me.canDraw")
	}
}

func TestSkipAndForceEnd(t *testing.T) {
	g := newGame(t, ModeClassic, 5, 18, nil)
	now := t0.Add(sec(1))
	want := []Phase{PhaseDrawing, PhaseVoting, PhaseResult, PhaseNight, PhaseResult, PhaseReveal}
	for i, ph := range want {
		g.Skip(now)
		mustPhase(t, g, ph)
		if ph == PhaseDrawing && !g.RoundStart().Equal(now) {
			t.Fatal("RoundStart after skip")
		}
		if i == 1 { // voting: cast a vote that Skip resolves
			imp := ids(g, RoleImpostor, true)[0]
			crew := ids(g, RoleCrew, true)
			_ = g.Vote(crew[0], crew[1], now)
			_ = g.Vote(imp, crew[1], now)
		}
		if i == 2 {
			if r := view(g, "").Result; r.Target == "" {
				t.Fatalf("skip should resolve current votes: %+v", r)
			}
		}
		now = now.Add(sec(1))
	}
	if g.Round() != 2 || !g.Deadline().Equal(now.Add(-sec(1)).Add(sec(5))) {
		t.Fatalf("round %d deadline %v", g.Round(), g.Deadline())
	}
	g.ForceEnd(now)
	mustPhase(t, g, PhaseGameOver)
	if g.Winner() != WinnerNone || g.Reason() != ReasonAdmin || !g.EndedAt().Equal(now) {
		t.Fatal("force end")
	}
	v := view(g, "p0")
	if v.End == nil || v.End.Winner != WinnerNone || v.End.Reason != ReasonAdmin || len(v.End.Rounds) != 2 {
		t.Fatalf("end %+v", v.End)
	}
	g.Skip(now) // no-op
	g.ForceEnd(now.Add(sec(10)))
	if !g.EndedAt().Equal(now) {
		t.Fatal("second ForceEnd changed endedAt")
	}
}

func TestFillVisibility(t *testing.T) {
	g := newGame(t, ModeClassic, 7, 19, func(s *Settings) { s.Impostors = 2; s.Hint = "category" })
	imps := ids(g, RoleImpostor, true)
	crew := ids(g, RoleCrew, true)

	vc := view(g, crew[0])
	if vc.Me.Role != RoleCrew || vc.Me.Prompt != g.Pick().Prompt || vc.Me.Category != "Custom" || vc.Me.Hint != "" {
		t.Fatalf("crew me %+v", vc.Me)
	}
	for _, p := range vc.Players {
		if (p.Role != "") != (p.ID == crew[0]) {
			t.Fatalf("crew sees role of %s", p.ID)
		}
		if p.ID != "spec" && !p.Alive {
			t.Fatal("alive")
		}
	}
	vi := view(g, imps[0])
	if vi.Me.Role != RoleImpostor || vi.Me.Prompt != "" || vi.Me.Hint != "" || vi.Me.Category != "Custom" {
		t.Fatalf("impostor me with category hint %+v", vi.Me)
	}
	for _, p := range vi.Players {
		want := Role("")
		if p.ID == imps[0] || p.ID == imps[1] {
			want = RoleImpostor
		}
		if p.ID == imps[0] {
			want = RoleImpostor
		}
		if p.Role != want {
			t.Fatalf("impostor view of %s: %q", p.ID, p.Role)
		}
	}
	vs := view(g, "spec")
	if vs.Me.Role != "" || vs.Me.Prompt != "" || vs.Me.Category != "" || vs.Me.CanDraw {
		t.Fatalf("spectator me %+v", vs.Me)
	}
	vo := view(g, "")
	for _, p := range vo.Players {
		if p.ID != "spec" && p.Role == "" {
			t.Fatal("observer sees all roles")
		}
	}
	if vo.Me.Hint != "" || vo.Me.Prompt == "" {
		t.Fatal("observer prompt; category hint is empty")
	}
	if vo.Votes != nil || vo.Result != nil || vo.Turn != nil || vo.Night != nil || vo.End != nil {
		t.Fatal("optional sections must be nil in reveal")
	}

	// revealOnEject=false hides an ejected player's role
	for _, reveal := range []bool{true, false} {
		g := newGame(t, ModeClassic, 7, 20, func(s *Settings) { s.Impostors = 1; s.RevealOnEject = reveal })
		toPhase(t, g, PhaseVoting)
		crew := ids(g, RoleCrew, true)
		now := g.Deadline().Add(-sec(5))
		for _, id := range aliveIDs(g) {
			target := crew[0]
			if id == crew[0] {
				target = SkipTarget
			}
			_ = g.Vote(id, target, now)
		}
		v := view(g, crew[1])
		gotRole := pv(v, crew[0]).Role
		if reveal != (gotRole == RoleCrew) || reveal != (v.Result.Role == RoleCrew) {
			t.Fatalf("revealOnEject=%v: player role %q result role %q", reveal, gotRole, v.Result.Role)
		}
		if pv(v, crew[0]).Alive {
			t.Fatal("ejected alive")
		}
		if v.Me.Vote != "" {
			t.Fatal("me.vote outside voting")
		}
	}
}

func TestLettersHint(t *testing.T) {
	g := newGame(t, ModeClassic, 3, 21, func(s *Settings) { s.Hint = "lengths" })
	imp := ids(g, RoleImpostor, true)[0]
	want := prompts.Mask(g.Pick().Prompt, "lengths")
	if got := view(g, imp).Me.Hint; got != want || strings.ContainsFunc(got, func(r rune) bool { return r != '_' && r != ' ' }) {
		t.Fatalf("hint %q want %q", got, want)
	}
}

func TestNormalize(t *testing.T) {
	d := DefaultSettings("ka")
	if d.Lang != "ka" || d.Mode != ModeClassic || d.Hint != "letters" || !d.RevealOnEject || d.RevealSec != 10 ||
		d.DrawSec != 65 || d.VoteSec != 35 || d.NightSec != 20 || d.ResultSec != 11 || d.TurnSec != 10 ||
		d.Laps != 2 || d.MaxRounds != 8 || d.Impostors != 1 || d.Categories == nil || d.Custom == nil {
		t.Fatalf("defaults %+v", d)
	}
	if DefaultSettings("fr").Lang != "en" {
		t.Fatal("default lang fallback")
	}
	if n, err := d.Normalize(); err != nil || n.Lang != "ka" || n.DrawSec != 65 || n.RevealSec != 10 || n.VoteSec != 35 ||
		n.NightSec != 20 || n.ResultSec != 11 || n.TurnSec != 10 {
		t.Fatal("defaults normalize unchanged")
	}

	low := Settings{Impostors: -1, RevealSec: 0, DrawSec: 1, VoteSec: 1, NightSec: 1, ResultSec: 1, TurnSec: 1, Laps: 0, MaxRounds: 0}
	n, err := low.Normalize()
	if err != nil {
		t.Fatal(err)
	}
	if n.Impostors != 1 || n.RevealSec != 3 || n.DrawSec != 20 || n.VoteSec != 10 || n.NightSec != 5 ||
		n.ResultSec != 3 || n.TurnSec != 3 || n.Laps != 1 || n.MaxRounds != 3 || n.Mode != ModeClassic ||
		n.Lang != "en" || n.Hint != "letters" || n.Categories == nil || n.Custom == nil {
		t.Fatalf("low %+v", n)
	}
	high := Settings{Mode: "twins", Lang: "ka", Hint: "lengths", Impostors: 9, RevealSec: 99, DrawSec: 999, VoteSec: 999, NightSec: 999, ResultSec: 99, TurnSec: 99, Laps: 9, MaxRounds: 99}
	n, _ = high.Normalize()
	if n.Impostors != 3 || n.RevealSec != 15 || n.DrawSec != 180 || n.VoteSec != 120 || n.NightSec != 60 ||
		n.ResultSec != 15 || n.TurnSec != 20 || n.Laps != 5 || n.MaxRounds != 15 || n.Mode != "twins" || n.Hint != "lengths" {
		t.Fatalf("high %+v", n)
	}
	for _, bad := range []Settings{{Mode: "x"}, {Lang: "fr"}, {Hint: "all"}} {
		if _, err := bad.Normalize(); !errors.Is(err, ErrBadSettings) {
			t.Errorf("%+v: %v", bad, err)
		}
	}

	many := make([]string, 0, 700)
	for i := range 700 {
		many = append(many, fmt.Sprintf("prompt%d", i))
	}
	s := DefaultSettings("en")
	s.Custom = append([]string{"  Cat  ", "cat", "", "   ", strings.Repeat("я", 81), strings.Repeat("я", 80), "a\x00b", "ბუ"}, many...)
	s.Categories = []string{" animals ", "animals", "", "food"}
	s.AITheme = "  " + strings.Repeat("ბ", 70) + " "
	n, _ = s.Normalize()
	if len(n.Custom) != 500 || n.Custom[0] != "Cat" || n.Custom[1] != strings.Repeat("я", 80) || n.Custom[2] != "ab" || n.Custom[3] != "ბუ" {
		t.Fatalf("custom %q (len %d)", n.Custom[:4], len(n.Custom))
	}
	if len(n.Categories) != 2 || n.Categories[0] != "animals" || n.Categories[1] != "food" {
		t.Fatalf("categories %q", n.Categories)
	}
	if n.AITheme != strings.Repeat("ბ", 60) {
		t.Fatalf("aiTheme %q", n.AITheme)
	}
	if len(s.Custom) != 708 {
		t.Fatal("Normalize must not mutate the input slice")
	}
}

// Custom prompts are single words: anything containing whitespace after
// trimming (a phrase) is dropped, never split or truncated.
func TestNormalizeCustomOneWord(t *testing.T) {
	s := DefaultSettings("en")
	s.Custom = []string{"  pizza  ", "giant pizza", "ninja eating a giant pizza", "tab\tword", "nb\u00a0sp", "ხაჭაპური", "აჭარული ხაჭაპური", "well-known", "line\nbreak", "Pizza"}
	n, err := s.Normalize()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"pizza", "ხაჭაპური", "well-known"}
	if len(n.Custom) != len(want) {
		t.Fatalf("custom %q, want %q", n.Custom, want)
	}
	for i := range want {
		if n.Custom[i] != want[i] {
			t.Fatalf("custom %q, want %q", n.Custom, want)
		}
	}
}

func TestDeterminism(t *testing.T) {
	run := func() string {
		g := newGame(t, ModeTwins, 8, 99, func(s *Settings) { s.Impostors = 2 })
		var b strings.Builder
		for g.Phase() != PhaseGameOver {
			if g.Phase() == PhaseNight {
				imps := ids(g, RoleImpostor, true)
				crew := ids(g, RoleCrew, true)
				for i, id := range imps {
					_ = g.NightPick(id, crew[i%len(crew)], g.Deadline().Add(-sec(1)))
				}
				continue
			}
			fmt.Fprintf(&b, "%s/%d/%s/%s;", g.Phase(), g.Round(), g.Pick().Prompt, g.Twin())
			step(t, g)
		}
		fmt.Fprintf(&b, "%s/%s", g.Winner(), g.Reason())
		return b.String()
	}
	if a, b := run(), run(); a != b {
		t.Fatalf("non-deterministic:\n%s\n%s", a, b)
	}
}

func TestEliminateLastVoterEndsVoting(t *testing.T) {
	g := newGame(t, ModeClassic, 7, 22, func(s *Settings) { s.Impostors = 1 })
	toPhase(t, g, PhaseVoting)
	now := g.Deadline().Add(-sec(20))
	crew := ids(g, RoleCrew, true)
	last := crew[0]
	for _, id := range aliveIDs(g) {
		if id != last {
			if err := g.Vote(id, SkipTarget, now); err != nil {
				t.Fatal(err)
			}
		}
	}
	mustPhase(t, g, PhaseVoting)
	g.Eliminate(last, now)
	mustPhase(t, g, PhaseResult)
	if !g.Deadline().Equal(now.Add(sec(6))) {
		t.Fatal("result should start at elimination time")
	}
	// disconnect of the last non-voter also ends voting early
	g = newGame(t, ModeClassic, 7, 22, func(s *Settings) { s.Impostors = 1 })
	toPhase(t, g, PhaseVoting)
	for _, id := range aliveIDs(g) {
		if id != last {
			_ = g.Vote(id, SkipTarget, now)
		}
	}
	g.SetConnected(last, false, now)
	mustPhase(t, g, PhaseResult)
	if !g.IsAlive(last) {
		t.Fatal("disconnected players stay alive")
	}
}
