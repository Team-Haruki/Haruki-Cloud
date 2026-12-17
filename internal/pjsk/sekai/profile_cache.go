package sekai

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"haruki-cloud/config"
	json "haruki-cloud/internal/jsonutil"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/utils/logger"

	"golang.org/x/sync/singleflight"
)

const (
	profileCacheMaxItemBytes  = 16 << 20
	profileCacheMaxEntries    = 256
	profileCacheMaxTotalBytes = 128 << 20
)

// ProfileCache is the in-process cache of SekaiAPI profile responses. The
// composition root builds one per process (backend.api_cache_ttl) and the
// render App owns it. It is nil-receiver safe: a nil cache, or one with a
// non-positive TTL, fetches every profile directly.
type ProfileCache struct {
	ttl time.Duration

	mu          sync.RWMutex
	entries     map[string]profileCacheEntry
	bytes       int64
	sequence    uint64
	nextCleanup atomic.Int64
	flight      singleflight.Group
}

type profileCacheEntry struct {
	raw       []byte
	expiresAt time.Time
	sequence  uint64
}

type profileFlightResult struct {
	raw           []byte
	err           error
	httpElapsed   time.Duration
	encodeElapsed time.Duration
	operations    []commandtrace.Stats
	leader        *profileFlightToken
}

type profileFlightToken byte

// NewProfileCache returns a profile cache holding responses for ttl.
func NewProfileCache(ttl time.Duration) *ProfileCache {
	return &ProfileCache{ttl: ttl, entries: make(map[string]profileCacheEntry)}
}

// TTL reports how long a cached profile stays fresh; 0 disables caching.
func (c *ProfileCache) TTL() time.Duration {
	if c == nil || c.ttl <= 0 {
		return 0
	}
	return c.ttl
}

// GetUserProfile returns the cached profile of (region, userID) or fetches it
// through client, sharing one upstream request between concurrent callers.
// Every caller receives an independently decoded response.
func (c *ProfileCache) GetUserProfile(ctx context.Context, client *HarukiSekaiAPIClient, region, userID string) (*GetAnotherProfileResponse, error) {
	if client == nil {
		return nil, ErrClientNotConfigured
	}
	if ctx == nil {
		ctx = context.Background()
	}
	region = strings.ToLower(strings.TrimSpace(region))
	userID = strings.TrimSpace(userID)
	if region == "" || userID == "" {
		return nil, fmt.Errorf("sekai api: profile selector is incomplete")
	}
	ttl := c.TTL()
	if ttl <= 0 {
		return client.WithContext(ctx).GetUserProfile(region, userID)
	}

	key := region + ":" + userID
	finishLookup := commandtrace.MeasureOperation(ctx, "sekai.profile_cache_lookup")
	resp, ok := c.load(key, time.Now())
	finishLookup()
	if ok {
		return resp, nil
	}

	callerToken := new(profileFlightToken)
	resultCh := c.flight.DoChan(key, func() (any, error) {
		return c.runFlight(ctx, client, region, userID, key, ttl, callerToken), nil
	})
	resolved, err := waitProfileFlight(ctx, resultCh)
	if err != nil {
		return nil, err
	}
	recordProfileFlightStats(ctx, resolved, callerToken)
	if resolved.err != nil {
		return nil, resolved.err
	}
	startedAt := time.Now()
	response, decodeErr := decodeCachedProfile(resolved.raw)
	commandtrace.RecordOperation(ctx, "sekai.profile_decode", time.Since(startedAt))
	return response, decodeErr
}

func (c *ProfileCache) runFlight(
	parent context.Context,
	client *HarukiSekaiAPIClient,
	region, userID, key string,
	ttl time.Duration,
	callerToken *profileFlightToken,
) profileFlightResult {
	detached := logger.DetachedContext(parent)
	detached = logger.WithContextAttrs(detached, slog.Bool("shared_work", true))
	sharedBase, cancel := context.WithTimeout(detached, config.HTTPClientTimeout)
	defer cancel()
	sharedCtx, trace := commandtrace.WithNewTrace(sharedBase)
	complete := func(result profileFlightResult) profileFlightResult {
		result.operations = trace.Snapshot().Operations
		return result
	}

	now := time.Now()
	if raw, ok := c.loadRaw(key, now); ok {
		return complete(profileFlightResult{raw: raw, leader: callerToken})
	}
	startedAt := time.Now()
	resp, err := client.WithContext(sharedCtx).GetUserProfile(region, userID)
	result := profileFlightResult{httpElapsed: time.Since(startedAt), leader: callerToken}
	if err != nil {
		result.err = err
		return complete(result)
	}
	startedAt = time.Now()
	raw, err := json.Marshal(resp)
	result.encodeElapsed = time.Since(startedAt)
	if err != nil {
		result.err = fmt.Errorf("sekai api: failed to encode profile response for cache: %w", err)
		return complete(result)
	}
	c.store(key, raw, now.Add(ttl), now, ttl)
	result.raw = raw
	return complete(result)
}

func waitProfileFlight(ctx context.Context, resultCh <-chan singleflight.Result) (profileFlightResult, error) {
	finishWait := commandtrace.MeasureOperation(ctx, "sekai.profile_cache_wait")
	defer finishWait()
	select {
	case <-ctx.Done():
		return profileFlightResult{}, ctx.Err()
	case result := <-resultCh:
		if result.Err != nil {
			return profileFlightResult{}, result.Err
		}
		resolved, ok := result.Val.(profileFlightResult)
		if !ok {
			return profileFlightResult{}, fmt.Errorf("sekai api: unexpected cached profile result type %T", result.Val)
		}
		return resolved, nil
	}
}

func recordProfileFlightStats(ctx context.Context, result profileFlightResult, callerToken *profileFlightToken) {
	commandtrace.MergeOperations(ctx, result.operations)
	if result.httpElapsed > 0 {
		commandtrace.RecordOperation(ctx, "sekai.profile_fetch", result.httpElapsed)
	}
	if result.encodeElapsed > 0 {
		commandtrace.RecordOperation(ctx, "sekai.profile_encode", result.encodeElapsed)
	}
	if result.leader != callerToken {
		commandtrace.RecordOperation(ctx, "sekai.profile_cache_shared", 0)
	}
}

func (c *ProfileCache) load(key string, now time.Time) (*GetAnotherProfileResponse, bool) {
	raw, ok := c.loadRaw(key, now)
	if !ok {
		return nil, false
	}
	resp, err := decodeCachedProfile(raw)
	if err != nil {
		c.mu.Lock()
		c.deleteLocked(key)
		c.mu.Unlock()
		return nil, false
	}
	return resp, true
}

// loadRaw returns the cached encoding of a profile. The bytes are shared with
// the cache and must be treated as read-only.
func (c *ProfileCache) loadRaw(key string, now time.Time) ([]byte, bool) {
	c.mu.RLock()
	entry, ok := c.entries[key]
	c.mu.RUnlock()
	if !ok {
		return nil, false
	}
	if !entry.expiresAt.IsZero() && now.After(entry.expiresAt) {
		c.mu.Lock()
		if current, ok := c.entries[key]; ok && current.sequence == entry.sequence {
			c.deleteLocked(key)
		}
		c.mu.Unlock()
		return nil, false
	}
	// Entries are never modified after store copies them in, and callers only
	// decode them, so the stored bytes are lent without a copy. Each decode
	// yields an independent response for its caller.
	return entry.raw, true
}

func decodeCachedProfile(raw []byte) (*GetAnotherProfileResponse, error) {
	var resp GetAnotherProfileResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("sekai api: failed to unmarshal cached profile response: %w", err)
	}
	return &resp, nil
}

func (c *ProfileCache) store(key string, raw []byte, expiresAt, now time.Time, ttl time.Duration) {
	if len(raw) > profileCacheMaxItemBytes {
		return
	}
	storedRaw := append([]byte(nil), raw...)

	c.mu.Lock()
	c.deleteLocked(key)
	c.sequence++
	c.entries[key] = profileCacheEntry{raw: storedRaw, expiresAt: expiresAt, sequence: c.sequence}
	c.bytes += int64(len(storedRaw))
	c.evictLocked(profileCacheMaxEntries, profileCacheMaxTotalBytes)
	c.mu.Unlock()

	c.maybeCleanup(now, ttl)
}

func (c *ProfileCache) maybeCleanup(now time.Time, ttl time.Duration) {
	interval := max(ttl, time.Minute)
	oldNext := c.nextCleanup.Load()
	if oldNext != 0 && now.UnixNano() < oldNext {
		return
	}
	if !c.nextCleanup.CompareAndSwap(oldNext, now.Add(interval).UnixNano()) {
		return
	}
	c.mu.Lock()
	for key, entry := range c.entries {
		if !entry.expiresAt.IsZero() && now.After(entry.expiresAt) {
			c.deleteLocked(key)
		}
	}
	c.mu.Unlock()
}

func (c *ProfileCache) evictLocked(maxEntries int, maxBytes int64) {
	for len(c.entries) > maxEntries || c.bytes > maxBytes {
		oldestKey := ""
		oldestSequence := ^uint64(0)
		for key, entry := range c.entries {
			if entry.sequence < oldestSequence {
				oldestKey = key
				oldestSequence = entry.sequence
			}
		}
		if oldestKey == "" {
			c.bytes = 0
			return
		}
		c.deleteLocked(oldestKey)
	}
}

func (c *ProfileCache) deleteLocked(key string) {
	entry, ok := c.entries[key]
	if !ok {
		return
	}
	delete(c.entries, key)
	c.bytes -= int64(len(entry.raw))
	if c.bytes < 0 {
		c.bytes = 0
	}
}
