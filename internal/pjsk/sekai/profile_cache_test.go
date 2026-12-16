package sekai

import (
	"context"
	"strconv"
	"testing"
	"time"
)

func TestProfileCacheNilAndDisabled(t *testing.T) {
	var nilCache *ProfileCache
	if nilCache.TTL() != 0 || NewProfileCache(-time.Second).TTL() != 0 {
		t.Fatal("nil or negative-TTL cache reports a positive TTL")
	}
	if _, err := nilCache.GetUserProfile(context.Background(), nil, "jp", "1"); err != ErrClientNotConfigured {
		t.Fatalf("nil client error = %v", err)
	}
	if _, err := NewProfileCache(time.Minute).GetUserProfile(context.Background(), &HarukiSekaiAPIClient{}, " ", "1"); err == nil {
		t.Fatal("incomplete selector accepted")
	}
}

func TestSekaiProfileCacheHitLendsStoredBytesAndDecodesIndependently(t *testing.T) {
	cache := NewProfileCache(time.Hour)
	now := time.Now()
	stored := []byte(`{"user":{"name":"cached"},"userCards":[{"cardId":1,"level":50}]}`)
	cache.store("profile", stored, now.Add(time.Hour), now, time.Hour)
	stored[2] = 'X' // the cache owns its own copy of the stored bytes

	first, ok := cache.loadRaw("profile", now)
	second, _ := cache.loadRaw("profile", now)
	if !ok || len(first) == 0 || &first[0] != &second[0] {
		t.Fatal("cache hit copied the stored bytes instead of lending them")
	}
	before := string(first)

	resp, ok := cache.load("profile", now)
	if !ok || resp.User.Name != "cached" || len(resp.UserCards) != 1 {
		t.Fatalf("cached profile = %#v, %v", resp, ok)
	}
	resp.User.Name = "mutated"
	resp.UserCards[0].Level = 1
	resp.UserCards = append(resp.UserCards, AnotherUserCard{CardID: 2})

	again, ok := cache.load("profile", now)
	if !ok || again.User.Name != "cached" || len(again.UserCards) != 1 || again.UserCards[0].Level != 50 {
		t.Fatalf("mutation leaked into the cache: %#v, %v", again, ok)
	}
	if after, _ := cache.loadRaw("profile", now); string(after) != before {
		t.Fatalf("cached bytes changed: %s", after)
	}
}

func TestSekaiProfileCacheEvictsOldestEntryAtCapacity(t *testing.T) {
	cache := NewProfileCache(time.Hour)
	now := time.Now()
	for i := 0; i <= profileCacheMaxEntries; i++ {
		cache.store("profile-"+strconv.Itoa(i), []byte(`{"user":{}}`), now.Add(time.Hour), now, time.Hour)
	}

	if _, ok := cache.loadRaw("profile-0", now); ok {
		t.Fatal("oldest cache entry was not evicted")
	}
	if _, ok := cache.loadRaw("profile-"+strconv.Itoa(profileCacheMaxEntries), now); !ok {
		t.Fatal("newest cache entry was unexpectedly evicted")
	}
	cache.mu.RLock()
	entryCount := len(cache.entries)
	cacheBytes := cache.bytes
	cache.mu.RUnlock()
	if entryCount != profileCacheMaxEntries {
		t.Fatalf("cache entries = %d, want %d", entryCount, profileCacheMaxEntries)
	}
	if cacheBytes <= 0 || cacheBytes > profileCacheMaxTotalBytes {
		t.Fatalf("cache bytes = %d, want 1..%d", cacheBytes, profileCacheMaxTotalBytes)
	}
}

func TestSekaiProfileCacheEvictsToTotalByteLimit(t *testing.T) {
	cache := NewProfileCache(time.Hour)
	cache.mu.Lock()
	cache.entries = map[string]profileCacheEntry{
		"oldest": {raw: []byte("1234"), sequence: 1},
		"middle": {raw: []byte("5678"), sequence: 2},
		"newest": {raw: []byte("9012"), sequence: 3},
	}
	cache.bytes = 12
	cache.evictLocked(3, 8)
	_, oldestPresent := cache.entries["oldest"]
	entryCount := len(cache.entries)
	cacheBytes := cache.bytes
	cache.mu.Unlock()

	if oldestPresent {
		t.Fatal("oldest entry was not evicted to satisfy byte limit")
	}
	if entryCount != 2 || cacheBytes != 8 {
		t.Fatalf("cache after byte eviction = %d entries/%d bytes, want 2 entries/8 bytes", entryCount, cacheBytes)
	}
}

func TestSekaiProfileCacheSkipsOversizedItem(t *testing.T) {
	cache := NewProfileCache(time.Hour)
	now := time.Now()
	cache.store("oversized", make([]byte, profileCacheMaxItemBytes+1), now.Add(time.Hour), now, time.Hour)
	if _, ok := cache.loadRaw("oversized", now); ok {
		t.Fatal("oversized profile was cached")
	}
}
