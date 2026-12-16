package handler

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"haruki-cloud/config"
	"haruki-cloud/internal/observability/commandtrace"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/utils/logger"

	"golang.org/x/sync/singleflight"
	json "haruki-cloud/internal/jsonutil"
)

type sekaiProfileCacheEntry struct {
	raw       []byte
	expiresAt time.Time
	sequence  uint64
}

const (
	sekaiProfileCacheMaxItemBytes  = 16 << 20
	sekaiProfileCacheMaxEntries    = 256
	sekaiProfileCacheMaxTotalBytes = 128 << 20
)

type sekaiProfileFlightResult struct {
	raw           []byte
	err           error
	httpElapsed   time.Duration
	encodeElapsed time.Duration
	operations    []commandtrace.Stats
	leader        *sekaiProfileFlightToken
}

type sekaiProfileFlightToken byte

var (
	sekaiProfileCacheMu          sync.RWMutex
	sekaiProfileCache            = make(map[string]sekaiProfileCacheEntry)
	sekaiProfileCacheGroup       singleflight.Group
	sekaiProfileCacheNextCleanup atomic.Int64
	sekaiProfileCacheBytes       int64
	sekaiProfileCacheSequence    uint64
)

func fetchCachedSekaiUserProfile(ctx context.Context, app *renderapp.App, region, userID string) (*sekaiapi.GetAnotherProfileResponse, error) {
	if app == nil || app.SekaiAPI == nil {
		return nil, sekaiapi.ErrClientNotConfigured
	}
	if ctx == nil {
		ctx = context.TODO()
	}
	region = strings.ToLower(strings.TrimSpace(region))
	userID = strings.TrimSpace(userID)
	if region == "" || userID == "" {
		return nil, fmt.Errorf("sekai api: profile selector is incomplete")
	}

	ttl := config.Cfg.Backend.APICacheTTL
	if ttl <= 0 {
		return app.SekaiAPI.WithContext(ctx).GetUserProfile(region, userID)
	}

	key := region + ":" + userID
	finishLookup := commandtrace.MeasureOperation(ctx, "sekai.profile_cache_lookup")
	resp, ok, err := loadCachedSekaiUserProfile(key, time.Now())
	finishLookup()
	if err != nil {
		return nil, err
	} else if ok {
		return resp, nil
	}

	callerToken := new(sekaiProfileFlightToken)
	resultCh := startSekaiProfileFlight(ctx, app, region, userID, key, ttl, callerToken)
	resolved, err := waitSekaiProfileFlight(ctx, resultCh)
	if err != nil {
		return nil, err
	}
	recordSekaiProfileFlightStats(ctx, resolved, callerToken)
	if resolved.err != nil {
		return nil, resolved.err
	}
	startedAt := time.Now()
	response, decodeErr := decodeSekaiUserProfile(resolved.raw)
	commandtrace.RecordOperation(ctx, "sekai.profile_decode", time.Since(startedAt))
	return response, decodeErr
}

// sekaiProfilePrefetch is a fetchCachedSekaiUserProfile call started ahead of
// the step that consumes it, so it overlaps another upstream fetch.
type sekaiProfilePrefetch struct {
	done chan struct{}
	resp *sekaiapi.GetAnotherProfileResponse
	err  error
}

func prefetchSekaiUserProfile(ctx context.Context, app *renderapp.App, region, userID string) *sekaiProfilePrefetch {
	prefetch := &sekaiProfilePrefetch{done: make(chan struct{})}
	go func() {
		defer close(prefetch.done)
		prefetch.resp, prefetch.err = fetchCachedSekaiUserProfile(ctx, app, region, userID)
	}()
	return prefetch
}

// wait blocks until the fetch finishes. It is safe to call more than once.
func (p *sekaiProfilePrefetch) wait() (*sekaiapi.GetAnotherProfileResponse, error) {
	<-p.done
	return p.resp, p.err
}

func startSekaiProfileFlight(
	ctx context.Context,
	app *renderapp.App,
	region, userID, key string,
	ttl time.Duration,
	callerToken *sekaiProfileFlightToken,
) <-chan singleflight.Result {
	return sekaiProfileCacheGroup.DoChan(key, func() (any, error) {
		return runSekaiProfileFlight(ctx, app, region, userID, key, ttl, callerToken), nil
	})
}

func runSekaiProfileFlight(
	parent context.Context,
	app *renderapp.App,
	region, userID, key string,
	ttl time.Duration,
	callerToken *sekaiProfileFlightToken,
) sekaiProfileFlightResult {
	detached := logger.DetachedContext(parent)
	detached = logger.WithContextAttrs(detached, slog.Bool("shared_work", true))
	sharedBase, cancel := context.WithTimeout(detached, config.HTTPClientTimeout)
	defer cancel()
	sharedCtx, trace := commandtrace.WithNewTrace(sharedBase)
	complete := func(result sekaiProfileFlightResult) sekaiProfileFlightResult {
		result.operations = trace.Snapshot().Operations
		return result
	}

	now := time.Now()
	if raw, ok := loadCachedSekaiUserProfileRaw(key, now); ok {
		return complete(sekaiProfileFlightResult{raw: raw, leader: callerToken})
	}
	startedAt := time.Now()
	resp, err := app.SekaiAPI.WithContext(sharedCtx).GetUserProfile(region, userID)
	result := sekaiProfileFlightResult{httpElapsed: time.Since(startedAt), leader: callerToken}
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
	storeCachedSekaiUserProfile(key, raw, now.Add(ttl), now, ttl)
	result.raw = raw
	return complete(result)
}

func waitSekaiProfileFlight(ctx context.Context, resultCh <-chan singleflight.Result) (sekaiProfileFlightResult, error) {
	finishWait := commandtrace.MeasureOperation(ctx, "sekai.profile_cache_wait")
	defer finishWait()
	select {
	case <-ctx.Done():
		return sekaiProfileFlightResult{}, ctx.Err()
	case result := <-resultCh:
		if result.Err != nil {
			return sekaiProfileFlightResult{}, result.Err
		}
		resolved, ok := result.Val.(sekaiProfileFlightResult)
		if !ok {
			return sekaiProfileFlightResult{}, fmt.Errorf("sekai api: unexpected cached profile result type %T", result.Val)
		}
		return resolved, nil
	}
}

func recordSekaiProfileFlightStats(ctx context.Context, result sekaiProfileFlightResult, callerToken *sekaiProfileFlightToken) {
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

func loadCachedSekaiUserProfile(key string, now time.Time) (*sekaiapi.GetAnotherProfileResponse, bool, error) {
	raw, ok := loadCachedSekaiUserProfileRaw(key, now)
	if !ok {
		return nil, false, nil
	}

	resp, err := decodeSekaiUserProfile(raw)
	if err != nil {
		sekaiProfileCacheMu.Lock()
		deleteSekaiUserProfileCacheEntryLocked(key)
		sekaiProfileCacheMu.Unlock()
		return nil, false, nil
	}
	return resp, true, nil
}

// loadCachedSekaiUserProfileRaw returns the cached encoding of a profile. The
// bytes are shared with the cache and must be treated as read-only.
func loadCachedSekaiUserProfileRaw(key string, now time.Time) ([]byte, bool) {
	sekaiProfileCacheMu.RLock()
	entry, ok := sekaiProfileCache[key]
	sekaiProfileCacheMu.RUnlock()
	if !ok {
		return nil, false
	}

	if !entry.expiresAt.IsZero() && now.After(entry.expiresAt) {
		sekaiProfileCacheMu.Lock()
		if current, ok := sekaiProfileCache[key]; ok && current.sequence == entry.sequence {
			deleteSekaiUserProfileCacheEntryLocked(key)
		}
		sekaiProfileCacheMu.Unlock()
		return nil, false
	}
	// Entries are never modified after storeCachedSekaiUserProfile copies them
	// in, and callers only decode them, so the stored bytes are lent without a
	// copy. Each decode yields an independent response for its caller.
	return entry.raw, true
}

func decodeSekaiUserProfile(raw []byte) (*sekaiapi.GetAnotherProfileResponse, error) {
	var resp sekaiapi.GetAnotherProfileResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("sekai api: failed to unmarshal cached profile response: %w", err)
	}
	return &resp, nil
}

func storeCachedSekaiUserProfile(key string, raw []byte, expiresAt, now time.Time, ttl time.Duration) {
	if len(raw) > sekaiProfileCacheMaxItemBytes {
		return
	}
	storedRaw := append([]byte(nil), raw...)

	sekaiProfileCacheMu.Lock()
	deleteSekaiUserProfileCacheEntryLocked(key)
	sekaiProfileCacheSequence++
	sekaiProfileCache[key] = sekaiProfileCacheEntry{
		raw:       storedRaw,
		expiresAt: expiresAt,
		sequence:  sekaiProfileCacheSequence,
	}
	sekaiProfileCacheBytes += int64(len(storedRaw))
	evictSekaiUserProfileCacheLocked(sekaiProfileCacheMaxEntries, sekaiProfileCacheMaxTotalBytes)
	sekaiProfileCacheMu.Unlock()

	maybeCleanupSekaiUserProfileCache(now, ttl)
}

func maybeCleanupSekaiUserProfileCache(now time.Time, ttl time.Duration) {
	interval := ttl
	if interval < time.Minute {
		interval = time.Minute
	}

	oldNext := sekaiProfileCacheNextCleanup.Load()
	if oldNext != 0 && now.UnixNano() < oldNext {
		return
	}
	newNext := now.Add(interval).UnixNano()
	if !sekaiProfileCacheNextCleanup.CompareAndSwap(oldNext, newNext) {
		return
	}

	sekaiProfileCacheMu.Lock()
	for key, entry := range sekaiProfileCache {
		if !entry.expiresAt.IsZero() && now.After(entry.expiresAt) {
			deleteSekaiUserProfileCacheEntryLocked(key)
		}
	}
	sekaiProfileCacheMu.Unlock()
}

func evictSekaiUserProfileCacheLocked(maxEntries int, maxBytes int64) {
	for len(sekaiProfileCache) > maxEntries || sekaiProfileCacheBytes > maxBytes {
		oldestKey := ""
		oldestSequence := ^uint64(0)
		for key, entry := range sekaiProfileCache {
			if entry.sequence < oldestSequence {
				oldestKey = key
				oldestSequence = entry.sequence
			}
		}
		if oldestKey == "" {
			sekaiProfileCacheBytes = 0
			return
		}
		deleteSekaiUserProfileCacheEntryLocked(oldestKey)
	}
}

func deleteSekaiUserProfileCacheEntryLocked(key string) {
	entry, ok := sekaiProfileCache[key]
	if !ok {
		return
	}
	delete(sekaiProfileCache, key)
	sekaiProfileCacheBytes -= int64(len(entry.raw))
	if sekaiProfileCacheBytes < 0 {
		sekaiProfileCacheBytes = 0
	}
}
