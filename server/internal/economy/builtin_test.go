package economy

import (
	"errors"
	"testing"
)

func TestBuiltinOverrides(t *testing.T) {
	s := newTestService(t)
	t.Cleanup(func() { setOverrides(nil) })

	list, err := s.BuiltinItems(ctx)
	if err != nil || len(list) == 0 {
		t.Fatalf("list: %d %v", len(list), err)
	}
	for _, b := range list {
		if b.Free || b.Earned {
			t.Fatalf("%s listed as overridable", b.ID)
		}
	}
	if _, err := s.SetOverride(ctx, "paper.plain", Override{Price: 10, Currency: Ink}); !errors.Is(err, ErrNotOverridable) {
		t.Fatalf("free item: %v", err)
	}
	if _, err := s.SetOverride(ctx, "nope", Override{Price: 10, Currency: Ink}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown item: %v", err)
	}
	if _, err := s.SetOverride(ctx, "paper.dots", Override{Price: 5, Currency: Ink}); !errors.Is(err, ErrBadCustom) {
		t.Fatalf("bad price: %v", err)
	}

	// Reprice into Nibs: the shop charges the new price.
	b, err := s.SetOverride(ctx, "paper.dots", Override{Price: 2, Currency: Nib, Rarity: "epic"})
	if err != nil || !b.Overridden || b.Price != 2 || b.Currency != Nib || b.Default.Price != 250 {
		t.Fatalf("override: %+v %v", b, err)
	}
	if it := ItemByID("paper.dots"); it.Price != 2 || it.Currency != Nib || it.Rarity != "epic" {
		t.Fatalf("live item %+v", it)
	}
	id := newProfile(t, s)
	setWallet(t, s, id, 0, 5)
	if _, err := s.Buy(ctx, id, "paper.dots"); err != nil {
		t.Fatalf("buy repriced: %v", err)
	}

	// Retire: no longer buyable, survives a reload, never featured.
	if _, err := s.SetOverride(ctx, "paper.grid", Override{Price: 300, Currency: Ink, Hidden: true}); err != nil {
		t.Fatal(err)
	}
	setOverrides(nil)
	if err := s.loadOverrides(ctx); err != nil || ItemByID("paper.grid").buyable() {
		t.Fatalf("retired item buyable after reload: %v", err)
	}
	for _, day := range []string{"2026-01-01", "2026-01-02", "2026-01-03", "2026-01-04", "2026-01-05"} {
		for _, f := range Featured(day) {
			if f == "paper.grid" {
				t.Fatal("retired item featured")
			}
		}
	}

	// Setting the default listing back, or resetting, drops the override.
	if b, err := s.SetOverride(ctx, "paper.grid", Override{Price: 300, Currency: Ink, Rarity: "common"}); err != nil || b.Overridden || !ItemByID("paper.grid").buyable() {
		t.Fatalf("back to default: %+v %v", b, err)
	}
	if b, err := s.ResetOverride(ctx, "paper.dots"); err != nil || b.Overridden || ItemByID("paper.dots").Price != 250 {
		t.Fatalf("reset: %+v %v", b, err)
	}
}
