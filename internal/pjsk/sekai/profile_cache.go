package sekai

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"haruki-cloud/config"
	"haruki-cloud/internal/core/upstreamerr"
	json "haruki-cloud/internal/jsonutil"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/utils/logger"

	"golang.org/x/sync/singleflight"
)

const (
	profileCacheMaxItemBytes  = 16 << 20
	profileCacheMaxTotalBytes = 128 << 20

	// DefaultProfileCacheMaxEntries is the entry capacity of a ProfileCache
	// whose config leaves MaxEntries at zero. Failure entries count too.
	DefaultProfileCacheMaxEntries = 4096
	// DefaultProfileNotFoundTTL is how long a 404 (ErrUserNotFound) answer
	// is cached when the config leaves NotFoundTTL at zero.
	DefaultProfileNotFoundTTL = 30 * time.Minute
	// DefaultProfileFailureTTL is how long a transport failure, timeout or
	// 5xx answer is cached when the config leaves FailureTTL at zero.
	DefaultProfileFailureTTL = 2 * time.Minute
	// DefaultProfileSoftDeadline is the wait of a WithSoftDeadline caller
	// when the config leaves SoftDeadline at zero.
	DefaultProfileSoftDeadline = 1500 * time.Millisecond
)

// ErrProfileSoftTimeout is returned to a WithSoftDeadline caller whose
// profile was not ready within the soft deadline. The shared fetch goes on
// in the background and fills the cache for the next lookup.
var ErrProfileSoftTimeout error = upstreamerr.NewSentinel(upstreamerr.ServiceGameData, upstreamerr.KindTimeout, 0, "sekai api: profile not ready within the soft deadline")

// ProfileCacheConfig configures a ProfileCache. For the durations, zero
// picks the default and a negative value disables the feature (TTL <= 0
// disables the whole cache, negative caching included). MaxEntries <= 0
// keeps the default.
type ProfileCacheConfig struct {
	// TTL is how long a profile stays fresh (backend.api_cache_ttl).
	TTL time.Duration
	// MaxEntries bounds the entries, failure entries included; the least
	// recently used entry is evicted first.
	MaxEntries int
	// NotFoundTTL is how long a 404 answer is cached.
	NotFoundTTL time.Duration
	// FailureTTL is how long a transport failure, timeout or 5xx answer is
	// cached. It is capped at TTL: a failure never outlives the good
	// profiles it stands in for. NotFoundTTL is not capped, since a 404
	// (no such player) is a stable answer rather than an outage.
	FailureTTL time.Duration
	// SoftDeadline is what SoftDeadline reports: the wait callers with a
	// fallback pass to WithSoftDeadline.
	SoftDeadline time.Duration
}

// ProfileCache is the in-process cache of SekaiAPI profile responses. The
// composition root builds one per process and the render App owns it. It
// also caches failed lookups (404 for NotFoundTTL, transport failures,
// timeouts and 5xx for FailureTTL) and answers them with the same error
// until they expire. It is nil-receiver safe: a nil cache, or one with a
// non-positive TTL, fetches every profile directly.
type ProfileCache struct {
	ttl          time.Duration
	notFoundTTL  time.Duration
	failureTTL   time.Duration
	softDeadline time.Duration
	maxEntries   int
	// now is the clock of entry expiry; tests replace it.
	now func() time.Time

	mu          sync.Mutex
	entries     map[string]*list.Element
	lru         *list.List // of *profileCacheEntry, most recently used first
	bytes       int64
	nextCleanup atomic.Int64
	flight      singleflight.Group
	// stale remembers recent successful fetches past their cache entry, to
	// measure stale-while-revalidate potential (sekai.profile_stale_*).
	stale *profileStaleShadow
}

// profileCacheEntry is a cached profile (raw) or a cached failure (err).
type profileCacheEntry struct {
	key       string
	raw       []byte
	err       error
	expiresAt time.Time
}

type profileFlightResult struct {
	raw         []byte
	err         error
	httpElapsed time.Duration
	operations  []commandtrace.Stats
	leader      *profileFlightToken
}

type profileFlightToken byte

// ProfileLookupOption tunes one ProfileCache lookup.
type ProfileLookupOption func(*profileLookupOptions)

type profileLookupOptions struct {
	softDeadline time.Duration
	siblingDone  <-chan struct{}
	siblingGrace time.Duration
}

// WithSoftDeadline bounds how long the caller waits for a profile that is
// not cached: after d it gets ErrProfileSoftTimeout while the shared fetch
// continues in the background (bounded by its own timeout) and fills the
// cache. Only callers that can fall back (to the suite snapshot) should use
// it. d <= 0 waits for the fetch as usual.
func WithSoftDeadline(d time.Duration) ProfileLookupOption {
	return func(o *profileLookupOptions) { o.softDeadline = d }
}

// WithSoftDeadlineAfterSibling keeps a WithSoftDeadline lookup that runs
// alongside another fetch (the suite snapshot) from giving up before that
// fetch is done: the soft deadline then expires no sooner than grace after
// done is closed. Giving up earlier would save no latency, since the caller
// waits for the sibling anyway. It has no effect without a soft deadline.
func WithSoftDeadlineAfterSibling(done <-chan struct{}, grace time.Duration) ProfileLookupOption {
	return func(o *profileLookupOptions) {
		o.siblingDone = done
		o.siblingGrace = max(grace, 0)
	}
}

// NewProfileCache returns a profile cache configured by cfg.
func NewProfileCache(cfg ProfileCacheConfig) *ProfileCache {
	failureTTL := durationOrDefault(cfg.FailureTTL, DefaultProfileFailureTTL)
	if cfg.TTL > 0 {
		failureTTL = min(failureTTL, cfg.TTL)
	}
	return &ProfileCache{
		ttl:          cfg.TTL,
		notFoundTTL:  durationOrDefault(cfg.NotFoundTTL, DefaultProfileNotFoundTTL),
		failureTTL:   failureTTL,
		softDeadline: durationOrDefault(cfg.SoftDeadline, DefaultProfileSoftDeadline),
		maxEntries:   intOrDefault(cfg.MaxEntries, DefaultProfileCacheMaxEntries),
		now:          time.Now,
		entries:      make(map[string]*list.Element),
		lru:          list.New(),
		stale:        newProfileStaleShadow(),
	}
}

// durationOrDefault maps zero to def and a negative value to 0 (off).
func durationOrDefault(value, def time.Duration) time.Duration {
	switch {
	case value == 0:
		return def
	case value < 0:
		return 0
	default:
		return value
	}
}

func intOrDefault(value, def int) int {
	if value <= 0 {
		return def
	}
	return value
}

// TTL reports how long a cached profile stays fresh; 0 disables caching.
func (c *ProfileCache) TTL() time.Duration {
	if c == nil || c.ttl <= 0 {
		return 0
	}
	return c.ttl
}

// SoftDeadline reports the configured wait for callers with a fallback; 0
// (nil or disabled cache, or soft_deadline < 0) means wait for the fetch.
func (c *ProfileCache) SoftDeadline() time.Duration {
	if c.TTL() <= 0 {
		return 0
	}
	return c.softDeadline
}

// GetUserProfile returns the cached profile of (region, userID) or fetches it
// through client, sharing one upstream request between concurrent callers.
// Every caller receives an independently decoded response. A cached failure
// is returned as the same error the fetch produced.
func (c *ProfileCache) GetUserProfile(ctx context.Context, client *HarukiSekaiAPIClient, region, userID string, opts ...ProfileLookupOption) (*GetAnotherProfileResponse, error) {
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
	var lookup profileLookupOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&lookup)
		}
	}

	key := region + ":" + userID
	finishLookup := commandtrace.MeasureOperation(ctx, "sekai.profile_cache_lookup")
	resp, ok, cachedErr := c.load(key, c.now())
	finishLookup()
	if ok {
		if cachedErr != nil {
			commandtrace.RecordOperation(ctx, "sekai.profile_neg_hit", 0)
			return nil, cachedErr
		}
		return resp, nil
	}
	if age, stale := c.stale.age(key, c.now()); stale {
		commandtrace.RecordOperation(ctx, profileStaleOperation(age), 0)
	}

	callerToken := new(profileFlightToken)
	resultCh := c.flight.DoChan(key, func() (any, error) {
		return c.runFlight(ctx, client, region, userID, key, ttl, callerToken), nil
	})
	resolved, err := waitProfileFlight(ctx, resultCh, lookup)
	if err != nil {
		if errors.Is(err, ErrProfileSoftTimeout) {
			commandtrace.RecordOperation(ctx, "sekai.profile_soft_timeout", lookup.softDeadline)
		}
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
	// The fetch is detached from the caller: a caller that gives up (its own
	// cancellation or a soft deadline) leaves it running to fill the cache.
	detached := logger.DetachedContext(parent)
	detached = logger.WithContextAttrs(detached, slog.Bool("shared_work", true))
	sharedBase, cancel := context.WithTimeout(detached, config.HTTPClientTimeout)
	defer cancel()
	sharedCtx, trace := commandtrace.WithNewTrace(sharedBase)
	complete := func(result profileFlightResult) profileFlightResult {
		result.operations = trace.Snapshot().Operations
		return result
	}

	if raw, ok, cachedErr := c.loadRaw(key, c.now()); ok {
		return complete(profileFlightResult{raw: raw, err: cachedErr, leader: callerToken})
	}
	startedAt := time.Now()
	// The upstream body is cached as received: the client has decoded it
	// once (so it is a valid profile), and every caller decodes its own
	// response from it, so it is never encoded again.
	raw, _, err := client.WithContext(sharedCtx).getUserProfileRaw(region, userID)
	result := profileFlightResult{httpElapsed: time.Since(startedAt), leader: callerToken}
	if err != nil {
		if negativeTTL := c.negativeTTL(err); negativeTTL > 0 {
			finishedAt := c.now()
			c.storeError(key, err, finishedAt.Add(negativeTTL), finishedAt, ttl)
		}
		result.err = err
		return complete(result)
	}
	storedAt := c.now()
	c.store(key, raw, storedAt.Add(ttl), storedAt, ttl)
	c.stale.record(key, storedAt)
	result.raw = raw
	return complete(result)
}

// negativeTTL reports how long the failed fetch err is cached: NotFoundTTL
// for a 404, FailureTTL for a transport failure, timeout or 5xx answer
// (maintenance included), and 0 (not cached) for anything else. A
// cancellation, or a failure before any request reached the upstream (a
// saturated local queue, no healthy target), is never cached: it says
// nothing about this player's profile, and caching it would turn a local
// burst into failures for every user looked up during it.
func (c *ProfileCache) negativeTTL(err error) time.Duration {
	if err == nil || errors.Is(err, context.Canceled) || isRequestNotSent(err) {
		return 0
	}
	if errors.Is(err, ErrUserNotFound) {
		return c.notFoundTTL
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return c.failureTTL
	}
	class, ok := upstreamerr.Classify(err)
	if !ok {
		return 0
	}
	switch class.Kind {
	case upstreamerr.KindTimeout, upstreamerr.KindUnavailable, upstreamerr.KindMaintenance:
		return c.failureTTL
	}
	if class.Status >= 500 {
		return c.failureTTL
	}
	return 0
}

// waitProfileFlight waits for the shared fetch, the caller's cancellation or
// the soft deadline (when positive), whichever comes first. With a sibling
// (WithSoftDeadlineAfterSibling) the soft deadline also waits for the
// sibling to finish plus its grace. Giving up never stops the fetch.
func waitProfileFlight(ctx context.Context, resultCh <-chan singleflight.Result, lookup profileLookupOptions) (profileFlightResult, error) {
	finishWait := commandtrace.MeasureOperation(ctx, "sekai.profile_cache_wait")
	defer finishWait()
	var (
		softExpired  <-chan time.Time
		siblingDone  <-chan struct{}
		graceExpired <-chan time.Time
		// deadlinePassed and siblingSettled must both hold to give up.
		deadlinePassed bool
		siblingSettled = true
	)
	if lookup.softDeadline > 0 {
		timer := time.NewTimer(lookup.softDeadline)
		defer timer.Stop()
		softExpired = timer.C
		if lookup.siblingDone != nil {
			siblingDone = lookup.siblingDone
			siblingSettled = false
		}
	}
	for {
		select {
		case <-ctx.Done():
			return profileFlightResult{}, ctx.Err()
		case <-softExpired:
			softExpired = nil
			deadlinePassed = true
		case <-siblingDone:
			siblingDone = nil
			if lookup.siblingGrace > 0 {
				grace := time.NewTimer(lookup.siblingGrace)
				defer grace.Stop()
				graceExpired = grace.C
			} else {
				siblingSettled = true
			}
		case <-graceExpired:
			graceExpired = nil
			siblingSettled = true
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
		if deadlinePassed && siblingSettled {
			return profileFlightResult{}, ErrProfileSoftTimeout
		}
	}
}

func recordProfileFlightStats(ctx context.Context, result profileFlightResult, callerToken *profileFlightToken) {
	commandtrace.MergeOperations(ctx, result.operations)
	if result.httpElapsed > 0 {
		commandtrace.RecordOperation(ctx, "sekai.profile_fetch", result.httpElapsed)
	}
	if result.leader != callerToken {
		commandtrace.RecordOperation(ctx, "sekai.profile_cache_shared", 0)
	}
}

// load returns the cached profile (decoded) or cached failure of key; the
// bool is false on a miss. An entry that no longer decodes is dropped as a miss.
func (c *ProfileCache) load(key string, now time.Time) (*GetAnotherProfileResponse, bool, error) {
	raw, ok, cachedErr := c.loadRaw(key, now)
	if !ok {
		return nil, false, nil
	}
	if cachedErr != nil {
		return nil, true, cachedErr
	}
	resp, err := decodeCachedProfile(raw)
	if err != nil {
		c.mu.Lock()
		c.deleteLocked(key)
		c.mu.Unlock()
		return nil, false, nil
	}
	return resp, true, nil
}

// loadRaw returns the cached encoding of a profile, or the cached failure,
// and marks the entry most recently used. The bytes are shared with the
// cache and must be treated as read-only.
func (c *ProfileCache) loadRaw(key string, now time.Time) ([]byte, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	element, ok := c.entries[key]
	if !ok {
		return nil, false, nil
	}
	entry := element.Value.(*profileCacheEntry)
	if !entry.expiresAt.IsZero() && now.After(entry.expiresAt) {
		c.removeElementLocked(element)
		return nil, false, nil
	}
	c.lru.MoveToFront(element)
	// Entries are never modified after store copies them in, and callers only
	// decode them, so the stored bytes are lent without a copy. Each decode
	// yields an independent response for its caller.
	return entry.raw, true, entry.err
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
	c.put(&profileCacheEntry{key: key, raw: storedRaw, expiresAt: expiresAt})
	c.maybeCleanup(now, ttl)
}

// storeError caches the failure err of key until expiresAt.
func (c *ProfileCache) storeError(key string, err error, expiresAt, now time.Time, ttl time.Duration) {
	c.put(&profileCacheEntry{key: key, err: err, expiresAt: expiresAt})
	c.maybeCleanup(now, ttl)
}

func (c *ProfileCache) put(entry *profileCacheEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.deleteLocked(entry.key)
	c.entries[entry.key] = c.lru.PushFront(entry)
	c.bytes += int64(len(entry.raw))
	c.evictLocked(c.maxEntries, profileCacheMaxTotalBytes)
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
	for _, element := range c.entries {
		entry := element.Value.(*profileCacheEntry)
		if !entry.expiresAt.IsZero() && now.After(entry.expiresAt) {
			c.removeElementLocked(element)
		}
	}
	c.mu.Unlock()
}

// evictLocked drops least recently used entries until both bounds hold.
func (c *ProfileCache) evictLocked(maxEntries int, maxBytes int64) {
	for len(c.entries) > maxEntries || c.bytes > maxBytes {
		oldest := c.lru.Back()
		if oldest == nil {
			c.bytes = 0
			return
		}
		c.removeElementLocked(oldest)
	}
}

func (c *ProfileCache) deleteLocked(key string) {
	if element, ok := c.entries[key]; ok {
		c.removeElementLocked(element)
	}
}

func (c *ProfileCache) removeElementLocked(element *list.Element) {
	entry := element.Value.(*profileCacheEntry)
	c.lru.Remove(element)
	delete(c.entries, entry.key)
	c.bytes -= int64(len(entry.raw))
	if c.bytes < 0 {
		c.bytes = 0
	}
}
