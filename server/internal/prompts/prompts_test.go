package prompts

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"unicode"
	"unicode/utf8"
)

func testLib(t *testing.T) *Library {
	t.Helper()
	lib, err := loadFS(os.DirFS("testdata"), "good")
	if err != nil {
		t.Fatalf("loadFS: %v", err)
	}
	return lib
}

func rng(seed uint64) *rand.Rand { return rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15)) }

func TestMask(t *testing.T) {
	tests := []struct {
		in, level, want string
	}{
		{"Ninja eating a giant pizza", "letters", "N____ e_____ a g____ p____"},
		{"Ninja eating a giant pizza", "lengths", "_____ ______ _ _____ _____"},
		{"Ninja eating a giant pizza", "category", ""},
		{"Ninja eating a giant pizza", "bogus", ""},
		{"well-known cat's hat", "letters", "w___-k____ c__'_ h__"},
		{"well-known cat's hat", "lengths", "____-_____ ___'_ ___"},
		{"cat’s hat", "letters", "c__’_ h__"},
		{"rock 'n' roll", "letters", "r___ 'n' r___"},
		{"ნინძა პიცას ჭამს", "letters", "ნ____ პ____ ჭ___"},
		{"ნინძა პიცას ჭამს", "lengths", "_____ _____ ____"},
		{"3 little pigs!", "letters", "3 l_____ p___!"},
		{"two  spaces", "letters", "t__  s_____"},
		{"Ärger über Öl", "letters", "Ä____ ü___ Ö_"},
		{"Кот в сапогах", "letters", "К__ в с______"},
		{"éclair", "letters", "é_____"},
		{"café", "letters", "c___"},
		{"", "letters", ""},
		{"x", "letters", "x"},
		{"a-b", "lengths", "_-_"},
	}
	for _, tt := range tests {
		if got := Mask(tt.in, tt.level); got != tt.want {
			t.Errorf("Mask(%q, %q) = %q, want %q", tt.in, tt.level, got, tt.want)
		}
	}
}

func TestLoadFS(t *testing.T) {
	lib := testLib(t)
	if got := lib.Langs(); len(got) != 2 || got[0] != "en" || got[1] != "ka" {
		t.Fatalf("Langs = %v", got)
	}
	cats := lib.Categories("en")
	if len(cats) != 2 || cats[0] != (Category{ID: "animals", Name: "Animals", Count: 4}) || cats[1] != (Category{ID: "food", Name: "Food", Count: 3}) {
		t.Fatalf("Categories(en) = %+v", cats)
	}
	if lib.Categories("xx") != nil {
		t.Fatal("unknown lang should return nil")
	}
	ka := lib.Categories("ka")
	if len(ka) != 1 || ka[0].Name != "ცხოველები" || ka[0].Count != 5 {
		t.Fatalf("Categories(ka) = %+v", ka)
	}
}

func TestLoadFSInvalid(t *testing.T) {
	for _, dir := range []string{"bad_dupid", "bad_twin", "bad_long", "missing"} {
		if _, err := loadFS(os.DirFS("testdata"), dir); err == nil {
			t.Errorf("%s: expected error", dir)
		}
	}
	bad := map[string]string{
		"syntax":      `{"lang":"en",`,
		"nolang":      `{"lang":"","categories":[{"id":"a","name":"A","prompts":["x"]}]}`,
		"nocats":      `{"lang":"en","categories":[]}`,
		"noprompts":   `{"lang":"en","categories":[{"id":"a","name":"A","prompts":[]}]}`,
		"emptyprompt": `{"lang":"en","categories":[{"id":"a","name":"A","prompts":[""]}]}`,
		"padded":      `{"lang":"en","categories":[{"id":"a","name":"A","prompts":[" x"]}]}`,
		"noname":      `{"lang":"en","categories":[{"id":"a","name":"","prompts":["x"]}]}`,
		"noid":        `{"lang":"en","categories":[{"id":"","name":"A","prompts":["x"]}]}`,
		"triple":      `{"lang":"en","categories":[{"id":"a","name":"A","prompts":["x"],"twins":[["a","b","c"]]}]}`,
	}
	for name, js := range bad {
		fsys := fstest.MapFS{"d/en.json": {Data: []byte(js)}}
		if _, err := loadFS(fsys, "d"); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
	dup := fstest.MapFS{
		"d/a.json": {Data: []byte(`{"lang":"en","categories":[{"id":"a","name":"A","prompts":["x"]}]}`)},
		"d/b.json": {Data: []byte(`{"lang":"en","categories":[{"id":"a","name":"A","prompts":["x"]}]}`)},
	}
	if _, err := loadFS(dup, "d"); err == nil {
		t.Error("duplicate lang: expected error")
	}
}

func drain(d *Deck, n int) []Pick {
	out := make([]Pick, n)
	for i := range out {
		out[i] = d.Next()
	}
	return out
}

func TestDeckNoRepeats(t *testing.T) {
	lib := testLib(t)
	for seed := uint64(0); seed < 50; seed++ {
		d, err := lib.NewDeck("en", nil, []string{"custom one", "  custom two ", "giant pizza"}, false, false, nil, "Custom", rng(seed))
		if err != nil {
			t.Fatal(err)
		}
		// 7 pack prompts + 2 new custom ("giant pizza" is a duplicate).
		if d.Len() != 9 {
			t.Fatalf("Len = %d, want 9", d.Len())
		}
		picks := drain(d, 9*4)
		for lap := 0; lap < 4; lap++ {
			seen := map[string]bool{}
			for _, p := range picks[lap*9 : lap*9+9] {
				if seen[p.Prompt] {
					t.Fatalf("seed %d lap %d: repeat %q", seed, lap, p.Prompt)
				}
				seen[p.Prompt] = true
				if p.TwinPrompt != "" {
					t.Fatal("classic deck returned a twin prompt")
				}
				want := "Animals"
				switch {
				case strings.HasPrefix(p.Prompt, "custom"):
					want = "Custom"
				case p.Prompt == "giant pizza" || p.Prompt == "melting ice cream" || p.Prompt == "burger tower":
					want = "Food"
				}
				if p.Category != want {
					t.Fatalf("category of %q = %q, want %q", p.Prompt, p.Category, want)
				}
			}
		}
		for i := 1; i < len(picks); i++ {
			if picks[i].Prompt == picks[i-1].Prompt {
				t.Fatalf("seed %d: immediate repeat at %d", seed, i)
			}
		}
	}
}

func TestDeckSelection(t *testing.T) {
	lib := testLib(t)
	custom5 := []string{"a1", "a2", "a3", "a4", "a5"}
	tests := []struct {
		name       string
		lang       string
		cats       []string
		custom     []string
		customOnly bool
		twins      bool
		extra      [][2]string
		wantLen    int
		wantErr    bool
	}{
		{"all en", "en", nil, nil, false, false, nil, 7, false},
		{"food only too few", "en", []string{"food"}, nil, false, false, nil, 0, true},
		{"food + custom", "en", []string{"food"}, []string{"x", "y"}, false, false, nil, 5, false},
		{"unknown category ignored", "en", []string{"nope", "animals", "food"}, nil, false, false, nil, 7, false},
		{"custom only", "en", nil, custom5, true, false, nil, 5, false},
		{"custom only too few", "en", nil, custom5[:4], true, false, nil, 0, true},
		{"custom only dedupe+invalid", "en", nil, []string{"a1", "a1", " ", strings.Repeat("z", 81), "a2", "a3", "a4"}, true, false, nil, 0, true},
		{"unknown lang custom", "xx", nil, custom5, false, false, nil, 5, false},
		{"unknown lang", "xx", nil, nil, false, false, nil, 0, true},
		{"twins all en", "en", nil, custom5, false, true, nil, 3, false},
		{"twins animals too few", "en", []string{"animals"}, nil, false, true, nil, 0, true},
		{"twins animals + extra", "en", []string{"animals"}, nil, false, true, [][2]string{{"p", "q"}}, 3, false},
		{"twins custom only no extra", "en", nil, custom5, true, true, nil, 0, true},
		{"twins custom only extra", "en", nil, nil, true, true, [][2]string{{"p", "q"}, {"r", "s"}, {"t", "u"}, {"q", "p"}, {"v", "v"}}, 3, false},
		{"twins ka", "ka", nil, nil, false, true, nil, 3, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, err := lib.NewDeck(tt.lang, tt.cats, tt.custom, tt.customOnly, tt.twins, tt.extra, "Custom", rng(1))
			if tt.wantErr {
				if !errors.Is(err, ErrNotEnoughPrompts) {
					t.Fatalf("err = %v, want ErrNotEnoughPrompts", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if d.Len() != tt.wantLen {
				t.Fatalf("Len = %d, want %d", d.Len(), tt.wantLen)
			}
			if d.Twins() != tt.twins {
				t.Fatal("Twins mismatch")
			}
		})
	}
}

func TestDeckTwins(t *testing.T) {
	lib := testLib(t)
	extra := [][2]string{{"red car", "blue car"}}
	pairs := map[string]string{
		"cat wearing a crown": "dog wearing a crown", "owl reading": "owl sleeping",
		"hot soup": "cold soup", "red car": "blue car",
	}
	cats := map[string]string{"cat wearing a crown": "Animals", "owl reading": "Animals", "hot soup": "Food", "red car": "AI"}
	for k, v := range pairs {
		pairs[v] = k
		cats[v] = cats[k]
	}
	d, err := lib.NewDeck("en", nil, []string{"never used 1", "never used 2"}, false, true, extra, "AI", rng(7))
	if err != nil {
		t.Fatal(err)
	}
	firstSide := map[string]int{}
	for i, p := range drain(d, 400) {
		if pairs[p.Prompt] != p.TwinPrompt {
			t.Fatalf("pick %d: %+v is not a pair", i, p)
		}
		if cats[p.Prompt] != p.Category {
			t.Fatalf("pick %d: category %q", i, p.Category)
		}
		firstSide[p.Prompt]++
	}
	if len(firstSide) != 8 {
		t.Fatalf("both sides should be used as Prompt, got %v", firstSide)
	}
}

func TestDeckDeterministic(t *testing.T) {
	lib := testLib(t)
	a, _ := lib.NewDeck("en", nil, nil, false, false, nil, "", rng(42))
	b, _ := lib.NewDeck("en", nil, nil, false, false, nil, "", rng(42))
	pa, pb := drain(a, 30), drain(b, 30)
	for i := range pa {
		if pa[i] != pb[i] {
			t.Fatalf("decks diverge at %d", i)
		}
	}
}

// TestLoadEmbedded validates the real packs in data/: they must load, every
// pack must be able to build a classic and a twins deck, and category ids must
// be identical across languages.
func TestLoadEmbedded(t *testing.T) {
	lib, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	var ref []string
	for _, lang := range lib.Langs() {
		var catIDs []string
		for _, c := range lib.Categories(lang) {
			catIDs = append(catIDs, c.ID)
		}
		if _, err := lib.NewDeck(lang, nil, nil, false, false, nil, "", rng(1)); err != nil {
			t.Errorf("%s classic deck: %v", lang, err)
		}
		if _, err := lib.NewDeck(lang, nil, nil, false, true, nil, "", rng(1)); err != nil {
			t.Errorf("%s twins deck: %v", lang, err)
		}
		if ref == nil {
			ref = catIDs
			continue
		}
		if strings.Join(ref, ",") != strings.Join(catIDs, ",") {
			t.Errorf("%s category ids %v differ from %v", lang, catIDs, ref)
		}
	}
}

// The shipped packs hold single words only (custom words may still be anything
// Mask supports): no whitespace, at most 20 runes, no duplicate prompts per
// language, the same category ids in every language, and enough of each.
func TestEmbeddedPacksAreSingleWords(t *testing.T) {
	lib, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, lang := range lib.Langs() {
		p := lib.packs[lang]
		var got []string
		seen := map[string]string{}
		check := func(cat, w string) {
			if strings.ContainsFunc(w, unicode.IsSpace) || utf8.RuneCountInString(w) > 20 {
				t.Errorf("%s/%s: %q is not a single short word", lang, cat, w)
			}
		}
		for _, c := range p.Categories {
			got = append(got, c.ID)
			if len(c.Prompts) < 24 || len(c.Twins) < 7 {
				t.Errorf("%s/%s: %d prompts, %d twin pairs", lang, c.ID, len(c.Prompts), len(c.Twins))
			}
			for _, w := range c.Prompts {
				check(c.ID, w)
				k := strings.ToLower(w)
				if prev, dup := seen[k]; dup {
					t.Errorf("%s: %q in both %s and %s", lang, w, prev, c.ID)
				}
				seen[k] = c.ID
			}
			for _, tw := range c.Twins {
				for _, w := range tw {
					check(c.ID, w)
				}
			}
		}
		if ids == nil {
			ids = got
		} else if strings.Join(ids, ",") != strings.Join(got, ",") {
			t.Errorf("%s category ids %v differ from %v", lang, got, ids)
		}
	}
}

func TestDeckPeek(t *testing.T) {
	var lib Library
	custom := []string{"a1", "a2", "a3", "a4", "a5", "cat in a hat"}
	d, err := lib.NewDeck("en", nil, custom, true, false, nil, "Custom", rng(9))
	if err != nil {
		t.Fatal(err)
	}
	for round := 0; round < 3*len(custom); round++ {
		peek := d.Peek(3)
		if len(peek) == 0 || len(peek) > 3 {
			t.Fatalf("round %d: peek %v", round, peek)
		}
		again := d.Peek(3)
		if fmt.Sprint(again) != fmt.Sprint(peek) {
			t.Fatalf("peek changed the deck: %v vs %v", peek, again)
		}
		if got := d.Next(); got != peek[0] {
			t.Fatalf("round %d: next %v, peeked %v", round, got, peek[0])
		}
	}
	if len(d.Peek(100)) > len(custom) || len(d.Peek(-1)) != 0 {
		t.Fatal("peek bounds")
	}
	tw, err := lib.NewDeck("en", nil, nil, true, true, [][2]string{{"cat", "dog"}, {"lion", "tiger"}, {"cup", "glass"}}, "AI", rng(2))
	if err != nil {
		t.Fatal(err)
	}
	p := tw.Peek(1)[0]
	n := tw.Next()
	if !((n.Prompt == p.Prompt && n.TwinPrompt == p.TwinPrompt) || (n.Prompt == p.TwinPrompt && n.TwinPrompt == p.Prompt)) {
		t.Fatalf("twins peek %v next %v", p, n)
	}
}
