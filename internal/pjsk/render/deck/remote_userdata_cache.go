package deck

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"haruki-cloud/internal/core/upstreamerr"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/utils/logger"

	"golang.org/x/sync/singleflight"
)

const (
	remoteUserdataCacheEntries = 256
	// deck-service keeps cached userdata for 30 minutes after its last use
	// (DECK_USERDATA_CACHE_TTL_SECONDS default 1800, refreshed on lookup), so
	// an entry is fresh for as long after its own last use. An entry past
	// that is still tried once: another Cloud process may have kept the hash
	// alive, and a hash deck-service no longer holds costs one "User data not
	// found" reply before the re-upload in doRecommendBatch.
	remoteUserdataCacheTTL     = 30 * time.Minute
	remoteUserdataMaxHashBytes = 4096
)

// Owned by one target state. Only digests and remote handles are retained,
// never the user's payload or the compressed upload.
type remoteUserdataCache struct {
	mu      sync.Mutex
	items   map[[32]byte]*list.Element
	lru     list.List
	uploads singleflight.Group
	// now is time.Now; tests replace it.
	now func() time.Time
}

type remoteUserdataEntry struct {
	key  [32]byte
	hash string
	// usedAt is the last upload or lookup of the entry (guarded by the
	// cache mutex).
	usedAt time.Time
}

func (c *remoteUserdataCache) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// get returns the entry of key and marks it used. expired reports that it
// had been idle for remoteUserdataCacheTTL: deck-service has probably
// dropped the hash, but trying it is cheaper than uploading.
func (c *remoteUserdataCache) get(key [32]byte) (entry *remoteUserdataEntry, expired bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el := c.items[key]
	if el == nil {
		return nil, false
	}
	entry = el.Value.(*remoteUserdataEntry)
	now := c.clock()
	expired = now.Sub(entry.usedAt) >= remoteUserdataCacheTTL
	entry.usedAt = now
	c.lru.MoveToFront(el)
	return entry, expired
}

func (c *remoteUserdataCache) put(key [32]byte, hash string) *remoteUserdataEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.items == nil {
		c.items = make(map[[32]byte]*list.Element)
	}
	if old := c.items[key]; old != nil {
		c.remove(old)
	}
	entry := &remoteUserdataEntry{key: key, hash: hash, usedAt: c.clock()}
	c.items[key] = c.lru.PushFront(entry)
	for len(c.items) > remoteUserdataCacheEntries {
		c.remove(c.lru.Back())
	}
	return entry
}

func (c *remoteUserdataCache) invalidate(key [32]byte, failed *remoteUserdataEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el := c.items[key]; el != nil && el.Value.(*remoteUserdataEntry) == failed {
		// A delayed failure must not erase a newer upload, even if the service
		// returns the same deterministic hash after restarting.
		c.remove(el)
	}
}

func (c *remoteUserdataCache) remove(el *list.Element) {
	delete(c.items, el.Value.(*remoteUserdataEntry).key)
	c.lru.Remove(el)
}

func remoteUserdataDigest(ctx context.Context, data []byte) [32]byte {
	finish := commandtrace.MeasureOperation(ctx, "deck.userdata_hash")
	defer finish()
	return sha256.Sum256(data)
}

type remoteUserdataFlight struct {
	retryAfterLeaderCancel bool
	entry                  *remoteUserdataEntry
	operations             []commandtrace.Stats
}

// cachedUserdata returns the deck-service handle of the userdata keyed by
// key, uploading data when this target has none. afterRemoteMiss marks the
// re-upload after deck-service rejected a known hash (counted as
// deck.userdata_remote_miss by the caller, not as a new miss). data is only
// read, and only until cachedUserdata returns.
func (r *RemoteDeckRecommender) cachedUserdata(ctx context.Context, exec *remoteExecution, key [32]byte, data []byte, afterRemoteMiss bool) (*remoteUserdataEntry, error) {
	state := exec.state
	cache := &state.userdata
	recorded := afterRemoteMiss
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if entry, expired := cache.get(key); entry != nil {
			if expired {
				commandtrace.RecordOperation(ctx, "deck.userdata_miss_expired", 0)
			} else {
				commandtrace.RecordOperation(ctx, "deck.userdata_cache_hit", 0)
			}
			return entry, nil
		}
		if !recorded {
			commandtrace.RecordOperation(ctx, "deck.userdata_miss_new", 0)
			recorded = true
		}
		base := logger.DetachedContext(ctx)
		var leader atomic.Bool
		result := cache.uploads.DoChan(hex.EncodeToString(key[:]), func() (any, error) {
			leader.Store(true)
			if err := ctx.Err(); err != nil {
				return remoteUserdataFlight{retryAfterLeaderCancel: true}, err
			}
			if entry, _ := cache.get(key); entry != nil {
				return remoteUserdataFlight{entry: entry}, nil
			}
			// The upload reads the leader's data without a copy: the leader's
			// cancellation path drains this flight before it returns, so the
			// buffer outlives every read.
			shared, cancel := context.WithTimeout(base, r.readySharedTimeout())
			defer cancel()
			// Upload remains tied to the initiating request's upstream lease.
			// If it cancels, surviving waiters retry under their own request.
			stop := context.AfterFunc(ctx, cancel)
			defer stop()
			if ctx.Err() != nil {
				cancel()
			}
			shared, trace := commandtrace.WithNewTrace(shared)
			finish := commandtrace.MeasureOperation(shared, "deck.userdata_upload")
			payload := buildMultipartPayload(shared, data)
			var response remoteUserDataCacheResponse
			err := r.postBinary(shared, exec.shared(), "/cache_userdata", payload, &response)
			if err == nil && (strings.TrimSpace(response.UserdataHash) == "" || len(response.UserdataHash) > remoteUserdataMaxHashBytes) {
				err = deckTagged(upstreamerr.KindCacheExpired, fmt.Errorf("deck-service cache_userdata returned empty userdata_hash or oversized hash"))
			}
			if err == nil {
				err = shared.Err()
			}
			var entry *remoteUserdataEntry
			if err == nil {
				entry = cache.put(key, response.UserdataHash)
			}
			finish()
			return remoteUserdataFlight{entry: entry, operations: trace.Snapshot().Operations, retryAfterLeaderCancel: ctx.Err() != nil}, err
		})
		finishWait := commandtrace.MeasureOperation(ctx, "deck.userdata_wait")
		select {
		case <-ctx.Done():
			if leader.Load() {
				// Keep the initiating lease until its canceled HTTP operation
				// has stopped. Other waiters can cancel without waiting.
				outcome := <-result
				completed := outcome.Val.(remoteUserdataFlight)
				commandtrace.MergeOperations(ctx, completed.operations)
			}
			finishWait()
			return nil, ctx.Err()
		case outcome := <-result:
			finishWait()
			completed := outcome.Val.(remoteUserdataFlight)
			commandtrace.MergeOperations(ctx, completed.operations)
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if outcome.Err != nil && completed.retryAfterLeaderCancel {
				continue
			}
			return completed.entry, outcome.Err
		}
	}
}
