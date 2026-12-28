// Package chatapp knows the chat platforms on which a bot is an app with its
// own ID, and which identities a request of such an app may read.
//
// QQBot, Tencent's official bot platform, is open: anyone can register an app.
// It names a user or group by a QID, "<64 hex digits>_<AppID>": the same
// person has a different QID in every app, and the AppID says which app the
// QID belongs to.
//
// Discord and Telegram are closed: only the operator of this service runs bots
// there. A user has one public ID for all bots, so the ID says nothing about
// who reports it, and any other bot could name any user. An identity of these
// platforms is therefore only accepted inside a request that passed the app
// check, in every check mode.
//
// A bot request carries the app it was checked for as a Scope. Every lookup
// that turns a platform identity into data calls CheckIdentity, so a request
// cannot reach a user outside its scope, no matter how the command names them
// (sender, mention or argument).
package chatapp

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

// The request platforms.
const (
	QQBot    = "qqbot"
	Discord  = "discord"
	Telegram = "telegram"
)

// Platforms returns all platforms of this package.
func Platforms() []string { return []string{QQBot, Discord, Telegram} }

// Is reports whether platform is exactly one of Platforms.
func Is(platform string) bool {
	return platform == QQBot || platform == Discord || platform == Telegram
}

// Name returns the platform that platform means, also when it is spelled
// differently (case, outer spaces); ok is false for every other platform. A
// caller that acts for a user must insist on the exact form.
func Name(platform string) (name string, ok bool) {
	name = strings.ToLower(strings.TrimSpace(platform))
	return name, Is(name)
}

// Closed reports whether only the operator's own bots exist on platform.
func Closed(platform string) bool {
	name, _ := Name(platform)
	return name == Discord || name == Telegram
}

var (
	qidPattern = regexp.MustCompile(`^[0-9a-f]{64}_([0-9]{1,20})$`)
	// A Telegram group has a negative ID.
	userIDPattern  = regexp.MustCompile(`^[1-9][0-9]{0,19}$`)
	groupIDPattern = regexp.MustCompile(`^-?[1-9][0-9]{0,19}$`)
)

// AppIDOf returns the AppID a QID belongs to; ok is false when id is not a
// QID.
func AppIDOf(id string) (appID string, ok bool) {
	match := qidPattern.FindStringSubmatch(id)
	if match == nil {
		return "", false
	}
	return match[1], true
}

// ValidUserID reports whether id can be a user of a closed platform.
func ValidUserID(id string) bool { return userIDPattern.MatchString(id) }

// ValidGroupID reports whether id can be a group of a closed platform.
func ValidGroupID(id string) bool { return groupIDPattern.MatchString(id) }

// Scope is the app one bot request may read users of.
type Scope struct {
	Platform string
	AppID    string
	// Enforce refuses identities outside the scope. Without it they are only
	// logged. It is always set on a closed platform.
	Enforce bool
	// App is the registered app the request comes from. It is nil when the
	// request failed the check and runs only because failures are just logged.
	App *App
}

// App is a registered app, as the registry describes it.
type App struct {
	Platform string
	ID       string
	// BotID is the bot the app is registered for.
	BotID string
	// Name is the display name given at registration.
	Name string
}

// VerifiedApp returns the registered app the request of ctx comes from. ok is
// false when nothing proves which app that is: a request of another platform,
// or one that failed the check.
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

// ScopeFrom returns the scope of ctx; ok is false for work that is not a
// request of an app.
func ScopeFrom(ctx context.Context) (scope Scope, ok bool) {
	if ctx == nil {
		return Scope{}, false
	}
	scope, ok = ctx.Value(scopeKey{}).(Scope)
	return scope, ok
}

// loggedTargets keeps the warnings of CheckIdentity to one per hour and pair of
// apps. The app of the identity comes from the client.
var loggedTargets = loglimit.New(time.Hour, 1024, nil)

// CheckIdentity returns a user error when ctx may not act for (platform,
// userID).
//
// An identity of a closed platform needs a verified app of that platform; work
// without a scope is refused too. An official-bot identity has to belong to the
// app of the scope; it passes without a scope, and is only logged by a scope
// that does not enforce. Identities of other platforms always pass.
func CheckIdentity(ctx context.Context, platform, userID string) error {
	name, ok := Name(platform)
	if !ok {
		return nil
	}
	scope, scoped := ScopeFrom(ctx)
	if Closed(name) {
		if platform == name && scoped && scope.Platform == name && scope.App != nil && ValidUserID(userID) {
			return nil
		}
		if loggedTargets.Allow(name + "\x00" + scope.Platform + "\x00" + scope.AppID) {
			logger.WarnContext(ctx, "refused an identity of a platform the request was not checked for",
				"identity_platform", name, "request_platform", scope.Platform, "request_app_id", scope.AppID)
		}
		return errOutsideScope()
	}
	if !scoped {
		return nil
	}
	appID, valid := AppIDOf(userID)
	if platform == QQBot && scope.Platform == QQBot && valid && appID == scope.AppID {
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
	return errOutsideScope()
}

func errOutsideScope() error {
	return usererror.Forbidden(i18n.M("binding.target_other_bot"))
}
