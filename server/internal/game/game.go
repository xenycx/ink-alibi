// Package game is the pure Ink Alibi game state machine. It performs no I/O, starts no goroutines, never reads the clock
// and never uses global randomness: the caller (the room goroutine in
// internal/hub) injects `now` and a *rand.Rand. A Game is not safe for
// concurrent use.
//
// Contract API:
//
//	func DefaultSettings(lang string) Settings
//	func (s Settings) Normalize() (Settings, error)
//	func New(cfg Settings, players []Player, deck *prompts.Deck, rng *rand.Rand, now time.Time) (*Game, error)
//	func (g *Game) Advance(now time.Time) bool
//	func (g *Game) Deadline() time.Time
//	func (g *Game) Vote(pid, target string, now time.Time) error
//	func (g *Game) NightPick(pid, target string, now time.Time) error
//	func (g *Game) SetConnected(pid string, connected bool, now time.Time)
//	func (g *Game) Eliminate(pid string, now time.Time)
//	func (g *Game) CanDraw(pid string, now time.Time) bool
//	func (g *Game) Canvas(pid string) int
//	func (g *Game) Phase() Phase
//	func (g *Game) Round() int
//	func (g *Game) RoundStart() time.Time
//	func (g *Game) IsAlive(pid string) bool
//	func (g *Game) RoleOf(pid string) (Role, bool)
//	func (g *Game) Skip(now time.Time)
//	func (g *Game) ForceEnd(now time.Time)
//	func (g *Game) Fill(view *RoomView, viewer string)
//
// Extra read-only helpers for the hub (match records, admin views):
//
//	func (g *Game) Players() []PlayerState   // every game player, in New order
//	func (g *Game) Winner() string           // "" until gameover, then "crew" | "impostors" | "none"
//	func (g *Game) Reason() string           // "" until gameover, then the EndView reason
//	func (g *Game) StartedAt() time.Time     // now passed to New
//	func (g *Game) EndedAt() time.Time       // time gameover was reached (zero before)
//	func (g *Game) Settings() Settings       // normalized settings the game runs with
//	func (g *Game) Impostors() int           // effective impostor count at start
//	func (g *Game) Pick() prompts.Pick       // current round's prompt pick
//	func (g *Game) Twin() string             // current round's twin player id ("" if none)
//	func (g *Game) HasPlayer(pid string) bool // pid takes part in this game (not a spectator)
//
// Timing: transitions that fire because a deadline passed are executed at that
// deadline (not at `now`), so Advance after a long pause replays the whole
// chain of due phases deterministically. Early ends (all votes / picks in),
// Skip, Eliminate and SetConnected act at `now`.
package game

import (
	"errors"
	"math/rand/v2"
	"sort"
	"strings"
	"time"
	"unicode"

	"inkalibi/internal/prompts"
)

// Errors returned by the game API.
var (
	ErrBadPhase         = errors.New("game: bad phase")
	ErrBadTarget        = errors.New("game: bad target")
	ErrNotAllowed       = errors.New("game: not allowed")
	ErrNotEnoughPlayers = errors.New("game: not enough players")
	ErrBadPlayers       = errors.New("game: duplicate or empty player id")
	ErrNoDeck           = errors.New("game: nil deck or rng")
)

// MinPlayers is the minimum number of players to start a game.
const MinPlayers = 3

// SkipTarget is the vote target meaning "eject nobody".
const SkipTarget = "skip"

// Winners and reasons (EndView).
const (
	WinnerCrew      = "crew"
	WinnerImpostors = "impostors"
	WinnerNone      = "none"

	ReasonCaught   = "impostors_caught"
	ReasonMajority = "impostors_majority"
	ReasonRounds   = "round_limit"
	ReasonAdmin    = "admin_ended"
	ReasonGuessed  = "impostor_guessed" // a voted-out impostor guessed the crew's word
)

// Player is a participant handed to New by the hub.
type Player struct {
	ID   string
	Name string
	Slot int
}

// PlayerState is a read-only snapshot of a game player.
type PlayerState struct {
	ID        string
	Name      string
	Slot      int
	Role      Role
	Alive     bool
	Connected bool
	Infected  bool // infection mode: crew member turned impostor
	Twin      bool // was the twin in at least one round
}

type player struct {
	Player
	role      Role
	alive     bool
	connected bool
	infected  bool
	twinEver  bool
	revealed  bool // role public to everyone (ejected with revealOnEject, night victim, infected)
	diedRound int  // round in which the player died (0 = alive at the end)
	startRole Role // role dealt at the start (infection can change role)
	nights    int  // nights survived while crew (economy bounties)
}

type roundInfo struct {
	pick  prompts.Pick
	twin  string
	clue  string      // AI clue shown to impostors (hint "clue"); "" = letters
	vote  *ResultView // this round's results (recap)
	night *ResultView
	guess *GuessView
}

// Game is one match. Create with New.
type Game struct {
	cfg       Settings
	deck      *prompts.Deck
	rng       *rand.Rand
	players   []*player
	byID      map[string]*player
	impostors int

	phase     Phase
	round     int
	deadline  time.Time // end of the current phase (onecanvas drawing: see turn*)
	rounds    []roundInfo
	drawStart time.Time

	votes map[string]string // voter -> target id | "skip"
	picks map[string]string // impostor -> target id

	result *ResultView // last result (kept into gameover)

	// onecanvas drawing
	turnOrder    []string
	turnIdx      int
	turnTotal    int
	turnDeadline time.Time

	winner, reason     string
	startedAt, endedAt time.Time

	voteLog []voteRec // every counted vote on a player, whole match (awards)

	// last guess (Settings.LastGuess)
	pendingGuess string     // ejected impostor who still gets a guess after the result
	guess        *GuessView // current/last guess of this round; Judging while the AI judge runs
	awards       []Award    // computed once at gameover

	clues map[string]string // prompt -> AI clue (Settings.Hint == HintClue), set by the hub
}

// New starts a game: roles are assigned at random and round 1 begins in the
// reveal phase at now. cfg is normalized first (an invalid enum is returned as
// an error). Effective impostors = clamp(cfg.Impostors, 1, (n-1)/2).
func New(cfg Settings, players []Player, deck *prompts.Deck, rng *rand.Rand, now time.Time) (*Game, error) {
	cfg, err := cfg.Normalize()
	if err != nil {
		return nil, err
	}
	if len(players) < MinPlayers {
		return nil, ErrNotEnoughPlayers
	}
	if deck == nil || rng == nil {
		return nil, ErrNoDeck
	}
	g := &Game{
		cfg:       cfg,
		deck:      deck,
		rng:       rng,
		byID:      make(map[string]*player, len(players)),
		startedAt: now,
	}
	for _, p := range players {
		if p.ID == "" || g.byID[p.ID] != nil {
			return nil, ErrBadPlayers
		}
		ps := &player{Player: p, role: RoleCrew, alive: true, connected: true}
		g.players = append(g.players, ps)
		g.byID[p.ID] = ps
	}
	n := len(g.players)
	g.impostors = clamp(cfg.Impostors, 1, (n-1)/2)
	for i, idx := range rng.Perm(n) {
		if i >= g.impostors {
			break
		}
		g.players[idx].role = RoleImpostor
	}
	for _, p := range g.players {
		p.startRole = p.role
	}
	g.startRound(now)
	return g, nil
}

// ---- accessors -------------------------------------------------------------

func (g *Game) Phase() Phase              { return g.phase }
func (g *Game) Round() int                { return g.round }
func (g *Game) Settings() Settings        { return g.cfg }
func (g *Game) Impostors() int            { return g.impostors }
func (g *Game) Winner() string            { return g.winner }
func (g *Game) Reason() string            { return g.reason }
func (g *Game) StartedAt() time.Time      { return g.startedAt }
func (g *Game) EndedAt() time.Time        { return g.endedAt }
func (g *Game) HasPlayer(pid string) bool { return g.byID[pid] != nil }

// RoundStart is when the current round's drawing phase began. It is zero
// during the round's reveal phase (and therefore before the first drawing).
func (g *Game) RoundStart() time.Time { return g.drawStart }

// Pick returns the current round's prompt pick.
func (g *Game) Pick() prompts.Pick {
	if len(g.rounds) == 0 {
		return prompts.Pick{}
	}
	return g.rounds[len(g.rounds)-1].pick
}

// cur is the current round (nil before the first).
func (g *Game) cur() *roundInfo {
	if len(g.rounds) == 0 {
		return nil
	}
	return &g.rounds[len(g.rounds)-1]
}

// SetClues adds AI clues (prompt -> clue) for the "clue" hint level. A round
// keeps the hint it started with, except that a clue arriving during the
// current round's reveal still replaces the letters fallback.
func (g *Game) SetClues(m map[string]string) {
	if g.clues == nil {
		g.clues = make(map[string]string, len(m))
	}
	for k, v := range m {
		if k != "" && v != "" {
			g.clues[k] = v
		}
	}
	if cur := g.cur(); cur != nil && cur.clue == "" && g.phase == PhaseReveal {
		cur.clue = g.clues[cur.pick.Prompt]
	}
}

// HasClue reports whether prompt already has a clue.
func (g *Game) HasClue(prompt string) bool { return g.clues[prompt] != "" }

// RoundResult is one played round (match recap).
type RoundResult struct {
	Round int
	Pick  prompts.Pick
	Twin  string      // twin player id ("" if none)
	Vote  *ResultView // nil if the round ended before its vote
	Night *ResultView
	Guess *GuessView // the last guess of this round, if any
}

// RoundResults returns every round played so far.
func (g *Game) RoundResults() []RoundResult {
	out := make([]RoundResult, 0, len(g.rounds))
	for i, r := range g.rounds {
		out = append(out, RoundResult{Round: i + 1, Pick: r.pick, Twin: r.twin, Vote: r.vote, Night: r.night, Guess: r.guess})
	}
	return out
}

// Twin returns the current round's twin player id ("" if none).
func (g *Game) Twin() string {
	if len(g.rounds) == 0 {
		return ""
	}
	return g.rounds[len(g.rounds)-1].twin
}

func (g *Game) IsAlive(pid string) bool {
	p := g.byID[pid]
	return p != nil && p.alive
}

func (g *Game) RoleOf(pid string) (Role, bool) {
	p := g.byID[pid]
	if p == nil {
		return "", false
	}
	return p.role, true
}

// Players returns a snapshot of every game player in New order.
func (g *Game) Players() []PlayerState {
	out := make([]PlayerState, 0, len(g.players))
	for _, p := range g.players {
		out = append(out, PlayerState{
			ID: p.ID, Name: p.Name, Slot: p.Slot, Role: p.role, Alive: p.alive,
			Connected: p.connected, Infected: p.infected, Twin: p.twinEver,
		})
	}
	return out
}

// Deadline is the next moment Advance must be called (zero = none). In
// onecanvas drawing it is the current turn's end.
func (g *Game) Deadline() time.Time {
	switch {
	case g.phase == PhaseGameOver:
		return time.Time{}
	case g.oneCanvasDrawing():
		return g.turnDeadline
	}
	return g.deadline
}

// phaseEnd is the (estimated, for onecanvas) end of the current phase.
func (g *Game) phaseEnd() time.Time {
	if g.phase == PhaseGameOver {
		return time.Time{}
	}
	if g.oneCanvasDrawing() {
		rest := g.turnTotal - g.turnIdx - 1
		if rest < 0 {
			rest = 0
		}
		return g.turnDeadline.Add(time.Duration(rest) * g.sec(g.cfg.TurnSec))
	}
	return g.deadline
}

func (g *Game) sec(n int) time.Duration { return time.Duration(n) * time.Second }

func (g *Game) oneCanvasDrawing() bool {
	return g.phase == PhaseDrawing && g.cfg.Mode == ModeOneCanvas
}

// currentDrawer returns the onecanvas drawer id ("" if none).
func (g *Game) currentDrawer() string {
	if !g.oneCanvasDrawing() || len(g.turnOrder) == 0 || g.turnIdx < 0 || g.turnIdx >= g.turnTotal {
		return ""
	}
	return g.turnOrder[g.turnIdx%len(g.turnOrder)]
}

func (g *Game) aliveCounts() (imps, crew int) {
	for _, p := range g.players {
		if !p.alive {
			continue
		}
		if p.role == RoleImpostor {
			imps++
		} else {
			crew++
		}
	}
	return
}

// ---- transitions -----------------------------------------------------------

func (g *Game) startRound(at time.Time) {
	g.round++
	ri := roundInfo{pick: g.deck.Next()}
	if g.cfg.Mode == ModeTwins && ri.pick.TwinPrompt != "" {
		var crew []*player
		for _, p := range g.players {
			if p.alive && p.role == RoleCrew {
				crew = append(crew, p)
			}
		}
		if len(crew) >= 2 {
			t := crew[g.rng.IntN(len(crew))]
			t.twinEver = true
			ri.twin = t.ID
		}
	}
	ri.clue = g.clues[ri.pick.Prompt]
	g.rounds = append(g.rounds, ri)
	g.guess = nil
	g.phase = PhaseReveal
	g.deadline = at.Add(g.sec(g.cfg.RevealSec))
	g.drawStart = time.Time{}
	g.votes, g.picks = nil, nil
	g.resetTurns()
}

func (g *Game) resetTurns() {
	g.turnOrder, g.turnIdx, g.turnTotal, g.turnDeadline = nil, -1, 0, time.Time{}
}

func (g *Game) startDrawing(at time.Time) {
	g.phase = PhaseDrawing
	g.drawStart = at
	if g.cfg.Mode != ModeOneCanvas {
		g.deadline = at.Add(g.sec(g.cfg.DrawSec))
		return
	}
	g.resetTurns()
	for _, p := range g.players {
		if p.alive {
			g.turnOrder = append(g.turnOrder, p.ID)
		}
	}
	g.rng.Shuffle(len(g.turnOrder), func(i, j int) {
		g.turnOrder[i], g.turnOrder[j] = g.turnOrder[j], g.turnOrder[i]
	})
	g.turnTotal = g.cfg.Laps * len(g.turnOrder)
	g.deadline = at.Add(time.Duration(g.turnTotal) * g.sec(g.cfg.TurnSec)) // nominal; turns may end it sooner
	g.nextTurn(at)
}

// nextTurn moves to the next onecanvas turn whose drawer is alive and
// connected, starting it at `at`; past the last turn, voting starts.
func (g *Game) nextTurn(at time.Time) {
	for {
		g.turnIdx++
		if g.turnIdx >= g.turnTotal {
			g.startVoting(at)
			return
		}
		p := g.byID[g.turnOrder[g.turnIdx%len(g.turnOrder)]]
		if p.alive && p.connected {
			g.turnDeadline = at.Add(g.sec(g.cfg.TurnSec))
			return
		}
	}
}

func (g *Game) startVoting(at time.Time) {
	g.phase = PhaseVoting
	g.deadline = at.Add(g.sec(g.cfg.VoteSec))
	g.votes = make(map[string]string)
	g.resetTurns()
}

func (g *Game) startNight(at time.Time) {
	g.phase = PhaseNight
	g.deadline = at.Add(g.sec(g.cfg.NightSec))
	g.picks = make(map[string]string)
}

func (g *Game) startResult(at time.Time, r *ResultView) {
	r.ImpostorsLeft, _ = g.aliveCounts()
	g.result = r
	if cur := g.cur(); cur != nil {
		if r.Kind == "night" {
			cur.night = r
		} else {
			cur.vote = r
		}
	}
	g.phase = PhaseResult
	g.deadline = at.Add(g.sec(g.cfg.ResultSec))
}

// strike applies an ejection (night=false) or night pick (night=true) to t.
func (g *Game) strike(t *player, night bool, r *ResultView) {
	r.Target = t.ID
	if g.cfg.Mode == ModeInfection && t.role == RoleCrew {
		t.role = RoleImpostor
		t.infected = true
		t.revealed = true // the result announces the infection publicly
		r.Infected = true
		if night || g.cfg.RevealOnEject {
			r.Role = RoleCrew
		}
		return
	}
	t.alive = false
	t.diedRound = g.round
	if night {
		t.revealed = true // night victims are always crew; the result says so
		r.Role = RoleCrew
	} else if g.cfg.RevealOnEject {
		t.revealed = true
		r.Role = t.role
	}
	if !night && g.cfg.LastGuess && t.startRole == RoleImpostor && t.role == RoleImpostor {
		g.pendingGuess = t.ID
	}
}

func (g *Game) resolveVote(at time.Time) {
	counts := make(map[string]int)
	for voter, target := range g.votes {
		v := g.byID[voter]
		if v == nil || !v.alive {
			continue
		}
		if target != SkipTarget && !g.IsAlive(target) {
			continue
		}
		counts[target]++
		if target != SkipTarget {
			g.voteLog = append(g.voteLog, voteRec{round: g.round, voter: voter, target: target, targetRole: g.byID[target].role})
		}
	}
	r := &ResultView{Kind: "vote", Tally: sortedTally(counts)}
	if len(r.Tally) > 0 {
		top := r.Tally[0]
		if len(r.Tally) > 1 && r.Tally[1].Count == top.Count {
			r.Tie = true
		} else if top.Target != SkipTarget {
			g.strike(g.byID[top.Target], false, r)
		}
	}
	g.votes = nil
	g.startResult(at, r)
}

func (g *Game) resolveNight(at time.Time) {
	counts := make(map[string]int)
	for by, target := range g.picks {
		b, t := g.byID[by], g.byID[target]
		if b == nil || !b.alive || b.role != RoleImpostor || t == nil || !t.alive || t.role != RoleCrew {
			continue
		}
		counts[target]++
	}
	r := &ResultView{Kind: "night"}
	if tally := sortedTally(counts); len(tally) > 0 {
		n := 1
		for n < len(tally) && tally[n].Count == tally[0].Count {
			n++
		}
		g.strike(g.byID[tally[g.rng.IntN(n)].Target], true, r)
	}
	for _, p := range g.players {
		if p.alive && p.role == RoleCrew {
			p.nights++
		}
	}
	g.picks = nil
	g.startResult(at, r)
}

// sortedTally orders by count desc, then target id asc (deterministic).
func sortedTally(counts map[string]int) []TallyEntry {
	out := make([]TallyEntry, 0, len(counts))
	for t, c := range counts {
		out = append(out, TallyEntry{Target: t, Count: c})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Target < out[j].Target
	})
	return out
}

func (g *Game) endResult(at time.Time) {
	if g.pendingGuess != "" {
		g.guess = &GuessView{By: g.pendingGuess}
		g.pendingGuess = ""
		g.phase = PhaseGuess
		g.deadline = at.Add(g.sec(GuessSec))
		return
	}
	if g.winCheck(at) {
		return
	}
	if g.result != nil && g.result.Kind == "vote" && !g.cfg.NoNight {
		g.startNight(at)
		return
	}
	if g.round >= g.cfg.MaxRounds {
		g.gameOver(at, WinnerImpostors, ReasonRounds)
		return
	}
	g.startRound(at)
}

// winCheck ends the game if a side has won; reports whether it did.
func (g *Game) winCheck(at time.Time) bool {
	imps, crew := g.aliveCounts()
	switch {
	case imps == 0:
		g.gameOver(at, WinnerCrew, ReasonCaught)
	case imps >= crew:
		g.gameOver(at, WinnerImpostors, ReasonMajority)
	default:
		return false
	}
	return true
}

func (g *Game) gameOver(at time.Time, winner, reason string) {
	g.phase = PhaseGameOver
	g.deadline = time.Time{}
	g.winner, g.reason = winner, reason
	g.endedAt = at
	g.votes, g.picks = nil, nil
	g.resetTurns()
	g.awards = g.computeAwards()
}

// fire runs the transition due at `at` (the current Deadline()).
func (g *Game) fire(at time.Time) {
	switch g.phase {
	case PhaseReveal:
		g.startDrawing(at)
	case PhaseDrawing:
		if g.cfg.Mode == ModeOneCanvas {
			g.nextTurn(at)
		} else {
			g.startVoting(at)
		}
	case PhaseVoting:
		g.resolveVote(at)
	case PhaseResult:
		g.endResult(at)
	case PhaseNight:
		g.resolveNight(at)
	case PhaseGuess:
		g.resolveGuess(at, g.heldGuess()) // a guess still being judged counts as wrong
	}
}

// Guess is the voted-out impostor's last guess at the crew's word. A right
// guess wins the game for the impostors; otherwise play goes on. It is
// SubmitGuess without a judge.
func (g *Game) Guess(pid, text string, now time.Time) error {
	_, err := g.SubmitGuess(pid, text, false, now)
	return err
}

// SubmitGuess records the last guess. A guess that matches the word
// (SameWord) is resolved at once. Otherwise, with judge=true the guess is
// held: the phase waits up to JudgeHoldSec for GuessJudged (the hub asks the
// AI whether it means the same thing; the deadline passing counts as wrong)
// and held=true is returned. With judge=false it is resolved as wrong.
// Errors: ErrBadPhase (no guess phase, or a guess is already being judged),
// ErrNotAllowed (not the guesser), ErrBadTarget (empty text).
func (g *Game) SubmitGuess(pid, text string, judge bool, now time.Time) (held bool, err error) {
	if g.phase != PhaseGuess || g.guess == nil || g.guess.Judging {
		return false, ErrBadPhase
	}
	if g.guess.By != pid {
		return false, ErrNotAllowed
	}
	text = truncRunes(cleanText(text), MaxGuessRunes)
	if text == "" {
		return false, ErrBadTarget
	}
	if !judge || SameWord(text, g.Pick().Prompt) {
		g.resolveGuess(now, text)
		return false, nil
	}
	g.guess.Judging, g.guess.Text = true, text
	g.deadline = now.Add(g.sec(JudgeHoldSec))
	return true, nil
}

// GuessJudged resolves a held guess with the judge's verdict. text must be
// the held guess (a stale verdict returns ErrBadPhase).
func (g *Game) GuessJudged(pid, text string, correct bool, now time.Time) error {
	if g.phase != PhaseGuess || g.guess == nil || !g.guess.Judging || g.guess.By != pid || g.guess.Text != text {
		return ErrBadPhase
	}
	g.resolveGuessAs(now, text, correct)
	return nil
}

// Guesser is the player who may make the last guess right now ("" if nobody).
func (g *Game) Guesser() string {
	if g.phase != PhaseGuess || g.guess == nil || g.guess.Judging {
		return ""
	}
	return g.guess.By
}

// HeldGuess is the (cleaned) guess waiting for the judge ("" if none).
func (g *Game) HeldGuess() string { return g.heldGuess() }

// heldGuess is the guess being judged ("" if none).
func (g *Game) heldGuess() string {
	if g.guess != nil && g.guess.Judging {
		return g.guess.Text
	}
	return ""
}

// resolveGuess ends the guess phase; text is right if it matches the word.
func (g *Game) resolveGuess(at time.Time, text string) {
	g.resolveGuessAs(at, text, text != "" && SameWord(text, g.Pick().Prompt))
}

func (g *Game) resolveGuessAs(at time.Time, text string, correct bool) {
	gv := g.guess
	if gv == nil {
		gv = &GuessView{}
		g.guess = gv
	}
	gv.Done, gv.Judging, gv.Text, gv.Prompt = true, false, text, g.Pick().Prompt
	gv.Correct = text != "" && correct
	if cur := g.cur(); cur != nil {
		v := *gv
		cur.guess = &v
	}
	if gv.Correct {
		g.gameOver(at, WinnerImpostors, ReasonGuessed)
		return
	}
	g.endResult(at) // pendingGuess is clear: the usual win check / night
}

// SameWord compares a guess with the word: case, spacing and punctuation
// are ignored (any script).
func SameWord(a, b string) bool {
	norm := func(s string) string {
		var out []rune
		for _, r := range strings.ToLower(s) {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				out = append(out, r)
			}
		}
		return string(out)
	}
	na := norm(a)
	return na != "" && na == norm(b)
}

// Advance runs every transition that is due at now (possibly several, each at
// its own scheduled deadline). Reports whether anything changed.
func (g *Game) Advance(now time.Time) bool {
	changed := false
	for i := 0; i < 100000; i++ {
		d := g.Deadline()
		if d.IsZero() || now.Before(d) {
			break
		}
		g.fire(d)
		changed = true
	}
	return changed
}

// Skip (admin) ends the current phase at now, resolving it as it stands.
// In onecanvas drawing it ends the whole drawing phase, not just the turn.
func (g *Game) Skip(now time.Time) {
	switch g.phase {
	case PhaseReveal:
		g.startDrawing(now)
	case PhaseDrawing:
		g.startVoting(now)
	case PhaseVoting:
		g.resolveVote(now)
	case PhaseNight:
		g.resolveNight(now)
	case PhaseResult:
		g.endResult(now)
	case PhaseGuess:
		g.resolveGuess(now, g.heldGuess())
	}
}

// ForceEnd (admin) ends the game: winner "none", reason "admin_ended".
func (g *Game) ForceEnd(now time.Time) {
	if g.phase == PhaseGameOver {
		return
	}
	g.gameOver(now, WinnerNone, ReasonAdmin)
}

// ---- player actions --------------------------------------------------------

// Vote records (or changes) pid's vote. target is an alive player other than
// pid, or "skip". Errors: ErrBadPhase (not voting / deadline passed),
// ErrNotAllowed (not an alive player), ErrBadTarget.
func (g *Game) Vote(pid, target string, now time.Time) error {
	if g.phase != PhaseVoting || !now.Before(g.deadline) {
		return ErrBadPhase
	}
	p := g.byID[pid]
	if p == nil || !p.alive {
		return ErrNotAllowed
	}
	if target != SkipTarget {
		t := g.byID[target]
		if t == nil || !t.alive || t == p {
			return ErrBadTarget
		}
	}
	g.votes[pid] = target
	g.maybeEndVoting(now)
	return nil
}

// NightPick records (or changes) an alive impostor's pick of an alive crew
// member. Errors: ErrBadPhase, ErrNotAllowed, ErrBadTarget.
func (g *Game) NightPick(pid, target string, now time.Time) error {
	if g.phase != PhaseNight || !now.Before(g.deadline) {
		return ErrBadPhase
	}
	p := g.byID[pid]
	if p == nil || !p.alive || p.role != RoleImpostor {
		return ErrNotAllowed
	}
	t := g.byID[target]
	if t == nil || !t.alive || t.role != RoleCrew {
		return ErrBadTarget
	}
	g.picks[pid] = target
	g.maybeEndNight(now)
	return nil
}

func (g *Game) maybeEndVoting(now time.Time) {
	if g.phase != PhaseVoting {
		return
	}
	eligible := 0
	for _, p := range g.players {
		if p.alive && p.connected {
			eligible++
			if _, ok := g.votes[p.ID]; !ok {
				return
			}
		}
	}
	if eligible > 0 {
		g.resolveVote(now)
	}
}

func (g *Game) maybeEndNight(now time.Time) {
	if g.phase != PhaseNight {
		return
	}
	eligible := 0
	for _, p := range g.players {
		if p.alive && p.connected && p.role == RoleImpostor {
			eligible++
			if _, ok := g.picks[p.ID]; !ok {
				return
			}
		}
	}
	if eligible > 0 {
		g.resolveNight(now)
	}
}

// SetConnected updates a player's connection state. Disconnected players
// stay alive but no longer block early ends; a disconnected onecanvas drawer
// loses the current turn immediately.
func (g *Game) SetConnected(pid string, connected bool, now time.Time) {
	p := g.byID[pid]
	if p == nil || p.connected == connected {
		return
	}
	p.connected = connected
	if connected || g.phase == PhaseGameOver {
		return
	}
	g.afterLoss(pid, now)
}

// Eliminate removes a player from play (leave, kick, grace expired): they
// die, their votes/picks and votes/picks on them are dropped, then the win
// condition and early ends are re-checked.
func (g *Game) Eliminate(pid string, now time.Time) {
	p := g.byID[pid]
	if p == nil || !p.alive || g.phase == PhaseGameOver {
		return
	}
	p.alive = false
	p.diedRound = g.round
	for m := range 2 {
		sel := g.votes
		if m == 1 {
			sel = g.picks
		}
		for by, t := range sel {
			if by == pid || t == pid {
				delete(sel, by)
			}
		}
	}
	// A voted-out impostor's last guess is still owed (result → guess, or the
	// guess itself): endResult / the guess resolution run the win check after it.
	if g.phase != PhaseGuess && g.pendingGuess == "" && g.winCheck(now) {
		return
	}
	g.afterLoss(pid, now)
}

func (g *Game) afterLoss(pid string, now time.Time) {
	switch g.phase {
	case PhaseDrawing:
		if g.currentDrawer() == pid {
			g.nextTurn(now)
		}
	case PhaseVoting:
		g.maybeEndVoting(now)
	case PhaseNight:
		g.maybeEndNight(now)
	}
}

func (g *Game) canDrawState(p *player) bool {
	if p == nil || !p.alive || g.phase != PhaseDrawing {
		return false
	}
	if g.cfg.Mode == ModeOneCanvas {
		return g.currentDrawer() == p.ID
	}
	return true
}

// CanDraw reports whether strokes from pid are accepted at now.
func (g *Game) CanDraw(pid string, now time.Time) bool {
	p := g.byID[pid]
	if !g.canDrawState(p) || now.Before(g.drawStart) {
		return false
	}
	if g.cfg.Mode == ModeOneCanvas {
		return now.Before(g.turnDeadline)
	}
	return now.Before(g.deadline)
}

// Canvas is the canvas slot pid draws on: SharedCanvas in onecanvas, else the
// player's own slot; -1 for unknown players.
func (g *Game) Canvas(pid string) int {
	p := g.byID[pid]
	if p == nil {
		return -1
	}
	if g.cfg.Mode == ModeOneCanvas {
		return SharedCanvas
	}
	return p.Slot
}
