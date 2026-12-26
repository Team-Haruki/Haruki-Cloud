package connection

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"haruki-cloud/internal/core/qqbot"
	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/pjsk/displaytime"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/utils/logger"
	"haruki-cloud/utils/usererror"
)

const (
	// unboundTTL is how long "nothing to bind" is remembered for an identity
	// without bindings.
	unboundTTL        = time.Minute
	unboundMaxEntries = 10_000
	// importTimeout bounds the automatic import. The command that triggered it
	// may not need an account at all.
	importTimeout = 2 * time.Second

	// reminderInterval is how often one identity is reminded to confirm its old
	// grants; reminderIntervalLate applies in the last reminderLateWindow before
	// they stop.
	reminderInterval     = 7 * 24 * time.Hour
	reminderIntervalLate = 3 * 24 * time.Hour
	reminderLateWindow   = 14 * 24 * time.Hour
)

// ImportUnbound binds the confirmed accounts of an official-bot user who has no
// binding yet, so the first command after connecting just works. Failures are
// logged: the command itself then answers as for any user without a binding.
func (s *Service) ImportUnbound(ctx context.Context, platform, userID string) {
	if s == nil || platform != qqbot.Platform || userID == "" || s.unbound.known(userID) {
		return
	}
	bindings, err := s.accounts.List(ctx, platform, userID)
	if err != nil || len(bindings) > 0 {
		return
	}
	finish := commandtrace.MeasureOperation(ctx, "connection.import_unbound")
	defer finish()
	importCtx, cancel := context.WithTimeout(ctx, importTimeout)
	defer cancel()
	result, err := s.accounts.ImportConfirmed(importCtx, platform, userID)
	if result.Added > 0 {
		return
	}
	s.unbound.remember(userID)
	if err != nil && !errors.Is(err, sekaiapi.ErrInvalidPlatformUser) {
		logger.WarnContext(ctx, "accounts of an unbound official-bot user could not be looked up",
			"error", usererror.RedactForLog(usererror.LogText(err), usererror.DefaultLogMessageLimit))
	}
}

// ReminderLimiter lets an action through at most once per interval.
type ReminderLimiter interface {
	Allow(ctx context.Context, key string, interval time.Duration) bool
}

// Reminder is the note for a user whose data was read through an unconfirmed
// old grant. ok is false when they were reminded recently. until is when such
// grants stop, zero while that is not decided.
func (s *Service) Reminder(ctx context.Context, platform, userID string, until time.Time) (note i18n.Message, ok bool) {
	if s == nil || s.limiter == nil || platform != qqbot.Platform {
		return i18n.Message{}, false
	}
	interval := reminderInterval
	if !until.IsZero() && time.Until(until) <= reminderLateWindow {
		interval = reminderIntervalLate
	}
	if !s.limiter.Allow(ctx, identityKey(userID), interval) {
		return i18n.Message{}, false
	}
	if until.IsZero() {
		return i18n.M("connection.legacy.reminder"), true
	}
	return i18n.M("connection.legacy.reminder_until", i18n.Data{
		"Until": i18n.FormatUserTime(until, displaytime.RequestLocation(ctx)),
	}), true
}

const reminderKeyPrefix = "haruki:connection:legacy_reminder:"

type redisReminderLimiter struct{ client *redis.Client }

// NewRedisReminderLimiter keeps the last reminder of each identity in Redis. It
// returns nil without a client: no reminders are better than one on every reply.
func NewRedisReminderLimiter(client *redis.Client) ReminderLimiter {
	if client == nil {
		return nil
	}
	return redisReminderLimiter{client: client}
}

func (l redisReminderLimiter) Allow(ctx context.Context, key string, interval time.Duration) bool {
	// The key stores the time, not a bare lock with the interval as its TTL, so
	// a shorter interval applies to identities reminded under the longer one.
	key = reminderKeyPrefix + key
	last, err := l.client.Get(ctx, key).Int64()
	if err != nil && !errors.Is(err, redis.Nil) {
		return false
	}
	now := time.Now()
	if err == nil && now.Sub(time.Unix(last, 0)) < interval {
		return false
	}
	return l.client.Set(ctx, key, now.Unix(), reminderInterval).Err() == nil
}

// identityKey hides the identity in stored keys.
func identityKey(userID string) string {
	sum := sha256.Sum256([]byte(userID))
	return hex.EncodeToString(sum[:])
}

// unboundCache remembers identities the Toolbox had no accounts for.
type unboundCache struct {
	mu    sync.Mutex
	now   func() time.Time
	until map[string]time.Time
}

func newUnboundCache() *unboundCache {
	return &unboundCache{now: time.Now, until: make(map[string]time.Time)}
}

func (c *unboundCache) known(userID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	until, ok := c.until[userID]
	if ok && !c.now().Before(until) {
		delete(c.until, userID)
		return false
	}
	return ok
}

func (c *unboundCache) remember(userID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if len(c.until) >= unboundMaxEntries {
		for id, until := range c.until {
			if !now.Before(until) {
				delete(c.until, id)
			}
		}
		if len(c.until) >= unboundMaxEntries {
			clear(c.until)
		}
	}
	c.until[userID] = now.Add(unboundTTL)
}

func (c *unboundCache) forget(userID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.until, userID)
}
