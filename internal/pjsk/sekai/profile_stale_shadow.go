package sekai

import (
	"container/list"
	"sync"
	"time"
)

const (
	// profileStaleShadowMaxAge is the oldest successful fetch the shadow
	// remembers; older keys count as having no stale profile.
	profileStaleShadowMaxAge = 6 * time.Hour
	// profileStaleShadowMaxKeys bounds the shadow; the least recently
	// stored key is dropped first.
	profileStaleShadowMaxKeys = 4096
)

// profileStaleShadow remembers, per cache key, when the last successful
// profile was fetched: metadata only, never the body. It outlives the cache
// entry (expiry, LRU or byte eviction, a later cached failure), so a miss can
// report how old a profile a stale-while-revalidate cache could have served.
// It is measurement only and never changes a lookup's result.
type profileStaleShadow struct {
	mu      sync.Mutex
	entries map[string]*list.Element
	order   *list.List // of *profileStaleShadowEntry, most recently stored first
}

type profileStaleShadowEntry struct {
	key       string
	fetchedAt time.Time
}

func newProfileStaleShadow() *profileStaleShadow {
	return &profileStaleShadow{entries: make(map[string]*list.Element), order: list.New()}
}

// record notes a successful fetch of key at fetchedAt.
func (s *profileStaleShadow) record(key string, fetchedAt time.Time) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if element, ok := s.entries[key]; ok {
		element.Value.(*profileStaleShadowEntry).fetchedAt = fetchedAt
		s.order.MoveToFront(element)
		return
	}
	s.entries[key] = s.order.PushFront(&profileStaleShadowEntry{key: key, fetchedAt: fetchedAt})
	for len(s.entries) > profileStaleShadowMaxKeys {
		oldest := s.order.Back()
		s.order.Remove(oldest)
		delete(s.entries, oldest.Value.(*profileStaleShadowEntry).key)
	}
}

// age reports how long ago key was last fetched successfully, if within
// profileStaleShadowMaxAge. A key past that age is dropped.
func (s *profileStaleShadow) age(key string, now time.Time) (time.Duration, bool) {
	if s == nil {
		return 0, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	element, ok := s.entries[key]
	if !ok {
		return 0, false
	}
	age := now.Sub(element.Value.(*profileStaleShadowEntry).fetchedAt)
	if age >= profileStaleShadowMaxAge {
		s.order.Remove(element)
		delete(s.entries, key)
		return 0, false
	}
	return max(age, 0), true
}

// profileStaleOperation names the trace operation of a miss that a stale
// profile of the given age could have answered. Trace operations carry only
// counts and durations, so the age bucket is part of the name.
func profileStaleOperation(age time.Duration) string {
	switch {
	case age < 5*time.Minute:
		return "sekai.profile_stale_available.lt5m"
	case age < 30*time.Minute:
		return "sekai.profile_stale_available.lt30m"
	case age < time.Hour:
		return "sekai.profile_stale_available.lt1h"
	default:
		return "sekai.profile_stale_available.lt6h"
	}
}
