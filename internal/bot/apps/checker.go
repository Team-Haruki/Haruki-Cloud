// Package apps checks that a request from one of the chatapp platforms comes
// from an app registered for the calling bot (table bot_app).
//
// Users are known only by what the client reports. An official QQ bot must name
// users and groups of its own app; the check stops it from reporting the QID of
// another bot's user. On Discord and Telegram the ID says nothing about the
// bot, so only registered apps, the operator's own, are accepted at all, in
// every mode.
package apps

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"haruki-cloud/internal/core/chatapp"
	"haruki-cloud/internal/core/loglimit"
	"haruki-cloud/utils/logger"
)

// Mode says what happens to an official-bot request that fails the check. The
// closed platforms are always enforced.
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
	// platforms, and for official bots in ModeOff.
	Scope *chatapp.Scope
}

// Reasons a request fails the check, as logged.
const (
	reasonPlatform     = "platform_not_exact"
	reasonUser         = "user_id_malformed"
	reasonUserApp      = "user_id_of_other_app"
	reasonGroup        = "group_id_of_other_app"
	reasonGroupFormat  = "group_id_malformed"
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

// Checker applies the check. A nil Checker has no registry: it checks no
// official bot and refuses the closed platforms.
type Checker struct {
	registry *registry
	mode     Mode
	// logOnlyBots stay in ModeLogOnly while the mode is ModeEnforce.
	logOnlyBots map[string]struct{}
	logged      *loglimit.Limiter
}

// NewChecker returns the checker for mode, or nil without a source.
// logOnlyBots are bot IDs exempt from ModeEnforce.
func NewChecker(source Source, mode Mode, logOnlyBots []string) *Checker {
	if source == nil {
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
		logged:      loglimit.New(logInterval, maxLoggedFailures, nil),
	}
}

// Check checks one request. Requests of other platforms pass.
func (c *Checker) Check(ctx context.Context, req Request) Result {
	platform, ok := chatapp.Name(req.Platform)
	switch {
	case !ok:
		return Result{}
	case chatapp.Closed(platform):
		return c.checkClosed(ctx, req, platform)
	case c == nil || c.mode == ModeOff:
		return Result{}
	}
	enforce := c.mode == ModeEnforce
	if _, exempt := c.logOnlyBots[strings.TrimSpace(req.BotID)]; exempt {
		enforce = false
	}
	userAppID, _ := chatapp.AppIDOf(req.UserID)
	app, reason := c.failure(ctx, req, userAppID)
	if reason != "" {
		c.logFailure(ctx, req, platform, userAppID, reason, enforce)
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
	scope := &chatapp.Scope{Platform: platform, AppID: userAppID, Enforce: enforce}
	if reason == "" {
		scope.App = verifiedApp(platform, userAppID, app)
	}
	return Result{Scope: scope}
}

// checkClosed checks a request of a closed platform. It has no lenient form:
// without a registered app the user in the request is anyone's claim.
func (c *Checker) checkClosed(ctx context.Context, req Request, platform string) Result {
	if c == nil {
		return Result{Refused: true}
	}
	appID := strings.TrimSpace(req.SelfID)
	app, reason := App{}, ""
	switch {
	case req.Platform != platform:
		reason = reasonPlatform
	case !chatapp.ValidUserID(req.UserID):
		reason = reasonUser
	case req.GroupID != "" && !chatapp.ValidGroupID(req.GroupID):
		reason = reasonGroupFormat
	default:
		app, reason = c.registered(ctx, req.BotID, AppKey{Platform: platform, ID: appID})
	}
	if reason != "" {
		c.logFailure(ctx, req, platform, "", reason, true)
		return Result{Refused: true, Unavailable: reason == reasonUnavailable}
	}
	return Result{Scope: &chatapp.Scope{
		Platform: platform, AppID: appID, Enforce: true, App: verifiedApp(platform, appID, app),
	}}
}

func verifiedApp(platform, appID string, app App) *chatapp.App {
	return &chatapp.App{Platform: platform, ID: appID, BotID: strconv.Itoa(app.BotID), Name: app.Name}
}

// failure is the first rule an official-bot request breaks, or "" with the
// registered app.
func (c *Checker) failure(ctx context.Context, req Request, userAppID string) (App, string) {
	switch {
	case req.Platform != chatapp.QQBot:
		return App{}, reasonPlatform
	case userAppID == "":
		return App{}, reasonUser
	case userAppID != strings.TrimSpace(req.SelfID):
		return App{}, reasonUserApp
	}
	if req.GroupID != "" {
		if groupAppID, _ := chatapp.AppIDOf(req.GroupID); groupAppID != userAppID {
			return App{}, reasonGroup
		}
	}
	return c.registered(ctx, req.BotID, AppKey{Platform: chatapp.QQBot, ID: userAppID})
}

// registered is the app registered as key for botID, or why there is none.
func (c *Checker) registered(ctx context.Context, botID string, key AppKey) (App, string) {
	app, found, err := c.registry.lookup(ctx, key)
	switch {
	case err != nil:
		return App{}, reasonUnavailable
	case !found:
		return App{}, reasonUnregistered
	case strconv.Itoa(app.BotID) != strings.TrimSpace(botID):
		return App{}, reasonOtherBot
	case !app.Enabled:
		return App{}, reasonDisabled
	}
	return app, ""
}

// logFailure logs a failed request with the values an operator needs to
// register the app, never with the user or group. The same failure of a bot
// is logged once per logInterval.
func (c *Checker) logFailure(ctx context.Context, req Request, platform, userAppID, reason string, refused bool) {
	selfID := loggableAppID(req.SelfID)
	if !c.logged.Allow(strings.Join([]string{req.BotID, platform, reason, selfID, userAppID}, "\x00")) {
		return
	}
	logger.WarnContext(ctx, "official bot request failed the app check",
		"bot_id", req.BotID, "platform", platform, "reason", reason, "refused", refused,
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
