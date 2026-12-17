package sekai

import (
	"context"
	"strconv"
	"testing"
	"time"
)

func TestProfileCacheNilAndDisabled(t *testing.T) {
	var nilCache *ProfileCache
	if nilCache.TTL() != 0 || NewProfileCache(ProfileCacheConfig{TTL: -time.Second}).TTL() != 0 {
		t.Fatal("nil or negative-TTL cache reports a positive TTL")
	}
	if _, err := nilCache.GetUserProfile(context.Background(), nil, "jp", "1"); err != ErrClientNotConfigured {
		t.Fatalf("nil client error = %v", err)
	}
	if _, err := NewProfileCache(ProfileCacheConfig{TTL: time.Minute}).GetUserProfile(context.Background(), &HarukiSekaiAPIClient{}, " ", "1"); err == nil {
		t.Fatal("incomplete selector accepted")
	}
}

func TestSekaiProfileCacheHitLendsStoredBytesAndDecodesIndependently(t *testing.T) {
	cache := NewProfileCache(ProfileCacheConfig{TTL: time.Hour})
	now := time.Now()
	stored := []byte(`{"user":{"name":"cached"},"userCards":[{"cardId":1,"level":50}]}`)
	cache.store("profile", stored, now.Add(time.Hour), now, time.Hour)
	stored[2] = 'X' // the cache owns its own copy of the stored bytes

	first, ok, _ := cache.loadRaw("profile", now)
	second, _, _ := cache.loadRaw("profile", now)
	if !ok || len(first) == 0 || &first[0] != &second[0] {
		t.Fatal("cache hit copied the stored bytes instead of lending them")
	}
	before := string(first)

	resp, ok, _ := cache.load("profile", now)
	if !ok || resp.User.Name != "cached" || len(resp.UserCards) != 1 {
		t.Fatalf("cached profile = %#v, %v", resp, ok)
	}
	resp.User.Name = "mutated"
	resp.UserCards[0].Level = 1
	resp.UserCards = append(resp.UserCards, AnotherUserCard{CardID: 2})

	again, ok, _ := cache.load("profile", now)
	if !ok || again.User.Name != "cached" || len(again.UserCards) != 1 || again.UserCards[0].Level != 50 {
		t.Fatalf("mutation leaked into the cache: %#v, %v", again, ok)
	}
	if after, _, _ := cache.loadRaw("profile", now); string(after) != before {
		t.Fatalf("cached bytes changed: %s", after)
	}
}

func TestSekaiProfileCacheEvictsOldestEntryAtCapacity(t *testing.T) {
	cache := NewProfileCache(ProfileCacheConfig{TTL: time.Hour})
	if cache.maxEntries != DefaultProfileCacheMaxEntries {
		t.Fatalf("default capacity = %d, want %d", cache.maxEntries, DefaultProfileCacheMaxEntries)
	}
	now := time.Now()
	for i := 0; i <= DefaultProfileCacheMaxEntries; i++ {
		cache.store("profile-"+strconv.Itoa(i), []byte(`{"user":{}}`), now.Add(time.Hour), now, time.Hour)
	}

	if _, ok, _ := cache.loadRaw("profile-0", now); ok {
		t.Fatal("oldest cache entry was not evicted")
	}
	if _, ok, _ := cache.loadRaw("profile-"+strconv.Itoa(DefaultProfileCacheMaxEntries), now); !ok {
		t.Fatal("newest cache entry was unexpectedly evicted")
	}
	cache.mu.Lock()
	entryCount := len(cache.entries)
	listLen := cache.lru.Len()
	cacheBytes := cache.bytes
	cache.mu.Unlock()
	if entryCount != DefaultProfileCacheMaxEntries || listLen != entryCount {
		t.Fatalf("cache entries = %d (list %d), want %d", entryCount, listLen, DefaultProfileCacheMaxEntries)
	}
	if cacheBytes <= 0 || cacheBytes > profileCacheMaxTotalBytes {
		t.Fatalf("cache bytes = %d, want 1..%d", cacheBytes, profileCacheMaxTotalBytes)
	}
}

func TestSekaiProfileCacheEvictsLeastRecentlyUsed(t *testing.T) {
	cache := NewProfileCache(ProfileCacheConfig{TTL: time.Hour, MaxEntries: 3})
	now := time.Now()
	for _, key := range []string{"a", "b", "c"} {
		cache.store(key, []byte(`{"user":{}}`), now.Add(time.Hour), now, time.Hour)
	}
	// Reading "a" makes "b" the least recently used entry.
	if _, ok, _ := cache.loadRaw("a", now); !ok {
		t.Fatal("entry a missing")
	}
	cache.storeError("d", ErrUserNotFound, now.Add(time.Hour), now, time.Hour)
	if _, ok, _ := cache.loadRaw("b", now); ok {
		t.Fatal("least recently used entry b was not evicted")
	}
	for _, key := range []string{"a", "c", "d"} {
		if _, ok, _ := cache.loadRaw(key, now); !ok {
			t.Fatalf("entry %s was evicted", key)
		}
	}
	// Storing an existing key replaces it without growing the cache.
	cache.store("c", []byte(`{"user":{"name":"new"}}`), now.Add(time.Hour), now, time.Hour)
	cache.mu.Lock()
	entryCount, listLen := len(cache.entries), cache.lru.Len()
	cache.mu.Unlock()
	if entryCount != 3 || listLen != 3 {
		t.Fatalf("cache after replace = %d entries / %d list, want 3/3", entryCount, listLen)
	}
}

func TestSekaiProfileCacheEvictsToTotalByteLimit(t *testing.T) {
	cache := NewProfileCache(ProfileCacheConfig{TTL: time.Hour})
	now := time.Now()
	for _, key := range []string{"oldest", "middle", "newest"} {
		cache.store(key, []byte("1234"), now.Add(time.Hour), now, time.Hour)
	}
	cache.mu.Lock()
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
	cache := NewProfileCache(ProfileCacheConfig{TTL: time.Hour})
	now := time.Now()
	cache.store("oversized", make([]byte, profileCacheMaxItemBytes+1), now.Add(time.Hour), now, time.Hour)
	if _, ok, _ := cache.loadRaw("oversized", now); ok {
		t.Fatal("oversized profile was cached")
	}
}
