package hub

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"
	"unicode"

	"inkalibi/internal/ai"
	"inkalibi/internal/game"
	"inkalibi/internal/proto"
)

// The in-game AI features: clues for the "clue" hint level, the last-guess
// judge and the match recap. Each one is optional: when the AI is
// unavailable, switched off, out of budget or slow, the game goes on with the
// plain behaviour (letters hint, exact-match guess, no recap).

// matchAI is the per-match AI state (room goroutine only), reset by startGame.
type matchAI struct {
	seq       int             // match id: results of an older match are ignored
	clueAsked map[string]bool // words already requested (or cached) this match
	clueBusy  bool            // a clue request is running
	recap     string          // the match recap, once written
}

type clueResult struct {
	match int
	lang  string
	clues map[string]string
	err   error
}

type judgeResult struct {
	match     int
	key       string
	pid, text string
	correct   bool
	err       error
}

type recapResult struct {
	match int
	key   string
	text  string
	err   error
}

// ---- clues -----------------------------------------------------------------

// prepareClues makes sure the current word and the next aiClueAhead deck
// words have clues (hint level "clue"): cached clues are applied at once, the
// rest are asked for in one call. Called at the start of every round.
func (r *room) prepareClues(now time.Time) {
	g := r.g
	if g == nil || g.Phase() == game.PhaseGameOver || g.Settings().Hint != game.HintClue || !r.h.aiFeatures().Clues || r.match.clueBusy {
		return
	}
	lang := g.Settings().Lang
	words := []string{g.Pick().Prompt}
	if r.deck != nil {
		for _, p := range r.deck.Peek(aiClueAhead) {
			// twins decks: either side may become the crew word
			words = append(words, p.Prompt, p.TwinPrompt)
		}
	}
	have := map[string]string{}
	var missing []string
	for _, w := range words {
		if w == "" || g.HasClue(w) || r.match.clueAsked[w] {
			continue
		}
		r.match.clueAsked[w] = true
		if c, ok := r.h.ai.get(aiKey(featClue, lang, w), now); ok {
			have[w] = c.text
			continue
		}
		missing = append(missing, w)
	}
	if len(have) > 0 {
		g.SetClues(have)
		r.dirty = true
	}
	if len(missing) == 0 {
		return
	}
	if len(missing) > ai.MaxClueWords {
		for _, w := range missing[ai.MaxClueWords:] {
			delete(r.match.clueAsked, w) // asked for next round
		}
		missing = missing[:ai.MaxClueWords]
	}
	if !r.h.ai.reserve(now) {
		return // out of budget: the letters hint stands in
	}
	r.match.clueBusy = true
	gen, match := r.h.cfg.AI, r.match.seq
	r.goAI(aiTimeout, func(ctx context.Context) any {
		m, err := gen.Clues(ctx, lang, missing)
		return clueResult{match: match, lang: lang, clues: m, err: err}
	}, func(err error) any { return clueResult{match: match, lang: lang, err: err} })
}

func (r *room) handleClueResult(e clueResult, now time.Time) {
	if e.err != nil {
		r.log.Warn("AI clues failed", "err", e.err)
	}
	for w, c := range e.clues {
		r.h.ai.put(aiKey(featClue, e.lang, w), aiCached{text: c, at: now})
	}
	if e.match != r.match.seq || r.g == nil {
		return
	}
	r.match.clueBusy = false
	if len(e.clues) > 0 {
		r.g.SetClues(e.clues)
		r.dirty = true
	}
}

// ---- last-guess judge ------------------------------------------------------

// handleGuess takes the voted-out impostor's guess. A guess that is not an
// exact match is held for the AI judge when it is on; the judge has
// game.JudgeHoldSec to answer, otherwise (or on any error) the guess is wrong.
func (r *room) handleGuess(p *player, text string, now time.Time) string {
	if r.g == nil || p.spectator {
		return proto.ErrBadPhase
	}
	g := r.g
	word, lang := g.Pick().Prompt, g.Settings().Lang
	judge, cached, key := false, (*bool)(nil), ""
	if g.Guesser() == p.id && strings.TrimSpace(text) != "" && !game.SameWord(text, word) && r.h.aiFeatures().Judge {
		key = aiKey(featJudge, lang, word, guessKey(text))
		if c, ok := r.h.ai.get(key, now); ok {
			judge, cached = true, &c.ok
		} else {
			judge = r.h.ai.reserve(now)
		}
	}
	held, err := g.SubmitGuess(p.id, text, judge, now)
	if err != nil {
		return gameErrCode(err)
	}
	r.dirty = true
	if !held {
		return ""
	}
	guess := g.HeldGuess()
	if cached != nil {
		_ = g.GuessJudged(p.id, guess, *cached, now)
		return ""
	}
	gen, match, pid := r.h.cfg.AI, r.match.seq, p.id
	r.goAI(aiJudgeTimeout, func(ctx context.Context) any {
		ok, err := gen.Judge(ctx, lang, word, guess)
		return judgeResult{match: match, key: key, pid: pid, text: guess, correct: ok, err: err}
	}, func(err error) any { return judgeResult{match: match, pid: pid, text: guess, err: err} })
	return ""
}

// guessKey normalises a guess for the judge cache (case, spacing, punctuation).
func guessKey(s string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsDigit(r) && !unicode.IsLetter(r)
	}), " ")
}

func (r *room) handleJudgeResult(e judgeResult, now time.Time) {
	if e.err != nil {
		r.log.Warn("AI judge failed; the guess counts as wrong", "err", e.err)
	} else if e.key != "" {
		r.h.ai.put(e.key, aiCached{ok: e.correct, at: now})
	}
	if e.match != r.match.seq || r.g == nil {
		return
	}
	// stale (the hold ran out first) ⇒ ErrBadPhase, nothing to do
	if r.g.GuessJudged(e.pid, e.text, e.err == nil && e.correct, now) == nil {
		r.dirty = true
	}
}

// ---- match recap -----------------------------------------------------------

// startRecap asks for the match recap at gameover when the host turned it on.
func (r *room) startRecap(now time.Time) {
	g := r.g
	if !g.Settings().AIRecap || !r.h.aiFeatures().Recap || g.Reason() == game.ReasonAdmin {
		return
	}
	lang := g.Settings().Lang
	facts := r.recapFacts()
	raw, err := json.Marshal(facts)
	if err != nil {
		return
	}
	sum := sha256.Sum256(raw)
	key := aiKey(featRecap, lang, hex.EncodeToString(sum[:]))
	if c, ok := r.h.ai.get(key, now); ok {
		r.match.recap = c.text
		r.dirty = true
		return
	}
	if !r.h.ai.reserve(now) {
		return
	}
	gen, match := r.h.cfg.AI, r.match.seq
	r.goAI(aiTimeout, func(ctx context.Context) any {
		text, err := gen.Recap(ctx, lang, facts)
		return recapResult{match: match, key: key, text: text, err: err}
	}, func(err error) any { return recapResult{match: match, err: err} })
}

func (r *room) handleRecapResult(e recapResult, now time.Time) {
	if e.err != nil {
		r.log.Warn("AI recap failed", "err", e.err)
		return
	}
	r.h.ai.put(e.key, aiCached{text: e.text, at: now})
	if e.match != r.match.seq || r.g == nil || r.g.Phase() != game.PhaseGameOver {
		return
	}
	r.match.recap = e.text
	r.dirty = true
}

// recapFacts collects what the recap is written from: words, roles by
// player name, ejections and night victims, the last guesses, the winner and
// the awards.
func (r *room) recapFacts() ai.RecapFacts {
	g := r.g
	var v game.RoomView
	g.Fill(&v, "")
	name := func(id string) string {
		if p := r.players[id]; p != nil {
			return p.name
		}
		return r.matchNames[id]
	}
	f := ai.RecapFacts{Mode: g.Settings().Mode, Winner: g.Winner(), Reason: g.Reason()}
	for _, p := range g.Players() {
		_, here := r.players[p.ID]
		f.Players = append(f.Players, ai.RecapPlayer{Name: name(p.ID), Role: string(p.Role), Alive: p.Alive,
			Infected: p.Infected, Twin: p.Twin, LeftEarly: !here})
	}
	for _, rr := range g.RoundResults() {
		rc := ai.RecapRound{Round: rr.Round, Word: rr.Pick.Prompt}
		if rr.Twin != "" {
			rc.TwinWord = rr.Pick.TwinPrompt
		}
		if vr := rr.Vote; vr != nil {
			rc.VoteTie = vr.Tie
			switch {
			case vr.Target != "" && vr.Infected:
				rc.Infected = name(vr.Target)
			case vr.Target != "":
				rc.VotedOut = name(vr.Target)
				if role, ok := g.RoleOf(vr.Target); ok {
					rc.VotedOutWas = string(role)
				}
			}
		}
		if nr := rr.Night; nr != nil && nr.Target != "" {
			if nr.Infected {
				rc.Infected = name(nr.Target)
			} else {
				rc.NightVictim = name(nr.Target)
			}
		}
		if gv := rr.Guess; gv != nil {
			rc.Guess, rc.GuessRight = gv.Text, gv.Correct
		}
		f.Rounds = append(f.Rounds, rc)
	}
	if v.End != nil {
		for _, a := range v.End.Awards {
			f.Awards = append(f.Awards, ai.RecapAward{Award: a.ID, Player: name(a.Player), Value: a.Value})
		}
	}
	return f
}
