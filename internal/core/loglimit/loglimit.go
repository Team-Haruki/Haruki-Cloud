// Package loglimit keeps repeated log lines rare: the same key is let through
// at most once per interval.
package loglimit

import (
	"sync"
	"time"
)

// Limiter remembers when each key was last let through. It is safe for
// concurrent use.
type Limiter struct {
	interval time.Duration
	size     int
	now      func() time.Time

	mu   sync.Mutex
	last map[string]time.Time
}

// New returns a limiter for one line per key and interval. It remembers at
// most size keys, so keys may contain client input. now is the clock; nil
// means time.Now.
func New(interval time.Duration, size int, now func() time.Time) *Limiter {
	if now == nil {
		now = time.Now
	}
	return &Limiter{interval: interval, size: size, now: now, last: make(map[string]time.Time)}
}

// Allow reports whether the line of key is due, and counts it as logged.
func (l *Limiter) Allow(key string) bool {
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	last, seen := l.last[key]
	if seen && now.Sub(last) < l.interval {
		return false
	}
	if !seen && len(l.last) >= l.size {
		l.evict(now)
	}
	l.last[key] = now
	return true
}

// evict drops the expired keys, or the oldest one when none has expired.
func (l *Limiter) evict(now time.Time) {
	oldest, found := "", false
	for key, last := range l.last {
		if now.Sub(last) >= l.interval {
			delete(l.last, key)
			continue
		}
		if !found || last.Before(l.last[oldest]) {
			oldest, found = key, true
		}
	}
	if len(l.last) >= l.size {
		delete(l.last, oldest)
	}
}
