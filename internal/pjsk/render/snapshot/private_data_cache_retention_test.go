package snapshot

import (
	"bytes"
	"context"
	"fmt"
	"testing"
	"time"

	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/pjsk/accountdata"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"

	"github.com/klauspost/compress/zstd"
)

// zstdEncode compresses data the way Toolbox stores bodies (one frame with
// its content size).
func zstdEncode(data []byte) []byte {
	encoder, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1))
	if err != nil {
		panic(err)
	}
	defer encoder.Close()
	return encoder.EncodeAll(data, nil)
}

// fakeClock drives a cache's idle TTL.
type fakeClock struct{ now time.Time }

func (c *fakeClock) Now() time.Time          { return c.now }
func (c *fakeClock) advance(d time.Duration) { c.now = c.now.Add(d) }

func newClockedPrivateDataCache(limits CacheLimits) (*PrivateDataCache, *fakeClock) {
	cache := NewPrivateDataCacheWithLimits(limits)
	clock := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	cache.now = clock.Now
	return cache, clock
}

func packedFetch(data []byte) conditionalPrivateDataFetcher {
	return func(int64) (sekaiapi.PrivateDataBody, bool, error) {
		return sekaiapi.PrivateDataBody{Data: bytes.Clone(data), Packed: zstdEncode(data)}, false, nil
	}
}

func notModifiedFetch(int64) (sekaiapi.PrivateDataBody, bool, error) {
	return sekaiapi.PrivateDataBody{}, true, nil
}

func uploadPayload(uploadTime int64, filler int) []byte {
	return fmt.Appendf(nil, `{"upload_time":%d,"pad":"%s"}`, uploadTime, bytes.Repeat([]byte("ab"), filler))
}

func TestPrivateDataCacheNotModifiedRefreshesIdleTTL(t *testing.T) {
	cache, clock := newClockedPrivateDataCache(CacheLimits{IdleTTL: time.Hour})
	key := suiteKey()
	if _, _, err := cache.fetchPayloadWithFallback(t.Context(), key, 0, packedFetch(uploadPayload(100, 8))); err != nil {
		t.Fatal(err)
	}
	// Each validated use within the TTL keeps the entry alive well past
	// its store time.
	for range 3 {
		clock.advance(50 * time.Minute)
		if _, hit, err := cache.fetchPayloadWithFallback(t.Context(), key, 0, notModifiedFetch); err != nil || !hit {
			t.Fatalf("revalidated hit = %t, %v", hit, err)
		}
	}
	// A failed use does not refresh it.
	clock.advance(50 * time.Minute)
	if _, _, err := cache.fetchPayloadWithFallback(t.Context(), key, 0, func(int64) (sekaiapi.PrivateDataBody, bool, error) {
		return sekaiapi.PrivateDataBody{}, false, errSnapshotAccessRevoked
	}); err == nil {
		t.Fatal("fetch error must propagate")
	}
	clock.advance(11 * time.Minute)
	ctx, trace := commandtrace.WithTrace(t.Context())
	var known int64 = -1
	if _, _, err := cache.fetchPayloadWithFallback(ctx, key, 0, func(k int64) (sekaiapi.PrivateDataBody, bool, error) {
		known = k
		return packedFetch(uploadPayload(100, 8))(k)
	}); err != nil {
		t.Fatal(err)
	}
	if known != 0 || operationCounts(trace)["toolbox.cache_miss_expired"] != 1 {
		t.Fatalf("idle entry must expire: known=%d ops=%v", known, operationCounts(trace))
	}
}

func TestPrivateDataCacheMissReasons(t *testing.T) {
	cache, clock := newClockedPrivateDataCache(CacheLimits{IdleTTL: time.Hour, MaxEntries: 2})
	keyN := func(uid int64) PrivateDataKey { return PrivateDataKey{Server: "jp", DataType: "suite", UID: uid} }
	missReason := func(key PrivateDataKey) map[string]int {
		t.Helper()
		ctx, trace := commandtrace.WithTrace(t.Context())
		if _, _, err := cache.fetchPayloadWithFallback(ctx, key, 0, packedFetch(uploadPayload(100, 1))); err != nil {
			t.Fatal(err)
		}
		return operationCounts(trace)
	}
	if ops := missReason(keyN(1)); ops["toolbox.cache_miss_new"] != 1 {
		t.Fatalf("first read ops = %v", ops)
	}
	missReason(keyN(2))
	missReason(keyN(3)) // evicts uid 1
	if ops := missReason(keyN(1)); ops["toolbox.cache_miss_evicted"] != 1 {
		t.Fatalf("evicted read ops = %v", ops)
	}
	clock.advance(2 * time.Hour)
	if ops := missReason(keyN(1)); ops["toolbox.cache_miss_expired"] != 1 {
		t.Fatalf("expired read ops = %v", ops)
	}
	// A hit records no miss.
	ctx, trace := commandtrace.WithTrace(t.Context())
	if _, hit, err := cache.fetchPayloadWithFallback(ctx, keyN(1), 0, notModifiedFetch); err != nil || !hit {
		t.Fatalf("hit = %t, %v", hit, err)
	}
	for name := range operationCounts(trace) {
		if len(name) > len("toolbox.cache_miss") && name[:len("toolbox.cache_miss")] == "toolbox.cache_miss" {
			t.Fatalf("hit recorded %s", name)
		}
	}
}

func TestPrivateDataCacheKeepsCompressedBodiesAndDecodesOnUse(t *testing.T) {
	cache := NewPrivateDataCache()
	payload := syntheticSuitePayload(256<<10, 1700000000)
	first, hit, err := cache.fetchPayloadWithFallback(t.Context(), suiteKey(), 0, packedFetch(payload))
	if err != nil || hit || !bytes.Equal(first.data, payload) {
		t.Fatalf("cold read = %t, %v", hit, err)
	}
	stats := cache.Stats()
	if stats.Entries != 1 || stats.Packed != 1 || stats.DecodedBytes != int64(len(payload)) || stats.Bytes >= stats.DecodedBytes/4 {
		t.Fatalf("stats = %+v, want one compressed entry", stats)
	}

	ctx, trace := commandtrace.WithTrace(t.Context())
	warm, hit, err := cache.fetchPayloadWithFallback(ctx, suiteKey(), 0, notModifiedFetch)
	if err != nil || !hit || warm.data != nil || warm.size() != len(payload) || warm.uploadTime != 1700000000 {
		t.Fatalf("warm hit = %+v, %t, %v", warm, hit, err)
	}
	if operationCounts(trace)["snapshot.raw_cache_decompress"] != 0 {
		t.Fatal("a hit must not decode before the body is used")
	}
	for range 2 {
		data, err := warm.bytes(ctx)
		if err != nil || !bytes.Equal(data, payload) {
			t.Fatalf("decoded body differs: %v", err)
		}
	}
	if got := operationCounts(trace)["snapshot.raw_cache_decompress"]; got != 1 {
		t.Fatalf("decodes = %d, want one per payload", got)
	}
	owned, hit, err := cache.Fetch(t.Context(), suiteKey(), func(int64) ([]byte, bool, error) { return nil, true, nil })
	if err != nil || !hit || !bytes.Equal(owned, payload) {
		t.Fatalf("Fetch() = %t, %v", hit, err)
	}
	owned[0] = 'X'
	if data, _ := warm.bytes(ctx); data[0] == 'X' {
		t.Fatal("Fetch must hand out a private copy")
	}
}

func TestPrivateDataCacheDropsUndecodableBody(t *testing.T) {
	cache := NewPrivateDataCache()
	payload := uploadPayload(100, 64)
	if _, _, err := cache.fetchPayloadWithFallback(t.Context(), suiteKey(), 0, func(int64) (sekaiapi.PrivateDataBody, bool, error) {
		return sekaiapi.PrivateDataBody{Data: payload, Packed: []byte("not zstd")}, false, nil
	}); err != nil {
		t.Fatal(err)
	}
	warm, hit, err := cache.fetchPayloadWithFallback(t.Context(), suiteKey(), 0, notModifiedFetch)
	if err != nil || !hit {
		t.Fatalf("hit = %t, %v", hit, err)
	}
	if _, err := warm.bytes(t.Context()); err == nil {
		t.Fatal("corrupt body must fail to decode")
	}
	if _, found, _ := cache.load(suiteKey()); found {
		t.Fatal("an undecodable body must be dropped")
	}
	// The next read is a full one and traces why the entry left.
	ctx, trace := commandtrace.WithTrace(t.Context())
	var known int64 = -1
	if _, _, err := cache.fetchPayloadWithFallback(ctx, suiteKey(), 0, func(k int64) (sekaiapi.PrivateDataBody, bool, error) {
		known = k
		return packedFetch(payload)(k)
	}); err != nil {
		t.Fatal(err)
	}
	if ops := operationCounts(trace); known != 0 || ops["toolbox.cache_miss_corrupt"] != 1 || ops["toolbox.cache_miss_evicted"] != 0 {
		t.Fatalf("read after drop: known=%d ops=%v", known, ops)
	}
}

// corruptCachedBodies replaces every compressed cache body with bytes that
// fail to decode, as a damaged entry would.
func corruptCachedBodies(t *testing.T, cache *PrivateDataCache) {
	t.Helper()
	cache.mu.Lock()
	defer cache.mu.Unlock()
	corrupted := 0
	for _, el := range cache.items {
		entry := el.Value.(*privateDataStoreEntry)
		if !entry.packed {
			continue
		}
		cache.accountLocked(entry, -1)
		bad := *entry
		bad.body = []byte("not zstd")
		el.Value = &bad
		cache.accountLocked(&bad, 1)
		corrupted++
	}
	if corrupted == 0 {
		t.Fatal("no compressed entries to corrupt")
	}
}

func TestPrivateDataCacheFetchRecoversFromUndecodableBody(t *testing.T) {
	cache := NewPrivateDataCache()
	payload := uploadPayload(100, 64)
	if _, _, err := cache.fetchPayloadWithFallback(t.Context(), suiteKey(), 0, packedFetch(payload)); err != nil {
		t.Fatal(err)
	}
	corruptCachedBodies(t, cache)
	var knownTimes []int64
	data, hit, err := cache.Fetch(t.Context(), suiteKey(), func(known int64) ([]byte, bool, error) {
		knownTimes = append(knownTimes, known)
		if known > 0 {
			return nil, true, nil
		}
		return bytes.Clone(payload), false, nil
	})
	if err != nil || hit || !bytes.Equal(data, payload) {
		t.Fatalf("Fetch() = %t, %v", hit, err)
	}
	if len(knownTimes) != 2 || knownTimes[0] != 100 || knownTimes[1] != 0 {
		t.Fatalf("known upload times = %v, want a 304 then a full read", knownTimes)
	}
}

func TestToolboxProviderRecoversFromUndecodableCachedBody(t *testing.T) {
	client := &fakePrivateDataClient{suiteJSON: []byte(minimalSuiteJSON), mysekaiJSON: []byte(revalidationMySekaiJSON), uploadTime: "1710000000", packBodies: true}
	provider := newRevalidationProvider(client)
	opts := ResolveOptions{NeedMySekai: true}
	if _, err := provider.Resolve(WithRequestCache(context.Background()), validToolboxSelector(), opts); err != nil {
		t.Fatalf("cold Resolve() error = %v", err)
	}
	corruptCachedBodies(t, provider.privateCache)
	// Force a rebuild, which must decode the damaged bodies.
	provider.WithBuiltSnapshotCache(NewBuiltSnapshotCache())
	ctx, trace := commandtrace.WithTrace(WithRequestCache(context.Background()))
	snap, err := provider.Resolve(ctx, validToolboxSelector(), opts)
	if err != nil || snap == nil {
		t.Fatalf("Resolve() after decode failure = %v", err)
	}
	ops := operationCounts(trace)
	if ops["snapshot.raw_cache_corrupt_refetch"] != 1 || ops["toolbox.cache_miss_corrupt"] != 2 {
		t.Fatalf("ops = %v", ops)
	}
	if len(client.suiteCalls) != 2 || len(client.mysekaiCalls) != 2 {
		t.Fatalf("full transfers suite=%d mysekai=%d, want a second full read of each", len(client.suiteCalls), len(client.mysekaiCalls))
	}
	if got := client.suiteKnownTimes[len(client.suiteKnownTimes)-1]; got != 0 {
		t.Fatalf("recovery read sent known upload_time %d, want 0", got)
	}
	// The recovered bodies are cached again and serve the next command.
	if _, err := provider.Resolve(WithRequestCache(context.Background()), validToolboxSelector(), opts); err != nil {
		t.Fatalf("warm Resolve() error = %v", err)
	}
	if len(client.suiteCalls) != 2 || len(client.mysekaiCalls) != 2 {
		t.Fatalf("warm read transferred bodies again: suite=%d mysekai=%d", len(client.suiteCalls), len(client.mysekaiCalls))
	}
}

func TestMySekaiPayloadProviderRecoversFromUndecodableCachedBody(t *testing.T) {
	client := &fakePrivateDataClient{mysekaiJSON: []byte(revalidationMySekaiJSON), uploadTime: "1710000000", packBodies: true}
	bindings := &fakeBindingLookup{bindings: map[string]*accountdata.ResolvedBinding{
		"jp": {PJSKUserID: "123456789", Server: "jp", SuiteVisible: true, MySekaiVisible: true},
	}}
	payloads := NewToolboxMySekaiPayloadProvider(bindings, client).WithPrivateDataCache(NewPrivateDataCache())
	if _, err := payloads.Resolve(t.Context(), validToolboxSelector(), false); err != nil {
		t.Fatal(err)
	}
	corruptCachedBodies(t, payloads.privateCache)
	ctx, trace := commandtrace.WithTrace(t.Context())
	data, err := payloads.Resolve(ctx, validToolboxSelector(), false)
	if err != nil || !bytes.Equal(data, []byte(revalidationMySekaiJSON)) {
		t.Fatalf("Resolve() after decode failure = %v", err)
	}
	if ops := operationCounts(trace); ops["snapshot.raw_cache_corrupt_refetch"] != 1 || ops["toolbox.cache_miss_corrupt"] != 1 || len(client.mysekaiCalls) != 2 {
		t.Fatalf("ops = %v, full reads = %d", ops, len(client.mysekaiCalls))
	}
}

func TestPrivateDataCacheByteCapCountsCompressedSize(t *testing.T) {
	payload := syntheticSuitePayload(256<<10, 1700000000)
	packedSize := int64(len(zstdEncode(payload)))
	// The budget holds four compressed bodies but not even one decoded body.
	cache := NewPrivateDataCacheWithLimits(CacheLimits{MaxBytes: 4*packedSize + packedSize/2})
	if cache.maxBytes >= int64(len(payload)) {
		t.Fatalf("test budget %d must be below one decoded body (%d)", cache.maxBytes, len(payload))
	}
	for uid := range int64(6) {
		key := PrivateDataKey{Server: "jp", DataType: "suite", UID: uid}
		if _, _, err := cache.fetchPayloadWithFallback(t.Context(), key, 0, packedFetch(payload)); err != nil {
			t.Fatal(err)
		}
	}
	stats := cache.Stats()
	if stats.Entries != 4 || stats.Bytes > cache.maxBytes || stats.DecodedBytes != 4*int64(len(payload)) {
		t.Fatalf("stats = %+v, budget %d", stats, cache.maxBytes)
	}
	for uid, want := range []bool{false, false, true, true, true, true} {
		if _, found, _ := cache.load(PrivateDataKey{Server: "jp", DataType: "suite", UID: int64(uid)}); found != want {
			t.Fatalf("uid %d cached = %t, want %t (LRU order)", uid, found, want)
		}
	}
}

func TestToolboxProviderDecodesCompressedBodiesOnlyToBuild(t *testing.T) {
	client := &fakePrivateDataClient{suiteJSON: []byte(minimalSuiteJSON), mysekaiJSON: []byte(revalidationMySekaiJSON), uploadTime: "1710000000", packBodies: true}
	provider := newRevalidationProvider(client)
	opts := ResolveOptions{NeedMySekai: true}
	resolve := func() (Snapshot, map[string]int) {
		t.Helper()
		ctx, trace := commandtrace.WithTrace(WithRequestCache(context.Background()))
		snap, err := provider.Resolve(ctx, validToolboxSelector(), opts)
		if err != nil {
			t.Fatalf("Resolve() error = %v", err)
		}
		return snap, operationCounts(trace)
	}
	cold, _ := resolve()
	if stats := provider.privateCache.Stats(); stats.Packed != 2 {
		t.Fatalf("stats = %+v, want both bodies compressed", stats)
	}
	warm, ops := resolve()
	if warm != cold || ops["snapshot.raw_cache_hit"] != 2 || ops["snapshot.raw_cache_decompress"] != 0 {
		t.Fatalf("memoized warm render must not decode: ops=%v", ops)
	}
	provider.WithBuiltSnapshotCache(NewBuiltSnapshotCache())
	rebuilt, ops := resolve()
	if rebuilt == nil || rebuilt == cold || ops["snapshot.raw_cache_decompress"] != 2 {
		t.Fatalf("rebuild from compressed bodies: ops=%v", ops)
	}
	if len(client.suiteCalls) != 1 || len(client.mysekaiCalls) != 1 {
		t.Fatalf("full transfers suite=%d mysekai=%d, want 1 each", len(client.suiteCalls), len(client.mysekaiCalls))
	}
}

// BenchmarkPrivateDataCacheHit compares serving a warm entry kept decoded
// with one kept compressed and decoded on use, and the store cost of each.
// A cold Toolbox read costs ~120 ms of transfer plus its own decode.
func BenchmarkPrivateDataCacheHit(b *testing.B) {
	for _, name := range []string{"suite5MiB", "suite13MiB"} {
		payload := benchmarkSyntheticPayloads()[name]
		packed := zstdEncode(payload)
		b.Run(name+"/store_plain", func(b *testing.B) {
			cache := NewPrivateDataCache()
			for b.Loop() {
				cache.storePayload(b.Context(), suiteKey(), privateDataPayload{data: payload, uploadTime: 1}, nil)
			}
		})
		b.Run(name+"/store_packed", func(b *testing.B) {
			cache := NewPrivateDataCache()
			for b.Loop() {
				cache.storePayload(b.Context(), suiteKey(), privateDataPayload{data: payload, uploadTime: 1}, packed)
			}
			b.ReportMetric(float64(len(payload))/float64(len(packed)), "ratio")
		})
		for _, mode := range []string{"plain", "packed"} {
			b.Run(name+"/hit_"+mode, func(b *testing.B) {
				cache := NewPrivateDataCache()
				var body []byte
				if mode == "packed" {
					body = packed
				}
				cache.storePayload(b.Context(), suiteKey(), privateDataPayload{data: payload, uploadTime: 1}, body)
				b.SetBytes(int64(len(payload)))
				for b.Loop() {
					warm, _, err := cache.fetchPayloadWithFallback(b.Context(), suiteKey(), 0, notModifiedFetch)
					if err != nil {
						b.Fatal(err)
					}
					if _, err := warm.bytes(b.Context()); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

func TestBuiltSnapshotCacheGetRefreshesIdleTTL(t *testing.T) {
	cache := NewBuiltSnapshotCacheFromLimits(CacheLimits{IdleTTL: time.Hour})
	clock := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	cache.now = clock.Now
	used, idle := builtKey(1, 100), builtKey(2, 100)
	snap := buildTestSnapshot(t)
	cache.Put(idle, snap, 1000)
	cache.Put(used, snap, 1000)
	for range 3 {
		clock.advance(40 * time.Minute)
		if cache.Get(used) == nil {
			t.Fatal("a used entry must stay cached past its store time")
		}
	}
	if _, ok := cache.latestKey(used.identity()); !ok {
		t.Fatal("a used entry must stay revalidatable")
	}
	if cache.Get(idle) != nil {
		t.Fatal("an idle entry must expire")
	}
	clock.advance(61 * time.Minute)
	if cache.Get(used) != nil {
		t.Fatal("the used entry must expire once idle")
	}
}

func TestSnapshotCacheLimitsDefaults(t *testing.T) {
	raw := NewPrivateDataCacheWithLimits(CacheLimits{})
	if raw.maxBytes != DefaultPrivateDataCacheMaxBytes || raw.maxEntries != DefaultPrivateDataCacheMaxEntries || raw.ttl != DefaultPrivateDataCacheIdleTTL {
		t.Fatalf("raw defaults = %d %d %v", raw.maxBytes, raw.maxEntries, raw.ttl)
	}
	raw = NewPrivateDataCacheWithLimits(CacheLimits{MaxBytes: 1, MaxEntries: 2, IdleTTL: time.Minute})
	if raw.maxBytes != 1 || raw.maxEntries != 2 || raw.ttl != time.Minute {
		t.Fatalf("raw limits = %d %d %v", raw.maxBytes, raw.maxEntries, raw.ttl)
	}
	built := NewBuiltSnapshotCacheFromLimits(CacheLimits{MaxEntries: -1})
	if built.maxBytes != DefaultBuiltSnapshotCacheMaxBytes || built.maxEntries != DefaultBuiltSnapshotCacheMaxEntries || built.ttl != DefaultBuiltSnapshotCacheIdleTTL {
		t.Fatalf("built defaults = %d %d %v", built.maxBytes, built.maxEntries, built.ttl)
	}
}
