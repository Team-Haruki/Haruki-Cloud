package handler

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"haruki-cloud/internal/core/chatapp"
	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/accountdata"
	"haruki-cloud/internal/pjsk/parser"
	"haruki-cloud/internal/pjsk/render/common"
	"haruki-cloud/utils/usererror"

	json "haruki-cloud/internal/jsonutil"
)

const modeGlobalBack = "global-back"

type globalBackParams struct {
	Platform       string `json:"platform"`
	PlatformUserID string `json:"platform_user_id"`
	TargetPlatform string `json:"target_platform"`
	TargetUserID   string `json:"target_user_id"`
}

func (sekaiHandlers) GlobalBackHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path:        "admin/back",
		Commands:    []string{"/back"},
		ParseUIDArg: common.BoolPtr(false),
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			platform, userID, err := parseBackTarget(ctx.GetArgs())
			if err != nil {
				return nil, err
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleAdmin, modeGlobalBack, globalBackParams{
				Platform:       ctx.GetPlatform(),
				PlatformUserID: ctx.GetUserId(),
				TargetPlatform: platform,
				TargetUserID:   userID,
			}), nil
		},
	}, func(fs *commandFamilies) *moderationFamily { return fs.moderation }, (*moderationFamily).executeGlobalModeration)
}

// parseBackTarget reads "<QQ number>" or "<platform>:<user ID>". The platform
// is never guessed: a Telegram user may have the number of a QQ user.
func parseBackTarget(args string) (platform, userID string, err error) {
	fields := strings.Fields(strings.ReplaceAll(args, "\uff1a", ":"))
	if len(fields) != 1 {
		return "", "", usererror.Usage(i18n.M("moderation.back.usage_reason"), "/back")
	}
	name, id, other := strings.Cut(fields[0], ":")
	if !other {
		qqID, err := validateQQID(fields[0])
		return accountdata.PlatformQQ, qqID, err
	}
	platform, known := chatapp.Name(name)
	valid := chatapp.ValidUserID(id)
	if platform == chatapp.QQBot {
		_, valid = chatapp.AppIDOf(id)
	}
	if !known || !valid {
		return "", "", usererror.BadParam(fields[0], i18n.M("moderation.back.target_format"))
	}
	return platform, id, nil
}

func validateQQID(value string) (string, error) {
	value = strings.TrimSpace(value)
	qqID, err := strconv.ParseInt(value, 10, 64)
	if err != nil || qqID <= 0 {
		return "", usererror.BadParam(value, i18n.M("moderation.qq_invalid"))
	}
	return strconv.FormatInt(qqID, 10), nil
}

// globalModerator is the ban service as the global moderation commands use
// it.
type globalModerator interface {
	IsAdmin(platform, userID string) bool
	Back(ctx context.Context, platform, userID string) error
}

// moderationDeps are the dependencies of the moderation family.
type moderationDeps struct {
	// moderator is the ban service, assigned as is (a nil service keeps its
	// nil-receiver replies).
	moderator globalModerator
	// hasModerator reports whether a ban service is configured.
	hasModerator bool
}

// moderationFamily executes the global moderation commands.
type moderationFamily struct {
	moderator    globalModerator
	hasModerator bool
}

func newModerationFamily(deps moderationDeps) *moderationFamily {
	return &moderationFamily{moderator: deps.moderator, hasModerator: deps.hasModerator}
}

func (f *moderationFamily) executeGlobalModeration(rc *RequestContext) (onebot11.Message, error) {
	if rc == nil || !f.hasModerator {
		return nil, usererror.Misconfigured(usererror.Misconfigured(errors.New("global moderation: ban checker is not configured")))
	}
	switch rc.Cmd.Mode {
	case modeGlobalBack:
		var params globalBackParams
		if err := json.Unmarshal(rc.Cmd.Params, &params); err != nil {
			return nil, usererror.Internal(fmt.Errorf("decode back params: %w", err))
		}
		if !f.moderator.IsAdmin(params.Platform, params.PlatformUserID) {
			return nil, usererror.Forbidden(i18n.M("moderation.not_admin"))
		}
		if err := f.moderator.Back(rc.Ctx, params.TargetPlatform, params.TargetUserID); err != nil {
			return nil, moderationFailure(err)
		}
		if params.TargetPlatform != accountdata.PlatformQQ {
			return onebot11.Message{onebot11.Text(i18n.T("moderation.back.done_user", i18n.Data{
				"Platform": i18n.PlatformLabel(params.TargetPlatform), "ID": params.TargetUserID,
			}))}, nil
		}
		return onebot11.Message{onebot11.Text(i18n.T("moderation.back.done", i18n.Data{"QQ": params.TargetUserID}))}, nil
	default:
		return nil, usererror.Internal(fmt.Errorf("unsupported global moderation mode %q", rc.Cmd.Mode))
	}
}

// moderationFailure keeps typed errors from the ban service and hides any
// other error (database failures) behind the generic reply.
func moderationFailure(err error) error {
	if _, ok := usererror.As(err); ok {
		return err
	}
	return usererror.Internal(err)
}
