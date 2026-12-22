package snapshot

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	json "haruki-cloud/internal/jsonutil"
	"haruki-cloud/internal/observability/commandtrace"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/utils/logger"
)

// PrivateDataCache is a process-wide cache of Toolbox private-data payloads
// (suite / mysekai), shared across bot commands and keyed by game account
// (server, data type, uid, projection, profile) rather than by requester
// identity.
//
// Freshness and authorization are both enforced per request by the caller's
// own upstream read (see Fetch): a cached payload is only served after the
// caller's authorized request confirms the stored upload_time is still
// current. Because that read carries the same platform / platform_user_id
// authorization as a full fetch, an unauthorized caller fails it and never
// reaches cached data, so sharing by game account does not leak private
// payloads.
//
// Bodies Toolbox sent zstd-encoded are kept in that compressed form (about a
// tenth of the decoded size) and decoded only when a request actually needs
// the JSON: a warm render whose built snapshot is memoized never decodes.
// Other bodies are kept as received.
//
// Retention is an idle TTL: storing an entry or serving it after a
// not-modified answer refreshes it, so accounts in regular use stay cached.
// Every use is revalidated upstream, so the TTL and bounds govern memory only.
//
// The stored body slices are immutable: they are never mutated in place, so a
// reader may share them after releasing the lock without racing a concurrent
// store or eviction.
type PrivateDataCache struct {
	mu         sync.Mutex
	ll         *list.List
	items      map[PrivateDataKey]*list.Element
	curBytes   int64
	maxBytes   int64
	maxEntries int
	ttl        time.Duration
	now        func() time.Time

	// decodedBytes and packedEntries feed Stats without walking the list.
	decodedBytes  int64
	packedEntries int

	// ghosts remembers why recently dropped keys left, so a later miss can
	// be reported as expired or evicted instead of new.
	ghosts  map[PrivateDataKey]*list.Element
	ghostLL *list.List

	decoder *payloadDecoder
	logger  *logger.Logger
}

// PrivateDataKey identifies a private-data payload by game account. It
// deliberately excludes the requester identity so authorized callers share one
// cached payload per account and body shape.
type PrivateDataKey struct {
	Server   string
	DataType string
	UID      int64
	// Projection is the normalized comma-separated field set; empty is full.
	Projection string
	// Profile is the Toolbox Suite profile of a whole-Suite body; empty is
	// the whole document. Bodies of different profiles share upload_time, so
	// without it a 304 could confirm a cached body of another shape.
	Profile string
}

// privateDataPayload is immutable after creation. Internal consumers read the
// decoded JSON through bytes; a caller that exposes mutable bytes must use
// ownedBytes.
type privateDataPayload struct {
	data       []byte
	uploadTime int64
	// versionOnly marks a payload whose upload_time upstream confirmed against
	// a version only the built-snapshot cache holds, so it carries no body.
	versionOnly bool
	// packed, when set, holds the compressed cache body data is decoded from
	// on first use; data is nil then.
	packed *packedPayload
}

// packedPayload decodes one compressed cache body at most once. It is created
// per cache hit, so the decoded JSON lives only as long as the requests (and
// built snapshots) holding this payload, never in the cache itself.
type packedPayload struct {
	cache *PrivateDataCache
	key   PrivateDataKey
	body  []byte
	size  int

	once sync.Once
	data []byte
	err  error
}

// newPrivateDataPayloadContext takes ownership of data: the caller must not
// modify or reuse it afterwards. Fetch results are freshly allocated per
// response (decompressed or read from the body), so nothing else holds them.
func newPrivateDataPayloadContext(ctx context.Context, data []byte) privateDataPayload {
	finishStamp := commandtrace.MeasureOperation(ctx, "snapshot.payload_stamp")
	uploadTime, _ := payloadUploadTime(data)
	finishStamp()
	return privateDataPayload{data: data, uploadTime: uploadTime}
}

// size is the decoded payload length, known without decoding.
func (p privateDataPayload) size() int {
	if p.packed != nil {
		return p.packed.size
	}
	return len(p.data)
}

// bytes returns the decoded JSON, decoding a compressed cache body on first
// use. The result is shared and must not be modified.
func (p privateDataPayload) bytes(ctx context.Context) ([]byte, error) {
	if p.packed == nil {
		return p.data, nil
	}
	return p.packed.decode(ctx)
}

// errCachedBodyUndecodable marks a compressed cache body that failed to
// decode. The entry is already dropped, so a fresh full read recovers.
var errCachedBodyUndecodable = errors.New("snapshot: cached private data body is undecodable")

// undecodable reports whether p is a compressed cache body that fails to
// decode. It decodes p if no request has yet, so it may be called after an
// error from a build that decoded another request's copy of the same body.
func (p privateDataPayload) undecodable(ctx context.Context) bool {
	if p.packed == nil {
		return false
	}
	_, err := p.packed.decode(ctx)
	return err != nil
}

// ownedBytes returns a private copy of the decoded JSON.
func (p privateDataPayload) ownedBytes(ctx context.Context) ([]byte, error) {
	data, err := p.bytes(ctx)
	if err != nil {
		return nil, err
	}
	return slices.Clone(data), nil
}

func (p *packedPayload) decode(ctx context.Context) ([]byte, error) {
	p.once.Do(func() {
		finish := commandtrace.MeasureOperation(ctx, "snapshot.raw_cache_decompress")
		p.data, p.err = p.cache.decoder.decode(p.body, p.size)
		finish()
		if p.err != nil {
			// A body that cannot be decoded is useless to every later request.
			p.cache.dropBody(p.key, p.body)
			p.err = fmt.Errorf("%w: %w", errCachedBodyUndecodable, p.err)
		}
	})
	return p.data, p.err
}

type privateDataStoreEntry struct {
	key PrivateDataKey
	// body is the zstd frame as received when packed, else the decoded JSON.
	body       []byte
	packed     bool
	size       int
	uploadTime int64
	lastUsed   time.Time
}

// Miss reasons reported as toolbox.cache_miss_<reason>.
const (
	privateDataMissNew     = "new"
	privateDataMissExpired = "expired"
	privateDataMissEvicted = "evicted"
	// privateDataMissCorrupt follows a drop of a body that failed to decode.
	privateDataMissCorrupt = "corrupt"
)

type privateDataGhost struct {
	key    PrivateDataKey
	reason string
}

// CacheLimits bounds a process-wide snapshot cache. Zero or negative fields
// select the cache's defaults.
type CacheLimits struct {
	// MaxBytes bounds the retained bytes (compressed bodies count their
	// compressed size).
	MaxBytes   int64
	MaxEntries int
	// IdleTTL drops an entry this long after its last store or use.
	IdleTTL time.Duration
}

const (
	// DefaultPrivateDataCacheMaxBytes bounds retained (mostly compressed)
	// bodies; at Toolbox's ~10x zstd ratio it holds about 3.5 GiB of JSON.
	DefaultPrivateDataCacheMaxBytes   = 384 << 20 // 384 MiB
	DefaultPrivateDataCacheMaxEntries = 50_000
	DefaultPrivateDataCacheIdleTTL    = 6 * time.Hour
)

// NewPrivateDataCache builds a cache with default bounds. The bounds only
// govern memory retention; correctness is guaranteed by per-request upload_time
// validation regardless of eviction.
func NewPrivateDataCache() *PrivateDataCache {
	return NewPrivateDataCacheWithLimits(CacheLimits{})
}

// NewPrivateDataCacheWithLimits builds a cache with explicit bounds; zero or
// negative fields select the defaults.
func NewPrivateDataCacheWithLimits(limits CacheLimits) *PrivateDataCache {
	if limits.MaxBytes <= 0 {
		limits.MaxBytes = DefaultPrivateDataCacheMaxBytes
	}
	if limits.MaxEntries <= 0 {
		limits.MaxEntries = DefaultPrivateDataCacheMaxEntries
	}
	if limits.IdleTTL <= 0 {
		limits.IdleTTL = DefaultPrivateDataCacheIdleTTL
	}
	return &PrivateDataCache{
		ll:         list.New(),
		items:      make(map[PrivateDataKey]*list.Element),
		maxBytes:   limits.MaxBytes,
		maxEntries: limits.MaxEntries,
		ttl:        limits.IdleTTL,
		now:        time.Now,
		ghosts:     make(map[PrivateDataKey]*list.Element),
		ghostLL:    list.New(),
		decoder:    &payloadDecoder{},
		logger:     logger.NewLoggerFromGlobal("PrivateDataCache"),
	}
}

// PrivateDataCacheStats is a point-in-time view of the cache's retention.
type PrivateDataCacheStats struct {
	Entries int
	// Bytes is the retained size; DecodedBytes is what those bodies decode to.
	Bytes        int64
	DecodedBytes int64
	Packed       int
}

// Stats reports the cache's current retention.
func (c *PrivateDataCache) Stats() PrivateDataCacheStats {
	if c == nil {
		return PrivateDataCacheStats{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.statsLocked()
}

func (c *PrivateDataCache) statsLocked() PrivateDataCacheStats {
	return PrivateDataCacheStats{Entries: c.ll.Len(), Bytes: c.curBytes, DecodedBytes: c.decodedBytes, Packed: c.packedEntries}
}

// accountLocked adds (sign 1) or removes (sign -1) entry from the totals.
func (c *PrivateDataCache) accountLocked(entry *privateDataStoreEntry, sign int) {
	c.curBytes += int64(sign * len(entry.body))
	c.decodedBytes += int64(sign * entry.size)
	if entry.packed {
		c.packedEntries += sign
	}
}

// Fetch returns the private-data payload for key, serving the cached copy when
// upstream confirms the stored payload's upload_time is still current.
//
// fetch performs one authorized upstream read. It receives the cached entry's
// upload_time (0 when nothing usable is cached) and reports either the full
// payload or notModified=true when upstream validated that timestamp without
// resending the body. Authorization stays per request: the closure carries the
// caller's own platform identity, and a cached payload is only served after
// that caller's authorized request confirms the timestamp — the cache never
// substitutes one caller's authorization for another's. The returned bool
// reports whether the payload was served from the cross-request cache.
//
// Semantics:
//   - cold (no entry): fetch(0); parse and store the payload's upload_time.
//   - warm, unchanged: fetch(ts) reports notModified; serve the cached payload.
//   - warm, changed:   fetch(ts) returns the new payload; refresh the entry.
//   - any fetch error is returned as-is and the cached payload is never
//     served: the error may be an authorization revocation, not just a blip.
//   - a cached body that fails to decode is dropped and read again in full.
//
// A nil receiver bypasses caching entirely and always calls fetch(0), so the
// cache is an optional dependency.
func (c *PrivateDataCache) Fetch(
	ctx context.Context,
	key PrivateDataKey,
	fetch func(knownUploadTime int64) (data []byte, notModified bool, err error),
) ([]byte, bool, error) {
	payload, hit, err := c.fetchPayloadContext(ctx, key, fetch)
	if err != nil {
		return nil, false, err
	}
	data, err := payload.ownedBytes(ctx)
	if errors.Is(err, errCachedBodyUndecodable) {
		// The undecodable body is dropped; read the payload again in full.
		if payload, hit, err = c.fetchPayloadContext(ctx, key, fetch); err != nil {
			return nil, false, err
		}
		data, err = payload.ownedBytes(ctx)
	}
	if err != nil {
		return nil, false, err
	}
	return data, hit, nil
}

// fetchPayloadContext is fetchPayloadWithFallback for a reader that returns
// decoded bodies only; they are cached as received.
func (c *PrivateDataCache) fetchPayloadContext(
	ctx context.Context,
	key PrivateDataKey,
	fetch func(knownUploadTime int64) (data []byte, notModified bool, err error),
) (privateDataPayload, bool, error) {
	return c.fetchPayloadWithFallback(ctx, key, 0, plainPrivateDataFetcher(fetch))
}

// plainPrivateDataFetcher adapts a reader of decoded bodies.
func plainPrivateDataFetcher(fetch func(int64) ([]byte, bool, error)) conditionalPrivateDataFetcher {
	return func(known int64) (sekaiapi.PrivateDataBody, bool, error) {
		data, notModified, err := fetch(known)
		return sekaiapi.PrivateDataBody{Data: data}, notModified, err
	}
}

// fetchPayloadWithFallback keeps the validated payload and its parsed version
// together, avoiding full-body copies and timestamp scans on the warm path.
//
// For a caller that holds a built snapshot of this payload, when the raw entry
// is gone, fallbackKnown (that snapshot's upload_time) is sent instead of 0,
// and a not-modified answer returns a versionOnly payload: the version is
// confirmed by this caller's own authorized read, and the caller serves its
// built snapshot.
func (c *PrivateDataCache) fetchPayloadWithFallback(
	ctx context.Context,
	key PrivateDataKey,
	fallbackKnown int64,
	fetch conditionalPrivateDataFetcher,
) (privateDataPayload, bool, error) {
	var (
		cached privateDataStoreEntry
		found  bool
	)
	known := int64(0)
	if c != nil {
		finishLookup := commandtrace.MeasureOperation(ctx, "snapshot.raw_cache_lookup")
		var reason string
		cached, found, reason = c.load(key)
		finishLookup()
		if found {
			known = cached.uploadTime
		} else {
			commandtrace.RecordOperation(ctx, "toolbox.cache_miss_"+reason, 0)
		}
	} else {
		commandtrace.RecordOperation(ctx, "snapshot.raw_cache_bypass", 0)
	}
	if !found && fallbackKnown > 0 {
		known = fallbackKnown
	}

	body, notModified, err := fetch(known)
	if err != nil {
		return privateDataPayload{}, false, err
	}
	if notModified {
		if !found && fallbackKnown > 0 {
			commandtrace.RecordOperation(ctx, "snapshot.raw_cache_version_only", 0)
			return privateDataPayload{uploadTime: fallbackKnown, versionOnly: true}, false, nil
		}
		if !found {
			// Upstream cannot validate a timestamp this request never sent.
			return privateDataPayload{}, false, fmt.Errorf("snapshot: upstream reported not-modified without a cached payload")
		}
		commandtrace.RecordOperation(ctx, "snapshot.raw_cache_hit", 0)
		c.touch(key, cached.uploadTime)
		return c.payloadOf(cached), true, nil
	}
	if c != nil {
		commandtrace.RecordOperation(ctx, "snapshot.raw_cache_miss", 0)
	}
	payload := newPrivateDataPayloadContext(ctx, body.Data)
	if c != nil && payload.uploadTime > 0 {
		c.storePayload(ctx, key, payload, body.Packed)
	}
	return payload, false, nil
}

// payloadOf serves a validated entry: a decoded body is shared as is, a
// compressed one is decoded on first use.
func (c *PrivateDataCache) payloadOf(entry privateDataStoreEntry) privateDataPayload {
	if !entry.packed {
		return privateDataPayload{data: entry.body, uploadTime: entry.uploadTime}
	}
	return privateDataPayload{
		uploadTime: entry.uploadTime,
		packed:     &packedPayload{cache: c, key: entry.key, body: entry.body, size: entry.size},
	}
}

// holds reports whether a live entry for key is cached, without touching,
// expiring or tracing it. The answer can be stale by the time it is used;
// callers only use it to decide whether a fallback upload_time could matter.
func (c *PrivateDataCache) holds(key PrivateDataKey) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	return ok && !c.expiredLocked(el.Value.(*privateDataStoreEntry), c.now())
}

// load returns a copy of the live entry for key, or the reason it is missing.
// It does not refresh the entry: only a validated use does (see touch).
func (c *PrivateDataCache) load(key PrivateDataKey) (privateDataStoreEntry, bool, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	if !ok {
		if ghost, ok := c.ghosts[key]; ok {
			return privateDataStoreEntry{}, false, ghost.Value.(*privateDataGhost).reason
		}
		return privateDataStoreEntry{}, false, privateDataMissNew
	}
	entry := el.Value.(*privateDataStoreEntry)
	if c.expiredLocked(entry, c.now()) {
		c.removeElementLocked(el, privateDataMissExpired)
		return privateDataStoreEntry{}, false, privateDataMissExpired
	}
	return *entry, true, ""
}

// touch refreshes the idle TTL and recency of the entry upstream just
// validated, unless a concurrent store replaced it meanwhile.
func (c *PrivateDataCache) touch(key PrivateDataKey, uploadTime int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	if !ok {
		return
	}
	entry := el.Value.(*privateDataStoreEntry)
	if entry.uploadTime != uploadTime {
		return
	}
	entry.lastUsed = c.now()
	c.ll.MoveToFront(el)
}

// storePayload caches payload under key. packed is the compressed body as
// received; when present it is retained instead of the decoded JSON.
func (c *PrivateDataCache) storePayload(ctx context.Context, key PrivateDataKey, payload privateDataPayload, packed []byte) {
	entry := &privateDataStoreEntry{key: key, body: payload.data, size: len(payload.data), uploadTime: payload.uploadTime}
	if len(packed) > 0 {
		// Clone: a response buffer may carry spare capacity worth keeping out
		// of a long-lived cache.
		entry.body = slices.Clone(packed)
		entry.packed = true
	}
	c.mu.Lock()
	now := c.now()
	entry.lastUsed = now
	c.sweepExpiredTailLocked(now)
	if el, ok := c.items[key]; ok {
		c.accountLocked(el.Value.(*privateDataStoreEntry), -1)
		// Replace with a fresh entry rather than mutating the existing one so a
		// concurrent reader that already copied the old entry keeps reading
		// immutable data.
		el.Value = entry
		c.ll.MoveToFront(el)
	} else {
		c.items[key] = c.ll.PushFront(entry)
	}
	c.accountLocked(entry, 1)
	c.forgetGhostLocked(key)
	evicted := c.evictLocked()
	stats := c.statsLocked()
	c.mu.Unlock()
	if c.logger.Enabled(ctx, slog.LevelDebug) {
		c.logger.DebugContext(ctx, "toolbox private data cached",
			"data_type", key.DataType,
			"packed", entry.packed,
			"body_bytes", len(entry.body),
			"decoded_bytes", entry.size,
			"evicted", evicted,
			"cache_entries", stats.Entries,
			"cache_bytes", stats.Bytes,
			"cache_decoded_bytes", stats.DecodedBytes,
		)
	}
}

// dropBody removes key's entry if it still holds body, which failed to decode.
func (c *PrivateDataCache) dropBody(key PrivateDataKey, body []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	if !ok {
		return
	}
	if stored := el.Value.(*privateDataStoreEntry).body; len(stored) > 0 && len(body) > 0 && &stored[0] == &body[0] {
		c.removeElementLocked(el, privateDataMissCorrupt)
	}
}

func (c *PrivateDataCache) expiredLocked(entry *privateDataStoreEntry, now time.Time) bool {
	return c.ttl > 0 && now.Sub(entry.lastUsed) > c.ttl
}

// sweepExpiredTailLocked drops expired entries from the LRU tail. Recency
// order matches lastUsed order (both move together), so the walk stops at
// the first live entry.
func (c *PrivateDataCache) sweepExpiredTailLocked(now time.Time) {
	for el := c.ll.Back(); el != nil; el = c.ll.Back() {
		if !c.expiredLocked(el.Value.(*privateDataStoreEntry), now) {
			return
		}
		c.removeElementLocked(el, privateDataMissExpired)
	}
}

func (c *PrivateDataCache) evictLocked() int {
	evicted := 0
	for (c.maxEntries > 0 && c.ll.Len() > c.maxEntries) || (c.maxBytes > 0 && c.curBytes > c.maxBytes) {
		el := c.ll.Back()
		if el == nil {
			break
		}
		c.removeElementLocked(el, privateDataMissEvicted)
		evicted++
	}
	return evicted
}

func (c *PrivateDataCache) removeElementLocked(el *list.Element, reason string) {
	entry := el.Value.(*privateDataStoreEntry)
	c.ll.Remove(el)
	delete(c.items, entry.key)
	c.accountLocked(entry, -1)
	c.rememberGhostLocked(entry.key, reason)
}

// rememberGhostLocked records why key left, bounded to maxEntries keys.
func (c *PrivateDataCache) rememberGhostLocked(key PrivateDataKey, reason string) {
	if el, ok := c.ghosts[key]; ok {
		el.Value.(*privateDataGhost).reason = reason
		c.ghostLL.MoveToFront(el)
		return
	}
	c.ghosts[key] = c.ghostLL.PushFront(&privateDataGhost{key: key, reason: reason})
	for c.ghostLL.Len() > max(c.maxEntries, 1) {
		back := c.ghostLL.Back()
		c.ghostLL.Remove(back)
		delete(c.ghosts, back.Value.(*privateDataGhost).key)
	}
}

func (c *PrivateDataCache) forgetGhostLocked(key PrivateDataKey) {
	if el, ok := c.ghosts[key]; ok {
		c.ghostLL.Remove(el)
		delete(c.ghosts, key)
	}
}

// parseTopLevelUploadTime extracts the top-level upload_time (seconds) embedded
// in a full private-data payload, matching the value the key=upload_time probe
// returns. Returns an error when the field is absent or unparseable, in which
// case the caller skips caching.
func parseTopLevelUploadTime(payload []byte) (int64, error) {
	var envelope struct {
		UploadTime *int64 `json:"upload_time"`
	}
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return 0, err
	}
	if envelope.UploadTime == nil {
		return 0, fmt.Errorf("upload_time is missing")
	}
	return *envelope.UploadTime, nil
}
