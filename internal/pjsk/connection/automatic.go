package connection

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/redis/go-redis/v9"

	"haruki-cloud/internal/core/chatapp"
	"haruki-cloud/internal/core/upstreamerr"
	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/pjsk/displaytime"
	"haruki-cloud/utils/logger"
	"haruki-cloud/utils/usererror"
)

const (
	// linkedTTL is how long a claimed short code makes Cloud look for accounts to
	// bind.
	linkedTTL = 24 * time.Hour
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

// ImportLinked binds the confirmed accounts of an app user who claimed a short
// code and has no binding yet, so the first command after connecting just works.
// It does nothing for anyone else: a user who removed their last binding must
// not get it back. Failures are logged: the command itself then answers as for
// any user without a binding.
func (s *Service) ImportLinked(ctx context.Context, platform, userID string) {
	if s == nil || !chatapp.Is(platform) {
		return
	}
	key := Requester{Platform: platform, UserID: userID}.key()
	confirmableUntil, waiting := s.linked.get(key)
	if !waiting {
		return
	}
	if _, ok := chatapp.VerifiedApp(ctx); !ok {
		return
	}
	bindings, err := s.accounts.List(ctx, platform, userID)
	if err != nil {
		return
	}
	if len(bindings) > 0 {
		s.linked.remove(key)
		return
	}
	finish := commandtrace.MeasureOperation(ctx, "connection.import_linked")
	defer finish()
	importCtx, cancel := context.WithTimeout(ctx, importTimeout)
	defer cancel()
	asked := s.linked.now()
	result, err := s.accounts.ImportConfirmed(importCtx, platform, userID)
	if err != nil && !nothingToBind(err) {
		logger.WarnContext(ctx, "accounts of a newly connected user could not be looked up",
			"error", usererror.RedactForLog(usererror.LogText(err), usererror.DefaultLogMessageLimit))
		return
	}
	// Until the confirmation number expires, "nothing" may only mean that the
	// user has not entered it yet.
	if result.Added > 0 || !asked.Before(confirmableUntil) {
		s.linked.remove(key)
	}
}

// nothingToBind reports whether err only says that nobody lets the identity see
// an account. Other refusals name a step the user has to take.
func nothingToBind(err error) bool {
	return upstreamerr.Is(err, upstreamerr.KindAccessDenied) || upstreamerr.Is(err, upstreamerr.KindConnectionRequired)
}

// ReminderLimiter lets an action through at most once per interval.
type ReminderLimiter interface {
	Allow(ctx context.Context, key string, interval time.Duration) bool
}

// Reminder is the note for a user whose data was read through an unconfirmed
// old grant. ok is false when they were reminded recently. until is when such
// grants stop, zero while that is not decided.
func (s *Service) Reminder(ctx context.Context, platform, userID string, until time.Time) (note i18n.Message, ok bool) {
	if s == nil || s.limiter == nil || platform != chatapp.QQBot {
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

// allowReminderScript stores the time, not a bare lock with the interval as its
// TTL, so a shorter interval applies to identities reminded under the longer
// one. It is a script so that two commands at once remind only once.
// KEYS[1] the identity; ARGV: now, interval and lifetime of the key in seconds.
var allowReminderScript = redis.NewScript(`
local last = tonumber(redis.call("GET", KEYS[1]) or "")
if last and tonumber(ARGV[1]) - last < tonumber(ARGV[2]) then
    return 0
end
redis.call("SET", KEYS[1], ARGV[1], "EX", ARGV[3])
return 1
`)

func (l redisReminderLimiter) Allow(ctx context.Context, key string, interval time.Duration) bool {
	allowed, err := allowReminderScript.Run(ctx, l.client, []string{reminderKeyPrefix + key},
		time.Now().Unix(), int64(interval/time.Second), int64(reminderInterval/time.Second)).Int64()
	return err == nil && allowed == 1
}

// identityKey hides the identity in stored keys.
func identityKey(userID string) string {
	sum := sha256.Sum256([]byte(userID))
	return hex.EncodeToString(sum[:])
}
