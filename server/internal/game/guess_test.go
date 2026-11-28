package game

import (
	"testing"
	"time"
)

// ejectImpostor votes the first impostor out and returns its id and the time.
func ejectImpostor(t *testing.T, g *Game) string {
	t.Helper()
	at := toPhase(t, g, PhaseVoting)
	imp := ids(g, RoleImpostor, true)[0]
	for _, id := range aliveIDs(g) {
		target := imp
		if id == imp {
			target = SkipTarget
		}
		if err := g.Vote(id, target, at); err != nil {
			t.Fatal(err)
		}
	}
	mustPhase(t, g, PhaseResult)
	return imp
}

func TestLastGuessRight(t *testing.T) {
	g := newGame(t, ModeClassic, 7, 5, func(s *Settings) { s.Impostors = 2; s.LastGuess = true })
	imp := ejectImpostor(t, g)
	at := step(t, g) // result → guess
	mustPhase(t, g, PhaseGuess)
	v := view(g, "p0")
	if v.Guess == nil || v.Guess.By != imp || v.Guess.Deadline == 0 || v.Guess.Prompt != "" {
		t.Fatalf("guess view %+v", v.Guess)
	}
	if err := g.Guess("p_nobody", "x", at); err == nil {
		t.Fatal("someone else guessed")
	}
	word := g.Pick().Prompt
	if err := g.Guess(imp, "  "+word+"!! ", at); err != nil {
		t.Fatal(err)
	}
	mustPhase(t, g, PhaseGameOver)
	if g.Winner() != WinnerImpostors || g.Reason() != ReasonGuessed {
		t.Fatalf("winner %s %s", g.Winner(), g.Reason())
	}
	if v := view(g, "p0"); v.Guess == nil || !v.Guess.Correct || v.Guess.Prompt != word {
		t.Fatalf("end guess %+v", v.Guess)
	}
}

func TestLastGuessWrongAndTimeout(t *testing.T) {
	g := newGame(t, ModeClassic, 7, 5, func(s *Settings) { s.Impostors = 2; s.LastGuess = true })
	imp := ejectImpostor(t, g)
	at := step(t, g)
	mustPhase(t, g, PhaseGuess)
	if err := g.Guess(imp, "definitely wrong", at); err != nil {
		t.Fatal(err)
	}
	mustPhase(t, g, PhaseNight) // play goes on
	if v := view(g, "p0"); v.Guess == nil || v.Guess.Correct || v.Guess.Text != "definitely wrong" || !v.Guess.Done {
		t.Fatalf("wrong guess view %+v", v.Guess)
	}
	// Timeout: the next ejected impostor says nothing.
	g2 := newGame(t, ModeClassic, 7, 5, func(s *Settings) { s.Impostors = 2; s.LastGuess = true })
	ejectImpostor(t, g2)
	step(t, g2)
	mustPhase(t, g2, PhaseGuess)
	step(t, g2)
	mustPhase(t, g2, PhaseNight)
}

func TestLastGuessOnlyWhenOnAndRevealed(t *testing.T) {
	g := newGame(t, ModeClassic, 7, 5, func(s *Settings) { s.Impostors = 2 })
	ejectImpostor(t, g)
	step(t, g)
	mustPhase(t, g, PhaseNight)
	s := DefaultSettings("en")
	s.LastGuess, s.RevealOnEject = true, false
	if n, _ := s.Normalize(); n.LastGuess {
		t.Fatal("last guess kept without reveal on eject")
	}
	s = DefaultSettings("en")
	s.Mode, s.Visibility, s.Blur = ModeOneCanvas, VisHidden, true
	if n, _ := s.Normalize(); n.Visibility != VisLive || n.Blur {
		t.Fatalf("onecanvas visibility = %+v", n)
	}
	s.Visibility = "bogus"
	s.Mode = ModeClassic
	if _, err := s.Normalize(); err == nil {
		t.Fatal("bad visibility accepted")
	}
}

func TestSameWord(t *testing.T) {
	for _, c := range []struct {
		a, b string
		ok   bool
	}{{"Cat wearing a crown", "cat wearing a crown", true}, {"catwearingacrown", "cat wearing a crown", true},
		{"კატა", "კატა!", true}, {"cat", "cats", false}, {"", "", false}, {"!!", "", false}} {
		if SameWord(c.a, c.b) != c.ok {
			t.Errorf("SameWord(%q,%q) != %v", c.a, c.b, c.ok)
		}
	}
}

// A guess that does not match exactly is held for the AI judge: the phase
// waits (deadline = now + JudgeHoldSec), the word stays hidden, and the verdict
// decides. Timeout = wrong.
func TestGuessJudgeHold(t *testing.T) {
	setup := func() (*Game, string, time.Time) {
		g := newGame(t, ModeClassic, 7, 5, func(s *Settings) { s.Impostors = 2; s.LastGuess = true })
		imp := ejectImpostor(t, g)
		at := step(t, g)
		mustPhase(t, g, PhaseGuess)
		return g, imp, at
	}

	// right by the judge
	g, imp, at := setup()
	now := at.Add(3 * time.Second)
	held, err := g.SubmitGuess(imp, "kitties", true, now)
	if err != nil || !held {
		t.Fatalf("held=%v err=%v", held, err)
	}
	mustPhase(t, g, PhaseGuess)
	if !g.Deadline().Equal(now.Add(sec(JudgeHoldSec))) {
		t.Fatalf("deadline %v", g.Deadline().Sub(now))
	}
	v := view(g, "p0")
	if v.Guess == nil || !v.Guess.Judging || v.Guess.Text != "kitties" || v.Guess.Prompt != "" || v.Guess.Done {
		t.Fatalf("judging view %+v", v.Guess)
	}
	if _, err := g.SubmitGuess(imp, "again", true, now); err != ErrBadPhase {
		t.Fatalf("second guess: %v", err)
	}
	if err := g.GuessJudged(imp, "other text", true, now); err != ErrBadPhase {
		t.Fatalf("stale verdict: %v", err)
	}
	if err := g.GuessJudged(imp, "kitties", true, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	mustPhase(t, g, PhaseGameOver)
	if g.Reason() != ReasonGuessed {
		t.Fatalf("reason %s", g.Reason())
	}
	if v := view(g, "p0"); !v.Guess.Correct || v.Guess.Judging || v.Guess.Prompt != g.Pick().Prompt {
		t.Fatalf("end view %+v", v.Guess)
	}

	// wrong by the judge: play goes on
	g, imp, at = setup()
	if held, _ := g.SubmitGuess(imp, "dog", true, at); !held {
		t.Fatal("not held")
	}
	if err := g.GuessJudged(imp, "dog", false, at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	mustPhase(t, g, PhaseNight)

	// the judge never answers: the hold runs out and the guess is wrong
	g, imp, at = setup()
	g.SubmitGuess(imp, "dog", true, at)
	step(t, g)
	mustPhase(t, g, PhaseNight)
	if v := view(g, "p0"); v.Guess == nil || v.Guess.Correct || v.Guess.Text != "dog" || v.Guess.Judging {
		t.Fatalf("timeout view %+v", v.Guess)
	}
	if err := g.GuessJudged(imp, "dog", true, at.Add(10*time.Second)); err != ErrBadPhase {
		t.Fatalf("late verdict: %v", err)
	}

	// an exact match never waits for the judge
	g, imp, at = setup()
	if held, err := g.SubmitGuess(imp, g.Pick().Prompt, true, at); held || err != nil {
		t.Fatalf("exact held=%v err=%v", held, err)
	}
	mustPhase(t, g, PhaseGameOver)
}

func TestRoundResults(t *testing.T) {
	g := newGame(t, ModeClassic, 7, 5, func(s *Settings) { s.Impostors = 2; s.LastGuess = true })
	imp := ejectImpostor(t, g)
	at := step(t, g)
	g.Guess(imp, "nope", at)
	rr := g.RoundResults()
	if len(rr) != 1 || rr[0].Round != 1 || rr[0].Vote == nil || rr[0].Vote.Target != imp || rr[0].Guess == nil || rr[0].Guess.Text != "nope" || rr[0].Pick.Prompt == "" {
		t.Fatalf("round results %+v", rr)
	}
}

// A crew player leaving while the last impostor's guess is owed must not end
// the game before the guess (it used to hand the crew the win at once).
func TestLastGuessSurvivesALeave(t *testing.T) {
	for _, during := range []Phase{PhaseResult, PhaseGuess} {
		g := newGame(t, ModeClassic, 6, 5, func(s *Settings) { s.Impostors = 1; s.LastGuess = true })
		imp := ejectImpostor(t, g)
		at := g.Deadline().Add(-time.Second)
		if during == PhaseGuess {
			at = step(t, g)
			mustPhase(t, g, PhaseGuess)
		}
		g.Eliminate(ids(g, RoleCrew, true)[0], at)
		if during == PhaseResult {
			step(t, g)
		}
		mustPhase(t, g, PhaseGuess)
		if err := g.Guess(imp, g.Pick().Prompt, at); err != nil {
			t.Fatal(err)
		}
		if g.Winner() != WinnerImpostors || g.Reason() != ReasonGuessed {
			t.Fatalf("%s: winner %s %s", during, g.Winner(), g.Reason())
		}
	}
}
