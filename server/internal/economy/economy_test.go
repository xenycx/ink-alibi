package economy

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"
)

var ctx = context.Background()

func newTestService(t *testing.T) *Service {
	t.Helper()
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func newProfile(t *testing.T, s *Service) string {
	t.Helper()
	cred, err := s.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.Authenticate(ctx, cred)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func setWallet(t *testing.T, s *Service, id string, ink, nibs int) {
	t.Helper()
	if _, err := s.db.Exec(`UPDATE profiles SET ink = ?, nibs = ? WHERE id = ?`, ink, nibs, id); err != nil {
		t.Fatal(err)
	}
}

func TestCreateAndAuthenticate(t *testing.T) {
	s := newTestService(t)
	cred, err := s.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.Authenticate(ctx, cred)
	if err != nil || len(id) != 16 {
		t.Fatalf("auth = %q, %v", id, err)
	}
	for _, bad := range []string{"", "x", id + ".nope", id + "." + newKey(), newProfileID() + "." + cred[17:]} {
		if _, err := s.Authenticate(ctx, bad); !errors.Is(err, ErrUnauthorized) {
			t.Errorf("Authenticate(%q) = %v", bad, err)
		}
	}
	me, err := s.Me(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if me.Level != 1 || me.Ink != 0 || me.Equipped[SlotPaper] != "paper.plain" || len(me.Bounties) != DailyBounties || !me.FirstWin || me.DeckSlots != 1 {
		t.Fatalf("fresh me = %+v", me)
	}
}

func TestReopenKeepsData(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	cred, _ := s.Create(ctx)
	id, _ := s.Authenticate(ctx, cred)
	setWallet(t, s, id, 500, 2)
	s.Close()
	s2, err := Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if _, err := s2.Authenticate(ctx, cred); err != nil {
		t.Fatal(err)
	}
	me, _ := s2.Me(ctx, id)
	if me.Ink != 500 || me.Nibs != 2 {
		t.Fatalf("after reopen: %+v", me)
	}
}

func TestMatchLines(t *testing.T) {
	crewWin := MatchFacts{Role: "crew", Won: true, CorrectVotes: 5, Awards: []string{"sharpest_eye"}}
	lines, xp := matchLines(crewWin, 1, false)
	ink, _ := sumInk(lines)
	// 25 finish + 40 win + 3×15 votes (capped) + 20 award
	if ink != 130 || xp != 130+XPPerMatch {
		t.Fatalf("crew win ink=%d xp=%d lines=%+v", ink, xp, lines)
	}
	lines, _ = matchLines(crewWin, 1, true)
	if ink2, _ := sumInk(lines); ink2 != 260 {
		t.Fatalf("first win ink = %d", ink2)
	}
	imp := MatchFacts{Role: "impostor", Won: true, RoundsSurvived: 9}
	lines, _ = matchLines(imp, 2, false)
	if ink, _ := sumInk(lines); ink != 2*(25+75+50) {
		t.Fatalf("impostor ×2 ink = %d", ink)
	}
	lose := MatchFacts{Role: "impostor", RoundsSurvived: 3}
	lines, _ = matchLines(lose, 1, true)
	if ink, _ := sumInk(lines); ink != 25 {
		t.Fatalf("loss ink = %d (%+v)", ink, lines)
	}
	if c := applyCap([]Line{{Ink: 50}, {Ink: 50}}, 30); len(c) != 3 || c[2].Ink != -70 {
		t.Fatalf("cap = %+v", c)
	}
}

func TestLevels(t *testing.T) {
	cases := []struct{ xp, level, into int }{{0, 1, 0}, {99, 1, 99}, {100, 2, 0}, {224, 2, 124}, {225, 3, 0}}
	for _, c := range cases {
		l, into, _ := LevelFor(c.xp)
		if l != c.level || into != c.into {
			t.Errorf("LevelFor(%d) = %d,%d want %d,%d", c.xp, l, into, c.level, c.into)
		}
	}
	if l, _, need := LevelFor(1 << 30); l != MaxLevel || need != 0 {
		t.Fatalf("max = %d %d", l, need)
	}
	ll := levelLines(3, 6)
	if len(ll) != 3 || ll[1].N != 5 || ll[1].Nibs != 1 || ll[1].Item != "badge.lv5" || ll[0].Nibs != 0 {
		t.Fatalf("level lines = %+v", ll)
	}
}

func TestSettleMatch(t *testing.T) {
	s := newTestService(t)
	a, b, guest := newProfile(t, s), newProfile(t, s), ""
	res := s.SettleMatch(ctx, "m1", []MatchInput{
		{ProfileID: a, Facts: MatchFacts{Role: "crew", Won: true, CorrectVotes: 1, AliveEnd: true, Strokes: 10}},
		{ProfileID: b, Ineligible: NoPayLeft},
		{ProfileID: guest},
	})
	if len(res) != 2 {
		t.Fatalf("results = %d", len(res))
	}
	ra := res[a]
	// 25 + 40 + 15 = 80, doubled by the first win
	if ra.Ineligible != "" || ra.Wallet.Ink < 160 || ra.XPAfter != 80+XPPerMatch {
		t.Fatalf("a = %+v", ra)
	}
	if rb := res[b]; rb.Ineligible != NoPayLeft || rb.Ink != 0 || rb.Wallet.Ink != 0 {
		t.Fatalf("b = %+v", rb)
	}
	me, _ := s.Me(ctx, a)
	if me.Ink != ra.Wallet.Ink || me.Matches != 1 || me.Wins != 1 || me.Streak != 1 || me.FirstWin {
		t.Fatalf("me after = %+v", me)
	}
	// Second win: no doubling.
	r2 := s.SettleMatch(ctx, "m2", []MatchInput{{ProfileID: a, Facts: MatchFacts{Role: "crew", Won: true}}})[a]
	got := 0
	for _, l := range r2.Lines {
		if l.Key == "first_win" {
			t.Fatal("first win paid twice")
		}
		if l.Key == "finish" || l.Key == "crew_win" {
			got += l.Ink
		}
	}
	if got != 65 {
		t.Fatalf("second win base = %d", got)
	}
}

func TestDailyCapAndStreak(t *testing.T) {
	s := newTestService(t)
	s.Settings = func() Settings { return Settings{Enabled: true, Multiplier: 1, DailyCap: 100} }
	a := newProfile(t, s)
	var last Summary
	for i := range 3 {
		last = s.SettleMatch(ctx, "m", []MatchInput{{ProfileID: a, Facts: MatchFacts{Role: "crew", Won: true}}})[a]
		_ = i
	}
	me, _ := s.Me(ctx, a)
	if me.Earned != 100 {
		t.Fatalf("earned = %d, want cap 100", me.Earned)
	}
	streak := false
	for _, l := range last.Lines {
		if l.Key == "streak" && l.Nibs == 1 {
			streak = true
		}
	}
	if !streak || me.Streak != 3 {
		t.Fatalf("no streak nib: %+v (streak %d)", last.Lines, me.Streak)
	}
	// A loss resets the streak.
	s.SettleMatch(ctx, "m", []MatchInput{{ProfileID: a, Facts: MatchFacts{Role: "crew"}}})
	if me, _ := s.Me(ctx, a); me.Streak != 0 {
		t.Fatalf("streak after loss = %d", me.Streak)
	}
}

func TestDisabledAndFrozen(t *testing.T) {
	s := newTestService(t)
	a := newProfile(t, s)
	s.Settings = func() Settings { return Settings{Enabled: false} }
	if r := s.SettleMatch(ctx, "m", []MatchInput{{ProfileID: a, Facts: MatchFacts{Won: true}}})[a]; r.Ineligible != NoPayDisabled || r.Ink != 0 {
		t.Fatalf("disabled = %+v", r)
	}
	if _, err := s.Buy(ctx, a, "paper.grid"); !errors.Is(err, ErrDisabled) {
		t.Fatalf("buy disabled = %v", err)
	}
	s.Settings = nil
	if err := s.SetFrozen(ctx, a, true); err != nil {
		t.Fatal(err)
	}
	if r := s.SettleMatch(ctx, "m", []MatchInput{{ProfileID: a, Facts: MatchFacts{Won: true}}})[a]; r.Ineligible != NoPayFrozen {
		t.Fatalf("frozen = %+v", r)
	}
	setWallet(t, s, a, 1000, 0)
	if _, err := s.Buy(ctx, a, "paper.grid"); !errors.Is(err, ErrFrozen) {
		t.Fatalf("buy frozen = %v", err)
	}
}

func TestBounties(t *testing.T) {
	d1 := bountiesFor("2026-11-28", "aaaaaaaaaaaaaaaa")
	d2 := bountiesFor("2026-11-28", "aaaaaaaaaaaaaaaa")
	if len(d1) != DailyBounties || !slices.Equal(d1, d2) {
		t.Fatalf("not deterministic: %v %v", d1, d2)
	}
	seen := map[string]bool{}
	for _, b := range d1 {
		if seen[b.ID] {
			t.Fatal("duplicate bounty")
		}
		seen[b.ID] = true
	}
	// Doing everything completes all three and the sweep.
	s := newTestService(t)
	a := newProfile(t, s)
	all := MatchFacts{Role: "crew", Won: true, CorrectVotes: 3, AliveEnd: true, NightsSurvived: 2, Strokes: 6, MaxRoundStroke: 6}
	var lines []Line
	for range 2 {
		lines = append(lines, s.SettleMatch(ctx, "m", []MatchInput{{ProfileID: a, Facts: all}})[a].Lines...)
	}
	s.SettleStamps(ctx, "m", map[string]int{a: 2})
	me, _ := s.Me(ctx, a)
	for _, b := range me.Bounties {
		if b.ID == "forger" {
			continue // needs the impostor role
		}
		if !b.Done {
			t.Errorf("bounty %s not done: %+v", b.ID, b)
		}
	}
}

func TestStamps(t *testing.T) {
	s := newTestService(t)
	a := newProfile(t, s)
	r := s.SettleStamps(ctx, "m", map[string]int{a: 9})[a]
	if r.Lines[0].Key != "stamps" || r.Lines[0].N != MaxStampsPaid || r.Lines[0].Ink != MaxStampsPaid*InkStamp {
		t.Fatalf("stamps = %+v", r)
	}
}

func TestBuyAndEquip(t *testing.T) {
	s := newTestService(t)
	a := newProfile(t, s)
	var changed []Look
	s.OnLookChange = func(_ string, l Look) { changed = append(changed, l) }
	if _, err := s.Buy(ctx, a, "paper.grid"); !errors.Is(err, ErrPoor) {
		t.Fatalf("poor = %v", err)
	}
	for _, id := range []string{"paper.plain", "badge.lv5", "nope"} {
		if _, err := s.Buy(ctx, a, id); err == nil {
			t.Fatalf("bought %s", id)
		}
	}
	if _, err := s.Equip(ctx, a, "paper.grid"); !errors.Is(err, ErrNotOwned) {
		t.Fatalf("equip unowned = %v", err)
	}
	setWallet(t, s, a, 1000, 5)
	w, err := s.Buy(ctx, a, "paper.grid")
	if err != nil {
		t.Fatal(err)
	}
	if want := 1000 - PriceOn(ItemByID("paper.grid"), Day(time.Now())); w.Ink != want {
		t.Fatalf("wallet = %+v want %d", w, want)
	}
	if _, err := s.Buy(ctx, a, "paper.grid"); !errors.Is(err, ErrOwned) {
		t.Fatalf("rebuy = %v", err)
	}
	l, err := s.Equip(ctx, a, "paper.grid")
	if err != nil || l.Paper != "paper.grid" || len(changed) != 1 {
		t.Fatalf("equip = %+v %v", l, err)
	}
	// Nib items and requirements.
	if _, err := s.Buy(ctx, a, "deckslot.3"); !errors.Is(err, ErrNotForSale) {
		t.Fatalf("deckslot.3 without 2 = %v", err)
	}
	if _, err := s.Buy(ctx, a, "deckslot.2"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Buy(ctx, a, "palette.neon"); err != nil {
		t.Fatal(err)
	}
	if l, _ := s.Equip(ctx, a, "palette.neon"); l.Palette != 1 {
		t.Fatalf("palette block = %d", l.Palette)
	}
	me, _ := s.Me(ctx, a)
	if me.DeckSlots != 2 {
		t.Fatalf("deck slots = %d", me.DeckSlots)
	}
}

func TestConcurrentBuysNeverOverspend(t *testing.T) {
	s := newTestService(t)
	a := newProfile(t, s)
	setWallet(t, s, a, 700, 0) // enough for about two 300-ish items
	items := []string{"paper.grid", "paper.sticky", "pen.brush", "pen.fountain", "frame.wood", "frame.doodle"}
	var wg sync.WaitGroup
	var mu sync.Mutex
	spent := 0
	for _, it := range items {
		wg.Go(func() {
			if _, err := s.Buy(ctx, a, it); err == nil {
				mu.Lock()
				spent += PriceOn(ItemByID(it), Day(time.Now()))
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	me, _ := s.Me(ctx, a)
	if me.Ink < 0 || me.Ink != 700-spent {
		t.Fatalf("ink = %d, spent %d", me.Ink, spent)
	}
}

func TestSketchbookNoDuplicates(t *testing.T) {
	s := newTestService(t)
	a := newProfile(t, s)
	pool := sketchbookPool()
	setWallet(t, s, a, InkSketchbook*len(pool), 0)
	got := map[string]bool{}
	for range pool {
		item, _, err := s.Sketchbook(ctx, a)
		if err != nil {
			t.Fatal(err)
		}
		if got[item] {
			t.Fatalf("duplicate %s", item)
		}
		got[item] = true
	}
	if _, _, err := s.Sketchbook(ctx, a); !errors.Is(err, ErrNothingLeft) {
		t.Fatalf("exhausted = %v", err)
	}
	if n, _ := s.SketchbookLeft(ctx, a); n != 0 {
		t.Fatalf("left = %d", n)
	}
}

func TestFeaturedDeterministic(t *testing.T) {
	a, b := Featured("2026-11-28"), Featured("2026-11-28")
	if len(a) != FeaturedCount || !slices.Equal(a, b) {
		t.Fatalf("featured %v %v", a, b)
	}
	it := ItemByID(a[0])
	if p := PriceOn(it, "2026-11-28"); p >= it.Price {
		t.Fatalf("featured price %d >= %d", p, it.Price)
	}
}

func TestDayBoundary(t *testing.T) {
	// 19:59 UTC is 23:59 in Tbilisi; 20:00 UTC is the next day.
	if d := Day(time.Date(2026, 11, 28, 19, 59, 0, 0, time.UTC)); d != "2026-11-28" {
		t.Fatal(d)
	}
	if d := Day(time.Date(2026, 11, 28, 20, 0, 0, 0, time.UTC)); d != "2026-11-29" {
		t.Fatal(d)
	}
	if n := NextDay(time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)); !n.Equal(time.Date(2026, 11, 28, 20, 0, 0, 0, time.UTC)) {
		t.Fatal(n)
	}
}

func TestRecoveryCode(t *testing.T) {
	s := newTestService(t)
	a := newProfile(t, s)
	code, err := s.NewRecoveryCode(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Redeem(ctx, "INK-00000-00000-00000-00000"); !errors.Is(err, ErrBadCode) {
		t.Fatalf("bad code = %v", err)
	}
	cred, err := s.Redeem(ctx, " ink "+code[4:]) // lowercase prefix, spaces
	if err != nil {
		t.Fatal(err)
	}
	if id, err := s.Authenticate(ctx, cred); err != nil || id != a {
		t.Fatalf("redeemed auth = %s %v", id, err)
	}
	// A new code replaces the old one.
	if _, err := s.NewRecoveryCode(ctx, a); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Redeem(ctx, code); !errors.Is(err, ErrBadCode) {
		t.Fatalf("old code still works: %v", err)
	}
}

func TestDecks(t *testing.T) {
	s := newTestService(t)
	a := newProfile(t, s)
	if err := s.SaveDeck(ctx, a, Deck{Slot: 1, Name: "Food", Words: []string{"apple", " Apple ", "pear", ""}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveDeck(ctx, a, Deck{Slot: 2, Name: "More", Words: []string{"x"}}); !errors.Is(err, ErrNotOwned) {
		t.Fatalf("slot 2 = %v", err)
	}
	decks, slots, err := s.Decks(ctx, a)
	if err != nil || slots != 1 || len(decks) != 1 || len(decks[0].Words) != 2 {
		t.Fatalf("decks = %+v %d %v", decks, slots, err)
	}
	if err := s.SaveDeck(ctx, a, Deck{Slot: 1}); err != nil {
		t.Fatal(err)
	}
	if decks, _, _ := s.Decks(ctx, a); len(decks) != 0 {
		t.Fatal("deck not deleted")
	}
}

func TestDiscordLink(t *testing.T) {
	s := newTestService(t)
	a, b := newProfile(t, s), newProfile(t, s)
	if o, _, err := s.linkDiscord(ctx, a, "111", ""); err != nil || o != DiscordLinked {
		t.Fatalf("link = %s %v", o, err)
	}
	if o, _, _ := s.linkDiscord(ctx, a, "111", ""); o != DiscordSame {
		t.Fatalf("relink = %s", o)
	}
	if o, _, _ := s.linkDiscord(ctx, a, "222", ""); o != DiscordTaken {
		t.Fatalf("other account = %s", o)
	}
	o, cred, err := s.linkDiscord(ctx, b, "111", "")
	if err != nil || o != DiscordSwitched {
		t.Fatalf("switch = %s %v", o, err)
	}
	if id, err := s.Authenticate(ctx, cred); err != nil || id != a {
		t.Fatalf("switched cred = %s %v", id, err)
	}
	// State round-trip.
	s.DiscordStored = func() DiscordConfig { return DiscordConfig{ClientID: "c", ClientSecret: "s"} }
	u, nonce, err := s.DiscordStart(a, "http://x/cb")
	if err != nil || u == "" {
		t.Fatal(err)
	}
	st := u[bytes.Index([]byte(u), []byte("state="))+6:]
	_ = st
	if _, ok := s.checkState("bad", nonce); ok {
		t.Fatal("bad state accepted")
	}
	tok := s.putClaim(claim{Outcome: DiscordLinked})
	if o, _, ok := s.TakeClaim(tok); !ok || o != DiscordLinked {
		t.Fatal("claim")
	}
	if _, _, ok := s.TakeClaim(tok); ok {
		t.Fatal("claim reused")
	}
}

func TestAdminOps(t *testing.T) {
	s := newTestService(t)
	a := newProfile(t, s)
	w, err := s.Grant(ctx, a, 100, 2, "event")
	if err != nil || w.Ink != 100 || w.Nibs != 2 {
		t.Fatalf("grant = %+v %v", w, err)
	}
	if w, _ := s.Grant(ctx, a, -500, 0, "fix"); w.Ink != 0 {
		t.Fatalf("negative grant went below 0: %+v", w)
	}
	ap, err := s.AdminProfile(ctx, a)
	if err != nil || len(ap.Ledger) != 2 {
		t.Fatalf("admin profile = %+v %v", ap, err)
	}
	st, err := s.Stats(ctx)
	if err != nil || st.Profiles != 1 {
		t.Fatalf("stats = %+v %v", st, err)
	}
	var buf bytes.Buffer
	if err := s.Backup(ctx, &buf); err != nil || buf.Len() == 0 || !bytes.HasPrefix(buf.Bytes(), []byte("SQLite format 3")) {
		t.Fatalf("backup = %d bytes, %v", buf.Len(), err)
	}
	if err := s.Delete(ctx, a); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Me(ctx, a); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted me = %v", err)
	}
}

func TestCatalogSane(t *testing.T) {
	blocks := map[int]bool{}
	for _, it := range Catalog {
		if it.buyable() && (it.Currency != Ink && it.Currency != Nib) {
			t.Errorf("%s: bad currency", it.ID)
		}
		if it.Slot == SlotPalette && !it.Free {
			if it.Block < 1 || it.Block > PaletteBlocks || blocks[it.Block] {
				t.Errorf("%s: bad palette block", it.ID)
			}
			blocks[it.Block] = true
		}
	}
	for slot, id := range Defaults {
		if it := ItemByID(id); it == nil || it.Slot != slot || !it.Free {
			t.Errorf("default %s=%s", slot, id)
		}
	}
	if len(sketchbookPool()) < 10 {
		t.Error("sketchbook pool too small")
	}
}
