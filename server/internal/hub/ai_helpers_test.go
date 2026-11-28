package hub

import (
	"slices"
	"strings"
	"testing"
	"time"

	"inkalibi/internal/game"
	"inkalibi/internal/store"
)

func wordsOf(m wsMsg) []string {
	var out []string
	ws, _ := m.raw["words"].([]any)
	for _, w := range ws {
		s, _ := w.(string)
		out = append(out, s)
	}
	return out
}

func TestAISubCaps(t *testing.T) {
	s := newAIService(nil, 8) // sub-cap 2 each
	now := time.Unix(1000, 0)
	for _, f := range []string{featHelpers, featTranslate} {
		if !s.reserveFor(f, now) || !s.reserveFor(f, now) {
			t.Fatalf("%s refused under its cap", f)
		}
		if s.reserveFor(f, now) {
			t.Fatalf("%s over its sub-cap", f)
		}
	}
	// the rest of the budget is still there for clues, the judge and recaps
	for i := range 4 {
		if !s.reserve(now) {
			t.Fatalf("core call %d refused", i)
		}
	}
	if s.reserve(now) || s.callsLastHour(now) != 8 {
		t.Fatal("total budget")
	}
	// sub-caps refill after an hour, and a full budget blocks them too
	later := now.Add(time.Hour)
	if !s.reserveFor(featHelpers, later) {
		t.Fatal("sub-cap not refilled")
	}
	full := newAIService(nil, 8)
	for range 8 {
		full.reserve(now)
	}
	if full.reserveFor(featTranslate, now) {
		t.Fatal("sub-capped call over the total budget")
	}
	if newAIService(nil, 200).subCap(featHelpers) != 50 || newAIService(nil, 2).subCap(featTranslate) != 1 || s.subCap(featClue) != 0 {
		t.Fatal("sub-cap sizes")
	}
}

func TestAIWordsHelpers(t *testing.T) {
	f := newFakeAI(t)
	h, srv := newTestHubAI(t, f.gen())
	code, cs := threePlayers(t, srv)
	host := cs[0]
	if v := host.nextState("features", 5*time.Second, func(game.RoomView) bool { return true }); !v.AI.Features.Helpers || !v.AI.Features.Translate {
		t.Fatalf("features %+v", v.AI.Features)
	}
	req := func(c *testClient, action string, words []string, lang string) {
		m := map[string]any{"t": "aiwords", "action": action, "words": words}
		if lang != "" {
			m["lang"] = lang
		}
		c.sendJSON(m)
	}
	// host only
	req(cs[1], "suggest", []string{"mask"}, "")
	cs[1].expectError("not_host")
	// bad requests
	req(host, "suggest", nil, "")
	host.expectError("bad_request")
	req(host, "shuffle", []string{"mask"}, "")
	host.expectError("bad_request")
	many := make([]string, 101)
	for i := range many {
		many[i] = "w"
	}
	req(host, "suggest", many, "")
	host.expectError("bad_request")
	req(host, "suggest", []string{strings.Repeat("x", 81)}, "")
	host.expectError("bad_request")
	req(host, "suggest", []string{"mask"}, "fr")
	host.expectError("bad_request")

	// suggest: words already in the list are dropped
	req(host, "suggest", []string{"mask", "cape"}, "")
	m := host.nextType("aiwords")
	if m.raw["action"] != "suggest" || m.raw["lang"] != "en" || strings.Join(wordsOf(m), "|") != "pumpkin|ghost" {
		t.Fatalf("suggest %s", m.data)
	}
	// one call per 20 s per room ...
	req(host, "suggest", []string{"cape"}, "")
	host.expectError("rate_limited")
	// ... but a cached answer is free
	req(host, "suggest", []string{"mask", "cape"}, "")
	if m := host.nextType("aiwords"); strings.Join(wordsOf(m), "|") != "pumpkin|ghost" {
		t.Fatalf("cached %s", m.data)
	}
	if f.n("suggest") != 1 {
		t.Fatalf("suggest calls %d", f.n("suggest"))
	}
	// translate (into the other language by default)
	roomOf(t, h, code, func(r *room, now time.Time) { r.words.last = now.Add(-aiWordsInterval) })
	req(host, "translate", []string{"cat", "dog"}, "")
	m = host.nextType("aiwords")
	if m.raw["action"] != "translate" || m.raw["lang"] != "ka" || strings.Join(wordsOf(m), "|") != "კატა|ძაღლი" {
		t.Fatalf("translate %s", m.data)
	}
	if u := f.user("translatewords"); !strings.Contains(u, `"from":"en`) || !strings.Contains(u, `"cat"`) {
		t.Fatalf("translate request %s", u)
	}

	// lobby only
	roomOf(t, h, code, func(r *room, now time.Time) { r.words.last = time.Time{} })
	startWith(t, cs, game.DefaultSettings("en"))
	req(host, "suggest", []string{"sun"}, "")
	host.expectError("bad_phase")

	// switched off
	feats := store.DefaultAIFeatures()
	feats.Helpers = false
	h.SetAIFeatures(feats)
	_, cs2 := threePlayers(t, srv)
	if v := cs2[0].nextState("features", 5*time.Second, func(game.RoomView) bool { return true }); v.AI.Features.Helpers || !v.AI.Features.Translate {
		t.Fatalf("features %+v", v.AI.Features)
	}
	req(cs2[0], "suggest", []string{"sun"}, "")
	cs2[0].expectError("ai_unavailable")
}

func TestAIWordsUnavailableWithoutKey(t *testing.T) {
	_, srv := newTestHub(t)
	_, cs := threePlayers(t, srv)
	cs[0].sendJSON(map[string]any{"t": "aiwords", "action": "suggest", "words": []string{"sun"}})
	cs[0].expectError("ai_unavailable")
	cs[0].sendJSON(map[string]any{"t": "translate", "id": 1})
	cs[0].expectError("ai_unavailable")
}

// chatID sends text on channel from c and returns the id the room gave it.
func chatID(t *testing.T, c *testClient, text, channel string) int64 {
	t.Helper()
	c.sendJSON(map[string]any{"t": "chat", "text": text, "channel": channel})
	m := c.next("own chat", 5*time.Second, func(m wsMsg) bool { return m.t == "chat" && m.raw["text"] == text })
	return int64(m.raw["id"].(float64))
}

func TestTranslateVisibility(t *testing.T) {
	f := newFakeAI(t)
	h, srv := newTestHubAI(t, f.gen())
	code, cs := threePlayers(t, srv)
	four := dial(t, srv)
	hello(four, "join", code, "Four", "")
	cs = append(cs, four)
	s := game.DefaultSettings("en")
	s.RevealSec = 30
	vs := startWith(t, cs, s)
	imp := impostorIndex(t, vs)
	var crew []int
	for i := range cs {
		if i != imp {
			crew = append(crew, i)
		}
	}
	translate := func(c *testClient, id int64) { c.sendJSON(map[string]any{"t": "translate", "id": id}) }

	// impostor channel: refused for a crew member, answered for the impostor
	impMsg := chatID(t, cs[imp], "hello team", "imp")
	translate(cs[crew[0]], impMsg)
	cs[crew[0]].expectError("bad_request")
	translate(cs[imp], impMsg)
	m := cs[imp].nextType("translation")
	if int64(m.raw["id"].(float64)) != impMsg || m.raw["text"] != "გამარჯობა" || m.raw["lang"] != "ka" {
		t.Fatalf("translation %s", m.data)
	}
	// a wrong channel hint and unknown ids are refused
	cs[imp].sendJSON(map[string]any{"t": "translate", "id": impMsg, "channel": "all"})
	cs[imp].expectError("bad_request")
	translate(cs[imp], 9999)
	cs[imp].expectError("bad_request")
	cs[imp].sendJSON(map[string]any{"t": "translate", "id": "x"})
	cs[imp].expectError("bad_request")

	// ghost channel: refused for the living, answered for the dead
	deadIdx := crew[0]
	roomOf(t, h, code, func(r *room, now time.Time) {
		r.g.Eliminate(vs[deadIdx].Me.ID, now)
		r.dirty = true
	})
	ghostMsg := chatID(t, cs[deadIdx], "boo from beyond", "all")
	translate(cs[crew[1]], ghostMsg)
	cs[crew[1]].expectError("bad_request")
	translate(cs[deadIdx], ghostMsg)
	if m := cs[deadIdx].nextType("translation"); m.raw["text"] != "გამარჯობა" {
		t.Fatalf("ghost translation %s", m.data)
	}
	if f.n("translate") != 2 {
		t.Fatalf("translate calls %d", f.n("translate"))
	}
	// everyone may translate the open channel; the same text is cached
	allMsg := chatID(t, cs[crew[1]], "hello team", "all")
	translate(cs[crew[2]], allMsg)
	if m := cs[crew[2]].nextType("translation"); m.raw["text"] != "გამარჯობა" {
		t.Fatalf("all translation %s", m.data)
	}
	if f.n("translate") != 2 {
		t.Fatal("cached translation asked again")
	}
	// Georgian text goes to English
	kaMsg := chatID(t, cs[crew[2]], "გამარჯობა ყველას", "all")
	translate(cs[crew[1]], kaMsg)
	if m := cs[crew[1]].nextType("translation"); m.raw["text"] != "hello" || m.raw["lang"] != "en" {
		t.Fatalf("ka→en %s", m.data)
	}
	// per-player limit: burst 3, then 1 per 4 s (cached answers are free)
	time.Sleep(time.Second) // the chat limit (burst 4) refills
	var ids []int64
	for i := range 4 {
		ids = append(ids, chatID(t, cs[imp], "note "+string(rune('a'+i)), "imp"))
	}
	for _, id := range ids {
		translate(cs[imp], id)
	}
	got, limited := 0, 0
	for got+limited < 4 {
		m := cs[imp].next("answers", 5*time.Second, func(m wsMsg) bool { return m.t == "translation" || m.t == "error" })
		if m.t == "translation" {
			got++
		} else if m.raw["code"] == "rate_limited" {
			limited++
		} else {
			t.Fatalf("unexpected %s", m.data)
		}
	}
	if got != 2 || limited != 2 { // one token went on the first imp translation above
		t.Fatalf("translations %d, limited %d", got, limited)
	}
}

func TestTranslateOff(t *testing.T) {
	f := newFakeAI(t)
	h, srv := newTestHubAI(t, f.gen())
	feats := store.DefaultAIFeatures()
	feats.Translate = false
	h.SetAIFeatures(feats)
	_, cs := threePlayers(t, srv)
	id := chatID(t, cs[1], "hello", "all")
	cs[0].sendJSON(map[string]any{"t": "translate", "id": id})
	cs[0].expectError("ai_unavailable")
	if f.n("translate") != 0 {
		t.Fatal("translated although off")
	}
}

func TestEventPacksInRooms(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	h, srv := newTestHubCfg(t, Config{Store: st, MaxConnsPerIP: 1000, MaxRoomsPerIP: 1000, ConnPerSec: 1000, ConnBurst: 1000, LookupPerSec: 1000, LookupBurst: 1000})
	_, cs := threePlayers(t, srv)
	words := []string{"mask", "pumpkin", "ghost", "witch", "cauldron"}
	p, err := h.SaveEventPack(store.EventPack{Name: "Halloween", EN: store.PackWords{Words: words}, KA: store.PackWords{Words: []string{"ნიღაბი"}}})
	if err != nil || p.ID != "halloween" {
		t.Fatalf("save %+v %v", p, err)
	}
	catID := EventCategoryPrefix + p.ID
	hasCat := func(v game.RoomView) bool {
		return slices.ContainsFunc(v.Categories, func(c game.CategoryInfo) bool { return c.ID == catID && c.Event && c.Count == 5 })
	}
	cs[0].nextState("event category", 5*time.Second, hasCat) // live rooms are refreshed
	// a deck of only the event pack
	s := game.DefaultSettings("en")
	s.Categories = []string{catID}
	s.RevealSec = 3
	vs := startWith(t, cs, s)
	crew := vs[(impostorIndex(t, vs)+1)%3]
	if !slices.Contains(words, crew.Me.Prompt) || crew.Me.Category != "Halloween" {
		t.Fatalf("prompt %q (%s)", crew.Me.Prompt, crew.Me.Category)
	}

	// a restart loads the packs from packs.json
	st2, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, srv2 := newTestHubCfg(t, Config{Store: st2, MaxConnsPerIP: 1000, MaxRoomsPerIP: 1000, ConnPerSec: 1000, ConnBurst: 1000, LookupPerSec: 1000, LookupBurst: 1000})
	_, cs2 := threePlayers(t, srv2)
	cs2[0].nextState("event category after restart", 5*time.Second, hasCat)

	// deleting removes it from live rooms
	if err := h.DeleteEventPack(p.ID); err != nil {
		t.Fatal(err)
	}
	if h.DeleteEventPack(p.ID) == nil {
		t.Fatal("deleted twice")
	}
	_, cs3 := threePlayers(t, srv)
	if v := cs3[0].nextState("no category", 5*time.Second, func(game.RoomView) bool { return true }); hasCat(v) {
		t.Fatal("deleted pack still offered")
	}
}
