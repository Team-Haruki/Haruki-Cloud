package handler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"haruki-cloud/internal/core/upstreamerr"
	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/accountdata"
	"haruki-cloud/internal/pjsk/connection"
	"haruki-cloud/internal/pjsk/drawing"
	"haruki-cloud/internal/pjsk/parser"
	"haruki-cloud/internal/pjsk/render/common"
	"haruki-cloud/internal/pjsk/render/profile"
	"haruki-cloud/internal/pjsk/render/snapshot"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/utils/logger"
	"haruki-cloud/utils/usererror"
)

func (sekaiHandlers) ProfileBindHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Commands: []string{
			"/pjsk bind", "/pjsk id",
			"/绑定", "/pjsk 绑定",
		},
		Path:        "profile/bind",
		ParseUIDArg: common.BoolPtr(false),
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			args := strings.TrimSpace(ctx.GetArgs())
			if args == "" {
				return nil, usererror.Misuse(i18n.M("binding.bind.uid_required"))
			}
			if rerouted, handled, err := tryRerouteProfileBindCommand(ctx, args); handled {
				return rerouted, err
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleProfile, accountdata.ProfileModeBind, newProfileBindingParams(ctx, args, "")), nil
		},
	}, func(fs *commandFamilies) *profileFamily { return fs.profile }, (*profileFamily).executeProfile)
}

func tryRerouteProfileBindCommand(ctx HarrukiSekaiHandlerContext, args string) (*CommandRequest, bool, error) {
	tokens := strings.Fields(strings.TrimSpace(args))
	if len(tokens) == 0 {
		return nil, false, nil
	}

	switch strings.ToLower(strings.TrimSpace(tokens[0])) {
	case "列表", "list": //copylint:ignore 解析关键字
		if len(tokens) != 1 {
			return nil, true, usererror.Misuse(i18n.M("common.no_args"))
		}
		params := newProfileBindingParams(ctx, "", "")
		if !ctx.HasExplicitRegion() {
			params.Server = ""
		}
		return makeCommandRequestWithParams(ctx, parser.ModuleProfile, accountdata.ProfileModeBindList, params), true, nil
	case "交换", "swap": //copylint:ignore 解析关键字
		if len(tokens) != 3 {
			return nil, true, usererror.Misuse(i18n.M("binding.swap.selectors_required"))
		}
		params := newProfileBindingParams(ctx, tokens[1], "")
		params.SelectorOther = tokens[2]
		if !ctx.HasExplicitRegion() {
			params.Server = ""
		}
		return makeCommandRequestWithParams(ctx, parser.ModuleProfile, accountdata.ProfileModeBindSwap, params), true, nil
	default:
		return nil, false, nil
	}
}

func buildProfileBindDerivedTrigger(ctx HarrukiSekaiHandlerContext, mode string) string {
	switch mode {
	case "list":
		if ctx.HasExplicitRegion() {
			return fmt.Sprintf("/%s绑定列表", ctx.Region().String()) //copylint:ignore 指令触发词
		}
		return "/绑定列表" //copylint:ignore 指令触发词
	case "swap":
		if ctx.HasExplicitRegion() {
			return fmt.Sprintf("/%s绑定交换", ctx.Region().String()) //copylint:ignore 指令触发词
		}
		return "/绑定交换" //copylint:ignore 指令触发词
	default:
		return ctx.originalTriggerCmd
	}
}

func (sekaiHandlers) ProfileBindListHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Commands: []string{
			"/绑定列表", "/pjsk bind list", "/pjsk绑定列表",
		},
		Path:        "profile/bind/list",
		ParseUIDArg: common.BoolPtr(false),
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			if strings.TrimSpace(ctx.GetArgs()) != "" {
				return nil, usererror.Misuse(i18n.M("common.no_args"))
			}
			params := newProfileBindingParams(ctx, "", "")
			if !ctx.HasExplicitRegion() {
				params.Server = ""
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleProfile, accountdata.ProfileModeBindList, params), nil
		},
	}, func(fs *commandFamilies) *profileFamily { return fs.profile }, (*profileFamily).executeProfile)
}

func (sekaiHandlers) ProfileUIDHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Commands: []string{
			"/查uid", "/uid", "/查id", "/id",
		},
		Path:        "profile/uid",
		ParseUIDArg: common.BoolPtr(true),
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			if strings.TrimSpace(ctx.GetArgs()) != "" {
				return nil, profileUIDUsageError()
			}
			selector := strings.TrimSpace(ctx.UIDArg())
			if strings.HasPrefix(selector, "@") {
				return nil, usererror.Forbidden(i18n.M("common.self_only"))
			}
			if selector != "" && !isBindingSelector(selector) {
				return nil, profileUIDUsageError()
			}

			params := newProfileBindingParams(ctx, selector, "")
			if !ctx.HasExplicitRegion() {
				params.Server = ""
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleProfile, accountdata.ProfileModeQueryUID, params), nil
		},
	}, func(fs *commandFamilies) *profileFamily { return fs.profile }, (*profileFamily).executeProfile)
}

func profileUIDUsageError() error {
	return usererror.Unrecognized()
}

func (sekaiHandlers) ProfileBindSwapHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Commands: []string{
			"/绑定交换", "/pjsk bind swap", "/pjsk绑定交换", "/交换绑定",
		},
		Path:        "profile/bind/swap",
		ParseUIDArg: common.BoolPtr(false),
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			args := strings.Fields(strings.TrimSpace(ctx.GetArgs()))
			if len(args) != 2 {
				return nil, usererror.Misuse(i18n.M("binding.swap.selectors_required"))
			}

			params := newProfileBindingParams(ctx, args[0], "")
			params.SelectorOther = args[1]
			if !ctx.HasExplicitRegion() {
				params.Server = ""
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleProfile, accountdata.ProfileModeBindSwap, params), nil
		},
	}, func(fs *commandFamilies) *profileFamily { return fs.profile }, (*profileFamily).executeProfile)
}

func (sekaiHandlers) ProfileUnbindHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Commands: []string{
			"/pjsk unbind", "/pjsk解绑", "/解绑", "/取消绑定",
		},
		Path:        "profile/unbind",
		ParseUIDArg: common.BoolPtr(false),
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			args := strings.TrimSpace(ctx.GetArgs())
			if args == "" {
				return nil, usererror.Misuse(i18n.M("binding.selector_required"))
			}
			params := newProfileBindingParams(ctx, args, "")
			scope := ""
			if ctx.HasExplicitRegion() {
				scope = ctx.Region().String()
			}
			params.Server = scope
			return makeCommandRequestWithParams(ctx, parser.ModuleProfile, accountdata.ProfileModeUnbind, params), nil
		},
	}, func(fs *commandFamilies) *profileFamily { return fs.profile }, (*profileFamily).executeProfile)
}

func (sekaiHandlers) ProfileLinkHandle() HarukiSekaiCommandHandler {
	return connectionCommand("/关联", "profile/link", accountdata.ProfileModeLink) //copylint:ignore 指令触发词
}

func (sekaiHandlers) ProfileUnlinkHandle() HarukiSekaiCommandHandler {
	return connectionCommand("/取消关联", "profile/unlink", accountdata.ProfileModeUnlink) //copylint:ignore 指令触发词
}

// connectionCommand hands the raw argument to package connection: whether it is
// empty decides what /关联 does.
func connectionCommand(command, path, mode string) HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Commands:    []string{command},
		Path:        path,
		ParseUIDArg: common.BoolPtr(false),
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			return makeCommandRequestWithParams(ctx, parser.ModuleProfile, mode, newProfileBindingParams(ctx, ctx.GetArgs(), "")), nil
		},
	}, func(fs *commandFamilies) *profileFamily { return fs.profile }, (*profileFamily).executeProfile)
}

func (sekaiHandlers) ProfileSetMainHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Commands: []string{
			"/pjsk set main", "/pjsk主账号", "/设置主账号", "/主账号",
			"/设置默认绑定", "/默认绑定",
		},
		Path:        "profile/default",
		ParseUIDArg: common.BoolPtr(false),
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			args := strings.TrimSpace(ctx.GetArgs())
			if args == "" {
				return nil, usererror.Misuse(i18n.M("binding.selector_required"))
			}

			scope := ""
			if ctx.HasExplicitRegion() {
				scope = ctx.Region().String()
			}
			params := newProfileBindingParams(ctx, args, scope)
			params.Server = scope // selector searches all bindings when no explicit region
			return makeCommandRequestWithParams(ctx, parser.ModuleProfile, accountdata.ProfileModeDefaultSet, params), nil
		},
	}, func(fs *commandFamilies) *profileFamily { return fs.profile }, (*profileFamily).executeProfile)
}

func (sekaiHandlers) ProfileClearDefaultBindingHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Commands: []string{
			"/取消默认绑定", "/清除默认绑定", "/取消主账号", "/清除主账号",
		},
		Path:        "profile/default/clear",
		ParseUIDArg: common.BoolPtr(false),
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			args := strings.TrimSpace(ctx.GetArgs())

			scope := ""
			if ctx.HasExplicitRegion() {
				scope = ctx.Region().String()
			}
			params := newProfileBindingParams(ctx, args, scope)
			params.Server = scope // selector searches all bindings when no explicit region
			return makeCommandRequestWithParams(ctx, parser.ModuleProfile, accountdata.ProfileModeDefaultClear, params), nil
		},
	}, func(fs *commandFamilies) *profileFamily { return fs.profile }, (*profileFamily).executeProfile)
}

// nameCensor is the censor service as the profile family uses it: it
// reports whether a player name or short bio may be shown.
type nameCensor interface {
	CensorName(ctx context.Context, harukiUserID int, userID string, name string, server string) bool
	CensorShortBio(ctx context.Context, harukiUserID int, userID string, content string, server string) bool
}

// uploadTimeReader is the Toolbox client as the data status commands use it.
type uploadTimeReader interface {
	GetUploadTimeContext(ctx context.Context, server string, dataType sekaiapi.ToolboxDataType, userID int64, platform, platformUserID string) ([]byte, error)
}

// profileDeps are the dependencies of the profile family.
type profileDeps struct {
	// configured reports whether the runtime was built from an App.
	configured bool
	// bindings runs the binding and settings commands; the domain entry
	// points take the concrete service, and nil replies that the binding
	// service is unavailable.
	bindings *accountdata.BindingService
	// censor filters player names and short bios, assigned as is.
	censor nameCensor
	// hasCensor reports whether a censor service is configured.
	hasCensor bool
	// toolbox reads the upload time of the private data, assigned as is (a
	// nil client keeps its nil-receiver error).
	toolbox uploadTimeReader
	// profiles renders the profile and custom profile cards.
	profiles *profile.Controller
	// drawing is the Drawing client the custom profile card requires.
	drawing *drawing.HarukiDrawingClient
	// hasSekaiAPI reports whether a SekaiAPI client is configured.
	hasSekaiAPI bool
	// connections runs /关联 and /取消关联; nil while connections are off.
	connections *connection.Service
}

// profileFamily executes the account commands: the profile card, bindings,
// profile settings and background, the custom profile card, arrest and the
// data status checks.
type profileFamily struct {
	configured  bool
	bindings    *accountdata.BindingService
	censor      nameCensor
	hasCensor   bool
	toolbox     uploadTimeReader
	profiles    *profile.Controller
	drawing     *drawing.HarukiDrawingClient
	hasSekaiAPI bool
	connections *connection.Service
}

func newProfileFamily(deps profileDeps) *profileFamily {
	return &profileFamily{
		configured:  deps.configured,
		bindings:    deps.bindings,
		censor:      deps.censor,
		hasCensor:   deps.hasCensor,
		toolbox:     deps.toolbox,
		profiles:    deps.profiles,
		drawing:     deps.drawing,
		hasSekaiAPI: deps.hasSekaiAPI,
		connections: deps.connections,
	}
}

func (f *profileFamily) executeProfile(rc *RequestContext) (onebot11.Message, error) {
	switch rc.Cmd.Mode {
	case accountdata.ProfileModeRender:
		var p userQueryParams
		mergeParams(rc.Cmd.Params, &p)
		_, message, err := f.renderProfileMessageForQuery(rc, p, rc.Cmd.Region, rc.Cmd.RegionExplicit)
		return message, err
	case profileModeCustomProfileCard:
		return f.executeProfileCustomProfileCard(rc)
	case accountdata.ProfileModeLink, accountdata.ProfileModeUnlink:
		return f.executeConnection(rc)
	case accountdata.ProfileModeBind, accountdata.ProfileModeBindList, accountdata.ProfileModeBindSwap, accountdata.ProfileModeUnbind, accountdata.ProfileModeDefaultSet, accountdata.ProfileModeDefaultClear, accountdata.ProfileModeQueryUID:
		if f.bindings == nil {
			return nil, accountdata.ErrBindingServiceUnavailable
		}
		params, err := accountdata.DecodeProfileBindingParams(rc.Cmd.Params)
		if err != nil {
			return nil, err
		}
		data, err := accountdata.ExecuteProfileBindingCommand(rc.Ctx, f.bindings, rc.Cmd.Mode, params)
		if err != nil {
			return nil, err
		}
		return onebot11.Message{onebot11.Text(string(data))}, nil
	case accountdata.ProfileModeHideID, accountdata.ProfileModeShowID,
		accountdata.ProfileModeHideSK, accountdata.ProfileModeShowSK,
		accountdata.ProfileModeHideInfo, accountdata.ProfileModeShowInfo,
		accountdata.ProfileModeHideArrest, accountdata.ProfileModeShowArrest,
		accountdata.ProfileModeHideAll, accountdata.ProfileModeShowAll,
		accountdata.ProfileModeVisibility,
		accountdata.ProfileModeHideSuite, accountdata.ProfileModeShowSuite,
		accountdata.ProfileModeHideMySekai, accountdata.ProfileModeShowMySekai,
		accountdata.ProfileModeVerify, accountdata.ProfileModeVerifyList,
		accountdata.ProfileModeSetTimeZone,
		accountdata.ProfileModeSetArrestDiff,
		accountdata.ProfileModeSetChartStyle,
		accountdata.ProfileModeSetSKLayout,
		accountdata.ProfileModeBGUpload, accountdata.ProfileModeBGClear:
		if f.bindings == nil {
			return nil, accountdata.ErrBindingServiceUnavailable
		}
		params, err := accountdata.DecodeProfileSettingsParams(rc.Cmd.Params)
		if err != nil {
			return nil, err
		}
		data, err := accountdata.ExecuteProfileSettingsCommand(rc.Ctx, f.bindings, rc.Cmd.Mode, params)
		if err != nil {
			return nil, err
		}
		return onebot11.Message{onebot11.Text(string(data))}, nil
	case accountdata.ProfileModeBGAdjust:
		if f.bindings == nil {
			return nil, accountdata.ErrBindingServiceUnavailable
		}
		params, err := accountdata.DecodeProfileSettingsParams(rc.Cmd.Params)
		if err != nil {
			return nil, err
		}
		data, err := accountdata.ExecuteProfileSettingsCommand(rc.Ctx, f.bindings, rc.Cmd.Mode, params)
		if err != nil {
			return nil, err
		}
		if params.Blur == nil && params.Alpha == nil && params.Vertical == nil {
			return onebot11.Message{onebot11.Text(string(data))}, nil
		}

		query := userQueryParams{
			Mode:           "self",
			Platform:       params.Platform,
			PlatformUserID: params.PlatformUserID,
			Selector:       params.Selector,
		}
		_, image, renderErr := f.renderProfileMessageForQuery(rc, query, params.Server, params.RegionExplicit)
		if renderErr != nil {
			text := strings.TrimSpace(string(data))
			if text == "" {
				text = i18n.T("profile.bg.adjusted_any")
			}
			profileLogger.WarnContext(rc.Ctx, "profile preview render failed after a background change",
				"error", usererror.RedactForLog(usererror.LogText(renderErr), usererror.DefaultLogMessageLimit))
			return onebot11.Message{onebot11.Text(text + "\n" + i18n.T("profile.bg.preview_failed"))}, nil
		}
		text := strings.TrimSpace(string(data))
		if text == "" {
			return image, nil
		}
		return append(image, onebot11.Text("\n"+text)), nil
	default:
		return nil, unsupportedModeError("profile", rc.Cmd.Mode)
	}
}

var profileLogger = logger.NewLoggerFromGlobal("PJSKProfile")

// playerProfileFetchError is the reply for a failed player profile fetch:
// typed errors pass, upstream failures are classified.
func playerProfileFetchError(err error) error {
	if isUserFacingError(err) {
		return err
	}
	if typed := upstreamerr.UserError(err); typed != nil {
		return typed
	}
	return usererror.Wrap(usererror.CodeUnavailable, i18n.M("profile.fetch_failed"), err)
}

func (f *profileFamily) renderProfileMessageForQuery(rc *RequestContext, p userQueryParams, region string, regionExplicit bool) (ResolvedGameTarget, onebot11.Message, error) {
	var zeroTarget ResolvedGameTarget
	if rc == nil || f.profiles == nil || !f.hasSekaiAPI {
		return zeroTarget, nil, usererror.Misconfigured(errors.New("profile service unavailable"))
	}

	profileCtrl := f.profiles.WithContext(rc.Ctx)
	region = regionWithDefault(region)

	target, err := rc.resolveGameTarget(p, region, regionExplicit, accountdata.ExposureProfile)
	if err != nil {
		return zeroTarget, nil, err
	}
	region = resolvedTargetRegion(region, target)

	resp, profileSnapshot, err := fetchProfileAndTargetSnapshot(rc, p, target, region)
	if err != nil {
		return zeroTarget, nil, playerProfileFetchError(err)
	}

	if f.hasCensor {
		harukiID := target.HarukiUserID
		if !f.censor.CensorName(rc.Ctx, harukiID, target.PJSKUserID, resp.User.Name, region) {
			resp.User.Name = ""
		}
		if !f.censor.CensorShortBio(rc.Ctx, harukiID, target.PJSKUserID, resp.UserProfile.Word, region) {
			resp.UserProfile.Word = ""
		}
	}

	q := profile.Query{
		Region:           region,
		Visible:          target.UIDVisible,
		BgSettings:       target.BgSettings,
		VerticalOverride: p.ProfileVertical,
	}
	data, err := profileCtrl.RenderProfileFromAPIWithSnapshotImage(q, resp, profileSnapshot)
	if err != nil {
		return zeroTarget, nil, err
	}
	message, err := rc.RenderedImageMessage(data)
	if err != nil {
		return zeroTarget, nil, err
	}
	return target, message, nil
}

// fetchProfileAndTargetSnapshot fetches the SekaiAPI profile and, for a self
// query with a visible suite, the target's suite snapshot concurrently. The
// profile error stays fatal and the snapshot stays optional; the snapshot is
// never fetched when the profile is not wanted (other modes, hidden suite).
func fetchProfileAndTargetSnapshot(rc *RequestContext, p userQueryParams, target ResolvedGameTarget, region string) (*sekaiapi.GetAnotherProfileResponse, snapshot.Snapshot, error) {
	var (
		platform, platformUserID string
		profileSnapshot          snapshot.Snapshot
	)
	if p.Mode == "self" && hasUsableSuiteData(target.Binding) {
		platform, platformUserID = platformCredentials(p)
	}
	var wg sync.WaitGroup
	if platform != "" {
		wg.Go(func() {
			profileSnapshot = rc.svc().snapshots.resolveTarget(rc.Ctx, rc.Assets(), region, platform, platformUserID, target.PJSKUserID, false)
		})
	}
	resp, err := rc.fetchSekaiProfile(region, target.PJSKUserID)
	wg.Wait()
	if err != nil {
		return nil, nil, err
	}
	return resp, profileSnapshot, nil
}
