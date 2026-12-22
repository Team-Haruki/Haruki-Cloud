package accountdata

import (
	"context"
	"strconv"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"haruki-cloud/internal/observability/commandtrace"
)

const (
	// ownerBanCacheTTL bounds how long the bot owner guard may act on a
	// stale owner ban or a stale bot row. Kill and Back on this process drop
	// the owner's entries at once, and BotChanged drops a bot's entry; a
	// change made by another process (another node, scripts/provision_bot,
	// a manual SQL edit) is seen after at most this long.
	ownerBanCacheTTL = 30 * time.Second
	// ownerBanCacheMaxEntries bounds the cache (one entry per active bot).
	ownerBanCacheMaxEntries = 2048
	// ownerBanLoadTimeout bounds one shared owner and ban lookup.
	ownerBanLoadTimeout = 5 * time.Second
)

// BotOwnerLookup returns the IM identity that owns botID (platform "qq" and
// the owner's QQ ID). Its error passes through BotOwnerBanned unchanged, so
// the caller can tell an unknown bot from a failed read.
type BotOwnerLookup = func(ctx context.Context, botID int) (platform, userID string, err error)

// ownerBanCache maps a bot ID to its owner and the owner's global ban, so the
// bot owner guard reads the bot and users databases once per bot and TTL
// instead of once per request. Lookups of one bot share a single flight.
// The ban expiry is evaluated at read time, so a timed ban never outlives
// its expiry in the cache.
type ownerBanCache struct {
	ttl time.Duration
	max int
	now func() time.Time

	mu      sync.Mutex
	entries map[int]ownerBanEntry
	// generation is bumped by every ban write (dropOwner): no lookup that
	// started before it stores what it read.
	generation uint64
	// botGenerations holds the stamp of the last BotChanged of a bot that
	// had a lookup in flight; an absent bot has stamp 0. Stamps come from
	// botSeq, so they never repeat. A bot is tracked only while it has an
	// entry or a lookup in flight, which keeps the map as small as the
	// cache however many unknown bot IDs BotChanged is given.
	botGenerations map[int]uint64
	botSeq         uint64
	// flights counts the lookups running per bot.
	flights map[int]int
	flight  singleflight.Group
}

type ownerBanEntry struct {
	platform  string
	userID    string
	status    GlobalBanStatus
	fetchedAt time.Time
}

func newOwnerBanCache(ttl time.Duration, maxEntries int) *ownerBanCache {
	return &ownerBanCache{
		ttl:            ttl,
		max:            maxEntries,
		now:            time.Now,
		entries:        make(map[int]ownerBanEntry),
		botGenerations: make(map[int]uint64),
		flights:        make(map[int]int),
	}
}

// BotOwnerBanned reports whether the owner of botID is globally banned. The
// bot's owner and the owner's ban are cached for up to 30 seconds; Kill and
// Back on this process drop the owner's entries and BotChanged drops the
// bot's. An error from owner (an unknown bot included) is returned as is and
// nothing is cached for it. A caller whose ctx ends returns ctx.Err() at once;
// the shared lookup goes on for the other waiters.
func (s *BanService) BotOwnerBanned(ctx context.Context, botID int, owner BotOwnerLookup) (bool, error) {
	if s == nil || s.owners == nil {
		platform, userID, err := owner(ctx, botID)
		if err != nil {
			return false, err
		}
		return s.IsGloballyBanned(ctx, platform, userID)
	}
	status, err := s.owners.status(ctx, botID, func(loadCtx context.Context) (ownerBanEntry, error) {
		platform, userID, err := owner(loadCtx, botID)
		if err != nil {
			return ownerBanEntry{}, err
		}
		status, err := s.GlobalBanStatus(loadCtx, platform, userID)
		if err != nil {
			return ownerBanEntry{}, err
		}
		return ownerBanEntry{platform: platform, userID: userID, status: status}, nil
	})
	return status.Active, err
}

// globalBanChanged runs after a global ban write for (platform, userID): the
// request account scope and the cached owner bans of that identity are
// dropped.
func (s *BanService) globalBanChanged(ctx context.Context, platform, userID string) {
	invalidateRequestAccounts(ctx)
	if s != nil && s.owners != nil {
		s.owners.dropOwner(platform, userID)
	}
}

// BotChanged drops what this process caches about botID's row (its owner
// and the owner's ban). Call it whenever this process learns the row was
// created, re-assigned or deleted, so the owner guard reloads it: a deleted
// bot is then refused and a re-assigned bot is judged by its new owner.
func (s *BanService) BotChanged(botID int) {
	if s != nil && s.owners != nil {
		s.owners.dropBot(botID)
	}
}

func (c *ownerBanCache) status(ctx context.Context, botID int, load func(context.Context) (ownerBanEntry, error)) (GlobalBanStatus, error) {
	now := c.now()
	c.mu.Lock()
	entry, ok := c.entries[botID]
	generation := c.generation
	botGeneration := c.botGenerations[botID]
	c.mu.Unlock()
	if ok && now.Sub(entry.fetchedAt) < c.ttl {
		commandtrace.RecordOperation(ctx, "owner_ban.cache_hit", 0)
		return entry.statusAt(now), nil
	}

	// A request that is already gone fails fast instead of starting or
	// joining a lookup.
	if err := ctx.Err(); err != nil {
		return GlobalBanStatus{}, err
	}
	finish := commandtrace.MeasureOperation(ctx, "owner_ban.cache_load")
	defer finish()
	// The generations are part of the key: a lookup that starts after a ban
	// write or a change of this bot never joins a flight that read before
	// it.
	key := strconv.Itoa(botID) + "/" + strconv.FormatUint(generation, 10) + "/" + strconv.FormatUint(botGeneration, 10)
	results := c.flight.DoChan(key, func() (any, error) {
		c.startFlight(botID)
		defer c.endFlight(botID)
		// Shared by every waiting request: one request's cancellation must
		// not fail the others, and the lookup outlives a caller that stops
		// waiting.
		loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ownerBanLoadTimeout)
		defer cancel()
		loaded, err := load(loadCtx)
		if err != nil {
			return ownerBanEntry{}, err
		}
		loaded.fetchedAt = c.now()
		c.put(botID, loaded, generation, botGeneration)
		return loaded, nil
	})
	select {
	case <-ctx.Done():
		return GlobalBanStatus{}, ctx.Err()
	case result := <-results:
		if result.Err != nil {
			return GlobalBanStatus{}, result.Err
		}
		return result.Val.(ownerBanEntry).statusAt(c.now()), nil
	}
}

// startFlight records that a lookup of botID is about to read, so a
// BotChanged from now on invalidates what it reads.
func (c *ownerBanCache) startFlight(botID int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.flights[botID]++
}

func (c *ownerBanCache) endFlight(botID int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.flights[botID]--; c.flights[botID] <= 0 {
		delete(c.flights, botID)
	}
	c.forgetLocked(botID)
}

// forgetLocked stops tracking botID's generation once it has neither an
// entry nor a lookup in flight: nothing is left that the stamp could
// invalidate, and a lookup that starts later reads the current row.
func (c *ownerBanCache) forgetLocked(botID int) {
	if _, cached := c.entries[botID]; cached {
		return
	}
	if c.flights[botID] > 0 {
		return
	}
	delete(c.botGenerations, botID)
}

// put stores an entry unless a ban write or a change of this bot
// invalidated it since the lookup started.
func (c *ownerBanCache) put(botID int, entry ownerBanEntry, generation, botGeneration uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.generation != generation || c.botGenerations[botID] != botGeneration {
		return
	}
	if _, exists := c.entries[botID]; !exists && len(c.entries) >= c.max {
		c.evictLocked(entry.fetchedAt)
	}
	c.entries[botID] = entry
}

// evictLocked frees room for one entry: the expired entries first, else an
// arbitrary one.
func (c *ownerBanCache) evictLocked(now time.Time) {
	for id, entry := range c.entries {
		if now.Sub(entry.fetchedAt) >= c.ttl {
			delete(c.entries, id)
			c.forgetLocked(id)
		}
	}
	if len(c.entries) < c.max {
		return
	}
	for id := range c.entries {
		delete(c.entries, id)
		c.forgetLocked(id)
		return
	}
}

// dropOwner removes the entries of every bot owned by (platform, userID) and
// starts a new generation, so lookups in flight do not store what they read
// before the write.
func (c *ownerBanCache) dropOwner(platform, userID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.generation++
	for id, entry := range c.entries {
		if entry.platform == platform && entry.userID == userID {
			delete(c.entries, id)
			c.forgetLocked(id)
		}
	}
}

// dropBot removes the entry of botID and, when a lookup of botID is in
// flight, gives the bot a new generation so that lookup does not store the
// owner it read before the bot row changed. Other bots are untouched, and a
// bot with neither an entry nor a lookup in flight costs nothing, so
// BotChanged on arbitrary IDs cannot keep the cache from filling.
func (c *ownerBanCache) dropBot(botID int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.flights[botID] > 0 {
		c.botSeq++
		c.botGenerations[botID] = c.botSeq
	}
	delete(c.entries, botID)
	c.forgetLocked(botID)
}

// statusAt is the cached ban as of now: a timed ban past its expiry is
// inactive. ExpiresAt is the caller's own copy.
func (e ownerBanEntry) statusAt(now time.Time) GlobalBanStatus {
	status := e.status
	if !status.Active {
		return GlobalBanStatus{}
	}
	if status.ExpiresAt != nil {
		if !status.ExpiresAt.After(now) {
			return GlobalBanStatus{}
		}
		expiresAt := *status.ExpiresAt
		status.ExpiresAt = &expiresAt
	}
	return status
}
