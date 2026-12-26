// Package qqbot knows the identities of Tencent's official bot platform. A
// user or group is named by a QID, "<64 hex digits>_<AppID>": the same
// person has a different QID in every app, and the AppID says which app the
// QID belongs to.
//
// A bot request carries the app it was checked for as a Scope. Every lookup
// that turns a platform identity into data calls CheckIdentity, so a request
// cannot reach a user of another app, no matter how the command names them
// (sender, mention or argument).
package qqbot

import (
	"context"
	"regexp"
	"strings"
	"time"

	"haruki-cloud/internal/core/loglimit"
	"haruki-cloud/internal/i18n"
	"haruki-cloud/utils/logger"
	"haruki-cloud/utils/usererror"
)

// Platform is the request platform of official bots.
const Platform = "qqbot"

var qidPattern = regexp.MustCompile(`^[0-9a-f]{64}_([0-9]{1,20})$`)

// AppIDOf returns the AppID a QID belongs to; ok is false when id is not a
// QID.
func AppIDOf(id string) (appID string, ok bool) {
	match := qidPattern.FindStringSubmatch(id)
	if match == nil {
		return "", false
	}
	return match[1], true
}

// IsPlatform reports whether platform names the official bot platform,
// including spellings other than Platform (case, outer spaces). Callers that
// need the exact form compare with Platform.
func IsPlatform(platform string) bool {
	return strings.EqualFold(strings.TrimSpace(platform), Platform)
}

// Scope is the app one bot request may read users of.
type Scope struct {
	AppID string
	// Enforce refuses identities outside the scope. Without it they are only
	// logged.
	Enforce bool
	// App is the registered app the request comes from. It is nil when the
	// request failed the check and runs only because failures are just logged.
	App *App
}

// App is a registered app, as the registry describes it.
type App struct {
	ID string
	// BotID is the bot the app is registered for.
	BotID string
	// Name is the display name given at registration.
	Name string
}

// VerifiedApp returns the registered app the request of ctx comes from. ok is
// false when nothing proves which app that is: no official-bot request, or
// one that failed the check.
func VerifiedApp(ctx context.Context) (app App, ok bool) {
	scope, scoped := ScopeFrom(ctx)
	if !scoped || scope.App == nil {
		return App{}, false
	}
	return *scope.App, true
}

type scopeKey struct{}

// WithScope returns ctx carrying scope.
func WithScope(ctx context.Context, scope Scope) context.Context {
	return context.WithValue(ctx, scopeKey{}, scope)
}

// ScopeFrom returns the scope of ctx; ok is false for work that is not an
// official-bot request.
func ScopeFrom(ctx context.Context) (scope Scope, ok bool) {
	if ctx == nil {
		return Scope{}, false
	}
	scope, ok = ctx.Value(scopeKey{}).(Scope)
	return scope, ok
}

// loggedTargets keeps the log-only warnings of CheckIdentity to one per hour
// and pair of apps. The app of the identity comes from the client.
var loggedTargets = loglimit.New(time.Hour, 1024, nil)

// CheckIdentity returns a user error when (platform, userID) is outside the
// scope of ctx. It allows everything without a scope, and identities of
// other platforms always. A scope that does not enforce logs instead.
func CheckIdentity(ctx context.Context, platform, userID string) error {
	scope, ok := ScopeFrom(ctx)
	if !ok || !IsPlatform(platform) {
		return nil
	}
	appID, valid := AppIDOf(userID)
	if platform == Platform && valid && appID == scope.AppID {
		return nil
	}
	if !scope.Enforce {
		if loggedTargets.Allow(scope.AppID + "\x00" + appID) {
			// Never the identity itself: it names a person.
			logger.WarnContext(ctx, "official bot request reads an identity of another app",
				"request_app_id", scope.AppID, "identity_app_id", appID, "identity_valid", valid)
		}
		return nil
	}
	return usererror.Forbidden(i18n.M("binding.target_other_bot"))
}
