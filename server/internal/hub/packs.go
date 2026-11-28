package hub

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"inkalibi/internal/ai"
	"inkalibi/internal/prompts"
	"inkalibi/internal/store"
)

// Admin event packs: prompt packs made in the console (usually AI-generated
// for an event theme, then reviewed). Each pack is one extra category
// "event-<id>" in every room's category picker: English words in English
// rooms, Georgian words in Georgian rooms. They are persisted in
// $DATA_DIR/packs.json and loaded into the prompt library at startup and on
// every change.

const (
	// EventCategoryPrefix starts the category id of every event pack.
	EventCategoryPrefix = "event-"

	packGenWords   = 40
	packGenTwins   = 10
	packGenTimeout = 90 * time.Second // synchronous admin request; Cloudflare cuts at 100 s
)

// EventPackDraft is a generated pack for the admin to review (not saved).
type EventPackDraft struct {
	Theme string          `json:"theme"`
	EN    store.PackWords `json:"en"`
	KA    store.PackWords `json:"ka"`
	// Failed lists the languages whose generation failed (the other half is usable).
	Failed []string `json:"failed,omitempty"`
}

// PackError is an event pack error with a code for the admin API.
type PackError struct{ code string }

func (e *PackError) Error() string { return "event pack: " + e.code }

// Code returns the error code.
func (e *PackError) Code() string { return e.code }

func packErr(code string) error { return &PackError{code: code} }

// Event pack error codes.
const (
	PackNotFound     = "not_found"
	PackBadName      = "bad_name"
	PackBadTheme     = "bad_theme"
	PackBadWords     = "bad_words"
	PackNoWords      = "no_words"
	PackTooMany      = "too_many_prompt_packs"
	PackAIOff        = "ai_unavailable"
	PackRateLimited  = "rate_limited"
	PackAIFailed     = "ai_failed"
	PackStorageError = "internal"
)

// eventPacks is the hub's pack list (the store's copy when persisting).
type eventPacks struct {
	mu    sync.Mutex // serialises changes (and their persistence)
	packs []store.EventPack
}

// loadEventPacks applies the stored packs to the library (hub.New).
func (h *Hub) loadEventPacks() {
	if st := h.cfg.Store; st != nil {
		h.packs.packs = st.EventPacks()
	}
	h.applyEventPacks(h.packs.packs)
}

// applyEventPacks replaces the library's extra categories with packs. Must
// be called with packs.mu held (or before the hub runs).
func (h *Hub) applyEventPacks(packs []store.EventPack) {
	for _, lang := range []string{"en", "ka"} {
		var cats []prompts.ExtraCategory
		for _, p := range packs {
			w := p.EN
			if lang == "ka" {
				w = p.KA
			}
			if len(w.Words) == 0 {
				continue
			}
			cats = append(cats, prompts.ExtraCategory{ID: EventCategoryPrefix + p.ID, Name: p.Name, Prompts: w.Words, Twins: w.Twins})
		}
		if err := h.lib.SetExtra(lang, cats); err != nil {
			h.log.Error("event packs: cannot use them", "lang", lang, "err", err)
		}
	}
}

// EventPacks implements AdminOps: every event pack, in saved order.
func (h *Hub) EventPacks() []store.EventPack {
	h.packs.mu.Lock()
	defer h.packs.mu.Unlock()
	out := make([]store.EventPack, len(h.packs.packs))
	copy(out, h.packs.packs)
	return out
}

// SaveEventPack implements AdminOps: create (empty ID: the id is made from
// the name) or replace a pack. The input is cleaned (whitespace, duplicates)
// and checked (name 1..32 runes, theme ≤ 60, words in their language's
// script, ≤ 200 words and 50 pairs per language, at least one word). Rooms
// see the change at once (their category list and new decks).
func (h *Hub) SaveEventPack(in store.EventPack) (store.EventPack, error) {
	p, err := cleanEventPack(in)
	if err != nil {
		return store.EventPack{}, err
	}
	h.packs.mu.Lock()
	defer h.packs.mu.Unlock()
	next := append([]store.EventPack(nil), h.packs.packs...)
	now := time.Now().UnixMilli()
	if in.ID == "" {
		if len(next) >= store.MaxEventPacks {
			return store.EventPack{}, packErr(PackTooMany)
		}
		p.ID = uniquePackID(slugify(p.Name), next)
		p.CreatedAt = now
		next = append(next, p)
	} else {
		i := packIndex(next, in.ID)
		if i < 0 {
			return store.EventPack{}, packErr(PackNotFound)
		}
		p.ID, p.CreatedAt = in.ID, next[i].CreatedAt
		next[i] = p
	}
	p.UpdatedAt = now
	next[packIndex(next, p.ID)] = p
	if err := h.commitPacks(next); err != nil {
		return store.EventPack{}, err
	}
	return p, nil
}

// DeleteEventPack implements AdminOps. Rooms that picked the pack simply
// lose that category.
func (h *Hub) DeleteEventPack(id string) error {
	h.packs.mu.Lock()
	defer h.packs.mu.Unlock()
	i := packIndex(h.packs.packs, id)
	if i < 0 {
		return packErr(PackNotFound)
	}
	next := append(append([]store.EventPack(nil), h.packs.packs[:i]...), h.packs.packs[i+1:]...)
	return h.commitPacks(next)
}

// commitPacks persists next, applies it to the library and refreshes every
// room. packs.mu must be held.
func (h *Hub) commitPacks(next []store.EventPack) error {
	if st := h.cfg.Store; st != nil {
		if err := st.SaveEventPacks(next); err != nil {
			h.log.Error("save event packs", "err", err)
			if errors.Is(err, store.ErrBadPack) {
				return packErr(PackBadWords)
			}
			return packErr(PackStorageError)
		}
	}
	h.packs.packs = next
	h.applyEventPacks(next)
	h.nudgeRooms()
	return nil
}

func packIndex(ps []store.EventPack, id string) int {
	for i, p := range ps {
		if p.ID == id {
			return i
		}
	}
	return -1
}

// GenerateEventPack implements AdminOps: asks the AI for ~40 single words
// and up to 10 twin pairs around theme, once in English and once in
// Georgian (two calls in parallel, both from the hourly budget). One
// language failing still returns the other (Failed names it).
func (h *Hub) GenerateEventPack(ctx context.Context, theme string) (EventPackDraft, error) {
	theme = ai.SanitizeTheme(theme)
	if theme == "" {
		return EventPackDraft{}, packErr(PackBadTheme)
	}
	if !h.ai.available() {
		return EventPackDraft{}, packErr(PackAIOff)
	}
	now := time.Now()
	if !h.ai.reserveFor(featPack, now) || !h.ai.reserveFor(featPack, now) {
		return EventPackDraft{}, packErr(PackRateLimited)
	}
	ctx, cancel := context.WithTimeout(ctx, packGenTimeout)
	defer cancel()
	type res struct {
		lang string
		b    ai.Batch
		err  error
	}
	ch := make(chan res, 2)
	for _, lang := range []string{"en", "ka"} {
		go func() {
			var out res
			defer func() {
				if p := recover(); p != nil {
					out = res{lang: lang, err: errors.New("ai panic")}
				}
				ch <- out
			}()
			b, err := h.cfg.AI.GenerateBatch(ctx, lang, ai.KindWords, theme, packGenWords)
			out = res{lang: lang, b: b, err: err}
		}()
	}
	d := EventPackDraft{Theme: theme, EN: store.PackWords{Words: []string{}, Twins: [][2]string{}}, KA: store.PackWords{Words: []string{}, Twins: [][2]string{}}}
	for range 2 {
		r := <-ch
		w := &d.EN
		if r.lang == "ka" {
			w = &d.KA
		}
		if r.err == nil {
			w.Words, w.Twins = cleanPackWords(r.lang, r.b.Prompts, r.b.Twins)
			if len(w.Twins) > packGenTwins {
				w.Twins = w.Twins[:packGenTwins]
			}
		}
		if r.err != nil || len(w.Words) == 0 {
			h.log.Warn("event pack generation failed", "lang", r.lang, "err", r.err)
			d.Failed = append(d.Failed, r.lang)
		}
	}
	if len(d.Failed) == 2 {
		return EventPackDraft{}, packErr(PackAIFailed)
	}
	return d, nil
}

// cleanPackWords keeps the valid generated words and pairs (silently).
func cleanPackWords(lang string, words []string, twins [][2]string) ([]string, [][2]string) {
	outW := []string{}
	seen := map[string]bool{}
	for _, w := range words {
		w = collapse(w)
		if packWordOK(w, lang) && !seen[strings.ToLower(w)] && len(outW) < store.MaxPackWords {
			seen[strings.ToLower(w)] = true
			outW = append(outW, w)
		}
	}
	outT := [][2]string{}
	for _, tw := range twins {
		a, b := collapse(tw[0]), collapse(tw[1])
		if packWordOK(a, lang) && packWordOK(b, lang) && !strings.EqualFold(a, b) && len(outT) < store.MaxPackTwins {
			outT = append(outT, [2]string{a, b})
		}
	}
	return outW, outT
}

// cleanEventPack normalises an admin's pack (whitespace, duplicate words
// and pairs dropped) and rejects anything invalid with a PackError.
func cleanEventPack(in store.EventPack) (store.EventPack, error) {
	p := store.EventPack{Name: collapse(in.Name), Theme: ai.SanitizeTheme(in.Theme)}
	if n := utf8.RuneCountInString(p.Name); n < 1 || n > store.MaxPackNameRunes {
		return p, packErr(PackBadName)
	}
	if utf8.RuneCountInString(collapse(in.Theme)) > store.MaxPackThemeRunes {
		return p, packErr(PackBadTheme)
	}
	for _, l := range []struct {
		lang string
		in   store.PackWords
		out  *store.PackWords
	}{{"en", in.EN, &p.EN}, {"ka", in.KA, &p.KA}} {
		seen := map[string]bool{}
		l.out.Words = []string{}
		for _, w := range l.in.Words {
			w = collapse(w)
			if w == "" || seen[strings.ToLower(w)] {
				continue
			}
			if !packWordOK(w, l.lang) {
				return p, packErr(PackBadWords)
			}
			seen[strings.ToLower(w)] = true
			l.out.Words = append(l.out.Words, w)
		}
		pairs := map[string]bool{}
		l.out.Twins = [][2]string{}
		for _, tw := range l.in.Twins {
			a, b := collapse(tw[0]), collapse(tw[1])
			if a == "" && b == "" {
				continue
			}
			if !packWordOK(a, l.lang) || !packWordOK(b, l.lang) || strings.EqualFold(a, b) {
				return p, packErr(PackBadWords)
			}
			k := strings.ToLower(a) + "\x00" + strings.ToLower(b)
			if strings.ToLower(b) < strings.ToLower(a) {
				k = strings.ToLower(b) + "\x00" + strings.ToLower(a)
			}
			if pairs[k] {
				continue
			}
			pairs[k] = true
			l.out.Twins = append(l.out.Twins, [2]string{a, b})
		}
		if len(l.out.Words) > store.MaxPackWords || len(l.out.Twins) > store.MaxPackTwins {
			return p, packErr(PackBadWords)
		}
	}
	if len(p.EN.Words) == 0 && len(p.KA.Words) == 0 {
		return p, packErr(PackNoWords)
	}
	return p, nil
}

// packWordOK: a valid pack word in the script of lang (Georgian words are
// mostly Mkhedruli; English words have no Georgian letters).
func packWordOK(w, lang string) bool {
	if !store.ValidPackWord(w) {
		return false
	}
	var letters, georgian int
	for _, r := range w {
		if unicode.IsLetter(r) {
			letters++
			if unicode.In(r, unicode.Georgian) {
				georgian++
			}
		}
	}
	if lang == "ka" {
		return georgian*2 > letters
	}
	return georgian == 0
}

// collapse trims, drops control/format characters and collapses whitespace.
func collapse(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			return ' '
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// slugify makes a pack id from a name: lowercase ASCII letters and digits,
// everything else becomes one '-'; at most 32 bytes; "pack" if nothing is left
// (e.g. a Georgian name).
func slugify(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			dash = false
		} else if b.Len() > 0 && !dash {
			b.WriteByte('-')
			dash = true
		}
		if b.Len() >= 32 {
			break
		}
	}
	s := strings.Trim(b.String(), "-")
	if s == "" {
		return "pack"
	}
	return s
}

// uniquePackID appends -2, -3, … to base until no pack uses it.
func uniquePackID(base string, ps []store.EventPack) string {
	id := base
	for n := 2; packIndex(ps, id) >= 0; n++ {
		id = base + "-" + strconv.Itoa(n)
	}
	return id
}
