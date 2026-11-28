package game

import (
	"testing"

	"inkalibi/internal/prompts"
)

// Hint "clue": impostors get the AI clue of the word when the hub has set
// one, else the letters hint. A round keeps its hint once drawing starts.
func TestClueHint(t *testing.T) {
	g := newGame(t, ModeClassic, 5, 3, func(s *Settings) { s.Hint = HintClue })
	imp := ids(g, RoleImpostor, true)[0]
	crew := ids(g, RoleCrew, true)[0]
	word := g.Pick().Prompt
	if got := view(g, imp).Me.Hint; got != prompts.Mask(word, HintLetters) {
		t.Fatalf("fallback hint %q", got)
	}
	g.SetClues(map[string]string{word: "a sneaky clue", "": "x"})
	if got := view(g, imp).Me.Hint; got != "a sneaky clue" {
		t.Fatalf("clue during reveal %q", got)
	}
	if v := view(g, crew); v.Me.Hint != "" || v.Me.Prompt != word {
		t.Fatalf("crew view %+v", v.Me)
	}
	if v := view(g, ""); v.Me.Hint != "a sneaky clue" {
		t.Fatalf("observer hint %q", v.Me.Hint)
	}
	if !g.HasClue(word) || g.HasClue("nope") {
		t.Fatal("HasClue")
	}

	// a clue arriving mid-drawing waits for the next round with that word
	g2 := newGame(t, ModeClassic, 5, 3, func(s *Settings) { s.Hint = HintClue })
	imp2 := ids(g2, RoleImpostor, true)[0]
	toPhase(t, g2, PhaseDrawing)
	g2.SetClues(map[string]string{g2.Pick().Prompt: "too late"})
	if got := view(g2, imp2).Me.Hint; got != prompts.Mask(g2.Pick().Prompt, HintLetters) {
		t.Fatalf("mid-round hint %q", got)
	}
}

func TestSettingsAIKindPhrases(t *testing.T) {
	d := DefaultSettings("en")
	if d.AIKind != AIWords || d.Phrases || d.AIRecap {
		t.Fatalf("defaults %+v", d)
	}
	s := Settings{AIKind: "", Hint: HintClue}
	n, err := s.Normalize()
	if err != nil || n.AIKind != AIWords || n.Hint != HintClue {
		t.Fatalf("n=%+v err=%v", n, err)
	}
	if _, err := (Settings{AIKind: "poems"}).Normalize(); err == nil {
		t.Fatal("bad aiKind accepted")
	}
	s = DefaultSettings("en")
	s.Phrases = true
	s.Custom = []string{"  cat  in\ta   hat ", "pizza", "Cat in a hat", "line\nbreak"}
	n, _ = s.Normalize()
	if len(n.Custom) != 3 || n.Custom[0] != "cat in a hat" || n.Custom[2] != "line break" {
		t.Fatalf("phrases %q", n.Custom)
	}
	s.Phrases = false
	if n, _ = s.Normalize(); len(n.Custom) != 1 || n.Custom[0] != "pizza" {
		t.Fatalf("no phrases %q", n.Custom)
	}
}
