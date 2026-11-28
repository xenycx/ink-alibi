package economy

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// Saved word-deck limits (same per-word limits as a room's custom words).
const (
	MaxDeckWords     = 500
	MaxDeckWordRunes = 80
	MaxDeckNameRunes = 32
)

// Deck is one saved list of custom words.
type Deck struct {
	Slot  int      `json:"slot"`
	Name  string   `json:"name"`
	Words []string `json:"words"`
}

// deckSlots returns how many deck slots a profile has.
func deckSlots(inv map[string]bool) int {
	n := 1
	items := Items()
	for i := range items {
		if it := &items[i]; it.Slot == SlotDeck && inv[it.ID] {
			n++
		}
	}
	return n
}

// Decks returns the saved decks and the slot count.
func (s *Service) Decks(ctx context.Context, id string) ([]Deck, int, error) {
	inv, err := owned(ctx, s.db, id)
	if err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT slot, name, words FROM word_decks WHERE profile_id = ? ORDER BY slot`, id)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []Deck{}
	for rows.Next() {
		var d Deck
		var words string
		if err := rows.Scan(&d.Slot, &d.Name, &words); err != nil {
			return nil, 0, err
		}
		if json.Unmarshal([]byte(words), &d.Words) != nil {
			d.Words = []string{}
		}
		out = append(out, d)
	}
	return out, deckSlots(inv), rows.Err()
}

// cleanDeck trims and validates a deck; duplicates (case-insensitive) are dropped.
func cleanDeck(d Deck) (Deck, bool) {
	d.Name = strings.TrimSpace(d.Name)
	if n := utf8.RuneCountInString(d.Name); n < 1 || n > MaxDeckNameRunes || len(d.Words) > MaxDeckWords {
		return d, false
	}
	seen := map[string]bool{}
	words := make([]string, 0, len(d.Words))
	for _, w := range d.Words {
		w = strings.Join(strings.Fields(w), " ")
		n := utf8.RuneCountInString(w)
		if n == 0 {
			continue
		}
		if n > MaxDeckWordRunes {
			return d, false
		}
		k := strings.ToLower(w)
		if seen[k] {
			continue
		}
		seen[k] = true
		words = append(words, w)
	}
	d.Words = words
	return d, true
}

// SaveDeck stores (or, with no words, deletes) the deck in its slot.
func (s *Service) SaveDeck(ctx context.Context, id string, d Deck) error {
	if len(d.Words) == 0 {
		_, err := s.db.ExecContext(ctx, `DELETE FROM word_decks WHERE profile_id = ? AND slot = ?`, id, d.Slot)
		return err
	}
	d, ok := cleanDeck(d)
	if !ok || len(d.Words) == 0 {
		return ErrBadRequest
	}
	words, _ := json.Marshal(d.Words)
	return s.tx(ctx, func(t *sql.Tx) error {
		inv, err := owned(ctx, t, id)
		if err != nil {
			return err
		}
		if d.Slot < 1 || d.Slot > deckSlots(inv) {
			return ErrNotOwned
		}
		_, err = t.ExecContext(ctx, `INSERT INTO word_decks (profile_id, slot, name, words) VALUES (?, ?, ?, ?)
			ON CONFLICT (profile_id, slot) DO UPDATE SET name = excluded.name, words = excluded.words`, id, d.Slot, d.Name, string(words))
		return err
	})
}
