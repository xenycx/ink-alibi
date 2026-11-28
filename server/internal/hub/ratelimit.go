package hub

import (
	"sync"
	"time"
)

// bucket is a token bucket. It is not goroutine-safe; each owner (a read pump
// or the room goroutine) keeps its own.
type bucket struct {
	rate   float64 // tokens per second
	burst  float64
	tokens float64
	last   time.Time
}

func newBucket(rate, burst float64) *bucket {
	return &bucket{rate: rate, burst: burst, tokens: burst}
}

func (b *bucket) refill(now time.Time) {
	if !b.last.IsZero() {
		if dt := now.Sub(b.last).Seconds(); dt > 0 {
			b.tokens += dt * b.rate
			if b.tokens > b.burst {
				b.tokens = b.burst
			}
		}
	}
	b.last = now
}

// allow consumes n tokens if available.
func (b *bucket) allow(now time.Time, n float64) bool {
	b.refill(now)
	if b.tokens < n {
		return false
	}
	b.tokens -= n
	return true
}

// full reports whether the bucket has fully recovered (used to prune idle entries).
func (b *bucket) full(now time.Time) bool {
	b.refill(now)
	return b.tokens >= b.burst
}

// strokeLimiter limits binary frames per client: frames/s and points/s.
type strokeLimiter struct {
	frames *bucket
	points *bucket
}

const (
	strokeFramesPerSec = 80
	strokeFramesBurst  = 120
	strokePointsPerSec = 2500
	strokePointsBurst  = 2500
)

func newStrokeLimiter() *strokeLimiter {
	return &strokeLimiter{
		frames: newBucket(strokeFramesPerSec, strokeFramesBurst),
		points: newBucket(strokePointsPerSec, strokePointsBurst),
	}
}

// allow reports whether a frame carrying pts points may pass. A frame denied
// by the points bucket does not consume a frame token and vice versa.
func (l *strokeLimiter) allow(now time.Time, pts int) bool {
	l.frames.refill(now)
	l.points.refill(now)
	if l.frames.tokens < 1 || l.points.tokens < float64(pts) {
		return false
	}
	l.frames.tokens--
	l.points.tokens -= float64(pts)
	return true
}

// ipLimiter is a goroutine-safe keyed token bucket (e.g. room creations per IP).
type ipLimiter struct {
	mu        sync.Mutex
	rate      float64
	burst     float64
	m         map[string]*bucket
	lastPrune time.Time
}

func newIPLimiter(rate, burst float64) *ipLimiter {
	return &ipLimiter{rate: rate, burst: burst, m: make(map[string]*bucket)}
}

func (l *ipLimiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now.Sub(l.lastPrune) > time.Minute {
		l.lastPrune = now
		for k, b := range l.m {
			if b.full(now) {
				delete(l.m, k)
			}
		}
	}
	b := l.m[key]
	if b == nil {
		b = newBucket(l.rate, l.burst)
		l.m[key] = b
	}
	return b.allow(now, 1)
}

// exhausted reports whether key currently has less than one token, without
// consuming anything (for limits charged only on failure).
func (l *ipLimiter) exhausted(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.m[key]
	if b == nil {
		return false
	}
	b.refill(now)
	return b.tokens < 1
}

func (l *ipLimiter) size() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.m)
}
