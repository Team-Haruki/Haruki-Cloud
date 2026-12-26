package snapshot

import (
	"context"
	"errors"
	"sync"
	"time"

	"haruki-cloud/internal/core/upstreamerr"
	"haruki-cloud/internal/observability/commandtrace"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
)

const (
	// DefaultPrivateDataDenialTTL is how long a Toolbox denial is reused for
	// the same request identity.
	DefaultPrivateDataDenialTTL = 20 * time.Second
	privateDataDenialMaxEntries = 10_000
)

// PrivateDataDenialCache briefly remembers Toolbox private-data answers that
// refuse a read (ErrAccountBindingNotFound, ErrInvalidPlatformUser,
// ErrAccountOwnerBanned), so a user retrying a command does not repeat a
// request whose answer cannot have changed yet.
//
// ErrGameDataNotFound (data not uploaded yet) is never cached: users upload
// and retry right away, and that answer changes with the upload. The same goes
// for a refusal the user can lift on the spot by connecting or by selecting
// more (upstreamerr.KindConnectionRequired and its siblings).
//
// Entries are keyed by the full request identity — requester platform and
// platform user, server, data type, game account and body shape — never by
// game account alone: Toolbox checks the requester's authorization before
// existence, so one requester's answer says nothing about another's.
// Transport failures, timeouts, other upstream errors and local errors are
// never cached.
type PrivateDataDenialCache struct {
	mu    sync.Mutex
	ttl   time.Duration
	now   func() time.Time
	items map[privateDataCacheKey]privateDataDenial
}

type privateDataDenial struct {
	err     error
	expires time.Time
}

// NewPrivateDataDenialCache builds a cache that keeps denials for ttl. Zero
// selects DefaultPrivateDataDenialTTL; a negative ttl disables the cache
// (nil, which every method accepts).
func NewPrivateDataDenialCache(ttl time.Duration) *PrivateDataDenialCache {
	if ttl < 0 {
		return nil
	}
	if ttl == 0 {
		ttl = DefaultPrivateDataDenialTTL
	}
	return &PrivateDataDenialCache{ttl: ttl, now: time.Now, items: make(map[privateDataCacheKey]privateDataDenial)}
}

// lookup returns the live cached denial for key, or nil.
func (c *PrivateDataDenialCache) lookup(key privateDataCacheKey) error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	denial, ok := c.items[key]
	if !ok {
		return nil
	}
	if !c.now().Before(denial.expires) {
		delete(c.items, key)
		return nil
	}
	return denial.err
}

// remember caches err for key when it is a cacheable Toolbox denial.
func (c *PrivateDataDenialCache) remember(key privateDataCacheKey, err error) {
	if c == nil || !isPrivateDataDenial(err) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if len(c.items) >= privateDataDenialMaxEntries {
		for k, denial := range c.items {
			if !now.Before(denial.expires) {
				delete(c.items, k)
			}
		}
		for k := range c.items {
			if len(c.items) < privateDataDenialMaxEntries {
				break
			}
			delete(c.items, k)
		}
	}
	c.items[key] = privateDataDenial{err: err, expires: now.Add(c.ttl)}
}

// fetch serves a cached denial for key or runs load, caching its denial.
// denied reports that the error came from the cache, without a request.
func (c *PrivateDataDenialCache) fetch(ctx context.Context, key privateDataCacheKey, load func() (privateDataPayload, error)) (payload privateDataPayload, denied bool, err error) {
	if err := c.lookup(key); err != nil {
		commandtrace.RecordOperation(ctx, "toolbox.negative_cache_hit", 0)
		return privateDataPayload{}, true, err
	}
	payload, err = load()
	if err != nil {
		c.remember(key, err)
	}
	return payload, false, err
}

// isPrivateDataDenial reports whether err is a cacheable Toolbox answer
// refusing the read, as opposed to a failure to get an answer. A not-uploaded
// answer is excluded: an upload changes it at once. So is a refusal with a
// structured reason: the user's next step changes it at once.
func isPrivateDataDenial(err error) bool {
	if class, ok := upstreamerr.Classify(err); ok {
		switch class.Kind {
		case upstreamerr.KindConnectionRequired, upstreamerr.KindGrantNeedsConfirm,
			upstreamerr.KindAccountNotSelected, upstreamerr.KindDataTypeNotSelected:
			return false
		}
	}
	return errors.Is(err, sekaiapi.ErrAccountBindingNotFound) ||
		errors.Is(err, sekaiapi.ErrInvalidPlatformUser) ||
		errors.Is(err, sekaiapi.ErrAccountOwnerBanned)
}

// privateDataErrorKind names a private-data failure for logs: the upstream
// kind when the error is classified, else canceled, deadline or local.
func privateDataErrorKind(err error) string {
	if class, ok := upstreamerr.Classify(err); ok && class.Kind != upstreamerr.KindUnknown {
		return string(class.Kind)
	}
	switch {
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline"
	default:
		return "local"
	}
}
