package economy

import "context"

// Built-in item overrides: the admin can reprice, re-rarity or retire any
// built-in shop item without a deploy. Overrides live in item_overrides and
// are applied to Catalog when the live catalog is published (catalog.go).
// Free items (the slot defaults) and earned badges cannot be overridden:
// retiring a default would leave players with nothing to equip.

// Override is the admin's listing of a built-in item.
type Override struct {
	Price    int    `json:"price"`
	Currency string `json:"currency"`
	Rarity   string `json:"rarity"`
	Hidden   bool   `json:"hidden"`
}

// BuiltinItem is a built-in item as the admin sees it: its live listing plus
// the shipped default.
type BuiltinItem struct {
	Item
	Default    Override `json:"default"`
	Overridden bool     `json:"overridden"`
}

// ErrNotOverridable is returned for free, earned or unknown built-in items.
var ErrNotOverridable = codeErr("not_overridable")

// overridable reports whether the admin may change this built-in's listing.
func (it *Item) overridable() bool { return !it.Free && !it.Earned && !it.Custom }

// checkListing validates a price/currency/rarity triple and returns the
// rarity with its default filled in.
func checkListing(price int, currency, rarity string) (string, error) {
	switch rarity {
	case "common", "rare", "epic", "legendary":
	case "":
		rarity = "common"
	default:
		return rarity, ErrBadCustom
	}
	switch currency {
	case Ink:
		if price < 10 || price > 100000 {
			return rarity, ErrBadCustom
		}
	case Nib:
		if price < 1 || price > 1000 {
			return rarity, ErrBadCustom
		}
	default:
		return rarity, ErrBadCustom
	}
	return rarity, nil
}

func (s *Service) overrides(ctx context.Context) (map[string]Override, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, price, currency, rarity, hidden FROM item_overrides`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Override{}
	for rows.Next() {
		var id string
		var o Override
		var hidden int
		if err := rows.Scan(&id, &o.Price, &o.Currency, &o.Rarity, &hidden); err != nil {
			return nil, err
		}
		o.Hidden = hidden != 0
		out[id] = o
	}
	return out, rows.Err()
}

func (s *Service) loadOverrides(ctx context.Context) error {
	o, err := s.overrides(ctx)
	if err != nil {
		return err
	}
	setOverrides(o)
	return nil
}

// BuiltinItems lists the built-in items the admin can manage, in catalog order.
func (s *Service) BuiltinItems(ctx context.Context) ([]BuiltinItem, error) {
	o, err := s.overrides(ctx)
	if err != nil {
		return nil, err
	}
	out := []BuiltinItem{}
	for i := range Catalog {
		def := &Catalog[i]
		if !def.overridable() {
			continue
		}
		b := BuiltinItem{Item: *def, Default: Override{Price: def.Price, Currency: def.Currency, Rarity: def.Rarity, Hidden: def.Hidden}}
		if live := ItemByID(def.ID); live != nil {
			b.Item = *live
		}
		_, b.Overridden = o[def.ID]
		out = append(out, b)
	}
	return out, nil
}

func builtinDefault(id string) (*Item, error) {
	for i := range Catalog {
		if it := &Catalog[i]; it.ID == id {
			if !it.overridable() {
				return nil, ErrNotOverridable
			}
			return it, nil
		}
	}
	return nil, ErrNotFound
}

// SetOverride stores the admin's listing of built-in item id. Setting it back
// to the shipped default removes the override.
func (s *Service) SetOverride(ctx context.Context, id string, o Override) (BuiltinItem, error) {
	def, err := builtinDefault(id)
	if err != nil {
		return BuiltinItem{}, err
	}
	if o.Rarity, err = checkListing(o.Price, o.Currency, o.Rarity); err != nil {
		return BuiltinItem{}, err
	}
	if o.Price == def.Price && o.Currency == def.Currency && o.Rarity == def.Rarity && !o.Hidden {
		return s.ResetOverride(ctx, id)
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO item_overrides (id, price, currency, rarity, hidden) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET price = excluded.price, currency = excluded.currency, rarity = excluded.rarity, hidden = excluded.hidden`,
		id, o.Price, o.Currency, o.Rarity, boolInt(o.Hidden))
	if err != nil {
		return BuiltinItem{}, err
	}
	return s.builtinAfterChange(ctx, id)
}

// ResetOverride restores built-in item id to its shipped listing.
func (s *Service) ResetOverride(ctx context.Context, id string) (BuiltinItem, error) {
	if _, err := builtinDefault(id); err != nil {
		return BuiltinItem{}, err
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM item_overrides WHERE id = ?`, id); err != nil {
		return BuiltinItem{}, err
	}
	return s.builtinAfterChange(ctx, id)
}

func (s *Service) builtinAfterChange(ctx context.Context, id string) (BuiltinItem, error) {
	if err := s.loadOverrides(ctx); err != nil {
		return BuiltinItem{}, err
	}
	list, err := s.BuiltinItems(ctx)
	if err != nil {
		return BuiltinItem{}, err
	}
	for _, b := range list {
		if b.ID == id {
			return b, nil
		}
	}
	return BuiltinItem{}, ErrNotFound
}
