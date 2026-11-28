package prompts

import (
	"sync"
	"testing"
)

func TestSetExtra(t *testing.T) {
	lib := testLib(t)
	v0 := lib.Version()
	ev := ExtraCategory{ID: "event-x", Name: "Event", Prompts: []string{"mask", "pumpkin", "ghost", "witch", "bat"}, Twins: [][2]string{{"bat", "owl"}, {"cat", "dog"}, {"lime", "lemon"}}}
	if err := lib.SetExtra("en", []ExtraCategory{ev}); err != nil {
		t.Fatal(err)
	}
	if lib.Version() == v0 {
		t.Fatal("version not bumped")
	}
	cats := lib.Categories("en")
	if last := cats[len(cats)-1]; last.ID != "event-x" || !last.Extra || last.Count != 5 || cats[0].Extra {
		t.Fatalf("categories %+v", cats)
	}
	if len(lib.Categories("ka")) != 1 {
		t.Fatal("extras leaked into another language")
	}
	// a deck of only the extra category, classic and twins
	d, err := lib.NewDeck("en", []string{"event-x"}, nil, false, false, nil, "Custom", rng(1))
	if err != nil || d.Len() != 5 || d.Next().Category != "Event" {
		t.Fatalf("deck %v %v", d, err)
	}
	if d, err := lib.NewDeck("en", []string{"event-x"}, nil, false, true, nil, "Custom", rng(1)); err != nil || d.Len() != 3 {
		t.Fatalf("twins deck %v", err)
	}
	// "all" includes the extras
	all, _ := lib.NewDeck("en", nil, nil, false, false, nil, "Custom", rng(1))
	if all.Len() != 4+3+5 {
		t.Fatalf("all deck %d", all.Len())
	}
	// clashes and invalid categories are refused, nothing changes
	for _, bad := range [][]ExtraCategory{
		{{ID: "animals", Name: "A", Prompts: []string{"x"}}},
		{ev, ev},
		{{ID: "event-y", Name: "Y"}},
		{{ID: "event-y", Name: "", Prompts: []string{"x"}}},
	} {
		if lib.SetExtra("en", bad) == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	if n := len(lib.Categories("en")); n != 3 {
		t.Fatalf("refused SetExtra changed the list: %d", n)
	}
	// removing
	if err := lib.SetExtra("en", nil); err != nil || len(lib.Categories("en")) != 2 {
		t.Fatal("extras not removed")
	}
}

func TestSetExtraConcurrent(t *testing.T) {
	lib := testLib(t)
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for range 200 {
				_ = lib.SetExtra("en", []ExtraCategory{{ID: "event-x", Name: "E", Prompts: []string{"a", "b", "c", "d", "e"}}})
				_ = lib.SetExtra("en", nil)
			}
		}()
		go func() {
			defer wg.Done()
			for range 200 {
				_ = lib.Categories("en")
				_, _ = lib.NewDeck("en", nil, nil, false, false, nil, "Custom", rng(uint64(i)))
			}
		}()
	}
	wg.Wait()
}
