package handler

import (
	"context"
	"fmt"
	"strings"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/displaytime"
	"haruki-cloud/internal/pjsk/parser"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	rendersnapshot "haruki-cloud/internal/pjsk/render/snapshot"
	"haruki-cloud/utils/usererror"
)

// ExecutionRuntime captures the request-scoped runtime prepared before a PJSK
// command enters its domain-specific executor.
type ExecutionRuntime struct {
	Context  context.Context
	Resolved *CommandRequest
	App      *renderapp.App
	Request  *RequestContext
}

// PrepareExecutionRuntime centralizes the request-level preflight shared by the
// current command execution pipeline. Future direct command execution can
// reuse the same requester-ban, region, timezone, and RequestContext
// preparation logic.
//
// When a short-circuit response should be returned immediately (for example the
// requester is banned), shortCircuit is non-nil and runtime is nil.
func PrepareExecutionRuntime(ctx context.Context, resolved *CommandRequest, app *renderapp.App) (runtime *ExecutionRuntime, shortCircuit onebot11.Message, err error) {
	if resolved == nil {
		return nil, nil, fmt.Errorf("bridge: nil resolved command")
	}
	if app == nil {
		return nil, nil, fmt.Errorf("bridge: nil render app")
	}

	// The time zone is resolved first so a ban reply shows the expiry in the
	// requester's time zone.
	ctx = WithRequesterTimeZone(ctx, app, resolved.RequesterPlatform, resolved.RequesterUserID)
	if reply, banned := RequesterBanReply(ctx, app, resolved.RequesterPlatform, resolved.RequesterUserID, resolved.Module); banned {
		return nil, reply, nil
	}

	finishRegion := commandtrace.MeasureOperation(ctx, "runtime.region_resolve")
	resolved.Region = resolveRegionFromDefaultBinding(ctx, resolved, app)
	finishRegion()
	ctx = rendersnapshot.WithRequestCache(ctx)
	ctx = applyForceRender(ctx, resolved, commandForceLimiter, app.Config.DrawingForceCooldown)

	return &ExecutionRuntime{
		Context:  ctx,
		Resolved: resolved,
		App:      app,
		Request:  NewRequestContext(ctx, resolved, app),
	}, nil, nil
}

// WithRequesterTimeZone returns ctx carrying the requester's display time
// zone, so replies (for example a ban expiry) are shown in it.
func WithRequesterTimeZone(ctx context.Context, app *renderapp.App, platform, userID string) context.Context {
	finishTimeZone := commandtrace.MeasureOperation(ctx, "runtime.timezone_resolve")
	timeZone := resolveRequesterHarukiUserTimeZone(ctx, app, platform, userID)
	finishTimeZone()
	return displaytime.WithRequestTimeZone(ctx, timeZone)
}

// RequesterBanReply is the requester ban check shared by command execution
// and the bot routes outside the command registry (the MySekai birthday
// monitor). banned is true when the requester may not use module; reply is
// then the refusal to send. A requester without a platform or user ID is not
// checked. ctx should carry the requester's time zone (WithRequesterTimeZone).
func RequesterBanReply(ctx context.Context, app *renderapp.App, platform, userID string, module parser.TargetModule) (reply onebot11.Message, banned bool) {
	platform = strings.TrimSpace(platform)
	userID = strings.TrimSpace(userID)
	if app == nil || platform == "" || userID == "" {
		return nil, false
	}
	finishBan := commandtrace.MeasureOperation(ctx, "runtime.ban_check")
	err := app.BanChecker.CheckBan(ctx, platform, userID, module)
	finishBan()
	if err == nil {
		return nil, false
	}
	return onebot11.Message{onebot11.Text(banReplyText(ctx, err))}, true
}

// banReplyText is the reply for a refused (banned) requester: the typed ban
// message, or the generic reply for any other error.
func banReplyText(ctx context.Context, err error) string {
	locale := i18n.LocaleFromContext(ctx)
	typed, ok := usererror.As(err)
	if !ok {
		return i18n.RequestFailed().In(locale)
	}
	text := strings.TrimSpace(typed.Text(locale))
	if text == "" || usererror.MessageContainsSensitiveURL(text) {
		return i18n.RequestFailed().In(locale)
	}
	return text
}
