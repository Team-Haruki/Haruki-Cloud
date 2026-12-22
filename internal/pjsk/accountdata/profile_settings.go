package accountdata

import (
	"context"
	"errors"
	"fmt"
	"strings"

	pjskdb "haruki-cloud/database/pjsk"
	pjskschema "haruki-cloud/ent/pjsk/schema"
	"haruki-cloud/internal/i18n"
	json "haruki-cloud/internal/jsonutil"
	"haruki-cloud/internal/pjsk/chartstyle"
	"haruki-cloud/internal/pjsk/displaytime"
	renderregion "haruki-cloud/internal/pjsk/region"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/internal/pjsk/sklayout"
	"haruki-cloud/utils/usererror"
)

const (
	ProfileModeHideID        = "profile-hide-id"
	ProfileModeShowID        = "profile-show-id"
	ProfileModeHideSK        = "profile-hide-sk"
	ProfileModeShowSK        = "profile-show-sk"
	ProfileModeHideInfo      = "profile-hide-info"
	ProfileModeShowInfo      = "profile-show-info"
	ProfileModeHideArrest    = "profile-hide-arrest"
	ProfileModeShowArrest    = "profile-show-arrest"
	ProfileModeHideAll       = "profile-hide-all"
	ProfileModeShowAll       = "profile-show-all"
	ProfileModeVisibility    = "profile-visibility"
	ProfileModeHideSuite     = "profile-hide-suite"
	ProfileModeShowSuite     = "profile-show-suite"
	ProfileModeHideMySekai   = "profile-hide-mysekai"
	ProfileModeShowMySekai   = "profile-show-mysekai"
	ProfileModeVerify        = "profile-verify"
	ProfileModeVerifyList    = "profile-verify-list"
	ProfileModeSetTimeZone   = "profile-set-timezone"
	ProfileModeSetArrestDiff = "profile-set-arrest-difficulty"
	ProfileModeSetChartStyle = "profile-set-chart-style"
	ProfileModeSetSKLayout   = "profile-set-sk-layout"
	ProfileModeBGUpload      = "profile-bg-upload"
	ProfileModeBGClear       = "profile-bg-clear"
	ProfileModeBGAdjust      = "profile-bg-adjust"
)

type ProfileDifficultyToggle struct {
	Difficulty sekaiapi.MusicDifficultyType `json:"difficulty"`
	Enabled    bool                         `json:"enabled"`
}

type ProfileSettingsCommandParams struct {
	Platform          string                    `json:"platform"`
	PlatformUserID    string                    `json:"platform_user_id"`
	Server            string                    `json:"server"`
	RegionExplicit    bool                      `json:"region_explicit,omitempty"`
	Selector          string                    `json:"selector,omitempty"`
	TimeZone          string                    `json:"time_zone,omitempty"`
	DifficultyToggles []ProfileDifficultyToggle `json:"difficulty_toggles,omitempty"`
	ChartStyle        string                    `json:"chart_style,omitempty"`
	SKLayout          string                    `json:"sk_layout,omitempty"`
	ImageURL          string                    `json:"image_url,omitempty"`
	Blur              *int                      `json:"blur,omitempty"`
	Alpha             *int                      `json:"alpha,omitempty"`
	Vertical          *bool                     `json:"vertical,omitempty"`
}

func DecodeProfileSettingsParams(raw json.RawMessage) (ProfileSettingsCommandParams, error) {
	var params ProfileSettingsCommandParams
	if len(raw) == 0 {
		return params, fmt.Errorf("bridge: missing profile settings params")
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return params, fmt.Errorf("bridge: unmarshal profile settings params: %w", err)
	}
	params.Platform = strings.TrimSpace(params.Platform)
	params.PlatformUserID = strings.TrimSpace(params.PlatformUserID)
	params.Server = strings.TrimSpace(strings.ToLower(params.Server))
	params.TimeZone = strings.TrimSpace(params.TimeZone)
	params.ChartStyle = strings.TrimSpace(strings.ToLower(params.ChartStyle))
	params.SKLayout = strings.TrimSpace(strings.ToLower(params.SKLayout))
	params.ImageURL = strings.TrimSpace(params.ImageURL)
	for i := range params.DifficultyToggles {
		params.DifficultyToggles[i].Difficulty = normalizeProfileDifficulty(params.DifficultyToggles[i].Difficulty)
	}
	if params.Platform == "" || params.PlatformUserID == "" {
		return params, fmt.Errorf("bridge: missing profile settings identity context")
	}
	normalized := renderregion.Normalize(params.Server)
	if normalized.IsZero() {
		return params, fmt.Errorf("bridge: invalid profile settings server %q", params.Server)
	}
	params.Server = normalized.String()
	return params, nil
}

func ExecuteProfileSettingsCommand(ctx context.Context, service *BindingService, mode string, params ProfileSettingsCommandParams) ([]byte, error) {
	ctx, done := beginAccountWrite(ctx)
	defer done()
	if service == nil || !service.IsReady() {
		return nil, ErrBindingServiceUnavailable
	}
	if profileSettingsModeMutates(mode, params) {
		if err := service.requireWritable(); err != nil {
			return nil, err
		}
	}
	resolveBinding := newProfileBindingResolver(ctx, service, params)
	switch mode {
	case ProfileModeHideID, ProfileModeShowID,
		ProfileModeHideSK, ProfileModeShowSK,
		ProfileModeHideInfo, ProfileModeShowInfo,
		ProfileModeHideArrest, ProfileModeShowArrest,
		ProfileModeHideAll, ProfileModeShowAll,
		ProfileModeHideSuite, ProfileModeShowSuite,
		ProfileModeHideMySekai, ProfileModeShowMySekai,
		ProfileModeVisibility:
		return executeProfileVisibilityMode(ctx, service, mode, params, resolveBinding)
	case ProfileModeVerify:
		return executeProfileVerifyMode(ctx, service, params, resolveBinding)
	case ProfileModeVerifyList:
		return executeProfileVerifyListMode(ctx, service, params)
	case ProfileModeSetTimeZone:
		return executeProfileTimeZoneMode(ctx, service, params)
	case ProfileModeSetArrestDiff:
		return executeProfileArrestDifficultyMode(ctx, service, params)
	case ProfileModeSetChartStyle:
		return executeProfileChartStyleMode(ctx, service, params)
	case ProfileModeSetSKLayout:
		return executeProfileSKLayoutMode(ctx, service, params)
	case ProfileModeBGUpload, ProfileModeBGClear, ProfileModeBGAdjust:
		return executeProfileBackgroundMode(ctx, service, mode, params, resolveBinding)
	default:
		return nil, fmt.Errorf("bridge: unsupported profile settings mode %q", mode)
	}
}

type profileBindingResolver func() (*pjskdb.UserBinding, error)

func newProfileBindingResolver(ctx context.Context, service *BindingService, params ProfileSettingsCommandParams) profileBindingResolver {
	return func() (*pjskdb.UserBinding, error) {
		if params.Selector != "" {
			selectorServer := ""
			if params.RegionExplicit {
				selectorServer = params.Server
			}
			return service.currentBindingEntityBySelector(ctx, params.Platform, params.PlatformUserID, selectorServer, params.Selector)
		}
		if !params.RegionExplicit {
			entity, err := service.currentBindingEntity(ctx, params.Platform, params.PlatformUserID, GlobalDefaultBindingScope)
			if err == nil {
				return entity, nil
			}
		}
		return service.currentBindingEntity(ctx, params.Platform, params.PlatformUserID, params.Server)
	}
}

// visibilityModes maps each per-exposure toggle mode to the exposures it
// changes and whether it shows them. /隐藏全部 and /显示全部 change the four
// exposures the single legacy flag covered; suite and MySekai data keep
// their own toggles because hiding them also blocks the owner's own queries.
var visibilityModes = map[string]struct {
	exposures []Exposure
	shown     bool
}{
	ProfileModeHideID:     {[]Exposure{ExposureUID}, false},
	ProfileModeShowID:     {[]Exposure{ExposureUID}, true},
	ProfileModeHideSK:     {[]Exposure{ExposureSK}, false},
	ProfileModeShowSK:     {[]Exposure{ExposureSK}, true},
	ProfileModeHideInfo:   {[]Exposure{ExposureProfile}, false},
	ProfileModeShowInfo:   {[]Exposure{ExposureProfile}, true},
	ProfileModeHideArrest: {[]Exposure{ExposureArrest}, false},
	ProfileModeShowArrest: {[]Exposure{ExposureArrest}, true},
	ProfileModeHideAll:    {Exposures, false},
	ProfileModeShowAll:    {Exposures, true},
}

func executeProfileVisibilityMode(ctx context.Context, service *BindingService, mode string, params ProfileSettingsCommandParams, resolve profileBindingResolver) ([]byte, error) {
	binding, err := resolve()
	if err != nil {
		return nil, err
	}
	update := service.pjskDB.UserBinding.UpdateOneID(binding.ID)
	if change, ok := visibilityModes[mode]; ok {
		visibility := bindingVisibility(binding)
		for _, exposure := range change.exposures {
			visibility = visibility.With(exposure, change.shown)
		}
		_, err = setBindingVisibility(update, visibility).Save(ctx)
	} else {
		switch mode {
		case ProfileModeHideSuite:
			_, err = update.SetSuiteVisible(false).Save(ctx)
		case ProfileModeShowSuite:
			_, err = update.SetSuiteVisible(true).Save(ctx)
		case ProfileModeHideMySekai:
			_, err = update.SetMysekaiVisible(false).Save(ctx)
		case ProfileModeShowMySekai:
			_, err = update.SetMysekaiVisible(true).Save(ctx)
		}
	}
	if err != nil {
		return nil, err
	}
	item, err := service.bindingListItemByID(ctx, params.Platform, params.PlatformUserID, binding.ID)
	if err != nil {
		return nil, err
	}
	return []byte(profileVisibilityResultText(mode, *item)), nil
}

// profileVisibilityResultText is the reply to a visibility command: what
// changed, then every visibility setting of the account. The status command
// (ProfileModeVisibility) only lists the settings.
func profileVisibilityResultText(mode string, item BindingListItem) string {
	account := bindingAccountLabel(item)
	settings := visibilitySettingsMessage(item)
	if mode == ProfileModeVisibility {
		return i18n.T("account.visibility.status", i18n.Data{"Account": account, "Settings": settings})
	}
	return i18n.T("account.visibility.changed", i18n.Data{"Result": profileVisibilityChange(mode, account), "Settings": settings})
}

func profileVisibilityChange(mode string, account i18n.Message) i18n.Message {
	data := i18n.Data{"Account": account}
	switch mode {
	case ProfileModeHideID:
		return i18n.M("account.visibility.hide_uid", data)
	case ProfileModeShowID:
		return i18n.M("account.visibility.show_uid", data)
	case ProfileModeHideSK:
		return i18n.M("account.visibility.hide_sk", data)
	case ProfileModeShowSK:
		return i18n.M("account.visibility.show_sk", data)
	case ProfileModeHideInfo:
		return i18n.M("account.visibility.hide_profile", data)
	case ProfileModeShowInfo:
		return i18n.M("account.visibility.show_profile", data)
	case ProfileModeHideArrest:
		return i18n.M("account.visibility.hide_arrest", data)
	case ProfileModeShowArrest:
		return i18n.M("account.visibility.show_arrest", data)
	case ProfileModeHideAll:
		return i18n.M("account.visibility.hide_all", data)
	case ProfileModeShowAll:
		return i18n.M("account.visibility.show_all", data)
	case ProfileModeHideSuite:
		return i18n.M("account.visibility.hide_suite", data)
	case ProfileModeShowSuite:
		return i18n.M("account.visibility.show_suite", data)
	case ProfileModeHideMySekai:
		return i18n.M("account.visibility.hide_mysekai", data)
	default:
		return i18n.M("account.visibility.show_mysekai", data)
	}
}

// visibilitySettingsMessage lists every visibility setting of a binding, one
// per line.
func visibilitySettingsMessage(item BindingListItem) i18n.Message {
	state := func(shown bool) i18n.Message {
		if shown {
			return i18n.M("account.visibility.state.shown")
		}
		return i18n.M("account.visibility.state.hidden")
	}
	return i18n.M("account.visibility.settings", i18n.Data{
		"UID":     state(item.Visibility.UID),
		"SK":      state(item.Visibility.SK),
		"Profile": state(item.Visibility.Profile),
		"Arrest":  state(item.Visibility.Arrest),
		"Suite":   state(item.SuiteVisible),
		"MySekai": state(item.MySekaiVisible),
	})
}

func executeProfileVerifyMode(ctx context.Context, service *BindingService, params ProfileSettingsCommandParams, resolve profileBindingResolver) ([]byte, error) {
	if service.fastVerifier == nil {
		return nil, usererror.Misconfigured(errors.New("pjsk: fast verification provider is not configured"))
	}
	entity, err := resolve()
	if err != nil {
		return nil, err
	}
	item, alreadyVerified, err := service.verifyBindingEntity(ctx, params.Platform, params.PlatformUserID, entity)
	if err != nil {
		return nil, err
	}
	if alreadyVerified {
		return []byte(i18n.T("account.verify.already", i18n.Data{"Account": bindingAccountLabel(*item)})), nil
	}
	return []byte(i18n.T("account.verify.done", i18n.Data{"Account": bindingAccountLabel(*item)})), nil
}

func executeProfileVerifyListMode(ctx context.Context, service *BindingService, params ProfileSettingsCommandParams) ([]byte, error) {
	items, err := service.List(ctx, params.Platform, params.PlatformUserID)
	if err != nil {
		return nil, err
	}
	server := ""
	if params.RegionExplicit {
		server = params.Server
		items = filterBindingsByServer(items, server)
	}
	return []byte(formatVerifyListText(items, server)), nil
}

func loadProfileUserSettings(ctx context.Context, service *BindingService, params ProfileSettingsCommandParams) (int, *pjskschema.UserSettings, error) {
	harukiUserID, err := service.identity.ResolveOrCreate(ctx, params.Platform, params.PlatformUserID)
	if err != nil {
		return 0, nil, err
	}
	settings, err := GetUserSettings(ctx, service.pjskDB, harukiUserID)
	if err != nil && !errors.Is(err, ErrUserSettingsNotFound) {
		return 0, nil, usererror.Unavailable(i18n.FeatureAccount, fmt.Errorf("read user settings: %w", err))
	}
	if settings == nil || errors.Is(err, ErrUserSettingsNotFound) {
		settings = newDefaultUserSettings()
	}
	return harukiUserID, settings, nil
}

func executeProfileTimeZoneMode(ctx context.Context, service *BindingService, params ProfileSettingsCommandParams) ([]byte, error) {
	resolved, candidates, err := displaytime.ResolveUserTimeZoneInput(params.TimeZone)
	if err != nil {
		return nil, err
	}
	if len(candidates) > 0 {
		return []byte(formatTimeZoneCandidatesText(candidates)), nil
	}
	userID, settings, err := loadProfileUserSettings(ctx, service, params)
	if err != nil {
		return nil, err
	}
	settings.TimeZone = resolved
	if err := UpsertUserSettings(ctx, service.pjskDB, userID, settings); err != nil {
		return nil, usererror.Wrap(usererror.CodeUnavailable, i18n.M("profile.settings.save_failed"), fmt.Errorf("save time zone: %w", err))
	}
	return []byte(i18n.T("account.settings.timezone_set", i18n.Data{"TimeZone": resolved})), nil
}

func executeProfileArrestDifficultyMode(ctx context.Context, service *BindingService, params ProfileSettingsCommandParams) ([]byte, error) {
	if len(params.DifficultyToggles) == 0 {
		return nil, usererror.Misuse(i18n.M("profile.arrest_difficulty.required"))
	}
	userID, settings, err := loadProfileUserSettings(ctx, service, params)
	if err != nil {
		return nil, err
	}
	enabled, err := applyProfileDifficultyToggles(EnabledDifficulties(settings), params.DifficultyToggles)
	if err != nil {
		return nil, err
	}
	settings.PJSKEnabledDifficulties = difficultiesToStored(enabled)
	if err := UpsertUserSettings(ctx, service.pjskDB, userID, settings); err != nil {
		return nil, usererror.Wrap(usererror.CodeUnavailable, i18n.M("profile.settings.save_failed"), fmt.Errorf("save arrest difficulties: %w", err))
	}
	return []byte(formatProfileDifficultySummary(enabled)), nil
}

func executeProfileChartStyleMode(ctx context.Context, service *BindingService, params ProfileSettingsCommandParams) ([]byte, error) {
	style := chartstyle.Normalize(params.ChartStyle)
	if style == "" {
		return nil, usererror.Invalid(i18n.M("profile.chart_style.invalid"))
	}
	userID, settings, err := loadProfileUserSettings(ctx, service, params)
	if err != nil {
		return nil, err
	}
	settings.ChartStyle = style
	if err := UpsertUserSettings(ctx, service.pjskDB, userID, settings); err != nil {
		return nil, usererror.Wrap(usererror.CodeUnavailable, i18n.M("profile.settings.save_failed"), fmt.Errorf("save chart style: %w", err))
	}
	return []byte(i18n.T("account.settings.chart_style_set", i18n.Data{"Style": style})), nil
}

func executeProfileSKLayoutMode(ctx context.Context, service *BindingService, params ProfileSettingsCommandParams) ([]byte, error) {
	layout := sklayout.Normalize(params.SKLayout)
	if layout == "" {
		return nil, usererror.Invalid(i18n.M("profile.sk_layout.invalid"))
	}
	userID, settings, err := loadProfileUserSettings(ctx, service, params)
	if err != nil {
		return nil, err
	}
	settings.SKLayout = layout
	if err := UpsertUserSettings(ctx, service.pjskDB, userID, settings); err != nil {
		return nil, usererror.Wrap(usererror.CodeUnavailable, i18n.M("profile.settings.save_failed"), fmt.Errorf("save sk layout: %w", err))
	}
	return []byte(i18n.T("account.settings.sk_layout_set", i18n.Data{"Layout": skLayoutName(layout)})), nil
}

// skLayoutName is the word the reply uses for a layout: the one the user types.
func skLayoutName(layout string) string {
	if layout == sklayout.Rich {
		return i18n.T("profile.sk_layout.name.rich")
	}
	return i18n.T("profile.sk_layout.name.classic")
}

func executeProfileBackgroundMode(ctx context.Context, service *BindingService, mode string, params ProfileSettingsCommandParams, resolve profileBindingResolver) ([]byte, error) {
	binding, err := resolve()
	if err != nil {
		return nil, err
	}
	switch mode {
	case ProfileModeBGUpload:
		item, err := service.setBindingProfileBG(ctx, params.Platform, params.PlatformUserID, binding, params.ImageURL)
		if err != nil {
			return nil, err
		}
		return []byte(i18n.T("account.bg.uploaded", i18n.Data{"Region": i18n.RegionLabel(item.Server)})), nil
	case ProfileModeBGClear:
		item, err := service.clearBindingProfileBG(ctx, params.Platform, params.PlatformUserID, binding)
		if err != nil {
			return nil, err
		}
		return []byte(i18n.T("account.bg.cleared", i18n.Data{"Region": i18n.RegionLabel(item.Server)})), nil
	case ProfileModeBGAdjust:
		if params.Blur == nil && params.Alpha == nil && params.Vertical == nil {
			item, err := service.bindingListItemByID(ctx, params.Platform, params.PlatformUserID, binding.ID)
			if err != nil {
				return nil, err
			}
			return []byte(formatProfileBGSettingsText(*item)), nil
		}
		item, err := service.adjustBindingProfileBG(ctx, params.Platform, params.PlatformUserID, binding, params.Blur, params.Alpha, params.Vertical)
		if err != nil {
			return nil, err
		}
		return []byte(i18n.T("account.bg.adjusted", i18n.Data{"Region": i18n.RegionLabel(item.Server)})), nil
	default:
		return nil, fmt.Errorf("bridge: unsupported profile background mode %q", mode)
	}
}

func profileSettingsModeMutates(mode string, params ProfileSettingsCommandParams) bool {
	switch mode {
	case ProfileModeHideID,
		ProfileModeShowID,
		ProfileModeHideSK,
		ProfileModeShowSK,
		ProfileModeHideInfo,
		ProfileModeShowInfo,
		ProfileModeHideArrest,
		ProfileModeShowArrest,
		ProfileModeHideAll,
		ProfileModeShowAll,
		ProfileModeHideSuite,
		ProfileModeShowSuite,
		ProfileModeHideMySekai,
		ProfileModeShowMySekai,
		ProfileModeSetTimeZone,
		ProfileModeSetArrestDiff,
		ProfileModeSetChartStyle,
		ProfileModeSetSKLayout,
		ProfileModeBGUpload,
		ProfileModeBGClear:
		return true
	case ProfileModeBGAdjust:
		return params.Blur != nil || params.Alpha != nil || params.Vertical != nil
	default:
		return false
	}
}

func formatVerifyListText(items []BindingListItem, server string) string {
	if len(items) == 0 {
		if server != "" {
			return i18n.T("binding.none_in_region", i18n.Data{"Region": i18n.RegionLabel(server)})
		}
		return i18n.T("binding.none")
	}

	lines := make([]string, 0, len(items)+1)
	if server != "" {
		lines = append(lines, i18n.T("account.verify_list.header_region", i18n.Data{"Region": i18n.RegionLabel(server)}))
	} else {
		lines = append(lines, i18n.T("account.verify_list.header"))
	}
	for i, item := range items {
		lines = append(lines, formatVerifyListItem(item, i+1, server != ""))
	}
	return strings.Join(lines, "\n")
}

func formatVerifyListItem(item BindingListItem, globalIndex int, useServerIndex bool) string {
	status := i18n.M("account.verify_list.unverified")
	if item.Verified {
		status = i18n.M("account.verify_list.verified")
	}
	displayIndex := globalIndex
	if useServerIndex {
		displayIndex = item.Index
	}
	if marks := bindingDefaultMarks(item); marks != "" {
		return i18n.T("account.verify_list.item_marked", i18n.Data{"Index": displayIndex, "Account": bindingAccountLabel(item), "Status": status, "Marks": marks})
	}
	return i18n.T("account.verify_list.item", i18n.Data{"Index": displayIndex, "Account": bindingAccountLabel(item), "Status": status})
}

func formatProfileBGSettingsText(item BindingListItem) string {
	region := i18n.RegionLabel(item.Server)
	if item.Bg == nil || item.Bg.ImgPath == nil || strings.TrimSpace(*item.Bg.ImgPath) == "" {
		return i18n.T("account.bg.none", i18n.Data{"Region": region})
	}
	orientation := i18n.M("account.bg.horizontal")
	if item.Bg.Vertical {
		orientation = i18n.M("account.bg.vertical")
	}
	return i18n.T("account.bg.settings", i18n.Data{
		"Region":      region,
		"Account":     bindingAccountLabel(item),
		"Orientation": orientation,
		"Blur":        item.Bg.Blur,
		"Alpha":       item.Bg.Alpha,
	})
}

func formatTimeZoneCandidatesText(candidates []string) string {
	const maxCandidates = 20

	limit := min(len(candidates), maxCandidates)
	listed := append([]string(nil), candidates[:limit]...)
	if len(candidates) > limit {
		listed = append(listed, i18n.T("account.settings.timezone_more", i18n.Data{"Count": len(candidates) - limit}))
	}
	return i18n.T("account.settings.timezone_candidates", i18n.Data{
		"Candidates": strings.Join(listed, "\n"),
	})
}

func normalizeProfileDifficulty(value sekaiapi.MusicDifficultyType) sekaiapi.MusicDifficultyType {
	switch strings.ToLower(strings.TrimSpace(string(value))) {
	case string(sekaiapi.MusicDifficultyEasy):
		return sekaiapi.MusicDifficultyEasy
	case string(sekaiapi.MusicDifficultyNormal):
		return sekaiapi.MusicDifficultyNormal
	case string(sekaiapi.MusicDifficultyHard):
		return sekaiapi.MusicDifficultyHard
	case string(sekaiapi.MusicDifficultyExpert):
		return sekaiapi.MusicDifficultyExpert
	case string(sekaiapi.MusicDifficultyMaster):
		return sekaiapi.MusicDifficultyMaster
	case string(sekaiapi.MusicDifficultyAppend):
		return sekaiapi.MusicDifficultyAppend
	default:
		return ""
	}
}

func applyProfileDifficultyToggles(current []sekaiapi.MusicDifficultyType, toggles []ProfileDifficultyToggle) ([]sekaiapi.MusicDifficultyType, error) {
	enabled := make(map[sekaiapi.MusicDifficultyType]bool, len(sekaiapi.AllMusicDifficulties))
	for _, diff := range current {
		normalized := normalizeProfileDifficulty(diff)
		if normalized != "" {
			enabled[normalized] = true
		}
	}
	for _, toggle := range toggles {
		diff := normalizeProfileDifficulty(toggle.Difficulty)
		if diff == "" {
			return nil, usererror.BadParam(string(toggle.Difficulty), i18n.M("profile.arrest_difficulty.unknown"))
		}
		enabled[diff] = toggle.Enabled
	}

	result := make([]sekaiapi.MusicDifficultyType, 0, len(sekaiapi.AllMusicDifficulties))
	for _, diff := range sekaiapi.AllMusicDifficulties {
		if enabled[diff] {
			result = append(result, diff)
		}
	}
	return result, nil
}

// formatProfileDifficultySummary is the reply after changing the arrest
// difficulties: the enabled and the disabled ones, in game order.
func formatProfileDifficultySummary(enabled []sekaiapi.MusicDifficultyType) string {
	enabledSet := make(map[sekaiapi.MusicDifficultyType]bool, len(enabled))
	for _, diff := range enabled {
		normalized := normalizeProfileDifficulty(diff)
		if normalized != "" {
			enabledSet[normalized] = true
		}
	}

	var on, off []string
	for _, diff := range sekaiapi.AllMusicDifficulties {
		label := i18n.DifficultyLabel(string(diff)).String()
		if enabledSet[diff] {
			on = append(on, label)
		} else {
			off = append(off, label)
		}
	}
	return i18n.T("account.settings.arrest_difficulty_set", i18n.Data{
		"Enabled":  difficultyListOrNone(on),
		"Disabled": difficultyListOrNone(off),
	})
}

func difficultyListOrNone(labels []string) string {
	if len(labels) == 0 {
		return i18n.T("account.settings.none")
	}
	return strings.Join(labels, "、")
}

func newDefaultUserSettings() *pjskschema.UserSettings {
	return &pjskschema.UserSettings{
		PJSKEnabledDifficulties: []pjskschema.MusicDifficulty{
			pjskschema.MusicDifficultyExpert,
			pjskschema.MusicDifficultyMaster,
		},
	}
}
