package economy

import (
	"context"
	"crypto/rand"
	"database/sql"
	"hash/fnv"
	"math/big"
	"slices"
)

// Featured returns the day's featured items (deterministic per day: no cron).
// Only built-in items rotate, picked from their default listing, so the admin
// adding custom items or repricing during the day never changes which items a
// player was shown; an item the admin retires simply drops out.
func Featured(day string) []string {
	var pool []*Item
	for i := range Catalog {
		if it := &Catalog[i]; it.buyable() && it.Slot != SlotDeck {
			pool = append(pool, it)
		}
	}
	type scored struct {
		id string
		h  uint64
	}
	s := make([]scored, len(pool))
	for i, it := range pool {
		f := fnv.New64a()
		f.Write([]byte("shop\x00" + day + "\x00" + it.ID))
		s[i] = scored{it.ID, f.Sum64()}
	}
	slices.SortFunc(s, func(a, b scored) int {
		switch {
		case a.h < b.h:
			return -1
		case a.h > b.h:
			return 1
		}
		return 0
	})
	out := make([]string, 0, FeaturedCount)
	for _, x := range s[:min(FeaturedCount, len(s))] {
		if it := ItemByID(x.id); it != nil && it.buyable() {
			out = append(out, x.id)
		}
	}
	return out
}

// PriceOn is the item's price on day (featured items are discounted).
func PriceOn(it *Item, day string) int {
	if !slices.Contains(Featured(day), it.ID) {
		return it.Price
	}
	p := it.Price * FeaturedPercent / 100
	if it.Currency == Ink {
		p = p / 10 * 10
	}
	return max(p, 1)
}

// Shop is GET /api/shop.
type Shop struct {
	Enabled    bool           `json:"enabled"`
	Day        string         `json:"day"`
	NextDay    int64          `json:"nextDay"`
	Items      []Item         `json:"items"`
	Featured   []string       `json:"featured"`
	Prices     map[string]int `json:"prices"` // today's price of featured items
	Sketchbook int            `json:"sketchbook"`
	Bounties   []Bounty       `json:"bountyPool"`
	Rates      map[string]int `json:"rates"`
	// DiscordReady: Discord sign-in is configured (the home screen offers it
	// before a profile exists).
	DiscordReady bool `json:"discordReady"`
}

// Shop returns the catalog and today's storefront.
func (s *Service) Shop() Shop {
	now := s.now()
	day := Day(now)
	f := Featured(day)
	prices := make(map[string]int, len(f))
	for _, id := range f {
		prices[id] = PriceOn(ItemByID(id), day)
	}
	return Shop{
		Enabled: s.settings().Enabled, Day: day, NextDay: NextDay(now).UnixMilli(),
		Items: Items(), Featured: f, Prices: prices, Sketchbook: InkSketchbook, Bounties: BountyPool,
		DiscordReady: s.DiscordReady(),
		Rates: map[string]int{
			"finish": InkFinish, "crew_win": InkCrewWin, "correct_vote": InkCorrectVote, "impostor_win": InkImpostorWin,
			"round_survived": InkRoundSurvived, "award": InkAward, "stamp": InkStamp, "level": InkPerLevel,
			"min_strokes": MinStrokes, "min_players": MinEligible,
		},
	}
}

func (s *Service) checkActive(ctx context.Context, t *sql.Tx, id string) (profileRow, error) {
	if !s.settings().Enabled {
		return profileRow{}, ErrDisabled
	}
	row, err := loadRow(ctx, t, id)
	if err != nil {
		return row, err
	}
	if row.frozen {
		return row, ErrFrozen
	}
	return row, nil
}

func pay(row *profileRow, it *Item, price int) error {
	switch it.Currency {
	case Ink:
		if row.ink < price {
			return ErrPoor
		}
		row.ink -= price
	case Nib:
		if row.nibs < price {
			return ErrPoor
		}
		row.nibs -= price
	default:
		return ErrNotForSale
	}
	return nil
}

func saveWallet(ctx context.Context, t *sql.Tx, id string, row profileRow) error {
	_, err := t.ExecContext(ctx, `UPDATE profiles SET ink = ?, nibs = ? WHERE id = ?`, row.ink, row.nibs, id)
	return err
}

// Buy purchases an item at today's price.
func (s *Service) Buy(ctx context.Context, id, itemID string) (Wallet, error) {
	it := ItemByID(itemID)
	if it == nil {
		return Wallet{}, ErrUnknownItem
	}
	if !it.buyable() {
		return Wallet{}, ErrNotForSale
	}
	now := s.now()
	day := Day(now)
	var w Wallet
	err := s.tx(ctx, func(t *sql.Tx) error {
		row, err := s.checkActive(ctx, t, id)
		if err != nil {
			return err
		}
		inv, err := owned(ctx, t, id)
		if err != nil {
			return err
		}
		if inv[it.ID] {
			return ErrOwned
		}
		if it.Requires != "" && !inv[it.Requires] {
			return ErrNotForSale
		}
		price := PriceOn(it, day)
		if err := pay(&row, it, price); err != nil {
			return err
		}
		if err := saveWallet(ctx, t, id, row); err != nil {
			return err
		}
		if err := grantItem(ctx, t, id, it.ID, now.UnixMilli()); err != nil {
			return err
		}
		ink, nibs := 0, 0
		if it.Currency == Ink {
			ink = -price
		} else {
			nibs = -price
		}
		w = Wallet{row.ink, row.nibs}
		return ledger(ctx, t, id, now.UnixMilli(), "buy", ink, nibs, it.ID)
	})
	return w, err
}

// SketchbookLeft is how many items the Mystery Sketchbook can still give id.
func (s *Service) SketchbookLeft(ctx context.Context, id string) (int, error) {
	inv, err := owned(ctx, s.db, id)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, it := range sketchbookPool() {
		if !inv[it.ID] {
			n++
		}
	}
	return n, nil
}

// Sketchbook spends InkSketchbook on one random unowned Ink cosmetic.
func (s *Service) Sketchbook(ctx context.Context, id string) (string, Wallet, error) {
	now := s.now()
	var got string
	var w Wallet
	err := s.tx(ctx, func(t *sql.Tx) error {
		row, err := s.checkActive(ctx, t, id)
		if err != nil {
			return err
		}
		inv, err := owned(ctx, t, id)
		if err != nil {
			return err
		}
		var left []*Item
		for _, it := range sketchbookPool() {
			if !inv[it.ID] {
				left = append(left, it)
			}
		}
		if len(left) == 0 {
			return ErrNothingLeft
		}
		if row.ink < InkSketchbook {
			return ErrPoor
		}
		row.ink -= InkSketchbook
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(left))))
		if err != nil {
			return err
		}
		got = left[n.Int64()].ID
		if err := saveWallet(ctx, t, id, row); err != nil {
			return err
		}
		if err := grantItem(ctx, t, id, got, now.UnixMilli()); err != nil {
			return err
		}
		w = Wallet{row.ink, row.nibs}
		return ledger(ctx, t, id, now.UnixMilli(), "sketchbook", -InkSketchbook, 0, got)
	})
	return got, w, err
}

// Equip puts an owned item in its slot.
func (s *Service) Equip(ctx context.Context, id, itemID string) (Look, error) {
	it := ItemByID(itemID)
	if it == nil {
		return Look{}, ErrUnknownItem
	}
	if !slices.Contains(Slots, it.Slot) {
		return Look{}, ErrBadSlot
	}
	var look Look
	err := s.tx(ctx, func(t *sql.Tx) error {
		if _, err := loadRow(ctx, t, id); err != nil {
			return err
		}
		if !it.Free {
			inv, err := owned(ctx, t, id)
			if err != nil {
				return err
			}
			if !inv[it.ID] {
				return ErrNotOwned
			}
		}
		if _, err := t.ExecContext(ctx, `INSERT INTO equipped (profile_id, slot, item_id) VALUES (?, ?, ?)
			ON CONFLICT (profile_id, slot) DO UPDATE SET item_id = excluded.item_id`, id, it.Slot, it.ID); err != nil {
			return err
		}
		var err error
		look, err = s.lookTx(ctx, t, id)
		return err
	})
	if err == nil && s.OnLookChange != nil {
		s.OnLookChange(id, look)
	}
	return look, err
}

// lookChanged recomputes id's look and reports it (OnLookChange); best effort.
func (s *Service) lookChanged(ctx context.Context, id string) {
	if s.OnLookChange == nil {
		return
	}
	if l, err := s.Look(ctx, id); err == nil {
		s.OnLookChange(id, l)
	}
}
