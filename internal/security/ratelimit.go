package security

import (
	"math"
	"sync"
	"time"
)

type slidingBucket struct {
	windowStart time.Time
	prevCount   int
	currCount   int
	lastSeen    time.Time
}

// SlidingWindowLimiter implements a lightweight, thread-safe two-window sliding
// counter rate limiter keyed by (bucket, actorKey) with bounded memory via
// periodic stale-entry eviction.
type SlidingWindowLimiter struct {
	mu         sync.Mutex
	windowSize time.Duration
	entries    map[string]*slidingBucket
	lastSweep  time.Time
}

func NewSlidingWindowLimiter(windowSize time.Duration) *SlidingWindowLimiter {
	if windowSize <= 0 {
		windowSize = time.Minute
	}
	return &SlidingWindowLimiter{
		windowSize: windowSize,
		entries:    make(map[string]*slidingBucket),
		lastSweep:  time.Now().UTC(),
	}
}

// Allow checks whether the request from actorKey inside bucket fits within limit.
// Returns (allowed, retryAfterSeconds).
func (l *SlidingWindowLimiter) Allow(bucket, actorKey string, limit int, now time.Time) (bool, int) {
	if limit <= 0 {
		return true, 0
	}
	now = now.UTC()
	key := bucket + "|" + actorKey

	l.mu.Lock()
	defer l.mu.Unlock()

	if now.Sub(l.lastSweep) >= 2*l.windowSize {
		cutoff := now.Add(-2 * l.windowSize)
		for k, e := range l.entries {
			if e.lastSeen.Before(cutoff) {
				delete(l.entries, k)
			}
		}
		l.lastSweep = now
	}

	e, ok := l.entries[key]
	if !ok {
		l.entries[key] = &slidingBucket{
			windowStart: now,
			prevCount:   0,
			currCount:   1,
			lastSeen:    now,
		}
		return true, 0
	}

	elapsed := now.Sub(e.windowStart)
	if elapsed >= 2*l.windowSize {
		e.prevCount = 0
		e.currCount = 0
		e.windowStart = now
		elapsed = 0
	} else if elapsed >= l.windowSize {
		e.prevCount = e.currCount
		e.currCount = 0
		e.windowStart = e.windowStart.Add(l.windowSize)
		elapsed = now.Sub(e.windowStart)
	}

	weight := float64(l.windowSize-elapsed) / float64(l.windowSize)
	if weight < 0 {
		weight = 0
	} else if weight > 1 {
		weight = 1
	}

	effective := float64(e.prevCount)*weight + float64(e.currCount)
	if effective+1.0 > float64(limit) {
		retryAfter := int(math.Ceil((l.windowSize - elapsed).Seconds()))
		if retryAfter < 1 {
			retryAfter = 1
		}
		e.lastSeen = now
		return false, retryAfter
	}

	e.currCount++
	e.lastSeen = now
	return true, 0
}
