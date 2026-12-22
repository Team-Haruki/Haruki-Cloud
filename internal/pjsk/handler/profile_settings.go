package handler

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/accountdata"
	"haruki-cloud/internal/pjsk/displaytime"
	"haruki-cloud/internal/pjsk/parser"
	"haruki-cloud/internal/pjsk/render/common"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/utils/usererror"
)

func newProfileBindingParams(ctx HarrukiSekaiHandlerContext, selector, scope string) accountdata.ProfileBindingCommandParams {
	return accountdata.ProfileBindingCommandParams{
		Platform:       ctx.GetPlatform(),
		PlatformUserID: ctx.GetUserId(),
		Selector:       strings.TrimSpace(selector),
		Server:         ctx.Region().String(),
		Scope:          strings.TrimSpace(scope),
	}
}

func newProfileSettingsParams(ctx HarrukiSekaiHandlerContext, selector ...string) accountdata.ProfileSettingsCommandParams {
	params := accountdata.ProfileSettingsCommandParams{
		Platform:       ctx.GetPlatform(),
		PlatformUserID: ctx.GetUserId(),
		Server:         ctx.Region().String(),
		RegionExplicit: ctx.HasExplicitRegion(),
	}
	if len(selector) > 0 && selector[0] != "" {
		params.Selector = selector[0]
	}
	return params
}

// resolveSettingsSelector extracts a u[i] binding selector from the handler context.
// Returns empty string when no selector is specified (use default binding for region).
// Returns error if args are present but not a valid u[i] selector.
func resolveSettingsSelector(ctx HarrukiSekaiHandlerContext) (string, error) {
	args := strings.TrimSpace(ctx.GetArgs())
	if args != "" {
		return "", usererror.Misuse(i18n.M("profile.settings.selector_only"))
	}
	uidArg := ctx.UIDArg()
	if uidArg == "" {
		return "", nil
	}
	if isBindingSelector(uidArg) {
		return uidArg, nil
	}
	return "", usererror.Forbidden(i18n.M("profile.settings.self_only"))
}

var profileTimeZoneBaseCommands = []string{
	"/pjsk时区", "/pjsktimezone", "/pjsktz", "/时区", //copylint:ignore 指令触发词
}

func profileTimeZoneCommands() []string {
	commands := append([]string(nil), profileTimeZoneBaseCommands...)
	seen := make(map[string]struct{}, len(commands))
	for _, command := range commands {
		seen[command] = struct{}{}
	}

	for _, prefix := range []string{"/pjsktimezone", "/pjsktz"} {
		for _, alias := range displaytime.KnownTimeZoneAliases() {
			command := prefix + alias
			if _, ok := seen[command]; ok {
				continue
			}
			seen[command] = struct{}{}
			commands = append(commands, command)
		}
	}
	return commands
}

func extractProfileTimeZoneArg(ctx HarrukiSekaiHandlerContext) string {
	if args := strings.TrimSpace(ctx.GetArgs()); args != "" {
		return args
	}

	triggerCmd := strings.TrimSpace(ctx.GetTriggerCmd())
	for _, prefix := range profileTimeZoneBaseCommands {
		if len(triggerCmd) <= len(prefix) {
			continue
		}
		if !strings.HasPrefix(strings.ToLower(triggerCmd), strings.ToLower(prefix)) {
			continue
		}
		if suffix := strings.TrimSpace(triggerCmd[len(prefix):]); suffix != "" {
			return suffix
		}
	}
	return ""
}

func parseProfileDifficultyToken(raw string) sekaiapi.MusicDifficultyType {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "easy":
		return sekaiapi.MusicDifficultyEasy
	case "normal":
		return sekaiapi.MusicDifficultyNormal
	case "hard", "hd":
		return sekaiapi.MusicDifficultyHard
	case "expert", "ex":
		return sekaiapi.MusicDifficultyExpert
	case "master":
		return sekaiapi.MusicDifficultyMaster
	case "append", "apd":
		return sekaiapi.MusicDifficultyAppend
	default:
		return ""
	}
}

func parseProfileDifficultyState(raw string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "开启", "开", "on", "enable", "enabled", "true", "1": //copylint:ignore 解析关键字
		return true, true
	case "关闭", "关", "off", "disable", "disabled", "false", "0": //copylint:ignore 解析关键字
		return false, true
	default:
		return false, false
	}
}

func parseProfileDifficultyCompactToggle(raw string) (accountdata.ProfileDifficultyToggle, bool) {
	lower := strings.ToLower(strings.TrimSpace(raw))
	if lower == "" {
		return accountdata.ProfileDifficultyToggle{}, false
	}

	for _, suffix := range []string{"开启", "关闭", "开", "关"} { //copylint:ignore 解析关键字
		if !strings.HasSuffix(lower, suffix) {
			continue
		}
		diff := parseProfileDifficultyToken(strings.TrimSpace(strings.TrimSuffix(lower, suffix)))
		if diff == "" {
			return accountdata.ProfileDifficultyToggle{}, false
		}
		enabled, _ := parseProfileDifficultyState(suffix)
		return accountdata.ProfileDifficultyToggle{Difficulty: diff, Enabled: enabled}, true
	}

	return accountdata.ProfileDifficultyToggle{}, false
}

func parseProfileDifficultyToggles(raw string) ([]accountdata.ProfileDifficultyToggle, error) {
	normalized := strings.NewReplacer("，", " ", ",", " ", "、", " ", "\n", " ", "\t", " ").Replace(strings.TrimSpace(raw)) //copylint:ignore 解析关键字
	fields := strings.Fields(normalized)
	if len(fields) == 0 {
		return nil, fmt.Errorf("empty")
	}

	toggles := make([]accountdata.ProfileDifficultyToggle, 0, len(fields))
	for i := 0; i < len(fields); i++ {
		if toggle, ok := parseProfileDifficultyCompactToggle(fields[i]); ok {
			toggles = append(toggles, toggle)
			continue
		}

		if i+1 >= len(fields) {
			return nil, fmt.Errorf("invalid token %q", fields[i])
		}
		diff := parseProfileDifficultyToken(fields[i])
		enabled, ok := parseProfileDifficultyState(fields[i+1])
		if diff == "" || !ok {
			return nil, fmt.Errorf("invalid token %q", fields[i])
		}
		toggles = append(toggles, accountdata.ProfileDifficultyToggle{
			Difficulty: diff,
			Enabled:    enabled,
		})
		i++
	}
	return toggles, nil
}

func (sekaiHandlers) ProfileHideSuiteHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Commands: []string{
			"/pjsk hide suite", "/pjsk隐藏抓包", "/隐藏抓包",
		},
		Path: "profile/suite/hide",
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			selector, err := resolveSettingsSelector(ctx)
			if err != nil {
				return nil, err
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleProfile, accountdata.ProfileModeHideSuite, newProfileSettingsParams(ctx, selector)), nil
		},
	}, func(fs *commandFamilies) *profileFamily { return fs.profile }, (*profileFamily).executeProfile)
}

func (sekaiHandlers) ProfileShowSuiteHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Commands: []string{
			"/pjsk show suite", "/pjsk显示抓包", "/pjsk展示抓包", "/展示抓包",
		},
		Path: "profile/suite/show",
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			selector, err := resolveSettingsSelector(ctx)
			if err != nil {
				return nil, err
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleProfile, accountdata.ProfileModeShowSuite, newProfileSettingsParams(ctx, selector)), nil
		},
	}, func(fs *commandFamilies) *profileFamily { return fs.profile }, (*profileFamily).executeProfile)
}

func (sekaiHandlers) ProfileHideMySekaiHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Commands: []string{
			"/pjsk hide mysekai", "/pjsk隐藏烤森抓包", "/隐藏烤森抓包", "/隐藏烤森",
		},
		Path: "profile/mysekai/hide",
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			selector, err := resolveSettingsSelector(ctx)
			if err != nil {
				return nil, err
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleProfile, accountdata.ProfileModeHideMySekai, newProfileSettingsParams(ctx, selector)), nil
		},
	}, func(fs *commandFamilies) *profileFamily { return fs.profile }, (*profileFamily).executeProfile)
}

func (sekaiHandlers) ProfileShowMySekaiHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Commands: []string{
			"/pjsk show mysekai", "/pjsk显示烤森抓包", "/pjsk展示烤森抓包", "/展示烤森抓包", "/显示烤森",
		},
		Path: "profile/mysekai/show",
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			selector, err := resolveSettingsSelector(ctx)
			if err != nil {
				return nil, err
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleProfile, accountdata.ProfileModeShowMySekai, newProfileSettingsParams(ctx, selector)), nil
		},
	}, func(fs *commandFamilies) *profileFamily { return fs.profile }, (*profileFamily).executeProfile)
}

// visibilitySettingHandler is a command that changes (or, for
// ProfileModeVisibility, lists) the visibility settings of one of the
// requester's own bindings, chosen with an optional u序号.
func visibilitySettingHandler(path, mode string, commands ...string) HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Commands: commands,
		Path:     path,
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			selector, err := resolveSettingsSelector(ctx)
			if err != nil {
				return nil, err
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleProfile, mode, newProfileSettingsParams(ctx, selector)), nil
		},
	}, func(fs *commandFamilies) *profileFamily { return fs.profile }, (*profileFamily).executeProfile)
}

// ProfileHideIDHandle masks the game UID in replies and images. It used to
// hide every exposure; /隐藏全部 does that now.
func (sekaiHandlers) ProfileHideIDHandle() HarukiSekaiCommandHandler {
	return visibilitySettingHandler("profile/visibility/hide", accountdata.ProfileModeHideID,
		"/pjsk hide id", "/pjsk隐藏id", "/pjsk隐藏ID", "/隐藏id", "/隐藏ID", "/隐藏uid", //copylint:ignore 指令触发词
	)
}

func (sekaiHandlers) ProfileShowIDHandle() HarukiSekaiCommandHandler {
	return visibilitySettingHandler("profile/visibility/show", accountdata.ProfileModeShowID,
		"/pjsk show id", "/pjsk显示id", "/pjsk显示ID", "/pjsk展示id", "/pjsk展示ID", //copylint:ignore 指令触发词
		"/展示id", "/展示ID", "/显示id", "/显示ID", "/显示uid", //copylint:ignore 指令触发词
	)
}

func (sekaiHandlers) ProfileHideSKHandle() HarukiSekaiCommandHandler {
	return visibilitySettingHandler("profile/sk/hide", accountdata.ProfileModeHideSK,
		"/pjsk hide sk", "/pjsk隐藏sk", "/pjsk隐藏SK", "/隐藏sk", "/隐藏SK", //copylint:ignore 指令触发词
	)
}

func (sekaiHandlers) ProfileShowSKHandle() HarukiSekaiCommandHandler {
	return visibilitySettingHandler("profile/sk/show", accountdata.ProfileModeShowSK,
		"/pjsk show sk", "/pjsk显示sk", "/pjsk显示SK", "/pjsk展示sk", "/pjsk展示SK", //copylint:ignore 指令触发词
		"/显示sk", "/显示SK", "/展示sk", "/展示SK", //copylint:ignore 指令触发词
	)
}

func (sekaiHandlers) ProfileHideInfoHandle() HarukiSekaiCommandHandler {
	return visibilitySettingHandler("profile/info/hide", accountdata.ProfileModeHideInfo,
		"/pjsk hide profile", "/pjsk隐藏个人信息", "/隐藏个人信息", //copylint:ignore 指令触发词
	)
}

func (sekaiHandlers) ProfileShowInfoHandle() HarukiSekaiCommandHandler {
	return visibilitySettingHandler("profile/info/show", accountdata.ProfileModeShowInfo,
		"/pjsk show profile", "/pjsk显示个人信息", "/pjsk展示个人信息", "/显示个人信息", "/展示个人信息", //copylint:ignore 指令触发词
	)
}

func (sekaiHandlers) ProfileHideArrestHandle() HarukiSekaiCommandHandler {
	return visibilitySettingHandler("profile/arrest/hide", accountdata.ProfileModeHideArrest,
		"/pjsk hide arrest", "/pjsk隐藏逮捕", "/隐藏逮捕", //copylint:ignore 指令触发词
	)
}

func (sekaiHandlers) ProfileShowArrestHandle() HarukiSekaiCommandHandler {
	return visibilitySettingHandler("profile/arrest/show", accountdata.ProfileModeShowArrest,
		"/pjsk show arrest", "/pjsk显示逮捕", "/pjsk展示逮捕", "/显示逮捕", "/展示逮捕", //copylint:ignore 指令触发词
	)
}

func (sekaiHandlers) ProfileHideAllHandle() HarukiSekaiCommandHandler {
	return visibilitySettingHandler("profile/visibility/hide-all", accountdata.ProfileModeHideAll,
		"/pjsk hide all", "/pjsk隐藏全部", "/隐藏全部", //copylint:ignore 指令触发词
	)
}

func (sekaiHandlers) ProfileShowAllHandle() HarukiSekaiCommandHandler {
	return visibilitySettingHandler("profile/visibility/show-all", accountdata.ProfileModeShowAll,
		"/pjsk show all", "/pjsk显示全部", "/pjsk展示全部", "/显示全部", "/展示全部", //copylint:ignore 指令触发词
	)
}

func (sekaiHandlers) ProfileVisibilityHandle() HarukiSekaiCommandHandler {
	return visibilitySettingHandler("profile/visibility/status", accountdata.ProfileModeVisibility,
		"/pjsk privacy", "/pjsk隐私设置", "/隐私设置", "/可见性设置", //copylint:ignore 指令触发词
	)
}

func (sekaiHandlers) ProfileTimeZoneHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Commands:    profileTimeZoneCommands(),
		Path:        "profile/timezone",
		ParseUIDArg: common.BoolPtr(false),
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			args := extractProfileTimeZoneArg(ctx)
			if args == "" {
				return nil, usererror.Misuse(i18n.M("profile.timezone.required"))
			}
			params := newProfileSettingsParams(ctx)
			params.TimeZone = args
			return makeCommandRequestWithParams(ctx, parser.ModuleProfile, accountdata.ProfileModeSetTimeZone, params), nil
		},
	}, func(fs *commandFamilies) *profileFamily { return fs.profile }, (*profileFamily).executeProfile)
}

func (sekaiHandlers) ProfileChartStyleHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Commands: []string{
			"/pjsk chart style",
			"/谱面样式", "/谱面底色", "/设置谱面样式", "/设置谱面底色",
		},
		Path:        "profile/chart-style",
		ParseUIDArg: common.BoolPtr(false),
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			args := strings.TrimSpace(ctx.GetArgs())
			if args == "" {
				return nil, usererror.Misuse(i18n.M("profile.chart_style.required"))
			}
			params := newProfileSettingsParams(ctx)
			params.ChartStyle = args
			return makeCommandRequestWithParams(ctx, parser.ModuleProfile, accountdata.ProfileModeSetChartStyle, params), nil
		},
	}, func(fs *commandFamilies) *profileFamily { return fs.profile }, (*profileFamily).executeProfile)
}

func (sekaiHandlers) ProfileSKLayoutHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Commands: []string{
			"/sk style", "/pjsk sk style",
			"/sk样式", "/sk版本", "/设置sk样式", "/冲榜样式", "/查榜样式", //copylint:ignore 指令触发词
		},
		Path:        "profile/sk-layout",
		ParseUIDArg: common.BoolPtr(false),
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			args := strings.TrimSpace(ctx.GetArgs())
			if args == "" {
				return nil, usererror.Misuse(i18n.M("profile.sk_layout.required"))
			}
			params := newProfileSettingsParams(ctx)
			params.SKLayout = args
			return makeCommandRequestWithParams(ctx, parser.ModuleProfile, accountdata.ProfileModeSetSKLayout, params), nil
		},
	}, func(fs *commandFamilies) *profileFamily { return fs.profile }, (*profileFamily).executeProfile)
}

func (sekaiHandlers) ProfileArrestDifficultyHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Commands: []string{
			"/逮捕难度", "/pjsk逮捕难度", "/pjsk arrest difficulty",
		},
		Path:        "profile/arrest-difficulty",
		ParseUIDArg: common.BoolPtr(false),
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			args := strings.TrimSpace(ctx.GetArgs())
			if args == "" {
				return nil, usererror.Misuse(i18n.M("profile.arrest_difficulty.required"))
			}

			toggles, err := parseProfileDifficultyToggles(args)
			if err != nil {
				return nil, usererror.Misuse(i18n.M("profile.arrest_difficulty.invalid")).WithCause(err)
			}

			params := newProfileSettingsParams(ctx)
			params.DifficultyToggles = toggles
			return makeCommandRequestWithParams(ctx, parser.ModuleProfile, accountdata.ProfileModeSetArrestDiff, params), nil
		},
	}, func(fs *commandFamilies) *profileFamily { return fs.profile }, (*profileFamily).executeProfile)
}

func (sekaiHandlers) ProfileCheckDataHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Commands: []string{
			"/pjsk check data", "/pjsk抓包", "/pjsk抓包状态", "/pjsk抓包数据", "/pjsk抓包查询",
			"/抓包数据", "/抓包状态", "/抓包信息", "/sud", "/检查数据",
		},
		Path: "profile/check-data",
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			p, err := resolveSelfOnlyQueryParams(ctx)
			if err != nil {
				return nil, err
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleCheckData, "suite", p), nil
		},
	}, func(fs *commandFamilies) *profileFamily { return fs.profile }, (*profileFamily).executeCheckData)
}

func (sekaiHandlers) MsdHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Commands: []string{
			"/msd",
			"/pjsk check mysekai data",
			"/pjsk烤森抓包数据", "/pjsk烤森抓包", "/烤森抓包", "/烤森抓包数据", "/检查烤森数据",
		},
		Path: "profile/check-data-mysekai",
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			p, err := resolveSelfOnlyQueryParams(ctx)
			if err != nil {
				return nil, err
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleCheckData, "mysekai", p), nil
		},
	}, func(fs *commandFamilies) *profileFamily { return fs.profile }, (*profileFamily).executeCheckData)
}

func (sekaiHandlers) ProfileVerifyHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Commands: []string{
			"/pjsk verify", "/pjsk验证",
		},
		Path: "profile/verify",
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			selector, err := resolveSettingsSelector(ctx)
			if err != nil {
				return nil, err
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleProfile, accountdata.ProfileModeVerify, newProfileSettingsParams(ctx, selector)), nil
		},
	}, func(fs *commandFamilies) *profileFamily { return fs.profile }, (*profileFamily).executeProfile)
}

func (sekaiHandlers) ProfileVerifyListHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Commands: []string{
			"/pjsk verify list", "/pjsk验证列表", "/pjsk验证状态",
		},
		Path:        "profile/verify/list",
		ParseUIDArg: common.BoolPtr(false),
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			if strings.TrimSpace(ctx.GetArgs()) != "" {
				return nil, usererror.Misuse(i18n.M("common.no_args"))
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleProfile, accountdata.ProfileModeVerifyList, newProfileSettingsParams(ctx)), nil
		},
	}, func(fs *commandFamilies) *profileFamily { return fs.profile }, (*profileFamily).executeProfile)
}

func (f *profileFamily) executeCheckData(rc *RequestContext) (onebot11.Message, error) {
	var p userQueryParams
	mergeParams(rc.Cmd.Params, &p)

	region := regionWithDefault(rc.Cmd.Region)

	var dataType sekaiapi.ToolboxDataType
	var label string
	var uid int64
	var platform string
	var platformUserID string
	var pjskUID string
	var bindingVisible bool
	var resolvedHarukiID int
	var bindingServer string
	var currentBinding *accountdata.ResolvedBinding

	resolveBinding := func(requireSuite, requireMySekai bool) (*accountdata.ResolvedBinding, int, error) {
		hid, binding, err := rc.svc().targets.bindingWithFallback(
			rc.Ctx, p.Platform, p.PlatformUserID, region,
			rc.Cmd.RegionExplicit,
			bindingResolutionOptions{
				RequireSuite:   requireSuite,
				RequireMySekai: requireMySekai,
				Selector:       p.Selector,
			},
		)
		if err != nil {
			return nil, 0, normalizeBindingLookupError(err, i18n.Message{}, rc.tempBindingNotice())
		}
		return binding, hid, nil
	}

	switch rc.Cmd.Mode {
	case "mysekai":
		if !rc.svc().mysekaiGate.isRegionAllowed(rc.Cmd, regionWithDefault(rc.Cmd.Region)) {
			return rc.svc().mysekaiGate.reject(rc)
		}
		if p.Mode != "self" {
			return nil, usererror.Forbidden(i18n.M("common.self_only"))
		}

		binding, hid, err := resolveBinding(false, true)
		if err != nil {
			return nil, err
		}
		if !hasUsableMySekaiData(binding) {
			return nil, mysekaiDataNotFoundError(binding)
		}
		currentBinding = binding
		uid, err = strconv.ParseInt(binding.PJSKUserID, 10, 64)
		if err != nil {
			return nil, usererror.Internal(fmt.Errorf("invalid bound game UID: %w", err))
		}
		platform = p.Platform
		platformUserID = p.PlatformUserID
		dataType = sekaiapi.ToolboxDataTypeMySekai
		label = privateDataMySekai
		pjskUID = binding.PJSKUserID
		bindingVisible = binding.Visibility.UID
		resolvedHarukiID = hid
		bindingServer = binding.Server
	default:
		if p.Mode != "self" {
			return nil, usererror.Forbidden(i18n.M("common.self_only"))
		}
		binding, hid, err := resolveBinding(true, false)
		if err != nil {
			return nil, err
		}
		if !hasUsableSuiteData(binding) {
			return nil, suiteDataNotFoundError(binding)
		}
		currentBinding = binding
		uid, err = strconv.ParseInt(binding.PJSKUserID, 10, 64)
		if err != nil {
			return nil, usererror.Internal(fmt.Errorf("invalid bound game UID: %w", err))
		}
		platform = p.Platform
		platformUserID = p.PlatformUserID
		dataType = sekaiapi.ToolboxDataTypeSuite
		label = privateDataSuite
		pjskUID = binding.PJSKUserID
		bindingVisible = binding.Visibility.UID
		resolvedHarukiID = hid
		bindingServer = binding.Server
	}

	if bindingServer == "" {
		bindingServer = region
	}

	raw, err := f.toolbox.GetUploadTimeContext(rc.Ctx, bindingServer, dataType, uid, platform, platformUserID)
	if err != nil {
		return nil, normalizeToolboxDataFetchError(err, label, currentBinding, rc.tempBindingNotice())
	}

	ts, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	if err != nil {
		return nil, usererror.Wrap(usererror.CodeUnavailable, i18n.M("profile.data_status.invalid_time"), fmt.Errorf("parse upload time: %w", err))
	}

	timeZone := rc.svc().prefs.timeZone(rc.Ctx, resolvedHarukiID)
	uploaded := uploadedLine(time.Unix(ts, 0), timeZone)
	account := i18n.AccountLabel(bindingServer, pjskUID, bindingVisible)
	if label == privateDataMySekai {
		return onebot11.Message{onebot11.Text(i18n.T("profile.data_status.mysekai", i18n.Data{"Account": account, "Uploaded": uploaded}))}, nil
	}
	return onebot11.Message{onebot11.Text(i18n.T("profile.data_status.suite", i18n.Data{"Account": account, "Uploaded": uploaded}))}, nil
}
