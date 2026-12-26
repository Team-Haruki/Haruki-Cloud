package pjsk

import (
	"context"

	pjskhandler "haruki-cloud/internal/pjsk/handler"
	"haruki-cloud/internal/pjsk/subscription"
)

// BotRouteDeps are the domain dependencies of the PJSK bot routes. The
// composition root (internal/server) builds them once per process; the
// routes only decode requests and forward them.
type BotRouteDeps struct {
	// Commands executes the registry commands and serves the request
	// helpers of the birthday monitor routes. Nil registers no routes.
	Commands *pjskhandler.Runtime
	// ReadOnly marks a read-only node: no manifest seed, no command
	// telemetry.
	ReadOnly bool
	// Preview3DEnabled exposes the costume (3D preview) routes.
	Preview3DEnabled bool
	// ConnectionsEnabled exposes /关联 and /取消关联.
	ConnectionsEnabled bool
	// OwnerBans rejects bots whose owner is globally banned. Nil disables
	// the owner guard; it must be an untyped nil, never a typed-nil pointer.
	OwnerBans ownerBanChecker
	// Birthday serves the MySekai birthday monitor routes.
	Birthday BirthdayDeps
}

// BirthdayDeps are the shared services of the MySekai birthday monitor
// routes. subscription.Service is stateless after its setters run, so one
// instance serves every request.
type BirthdayDeps struct {
	// Subscriptions is the Toolbox-backed service with the event streams,
	// the HMES client and the MySekai region policy.
	Subscriptions *subscription.Service
	// Events is the DB-only service the internal event write route stores
	// with.
	Events *subscription.Service
	// PublicBaseURL is hmes.public_base_url (blank: no client action).
	PublicBaseURL string
}

// ownerBanChecker reports whether the owner of a bot is globally banned
// (accountdata.BanService, which caches the bot's owner and the owner's ban
// per bot for up to 30 seconds). owner reads the bot's owner identity; its
// error is returned as is.
//
// This process drops a cached entry on Kill/Back of the owner, when login
// reads the bot row, and when verify-session finds it missing
// (BotAuthOptions.BotRows).
// Changes made elsewhere are seen only after the TTL: Kill/Back on another
// node, scripts/provision_bot creating or re-binding a bot, or a bot row
// deleted by hand. Until then a deleted bot with a live session still passes
// the guard instead of getting 401 bot_session_invalid, and a bot_id moved to
// a new owner that has not logged in yet is judged by the old owner's ban.
type ownerBanChecker interface {
	BotOwnerBanned(ctx context.Context, botID int, owner func(ctx context.Context, botID int) (platform, userID string, err error)) (bool, error)
}
