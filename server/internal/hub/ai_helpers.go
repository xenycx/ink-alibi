package hub

import (
	"context"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"inkalibi/internal/ai"
	"inkalibi/internal/proto"
)

// The host's lobby word helpers (aiwords: suggest similar words, translate
// the custom list) and the chat translation (translate). Both answer only
// the requester, are optional (switch off ⇒ ai_unavailable, the buttons are
// hidden) and have their own share of the hourly budget so they can never
// starve the in-game features.

const (
	// aiWordsInterval: one word-helper call per room per 20 s (cached answers are free).
	aiWordsInterval = 20 * time.Second
	aiSuggestCount  = 20
	// Per player: one chat translation per 4 s, burst 3 (cached answers are free).
	translatePerSec = 0.25
	translateBurst  = 3
)

// subCap is the most calls per hour a capped feature may take from the
// shared budget: a quarter each, so helpers and translation together leave at
// least half of it to clues, the judge and recaps.
func (s *aiService) subCap(feature string) int {
	switch feature {
	case featHelpers, featTranslate:
		return max(1, s.maxPerHour/4)
	}
	return 0
}

// reserveFor is reserve with the feature's sub-cap (if any) on top.
func (s *aiService) reserveFor(feature string, now time.Time) bool {
	limit := s.subCap(feature)
	if limit == 0 {
		return s.reserve(now)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneCalls(now)
	if len(s.calls) >= s.maxPerHour {
		return false
	}
	if s.sub == nil {
		s.sub = make(map[string][]time.Time)
	}
	calls := s.sub[feature]
	i := 0
	for i < len(calls) && now.Sub(calls[i]) >= time.Hour {
		i++
	}
	calls = append(calls[:0], calls[i:]...)
	if len(calls) >= limit {
		s.sub[feature] = calls
		return false
	}
	s.sub[feature] = append(calls, now)
	s.calls = append(s.calls, now)
	return true
}

// ---- host word helpers -------------------------------------------------------

// roomWords is the per-room word helper state (room goroutine only).
type roomWords struct {
	last time.Time // last call started
	busy bool
}

type aiWordsResult struct {
	c      *client
	action string
	lang   string
	key    string
	words  []string
	err    error
}

// otherLang is the other game language.
func otherLang(lang string) string {
	if lang == "ka" {
		return "en"
	}
	return "ka"
}

// handleAIWords runs a word helper for the host (lobby only).
func (r *room) handleAIWords(c *client, p *player, m proto.ClientMsg, now time.Time) string {
	if !r.isHost(p) {
		return proto.ErrNotHost
	}
	if r.g != nil {
		return proto.ErrBadPhase
	}
	if !r.h.aiFeatures().Helpers {
		return proto.ErrAIUnavailable
	}
	if m.Action != proto.AIWordsSuggest && m.Action != proto.AIWordsTranslate {
		return proto.ErrBadRequest
	}
	if len(m.Words) == 0 || len(m.Words) > ai.MaxHelperInput {
		return proto.ErrBadRequest
	}
	words := make([]string, 0, len(m.Words))
	for _, w := range m.Words {
		w = strings.TrimSpace(w)
		if n := utf8.RuneCountInString(w); n < 1 || n > ai.MaxHelperRunes {
			return proto.ErrBadRequest
		}
		words = append(words, w)
	}
	if m.Lang != "" && m.Lang != "en" && m.Lang != "ka" {
		return proto.ErrBadRequest
	}
	phrases := r.settings.Phrases
	lang := r.settings.Lang // suggest: the language of the suggestions
	if m.Lang != "" {
		lang = m.Lang
	}
	if m.Action == proto.AIWordsTranslate && m.Lang == "" {
		lang = otherLang(r.settings.Lang) // translate: the target language
	}
	key := aiKey(featHelpers, lang, m.Action, strconv.FormatBool(phrases), strings.Join(words, "\n"))
	if e, ok := r.h.ai.get(key, now); ok {
		c.send(proto.AIWordsMsg(m.Action, lang, e.prompts))
		return ""
	}
	if r.words.busy || (!r.words.last.IsZero() && now.Sub(r.words.last) < aiWordsInterval) {
		return proto.ErrRateLimited
	}
	if !r.h.ai.reserveFor(featHelpers, now) {
		return proto.ErrRateLimited
	}
	r.words.last, r.words.busy = now, true
	gen, action := r.h.cfg.AI, m.Action
	r.goAI(aiTimeout, func(ctx context.Context) any {
		var out []string
		var err error
		if action == proto.AIWordsSuggest {
			out, err = gen.Suggest(ctx, lang, words, phrases, aiSuggestCount)
		} else {
			out, err = gen.TranslateWords(ctx, otherLang(lang), lang, words, phrases)
		}
		return aiWordsResult{c: c, action: action, lang: lang, key: key, words: out, err: err}
	}, func(err error) any { return aiWordsResult{c: c, action: action, lang: lang, err: err} })
	return ""
}

func (r *room) handleAIWordsResult(e aiWordsResult, now time.Time) {
	r.words.busy = false
	if e.err != nil {
		r.log.Warn("AI word helper failed", "action", e.action, "err", e.err)
	} else {
		r.h.ai.put(e.key, aiCached{prompts: e.words, at: now})
	}
	if r.members[e.c] == nil {
		return // the requester left
	}
	if e.err != nil {
		e.c.sendError(proto.ErrAIUnavailable)
		return
	}
	e.c.send(proto.AIWordsMsg(e.action, e.lang, e.words))
}

// ---- chat translation ------------------------------------------------------

type translateWaiter struct {
	c  *client
	id int64
}

type translateResult struct {
	key  string
	lang string
	text string
	err  error
}

// handleTranslate translates one chat message for p, but only one p can see
// right now (canSee: impostor channel for impostors, ghost channel for the
// dead and at gameover). Unknown or invisible messages are bad_request.
func (r *room) handleTranslate(c *client, p *player, m proto.ClientMsg, now time.Time) string {
	if !r.h.aiFeatures().Translate {
		return proto.ErrAIUnavailable
	}
	id, err := strconv.ParseInt(string(m.ID), 10, 64)
	if err != nil {
		return proto.ErrBadRequest
	}
	var e *ChatEntry
	for i := range r.chat {
		if r.chat[i].ID == id {
			e = &r.chat[i]
			break
		}
	}
	if e == nil || (m.Channel != "" && m.Channel != e.Channel) || !r.canSee(p, e.Channel, r.phase()) {
		return proto.ErrBadRequest
	}
	src := ai.DetectLang(e.Text)
	to := m.Lang
	if to == "" {
		to = otherLang(src)
	}
	if src == "" || (to != "en" && to != "ka") || to == src {
		return proto.ErrBadRequest
	}
	key := aiKey(featTranslate, to, e.Text)
	if ce, ok := r.h.ai.get(key, now); ok {
		c.send(proto.TranslationMsg(id, to, ce.text))
		return ""
	}
	if !p.translateRL.allow(now, 1) {
		return proto.ErrRateLimited
	}
	if ws, ok := r.translating[key]; ok {
		r.translating[key] = append(ws, translateWaiter{c: c, id: id})
		return ""
	}
	if !r.h.ai.reserveFor(featTranslate, now) {
		return proto.ErrRateLimited
	}
	if r.translating == nil {
		r.translating = make(map[string][]translateWaiter)
	}
	r.translating[key] = []translateWaiter{{c: c, id: id}}
	gen, text := r.h.cfg.AI, e.Text
	r.goAI(aiTimeout, func(ctx context.Context) any {
		out, err := gen.Translate(ctx, to, text)
		return translateResult{key: key, lang: to, text: out, err: err}
	}, func(err error) any { return translateResult{key: key, lang: to, err: err} })
	return ""
}

func (r *room) handleTranslateResult(e translateResult, now time.Time) {
	ws := r.translating[e.key]
	delete(r.translating, e.key)
	if e.err != nil {
		r.log.Warn("AI translation failed", "err", e.err)
	} else {
		r.h.ai.put(e.key, aiCached{text: e.text, at: now})
	}
	for _, w := range ws {
		if r.members[w.c] == nil {
			continue
		}
		if e.err != nil {
			w.c.sendError(proto.ErrAIUnavailable)
		} else {
			w.c.send(proto.TranslationMsg(w.id, e.lang, e.text))
		}
	}
}
