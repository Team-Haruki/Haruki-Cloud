package connection

import (
	"sync"
	"time"
)

// expiringMaxEntries bounds an expiringMap: its keys are identities of clients.
const expiringMaxEntries = 10_000

// expiringMap remembers one value per identity for a while, in this process
// only. Everything in it can be lost at any time: the user is then asked to
// repeat a step.
type expiringMap[V any] struct {
	ttl time.Duration
	now func() time.Time

	mu      sync.Mutex
	entries map[string]expiringEntry[V]
}

type expiringEntry[V any] struct {
	value V
	until time.Time
}

func newExpiringMap[V any](ttl time.Duration) *expiringMap[V] {
	return &expiringMap[V]{ttl: ttl, now: time.Now, entries: make(map[string]expiringEntry[V])}
}

func (m *expiringMap[V]) get(userID string) (V, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.entries[userID]
	if ok && !m.now().Before(entry.until) {
		delete(m.entries, userID)
		ok = false
	}
	if !ok {
		var none V
		return none, false
	}
	return entry.value, true
}

func (m *expiringMap[V]) put(userID string, value V) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	if _, known := m.entries[userID]; !known && len(m.entries) >= expiringMaxEntries {
		for id, entry := range m.entries {
			if !now.Before(entry.until) {
				delete(m.entries, id)
			}
		}
		if len(m.entries) >= expiringMaxEntries {
			clear(m.entries)
		}
	}
	m.entries[userID] = expiringEntry[V]{value: value, until: now.Add(m.ttl)}
}

func (m *expiringMap[V]) remove(userID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.entries, userID)
}
