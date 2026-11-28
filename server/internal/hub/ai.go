package hub

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"inkalibi/internal/ai"
	"inkalibi/internal/game"
	"inkalibi/internal/proto"
)

const (
	aiIdle    = "idle"
	aiLoading = "loading"
	aiReady   = "ready"
	aiError   = "error"

	aiRoomInterval = 20 * time.Second
	aiTimeout      = 60 * time.Second  // helpers, clues, recap
	aiBatchTimeout = 120 * time.Second // a 40-prompt batch (DeepSeek can be slow)
	aiCacheTTL     = time.Hour
	aiCacheMax     = 1000
	aiPromptCount  = 40
	aiMinPrompts   = 5

	// The judge must answer inside the game's hold (game.JudgeHoldSec).
	aiJudgeTimeout = 7 * time.Second
	// aiClueAhead is how many upcoming deck words one clue request covers.
	aiClueAhead = 10
)

// AI features, the first part of every cache key.
const (
	featPrompts   = "prompts"
	featClue      = "clue"
	featJudge     = "judge"
	featRecap     = "recap"
	featHelpers   = "helpers"   // host word helpers (sub-capped)
	featTranslate = "translate" // chat translation (sub-capped)
	featPack      = "pack"      // admin event pack generation
)

// aiService is the hub-wide part of the AI features: availability, the
// hourly call budget shared by every feature, and the result cache keyed by
// (feature, lang, input). Goroutine-safe.
type aiService struct {
	gen        *ai.Generator
	maxPerHour int

	mu    sync.Mutex
	calls []time.Time
	sub   map[string][]time.Time // calls per sub-capped feature (subCap)
	cache map[string]aiCached
}

// aiCached is one cached result; which fields are set depends on the feature.
type aiCached struct {
	prompts []string
	twins   [][2]string
	clues   map[string]string // prompts: prompt -> clue
	text    string            // clue, recap
	ok      bool              // judge verdict
	at      time.Time
}

func newAIService(gen *ai.Generator, maxPerHour int) *aiService {
	return &aiService{gen: gen, maxPerHour: maxPerHour, cache: make(map[string]aiCached)}
}

func (s *aiService) available() bool { return s.gen != nil && s.gen.Available() }

func (s *aiService) pruneCalls(now time.Time) {
	i := 0
	for i < len(s.calls) && now.Sub(s.calls[i]) >= time.Hour {
		i++
	}
	s.calls = append(s.calls[:0], s.calls[i:]...)
}

// reserve takes one call from the hourly budget. Every AI call goes through it.
func (s *aiService) reserve(now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneCalls(now)
	if len(s.calls) >= s.maxPerHour {
		return false
	}
	s.calls = append(s.calls, now)
	return true
}

func (s *aiService) callsLastHour(now time.Time) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneCalls(now)
	return len(s.calls)
}

func (s *aiService) get(key string, now time.Time) (aiCached, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.cache[key]
	if !ok || now.Sub(e.at) >= aiCacheTTL {
		return aiCached{}, false
	}
	return e, true
}

func (s *aiService) put(key string, e aiCached) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, v := range s.cache {
		if e.at.Sub(v.at) >= aiCacheTTL {
			delete(s.cache, k)
		}
	}
	if _, ok := s.cache[key]; !ok && len(s.cache) >= aiCacheMax {
		var oldest string
		var at time.Time
		for k, v := range s.cache {
			if oldest == "" || v.at.Before(at) {
				oldest, at = k, v.at
			}
		}
		delete(s.cache, oldest)
	}
	s.cache[key] = e
}

// aiKey is the cache key of a feature's result: feature, language and the
// (case-folded, trimmed) inputs.
func aiKey(feature, lang string, input ...string) string {
	parts := []string{feature, lang}
	for _, in := range input {
		parts = append(parts, strings.ToLower(strings.TrimSpace(in)))
	}
	return strings.Join(parts, "\x00")
}

// promptsKey identifies an AI prompt batch.
func promptsKey(lang, kind, theme string) string { return aiKey(featPrompts, lang, kind, theme) }

// aiFeatures reports which AI features can be used right now: the key is set,
// the admin's master switch is on, and the feature's own switch is on.
func (h *Hub) aiFeatures() game.AIFeatures {
	if !h.aiAvailable() {
		return game.AIFeatures{}
	}
	f := h.config().AIFeatures
	return game.AIFeatures{Clues: f.Clues, Scenes: f.Scenes, Judge: f.Judge, Recap: f.Recap, Helpers: f.Helpers, Translate: f.Translate}
}

// goAI runs call off the room goroutine (bounded by timeout and the room's
// lifetime, panics caught) and posts the event it returns back to the room;
// failed builds the event for a panic.
func (r *room) goAI(timeout time.Duration, call func(ctx context.Context) any, failed func(error) any) {
	ctx := r.ctx
	go func() {
		var ev any
		func() {
			defer func() {
				if p := recover(); p != nil {
					ev = failed(fmt.Errorf("ai panic: %v", p))
				}
			}()
			cctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			ev = call(cctx)
		}()
		r.post(ev)
	}()
}

// ---- prompt batches --------------------------------------------------------

// roomAI is the per-room AI prompt state (room goroutine only).
type roomAI struct {
	status     string
	key        string
	theme      string
	prompts    []string
	twins      [][2]string
	clues      map[string]string
	lastLaunch time.Time
	gen        int // id of the latest generation; stale results are ignored
}

type aiResult struct {
	gen   int
	key   string
	batch ai.Batch
	err   error
}

func (r *room) aiView() game.AIView {
	v := game.AIView{Available: r.h.aiAvailable(), Status: r.ai.status, Theme: r.ai.theme, Features: r.h.aiFeatures()}
	if r.ai.status == aiReady {
		v.Count = len(r.ai.prompts)
	}
	return v
}

// aiKind is the prompt kind the room's AI batch uses: scenes only while the
// admin allows them, else single words.
func (r *room) aiKind() string {
	if r.settings.AIKind == game.AIScenes && r.h.aiFeatures().Scenes {
		return ai.KindScenes
	}
	return ai.KindWords
}

// aiPromptsKey is the cache key of the batch the current settings ask for.
func (r *room) aiPromptsKey() string {
	return promptsKey(r.settings.Lang, r.aiKind(), r.settings.AITheme)
}

// maybeStartAI starts a generation for the current settings if needed and
// allowed. requester (may be nil) is told about the per-room rate limit.
func (r *room) maybeStartAI(now time.Time, requester *client) {
	s := r.settings
	key := r.aiPromptsKey()
	if (r.ai.status == aiReady || r.ai.status == aiLoading) && r.ai.key == key {
		return
	}
	if !r.h.aiAvailable() {
		return // view shows ai.available=false; start falls back to packs
	}
	if c, ok := r.h.ai.get(key, now); ok {
		r.ai.gen++ // invalidate any running generation
		r.ai.status, r.ai.key, r.ai.theme = aiReady, key, s.AITheme
		r.ai.prompts, r.ai.twins, r.ai.clues = c.prompts, c.twins, c.clues
		r.dirty = true
		return
	}
	if !r.ai.lastLaunch.IsZero() && now.Sub(r.ai.lastLaunch) < aiRoomInterval {
		if requester != nil {
			requester.sendError(proto.ErrRateLimited)
		}
		return
	}
	if requester != nil && !r.h.aiLimit.allow(requester.ip, now) {
		requester.sendError(proto.ErrRateLimited)
		return
	}
	if !r.h.ai.reserve(now) {
		r.ai.gen++
		r.ai.status, r.ai.key, r.ai.theme = aiError, key, s.AITheme
		r.ai.prompts, r.ai.twins, r.ai.clues = nil, nil, nil
		r.dirty = true
		if requester != nil {
			requester.sendError(proto.ErrRateLimited)
		}
		return
	}
	r.ai.gen++
	id := r.ai.gen
	r.ai.status, r.ai.key, r.ai.theme = aiLoading, key, s.AITheme
	r.ai.prompts, r.ai.twins, r.ai.clues = nil, nil, nil
	r.ai.lastLaunch = now
	r.dirty = true

	gen, lang, kind, theme := r.h.cfg.AI, s.Lang, r.aiKind(), s.AITheme
	r.goAI(aiBatchTimeout, func(ctx context.Context) any {
		b, err := gen.GenerateBatch(ctx, lang, kind, theme, aiPromptCount)
		return aiResult{gen: id, key: key, batch: b, err: err}
	}, func(err error) any { return aiResult{gen: id, key: key, err: err} })
}

func (r *room) handleAIResult(e aiResult, now time.Time) {
	if e.gen != r.ai.gen {
		return
	}
	if e.err == nil && len(e.batch.Prompts) < aiMinPrompts {
		e.err = fmt.Errorf("only %d prompts", len(e.batch.Prompts))
	}
	if e.err != nil {
		r.log.Warn("AI generation failed", "err", e.err)
		r.ai.status, r.ai.prompts, r.ai.twins, r.ai.clues = aiError, nil, nil, nil
		r.dirty = true
		return
	}
	b := e.batch
	r.ai.status, r.ai.prompts, r.ai.twins, r.ai.clues = aiReady, b.Prompts, b.Twins, b.Clues
	r.h.ai.put(e.key, aiCached{prompts: b.Prompts, twins: b.Twins, clues: b.Clues, at: now})
	r.dirty = true
}
