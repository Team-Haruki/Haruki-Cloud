package snapshot

import (
	"container/list"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// BuiltSnapshotCache memoizes fully built Snapshots across commands so a warm
// render of unchanged data skips factory.Build entirely — the JSON normalize,
// the full suite unmarshal, the leader-image DB lookup, and the model
// transforms.
//
// Correctness comes from the key: a built snapshot is fully determined by its
// region, account, Suite field set or profile, and the upload_time of each source payload, so an entry can
// only ever be reused for byte-identical inputs. Freshness is inherited from the
// private-data layer — the caller reaches this cache only after an authorized
// upload_time probe validated those same upload_times for this request, so a
// changed account produces a different key and a fresh build.
//
// The stored Snapshot is shared read-only across concurrent requests. This is
// safe because every Snapshot accessor returns freshly built/defensively copied
// values and no accessor mutates the Snapshot; the two non-copying accessors
// (RawData, MusicMetaView) expose data every caller treats as read-only.
type BuiltSnapshotCache struct {
	builds     singleflight.Group
	mu         sync.Mutex
	ll         *list.List
	items      map[builtSnapshotKey]*list.Element
	maxEntries int
	maxBytes   int64
	curBytes   int64
	ttl        time.Duration
	now        func() time.Time

	// latest maps an account and field set to the newest stored key, so a
	// raw-cache miss can still revalidate a built snapshot (see latestKey).
	latest map[builtSnapshotIdentity]builtSnapshotKey
}

// builtSnapshotKey fully determines a built snapshot. MySekaiUploadTime is 0
// when NeedMySekai is false (mysekai data is not part of the snapshot).
type builtSnapshotKey struct {
	Region            string
	UID               int64
	SuiteUploadTime   int64
	SuiteProjection   string
	SuiteProfile      string
	NeedMySekai       bool
	MySekaiUploadTime int64
}

// builtSnapshotIdentity is a builtSnapshotKey without its upload_times.
type builtSnapshotIdentity struct {
	Region          string
	UID             int64
	SuiteProjection string
	SuiteProfile    string
	NeedMySekai     bool
}

func (k builtSnapshotKey) identity() builtSnapshotIdentity {
	return builtSnapshotIdentity{Region: k.Region, UID: k.UID, SuiteProjection: k.SuiteProjection, SuiteProfile: k.SuiteProfile, NeedMySekai: k.NeedMySekai}
}

// builtSnapshotEntry is replaced on Put; only lastUsed changes in place, and
// only under the cache lock.
type builtSnapshotEntry struct {
	key         builtSnapshotKey
	snapshot    Snapshot
	lastUsed    time.Time
	approxBytes int64
}

const (
	// Built snapshots retain both the parsed model and the raw JSON, so they are
	// larger per entry than raw payloads; keep the population bound conservative
	// and rely on the raw-bytes cache + factory.Build for the long tail.
	DefaultBuiltSnapshotCacheMaxEntries = 2048
	// DefaultBuiltSnapshotCacheIdleTTL drops an entry this long after its
	// last store or hit.
	DefaultBuiltSnapshotCacheIdleTTL = 6 * time.Hour
	// DefaultBuiltSnapshotCacheMaxBytes bounds the estimated retained memory.
	// Keys embed upload_time, so once an account uploads new data the old
	// entry is never queried again and Get's lazy TTL check never fires for
	// it — without a byte bound and the Put-time tail sweep, 2048 multi-MB
	// churned entries could pin >20GiB. With the old 3x estimate the 1GiB
	// budget really held about 400MiB; 512MiB at the measured 1.3x keeps about
	// the same number of entries and actual memory.
	DefaultBuiltSnapshotCacheMaxBytes = 512 << 20 // 512MiB estimated
	// builtSnapshotSizePercent scales source payload size to an estimate of a
	// built entry's footprint. The entry pins the decoded source JSON (the
	// private-data cache keeps zstd bodies compressed, so this is usually the
	// only decoded copy) plus a typed model of about 0.1-0.3x the payload;
	// measured retention is 1.1-1.3x.
	builtSnapshotSizePercent = 130
)

// NewBuiltSnapshotCache builds a cache with default bounds. Bounds govern only
// memory retention; correctness never depends on retention.
func NewBuiltSnapshotCache() *BuiltSnapshotCache {
	return NewBuiltSnapshotCacheFromLimits(CacheLimits{})
}

// NewBuiltSnapshotCacheFromLimits builds a cache from configured bounds; zero
// or negative fields select the defaults.
func NewBuiltSnapshotCacheFromLimits(limits CacheLimits) *BuiltSnapshotCache {
	if limits.MaxEntries <= 0 {
		limits.MaxEntries = DefaultBuiltSnapshotCacheMaxEntries
	}
	if limits.MaxBytes <= 0 {
		limits.MaxBytes = DefaultBuiltSnapshotCacheMaxBytes
	}
	if limits.IdleTTL <= 0 {
		limits.IdleTTL = DefaultBuiltSnapshotCacheIdleTTL
	}
	return NewBuiltSnapshotCacheWithLimits(limits.MaxEntries, limits.MaxBytes, limits.IdleTTL)
}

// NewBuiltSnapshotCacheWithLimits builds a cache with explicit bounds. A
// non-positive maxEntries or maxBytes disables that bound; a non-positive ttl
// disables expiry.
func NewBuiltSnapshotCacheWithLimits(maxEntries int, maxBytes int64, ttl time.Duration) *BuiltSnapshotCache {
	return &BuiltSnapshotCache{
		ll:         list.New(),
		items:      make(map[builtSnapshotKey]*list.Element),
		latest:     make(map[builtSnapshotIdentity]builtSnapshotKey),
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
		ttl:        ttl,
		now:        time.Now,
	}
}

// Get returns the memoized snapshot for key, or nil on miss / expiry. A hit
// refreshes the entry's idle TTL. A nil receiver always misses, so the cache
// is an optional dependency.
func (c *BuiltSnapshotCache) Get(key builtSnapshotKey) Snapshot {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	if !ok {
		return nil
	}
	entry := el.Value.(*builtSnapshotEntry)
	now := c.now()
	if c.ttl > 0 && now.Sub(entry.lastUsed) > c.ttl {
		c.removeElementLocked(el)
		return nil
	}
	entry.lastUsed = now
	c.ll.MoveToFront(el)
	return entry.snapshot
}

// latestKey returns the newest live key stored for an account and field set.
// Its upload_times are what a raw-cache miss sends upstream as the known
// version: a not-modified answer to that caller's own authorized read makes
// the entry under this key servable, exactly as for a raw-cache hit.
func (c *BuiltSnapshotCache) latestKey(id builtSnapshotIdentity) (builtSnapshotKey, bool) {
	if c == nil {
		return builtSnapshotKey{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	key, ok := c.latest[id]
	if !ok {
		return builtSnapshotKey{}, false
	}
	el, ok := c.items[key]
	if !ok {
		return builtSnapshotKey{}, false
	}
	if c.ttl > 0 && c.now().Sub(el.Value.(*builtSnapshotEntry).lastUsed) > c.ttl {
		return builtSnapshotKey{}, false
	}
	return key, true
}

// Put stores a built snapshot under key. payloadBytes is the total size of the
// source payloads the snapshot was built from (suite + mysekai JSON); the
// retained footprint is estimated as payloadBytes×builtSnapshotSizePercent/100.
// A nil receiver or snapshot is a no-op.
func (c *BuiltSnapshotCache) Put(key builtSnapshotKey, snapshot Snapshot, payloadBytes int64) {
	if c == nil || snapshot == nil {
		return
	}
	approx := payloadBytes * builtSnapshotSizePercent / 100
	if approx < 0 {
		approx = 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	c.sweepExpiredTailLocked(now)
	if el, ok := c.items[key]; ok {
		c.curBytes += approx - el.Value.(*builtSnapshotEntry).approxBytes
		el.Value = &builtSnapshotEntry{key: key, snapshot: snapshot, lastUsed: now, approxBytes: approx}
		c.ll.MoveToFront(el)
	} else {
		el = c.ll.PushFront(&builtSnapshotEntry{key: key, snapshot: snapshot, lastUsed: now, approxBytes: approx})
		c.items[key] = el
		c.curBytes += approx
	}
	c.latest[key.identity()] = key
	for (c.maxEntries > 0 && c.ll.Len() > c.maxEntries) || (c.maxBytes > 0 && c.curBytes > c.maxBytes) {
		back := c.ll.Back()
		if back == nil {
			break
		}
		c.removeElementLocked(back)
	}
}

// sweepExpiredTailLocked drops expired entries from the LRU tail. Entries
// whose key was churned by a new upload are never Get-ed again, so Get's lazy
// expiry cannot reclaim them; they sink to the tail as live entries stay hot.
// Recency order matches lastUsed order (Get and Put move both), which makes a
// stop-at-first-fresh tail walk an amortized-O(1) reclaim.
func (c *BuiltSnapshotCache) sweepExpiredTailLocked(now time.Time) {
	if c.ttl <= 0 {
		return
	}
	for {
		back := c.ll.Back()
		if back == nil {
			return
		}
		entry := back.Value.(*builtSnapshotEntry)
		if now.Sub(entry.lastUsed) <= c.ttl {
			return
		}
		c.removeElementLocked(back)
	}
}

func (c *BuiltSnapshotCache) removeElementLocked(el *list.Element) {
	entry := el.Value.(*builtSnapshotEntry)
	c.ll.Remove(el)
	delete(c.items, entry.key)
	if id := entry.key.identity(); c.latest[id] == entry.key {
		delete(c.latest, id)
	}
	c.curBytes -= entry.approxBytes
	if c.curBytes < 0 {
		c.curBytes = 0
	}
}
