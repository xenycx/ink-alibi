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
	aiTimeout      = 30 * time.Second
	aiCacheTTL     = time.Hour
	aiCacheMax     = 1000
	aiPromptCount  = 40
	aiMinPrompts   = 5
)

// aiService is the hub-wide part of AI generation: availability, the hourly
// call budget and the (lang, theme) result cache. Goroutine-safe.
type aiService struct {
	gen        *ai.Generator
	maxPerHour int

	mu    sync.Mutex
	calls []time.Time
	cache map[string]aiCached
}

type aiCached struct {
	prompts []string
	twins   [][2]string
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

// reserve takes one call from the hourly budget.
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
	if len(s.cache) >= aiCacheMax {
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

func aiKey(lang, theme string) string {
	return lang + "\x00" + strings.ToLower(strings.TrimSpace(theme))
}

// roomAI is the per-room AI state (room goroutine only).
type roomAI struct {
	status     string
	key        string
	theme      string
	prompts    []string
	twins      [][2]string
	lastLaunch time.Time
	gen        int // id of the latest generation; stale results are ignored
}

type aiResult struct {
	gen     int
	key     string
	prompts []string
	twins   [][2]string
	err     error
}

func (r *room) aiView() game.AIView {
	v := game.AIView{Available: r.h.aiAvailable(), Status: r.ai.status, Theme: r.ai.theme}
	if r.ai.status == aiReady {
		v.Count = len(r.ai.prompts)
	}
	return v
}

// maybeStartAI starts a generation for the current settings if needed and
// allowed. requester (may be nil) is told about the per-room rate limit.
func (r *room) maybeStartAI(now time.Time, requester *client) {
	s := r.settings
	key := aiKey(s.Lang, s.AITheme)
	if (r.ai.status == aiReady || r.ai.status == aiLoading) && r.ai.key == key {
		return
	}
	if !r.h.aiAvailable() {
		return // view shows ai.available=false; start falls back to packs
	}
	if c, ok := r.h.ai.get(key, now); ok {
		r.ai.gen++ // invalidate any running generation
		r.ai.status, r.ai.key, r.ai.theme = aiReady, key, s.AITheme
		r.ai.prompts, r.ai.twins = c.prompts, c.twins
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
		r.ai.prompts, r.ai.twins = nil, nil
		r.dirty = true
		if requester != nil {
			requester.sendError(proto.ErrRateLimited)
		}
		return
	}
	r.ai.gen++
	id := r.ai.gen
	r.ai.status, r.ai.key, r.ai.theme = aiLoading, key, s.AITheme
	r.ai.prompts, r.ai.twins = nil, nil
	r.ai.lastLaunch = now
	r.dirty = true

	gen, lang, theme, ctx := r.h.cfg.AI, s.Lang, s.AITheme, r.ctx
	go func() {
		res := aiResult{gen: id, key: key}
		func() {
			defer func() {
				if p := recover(); p != nil {
					res.err = fmt.Errorf("ai generator panic: %v", p)
				}
			}()
			cctx, cancel := context.WithTimeout(ctx, aiTimeout)
			defer cancel()
			res.prompts, res.twins, res.err = gen.Generate(cctx, lang, theme, aiPromptCount)
		}()
		r.post(res)
	}()
}

func (r *room) handleAIResult(e aiResult, now time.Time) {
	if e.gen != r.ai.gen {
		return
	}
	if e.err == nil && len(e.prompts) < aiMinPrompts {
		e.err = fmt.Errorf("only %d prompts", len(e.prompts))
	}
	if e.err != nil {
		r.log.Warn("AI generation failed", "err", e.err)
		r.ai.status, r.ai.prompts, r.ai.twins = aiError, nil, nil
		r.dirty = true
		return
	}
	r.ai.status, r.ai.prompts, r.ai.twins = aiReady, e.prompts, e.twins
	r.h.ai.put(e.key, aiCached{prompts: e.prompts, twins: e.twins, at: now})
	r.dirty = true
}
