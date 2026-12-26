// Package apps checks that a request from an official QQ bot comes from an
// app registered for the calling bot (table bot_app), and that the user and
// group it names belong to that app.
//
// An official-bot user is known only by a QID, which the client reports. The
// check stops a bot from reporting the QID of another bot's user.
package apps

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"haruki-cloud/internal/core/qqbot"
	"haruki-cloud/utils/logger"
)

// Mode says what happens to a request that fails the check.
type Mode string

const (
	// ModeOff checks nothing.
	ModeOff Mode = "off"
	// ModeLogOnly logs failures and accepts the request.
	ModeLogOnly Mode = "log-only"
	// ModeEnforce refuses the request.
	ModeEnforce Mode = "enforce"
)

// ParseMode reads the configured mode. Empty means log-only.
func ParseMode(raw string) (Mode, error) {
	switch mode := Mode(strings.ToLower(strings.TrimSpace(raw))); mode {
	case "":
		return ModeLogOnly, nil
	case ModeOff, ModeLogOnly, ModeEnforce:
		return mode, nil
	}
	return "", fmt.Errorf("unknown qqbot app check mode %q (want off, log-only or enforce)", raw)
}

// Request is the identity one bot request reports.
type Request struct {
	BotID    string
	Platform string
	SelfID   string
	UserID   string
	// GroupID is empty in a direct message.
	GroupID string
}

// Result is the outcome of Check.
type Result struct {
	// Refused is true when the request must not run. Unavailable then says
	// that the registry could not be read, so the refusal is temporary.
	Refused     bool
	Unavailable bool
	// Scope limits the identities the request may read. It is nil for other
	// platforms and in ModeOff.
	Scope *qqbot.Scope
}

// Reasons a request fails the check, as logged.
const (
	reasonPlatform     = "platform_not_exact"
	reasonUser         = "user_id_malformed"
	reasonUserApp      = "user_id_of_other_app"
	reasonGroup        = "group_id_of_other_app"
	reasonUnregistered = "app_not_registered"
	reasonDisabled     = "app_disabled"
	reasonOtherBot     = "app_of_other_bot"
	reasonUnavailable  = "registry_unavailable"
)

const (
	// logInterval is how often the same failure of the same bot is logged.
	logInterval = time.Hour
	// maxLoggedFailures bounds the remembered failures: self_id and the QID
	// come from the client.
	maxLoggedFailures = 1024
)

// Checker applies the check. A nil Checker checks nothing.
type Checker struct {
	registry *registry
	mode     Mode
	// logOnlyBots stay in ModeLogOnly while the mode is ModeEnforce.
	logOnlyBots map[string]struct{}
	now         func() time.Time

	mu     sync.Mutex
	logged map[string]time.Time
}

// NewChecker returns the checker for mode, or nil when there is nothing to
// check with (ModeOff or no source). logOnlyBots are bot IDs exempt from
// ModeEnforce.
func NewChecker(source Source, mode Mode, logOnlyBots []string) *Checker {
	if source == nil || mode == ModeOff {
		return nil
	}
	exempt := make(map[string]struct{}, len(logOnlyBots))
	for _, id := range logOnlyBots {
		exempt[strings.TrimSpace(id)] = struct{}{}
	}
	return &Checker{
		registry:    newRegistry(source),
		mode:        mode,
		logOnlyBots: exempt,
		now:         time.Now,
		logged:      make(map[string]time.Time),
	}
}

// Check checks one request. Requests of other platforms pass.
func (c *Checker) Check(ctx context.Context, req Request) Result {
	if c == nil || !qqbot.IsPlatform(req.Platform) {
		return Result{}
	}
	enforce := c.mode == ModeEnforce
	if _, exempt := c.logOnlyBots[strings.TrimSpace(req.BotID)]; exempt {
		enforce = false
	}
	userAppID, _ := qqbot.AppIDOf(req.UserID)
	reason := c.failure(ctx, req, userAppID)
	if reason != "" {
		c.logFailure(ctx, req, userAppID, reason, enforce)
		if enforce {
			return Result{Refused: true, Unavailable: reason == reasonUnavailable}
		}
	}
	if reason == reasonPlatform || reason == reasonUser {
		// Log-only, and no app to compare other identities with.
		return Result{}
	}
	// The scope follows the sender's QID, not self_id: they are equal once
	// the check passes, and in log-only mode a client that reports another
	// self_id still gets its mentions compared with its own users.
	return Result{Scope: &qqbot.Scope{AppID: userAppID, Enforce: enforce}}
}

// failure is the first rule req breaks, or "".
func (c *Checker) failure(ctx context.Context, req Request, userAppID string) string {
	switch {
	case req.Platform != qqbot.Platform:
		return reasonPlatform
	case userAppID == "":
		return reasonUser
	case userAppID != strings.TrimSpace(req.SelfID):
		return reasonUserApp
	}
	if req.GroupID != "" {
		if groupAppID, _ := qqbot.AppIDOf(req.GroupID); groupAppID != userAppID {
			return reasonGroup
		}
	}
	app, found, err := c.registry.lookup(ctx, userAppID)
	switch {
	case err != nil:
		return reasonUnavailable
	case !found:
		return reasonUnregistered
	case strconv.Itoa(app.BotID) != strings.TrimSpace(req.BotID):
		return reasonOtherBot
	case !app.Enabled:
		return reasonDisabled
	}
	return ""
}

// logFailure logs a failed request with the values an operator needs to
// register the app, never with the user or group. The same failure of a bot
// is logged once per logInterval.
func (c *Checker) logFailure(ctx context.Context, req Request, userAppID, reason string, refused bool) {
	selfID := loggableAppID(req.SelfID)
	key := strings.Join([]string{req.BotID, reason, selfID, userAppID}, "\x00")
	now := c.now()
	c.mu.Lock()
	last, seen := c.logged[key]
	due := !seen || now.Sub(last) >= logInterval
	if due {
		if len(c.logged) >= maxLoggedFailures {
			clear(c.logged)
		}
		c.logged[key] = now
	}
	c.mu.Unlock()
	if !due {
		return
	}
	logger.WarnContext(ctx, "official bot request failed the app check",
		"bot_id", req.BotID, "reason", reason, "refused", refused,
		"self_id", selfID, "user_app_id", userAppID)
}

// loggableAppID is id when it is a plain number, so a log line cannot carry
// arbitrary client text.
func loggableAppID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	if len(id) > 20 || strings.Trim(id, "0123456789") != "" {
		return "invalid"
	}
	return id
}
