package pjsk

import (
	"strings"

	"haruki-cloud/api"
	botapps "haruki-cloud/internal/bot/apps"
	"haruki-cloud/internal/core/chatapp"
	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/onebot11"

	"github.com/gofiber/fiber/v3"
)

// requestIdentityEnvelope is the identity every POST body under /pjsk
// carries (BotCommandRequest and birthdayRenderRequest).
type requestIdentityEnvelope struct {
	Platform        string `json:"platform" msgpack:"platform"`
	PlatformUserID  string `json:"platform_user_id" msgpack:"platform_user_id"`
	PlatformGroupID string `json:"platform_group_id" msgpack:"platform_group_id"`
	SelfID          string `json:"self_id" msgpack:"self_id"`
}

// verifyRegisteredApp checks a request from one of the chatapp platforms against
// the apps registered for the bot, and limits the request to the users that app
// may name (chatapp.Scope). It runs after the session check, which proves the
// bot ID, and before every handler, so a refused request joins no dedup or
// election.
//
// A refusal is a normal reply (HTTP 200): the client shows it to the user,
// while it only logs other statuses.
func verifyRegisteredApp(checker *botapps.Checker) fiber.Handler {
	return func(c fiber.Ctx) error {
		// Ack only stops redelivery, so it skips this check like the ban and
		// region checks.
		if isRoutePath(c, birthdayMonitorCommandPath+"/ack") {
			return c.Next()
		}
		var identity requestIdentityEnvelope
		if err := parseRequestBody(c, &identity); err != nil {
			// The handler decodes the same body and rejects it.
			return c.Next()
		}
		finish := commandtrace.MeasureOperation(c.Context(), "request.app_check")
		result := checker.Check(c.Context(), botapps.Request{
			BotID:    strings.Clone(c.Params("botId")),
			Platform: strings.Clone(identity.Platform),
			SelfID:   strings.Clone(identity.SelfID),
			UserID:   strings.Clone(identity.PlatformUserID),
			GroupID:  strings.Clone(identity.PlatformGroupID),
		})
		finish()
		if result.Refused {
			setCommandTraceOutcome(c, "rejected", nil)
			return botResponse(c, fiber.StatusOK, api.ResponseOK, appCheckReply(c, result))
		}
		if result.Scope != nil {
			c.SetContext(chatapp.WithScope(c.Context(), *result.Scope))
		}
		return c.Next()
	}
}

// isRoutePath reports whether the request is for path under /pjsk. The router
// ignores letter case and a trailing slash, so this does too.
func isRoutePath(c fiber.Ctx, path string) bool {
	return strings.HasSuffix(strings.ToLower(strings.TrimRight(c.Path(), "/")), "/"+path)
}

// appCheckReply is the reply to a refused request. A push render stays
// silent: nobody asked for it.
func appCheckReply(c fiber.Ctx, result botapps.Result) onebot11.Message {
	if isRoutePath(c, birthdayMonitorCommandPath+"/render") {
		return make(onebot11.Message, 0)
	}
	text := i18n.M("account.api.bot_app_unregistered")
	if result.Unavailable {
		text = i18n.RequestFailed()
	}
	return onebot11.Message{onebot11.Text(text.In(i18n.LocaleFromContext(c.Context())))}
}
