// Package prompts holds the drawing-prompt library of Ink Alibi: it loads the
// embedded prompt packs (data/<lang>.json), lists categories, builds decks that
// hand out prompts without repeats, and masks prompts into impostor hints.
//
// The package is pure: no goroutines, no logging, and randomness only through
// an injected *rand.Rand.
//
// Exported API:
//
//	func Load() (*Library, error)
//	func (l *Library) Categories(lang string) []Category
//	func (l *Library) Langs() []string
//	func (l *Library) NewDeck(lang string, categories []string, custom []string, customOnly bool,
//	        twins bool, extraTwins [][2]string, customName string, rng *rand.Rand) (*Deck, error)
//	func (d *Deck) Next() Pick
//	func (d *Deck) Len() int
//	func (d *Deck) Twins() bool
//	func Mask(prompt string, level string) string
//	var ErrNotEnoughPrompts error
package prompts

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"path"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxPromptRunes is the maximum length of a single prompt in runes.
const MaxPromptRunes = 80

// MinPrompts is the minimum number of usable prompts for a classic deck.
const MinPrompts = 5

// MinTwinPairs is the minimum number of usable twin pairs for a twins deck.
const MinTwinPairs = 3

// ErrNotEnoughPrompts is returned by NewDeck when the selected sources yield
// fewer than MinPrompts prompts (or fewer than MinTwinPairs pairs in twins mode).
var ErrNotEnoughPrompts = errors.New("prompts: not enough prompts")

//go:embed data/*.json
var embedded embed.FS

// Category describes one category of a language pack.
type Category struct {
	ID    string
	Name  string
	Count int // number of (classic) prompts in the category
}

// Pick is one round's prompt. TwinPrompt is set only by twins decks.
// Category is the display name of the category (customName for custom prompts).
type Pick struct {
	Prompt     string
	TwinPrompt string
	Category   string
}

type category struct {
	ID      string     `json:"id"`
	Name    string     `json:"name"`
	Prompts []string   `json:"prompts"`
	Twins   [][]string `json:"twins"`
}

type pack struct {
	Lang       string     `json:"lang"`
	Categories []category `json:"categories"`
}

// Library is an immutable set of language packs. Safe for concurrent reads.
type Library struct {
	packs map[string]*pack
}

// Load parses and validates the embedded data/*.json packs.
func Load() (*Library, error) {
	return loadFS(embedded, "data")
}

// loadFS loads every *.json file in dir of fsys as a language pack.
func loadFS(fsys fs.FS, dir string) (*Library, error) {
	files, err := fs.Glob(fsys, path.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("prompts: no packs in %s", dir)
	}
	sort.Strings(files)
	lib := &Library{packs: make(map[string]*pack)}
	for _, f := range files {
		raw, err := fs.ReadFile(fsys, f)
		if err != nil {
			return nil, err
		}
		var p pack
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, fmt.Errorf("prompts: %s: %w", f, err)
		}
		if err := p.validate(); err != nil {
			return nil, fmt.Errorf("prompts: %s: %w", f, err)
		}
		if _, dup := lib.packs[p.Lang]; dup {
			return nil, fmt.Errorf("prompts: %s: duplicate lang %q", f, p.Lang)
		}
		lib.packs[p.Lang] = &p
	}
	return lib, nil
}

func validPrompt(s string) bool {
	if s == "" || s != strings.TrimSpace(s) || !utf8.ValidString(s) {
		return false
	}
	if utf8.RuneCountInString(s) > MaxPromptRunes {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func (p *pack) validate() error {
	if strings.TrimSpace(p.Lang) == "" {
		return errors.New("empty lang")
	}
	if len(p.Categories) == 0 {
		return errors.New("no categories")
	}
	ids := make(map[string]bool)
	for i := range p.Categories {
		c := &p.Categories[i]
		if strings.TrimSpace(c.ID) == "" {
			return fmt.Errorf("category %d: empty id", i)
		}
		if ids[c.ID] {
			return fmt.Errorf("category %q: duplicate id", c.ID)
		}
		ids[c.ID] = true
		if strings.TrimSpace(c.Name) == "" {
			return fmt.Errorf("category %q: empty name", c.ID)
		}
		if len(c.Prompts) == 0 {
			return fmt.Errorf("category %q: no prompts", c.ID)
		}
		for _, pr := range c.Prompts {
			if !validPrompt(pr) {
				return fmt.Errorf("category %q: invalid prompt %q", c.ID, pr)
			}
		}
		for _, tw := range c.Twins {
			if len(tw) != 2 {
				return fmt.Errorf("category %q: twin pair must have 2 entries: %q", c.ID, tw)
			}
			if !validPrompt(tw[0]) || !validPrompt(tw[1]) {
				return fmt.Errorf("category %q: invalid twin pair %q", c.ID, tw)
			}
			if tw[0] == tw[1] {
				return fmt.Errorf("category %q: twin pair entries must differ: %q", c.ID, tw)
			}
		}
	}
	return nil
}

// Langs returns the loaded language codes, sorted.
func (l *Library) Langs() []string {
	out := make([]string, 0, len(l.packs))
	for k := range l.packs {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Categories lists the categories of lang in pack order (nil for an unknown lang).
func (l *Library) Categories(lang string) []Category {
	p := l.packs[lang]
	if p == nil {
		return nil
	}
	out := make([]Category, 0, len(p.Categories))
	for _, c := range p.Categories {
		out = append(out, Category{ID: c.ID, Name: c.Name, Count: len(c.Prompts)})
	}
	return out
}

type entry struct {
	a, b     string // b non-empty for twin pairs
	category string
}

// Deck hands out prompts in random order without repeats until exhausted, then
// reshuffles (never repeating the last prompt immediately). Not safe for
// concurrent use.
type Deck struct {
	entries []entry
	order   []int
	pos     int
	last    int
	twins   bool
	rng     *rand.Rand
}

// NewDeck builds a deck.
//
// Classic (twins=false): pool = prompts of the selected categories of lang
// (categories empty = all; unknown ids ignored) plus custom prompts; with
// customOnly only the custom prompts are used. Prompts are deduplicated.
// Fewer than MinPrompts ⇒ ErrNotEnoughPrompts.
//
// Twins (twins=true): pool = twin pairs of the selected categories plus
// extraTwins (category customName); with customOnly only extraTwins. Custom
// prompts are never used for twins. Fewer than MinTwinPairs ⇒ ErrNotEnoughPrompts.
func (l *Library) NewDeck(lang string, categories []string, custom []string, customOnly bool, twins bool, extraTwins [][2]string, customName string, rng *rand.Rand) (*Deck, error) {
	if rng == nil {
		return nil, errors.New("prompts: nil rng")
	}
	var cats []category
	if p := l.packs[lang]; p != nil && !customOnly {
		if len(categories) == 0 {
			cats = p.Categories
		} else {
			want := make(map[string]bool, len(categories))
			for _, id := range categories {
				want[id] = true
			}
			for _, c := range p.Categories {
				if want[c.ID] {
					cats = append(cats, c)
				}
			}
		}
	}
	d := &Deck{twins: twins, rng: rng, last: -1}
	seen := make(map[string]bool)
	if twins {
		add := func(a, b, cat string) {
			a, b = strings.TrimSpace(a), strings.TrimSpace(b)
			if !validPrompt(a) || !validPrompt(b) || a == b {
				return
			}
			k := a + "\x00" + b
			if b < a {
				k = b + "\x00" + a
			}
			if seen[k] {
				return
			}
			seen[k] = true
			d.entries = append(d.entries, entry{a: a, b: b, category: cat})
		}
		for _, c := range cats {
			for _, tw := range c.Twins {
				add(tw[0], tw[1], c.Name)
			}
		}
		for _, tw := range extraTwins {
			add(tw[0], tw[1], customName)
		}
		if len(d.entries) < MinTwinPairs {
			return nil, ErrNotEnoughPrompts
		}
	} else {
		add := func(s, cat string) {
			s = strings.TrimSpace(s)
			if !validPrompt(s) || seen[s] {
				return
			}
			seen[s] = true
			d.entries = append(d.entries, entry{a: s, category: cat})
		}
		for _, c := range cats {
			for _, pr := range c.Prompts {
				add(pr, c.Name)
			}
		}
		for _, pr := range custom {
			add(pr, customName)
		}
		if len(d.entries) < MinPrompts {
			return nil, ErrNotEnoughPrompts
		}
	}
	d.shuffle()
	return d, nil
}

func (d *Deck) shuffle() {
	if d.order == nil {
		d.order = make([]int, len(d.entries))
		for i := range d.order {
			d.order[i] = i
		}
	}
	d.rng.Shuffle(len(d.order), func(i, j int) { d.order[i], d.order[j] = d.order[j], d.order[i] })
	if len(d.order) > 1 && d.order[0] == d.last {
		j := 1 + d.rng.IntN(len(d.order)-1)
		d.order[0], d.order[j] = d.order[j], d.order[0]
	}
	d.pos = 0
}

// Len is the number of distinct prompts (or pairs) in the deck.
func (d *Deck) Len() int { return len(d.entries) }

// Twins reports whether the deck yields twin pairs.
func (d *Deck) Twins() bool { return d.twins }

// Next returns the next prompt. For twins decks the pair order is randomised:
// Prompt is one side and TwinPrompt the other.
func (d *Deck) Next() Pick {
	if d.pos >= len(d.order) {
		d.shuffle()
	}
	i := d.order[d.pos]
	d.pos++
	d.last = i
	e := d.entries[i]
	if !d.twins {
		return Pick{Prompt: e.a, Category: e.category}
	}
	if d.rng.IntN(2) == 0 {
		return Pick{Prompt: e.a, TwinPrompt: e.b, Category: e.category}
	}
	return Pick{Prompt: e.b, TwinPrompt: e.a, Category: e.category}
}
