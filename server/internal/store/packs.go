package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

const packsFile = "packs.json"

// Event pack limits (enforced on load and on save).
const (
	MaxEventPacks     = 50
	MaxPackNameRunes  = 32
	MaxPackThemeRunes = 60
	MaxPackWords      = 200 // per language
	MaxPackTwins      = 50  // per language
	MaxPackWordRunes  = 40
	maxPackIDLen      = 40
)

// EventPack is an admin-made prompt pack ("event pack"): it shows up as one
// extra category (id "event-<ID>") in every room's category picker, with the
// English words in English rooms and the Georgian words in Georgian rooms.
// Times are epoch milliseconds.
type EventPack struct {
	ID        string    `json:"id"` // slug: a-z, 0-9 and '-', 1..40 bytes
	Name      string    `json:"name"`
	Theme     string    `json:"theme,omitempty"`
	CreatedAt int64     `json:"createdAt"`
	UpdatedAt int64     `json:"updatedAt"`
	EN        PackWords `json:"en"`
	KA        PackWords `json:"ka"`
}

// PackWords are one language's prompts of an event pack.
type PackWords struct {
	Words []string    `json:"words"`
	Twins [][2]string `json:"twins"`
}

// ErrBadPack is wrapped by ValidateEventPack errors.
var ErrBadPack = errors.New("store: invalid event pack")

// ValidateEventPack checks the structural limits of a pack: id, name and
// theme length, word counts, every word 1..40 runes without control
// characters and trimmed, no duplicate words or pairs, twin sides differ, and
// at least one word in either language.
func ValidateEventPack(p EventPack) error {
	bad := func(format string, a ...any) error {
		return fmt.Errorf("%w: %s", ErrBadPack, fmt.Sprintf(format, a...))
	}
	if !ValidPackID(p.ID) {
		return bad("id %q", p.ID)
	}
	if n := utf8.RuneCountInString(p.Name); n < 1 || n > MaxPackNameRunes || strings.TrimSpace(p.Name) != p.Name || hasControl(p.Name) {
		return bad("name")
	}
	if utf8.RuneCountInString(p.Theme) > MaxPackThemeRunes || hasControl(p.Theme) {
		return bad("theme")
	}
	for _, l := range []struct {
		lang string
		w    PackWords
	}{{"en", p.EN}, {"ka", p.KA}} {
		if len(l.w.Words) > MaxPackWords || len(l.w.Twins) > MaxPackTwins {
			return bad("%s: too many words", l.lang)
		}
		seen := map[string]bool{}
		for _, w := range l.w.Words {
			if !ValidPackWord(w) || seen[strings.ToLower(w)] {
				return bad("%s: word %q", l.lang, w)
			}
			seen[strings.ToLower(w)] = true
		}
		pairs := map[string]bool{}
		for _, tw := range l.w.Twins {
			a, b := strings.ToLower(tw[0]), strings.ToLower(tw[1])
			if !ValidPackWord(tw[0]) || !ValidPackWord(tw[1]) || a == b {
				return bad("%s: pair %q", l.lang, tw)
			}
			k := a + "\x00" + b
			if b < a {
				k = b + "\x00" + a
			}
			if pairs[k] {
				return bad("%s: duplicate pair %q", l.lang, tw)
			}
			pairs[k] = true
		}
	}
	if len(p.EN.Words) == 0 && len(p.KA.Words) == 0 {
		return bad("no words")
	}
	return nil
}

// ValidPackID reports whether id is a pack slug: 1..40 bytes of a-z, 0-9 and
// '-', not starting or ending with '-'.
func ValidPackID(id string) bool {
	if id == "" || len(id) > maxPackIDLen || id[0] == '-' || id[len(id)-1] == '-' {
		return false
	}
	for _, r := range id {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return false
		}
	}
	return true
}

// ValidPackWord reports whether w is a usable pack word: trimmed, 1..40
// runes, at least one letter, no control or format characters.
func ValidPackWord(w string) bool {
	n := utf8.RuneCountInString(w)
	if n < 1 || n > MaxPackWordRunes || strings.TrimSpace(w) != w || !utf8.ValidString(w) || hasControl(w) {
		return false
	}
	return strings.ContainsFunc(w, unicode.IsLetter)
}

func hasControl(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) })
}

// loadPacks reads packs.json. A missing file means no packs; an unreadable
// or corrupt file is ignored (logged), and so is every invalid or duplicate
// pack in an otherwise readable file. Never fatal.
func (s *Store) loadPacks() {
	path := filepath.Join(s.dir, packsFile)
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		slog.Warn("event packs: cannot read file, ignoring it", "file", path, "err", err)
		return
	}
	var packs []EventPack
	if err := json.Unmarshal(b, &packs); err != nil {
		slog.Warn("event packs: corrupt file, ignoring it", "file", path, "err", err)
		return
	}
	seen := map[string]bool{}
	for _, p := range packs {
		if err := ValidateEventPack(p); err != nil || seen[p.ID] {
			slog.Warn("event packs: skipping an invalid pack", "file", path, "id", p.ID, "err", err)
			continue
		}
		if len(s.packs) == MaxEventPacks {
			slog.Warn("event packs: too many packs, ignoring the rest", "file", path)
			break
		}
		seen[p.ID] = true
		s.packs = append(s.packs, p)
	}
}

// EventPacks returns a deep copy of the event packs, in saved order.
func (s *Store) EventPacks() []EventPack {
	s.mu.Lock()
	defer s.mu.Unlock()
	return clonePacks(s.packs)
}

// SaveEventPacks validates and persists the whole pack list atomically.
func (s *Store) SaveEventPacks(packs []EventPack) error {
	if len(packs) > MaxEventPacks {
		return fmt.Errorf("%w: more than %d packs", ErrBadPack, MaxEventPacks)
	}
	seen := map[string]bool{}
	for _, p := range packs {
		if err := ValidateEventPack(p); err != nil {
			return err
		}
		if seen[p.ID] {
			return fmt.Errorf("%w: duplicate id %q", ErrBadPack, p.ID)
		}
		seen[p.ID] = true
	}
	packs = clonePacks(packs)
	for i := range packs { // encode empty lists as [] for the console
		for _, w := range []*PackWords{&packs[i].EN, &packs[i].KA} {
			if w.Words == nil {
				w.Words = []string{}
			}
			if w.Twins == nil {
				w.Twins = [][2]string{}
			}
		}
	}
	b, err := json.MarshalIndent(packs, "", "  ")
	if err != nil {
		return fmt.Errorf("store: encode packs: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := writeAtomic(s.dir, packsFile, append(b, '\n')); err != nil {
		return fmt.Errorf("store: save packs: %w", err)
	}
	s.packs = packs
	return nil
}

func clonePacks(in []EventPack) []EventPack {
	out := make([]EventPack, len(in))
	for i, p := range in {
		p.EN.Words = append([]string{}, p.EN.Words...)
		p.EN.Twins = append([][2]string{}, p.EN.Twins...)
		p.KA.Words = append([]string{}, p.KA.Words...)
		p.KA.Twins = append([][2]string{}, p.KA.Twins...)
		out[i] = p
	}
	return out
}
