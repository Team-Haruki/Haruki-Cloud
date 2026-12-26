package handler

import (
	"context"
	"fmt"
	"strings"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/accountdata"
	"haruki-cloud/internal/pjsk/displaytime"
	"haruki-cloud/internal/pjsk/parser"
	rendersnapshot "haruki-cloud/internal/pjsk/render/snapshot"
	"haruki-cloud/utils/usererror"
)

// ExecutionRuntime captures the request-scoped runtime prepared before a PJSK
// command enters its domain-specific executor.
type ExecutionRuntime struct {
	Context  context.Context
	Resolved *CommandRequest
	Request  *RequestContext

	families *commandFamilies
}

// prepare is the request-level preflight of Execute: the request account
// scope, requester time zone, requester ban, region, request snapshot cache, forced render and the
// RequestContext.
//
// When a short-circuit response should be returned immediately (for example the
// requester is banned), shortCircuit is non-nil and runtime is nil.
func (rt *Runtime) prepare(ctx context.Context, resolved *CommandRequest) (runtime *ExecutionRuntime, shortCircuit onebot11.Message, err error) {
	if resolved == nil {
		return nil, nil, fmt.Errorf("bridge: nil resolved command")
	}
	if rt == nil || !rt.configured {
		return nil, nil, fmt.Errorf("bridge: nil render app")
	}

	// One account read serves the whole request: the time zone, ban check,
	// region and every binding lookup after them share it.
	ctx = accountdata.WithRequestAccounts(ctx)
	// The time zone is resolved first so a ban reply shows the expiry in the
	// requester's time zone.
	ctx = rt.WithRequesterTimeZone(ctx, resolved.RequesterPlatform, resolved.RequesterUserID)
	if reply, banned := rt.RequesterBanReply(ctx, resolved.RequesterPlatform, resolved.RequesterUserID, resolved.Module); banned {
		return nil, reply, nil
	}

	ctx = rt.prepareConnections(ctx, resolved)

	finishRegion := commandtrace.MeasureOperation(ctx, "runtime.region_resolve")
	resolved.Region = rt.svc().targets.regionFromDefaultBinding(ctx, resolved)
	finishRegion()
	ctx = rendersnapshot.WithRequestCache(ctx)
	ctx = applyForceRender(ctx, resolved, rt.forceLimiter, rt.forceCooldown)

	return &ExecutionRuntime{
		Context:  ctx,
		Resolved: resolved,
		Request:  rt.NewRequestContext(ctx, resolved),
		families: rt.families,
	}, nil, nil
}

// WithRequesterTimeZone returns ctx carrying the requester's display time
// zone, so replies (for example a ban expiry) are shown in it. It opens the
// request account scope (accountdata.WithRequestAccounts) when ctx has none,
// so the ban check after it reuses the requester's account read.
func (rt *Runtime) WithRequesterTimeZone(ctx context.Context, platform, userID string) context.Context {
	ctx = accountdata.WithRequestAccounts(ctx)
	finishTimeZone := commandtrace.MeasureOperation(ctx, "runtime.timezone_resolve")
	timeZone := rt.svc().prefs.requesterTimeZone(ctx, platform, userID)
	finishTimeZone()
	return displaytime.WithRequestTimeZone(ctx, timeZone)
}

// RequesterBanReply is the requester ban check shared by command execution
// and the bot routes outside the command registry (the MySekai birthday
// monitor). banned is true when the requester may not use module; reply is
// then the refusal to send. A requester without a platform or user ID is not
// checked. ctx should carry the requester's time zone (WithRequesterTimeZone).
func (rt *Runtime) RequesterBanReply(ctx context.Context, platform, userID string, module parser.TargetModule) (reply onebot11.Message, banned bool) {
	platform = strings.TrimSpace(platform)
	userID = strings.TrimSpace(userID)
	if rt == nil || !rt.configured || platform == "" || userID == "" {
		return nil, false
	}
	finishBan := commandtrace.MeasureOperation(ctx, "runtime.ban_check")
	err := rt.svc().bans.CheckBan(ctx, platform, userID, module)
	finishBan()
	if err == nil {
		return nil, false
	}
	return onebot11.Message{onebot11.Text(banReplyText(ctx, err))}, true
}

// banChecker refuses banned requesters (the ban service). CheckBan returns
// nil for a requester who may use module.
type banChecker interface {
	CheckBan(ctx context.Context, platform, userID string, module parser.TargetModule) error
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
