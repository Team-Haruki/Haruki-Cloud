package handler

import (
	"strings"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/accountdata"
	"haruki-cloud/internal/pjsk/parser"
	"haruki-cloud/internal/pjsk/render/common"
	"haruki-cloud/utils/usererror"
)

var (
	profileHorizontalKeywords = []string{"横屏", "横向", "横版"}       //copylint:ignore 解析关键字
	profileVerticalKeywords   = []string{"竖屏", "竖向", "竖版", "纵向"} //copylint:ignore 解析关键字
)

func extractProfileVerticalArg(args string) (*bool, string) {
	remaining := strings.TrimSpace(args)
	for _, keyword := range profileHorizontalKeywords {
		if strings.Contains(remaining, keyword) {
			return commandBoolPtr(false), strings.TrimSpace(strings.Replace(remaining, keyword, "", 1))
		}
	}
	for _, keyword := range profileVerticalKeywords {
		if strings.Contains(remaining, keyword) {
			return commandBoolPtr(true), strings.TrimSpace(strings.Replace(remaining, keyword, "", 1))
		}
	}
	return nil, remaining
}

func extractFirstImageURL(ctx HarrukiSekaiHandlerContext) string {
	for _, segment := range ctx.GetMessage() {
		if segment.Type != "image" {
			continue
		}
		imgData, ok := segment.Data.(onebot11.ImageData)
		if !ok {
			continue
		}

		if imageURL := strings.TrimSpace(imgData.Url); imageURL != "" {
			return imageURL
		}
		if fileURL := strings.TrimSpace(imgData.File); strings.HasPrefix(strings.ToLower(fileURL), "http://") || strings.HasPrefix(strings.ToLower(fileURL), "https://") {
			return fileURL
		}
	}
	return ""
}

func parseProfileBGAdjustArgs(args string) (accountdata.ProfileSettingsCommandParams, error) {
	params := accountdata.ProfileSettingsCommandParams{}
	args = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(args, "度", ""), "%", "")) //copylint:ignore 解析关键字
	if args == "" {
		return params, nil
	}
	params.Vertical, args = extractProfileVerticalArg(args)
	tokens := strings.Fields(args)
	for i := 0; i < len(tokens); i++ {
		kind, raw, consumed, err := parseProfileBGToken(tokens, i)
		if err != nil {
			return params, err
		}
		value, err := parseProfileBGInt(raw, 0, profileBGValueLimit(kind))
		if err != nil {
			return params, err
		}
		if kind == "blur" {
			params.Blur = &value
		} else {
			params.Alpha = &value
		}
		i += consumed
	}
	return params, nil
}

func parseProfileBGToken(tokens []string, index int) (string, string, int, error) {
	token := strings.TrimSpace(tokens[index])
	switch strings.ToLower(token) {
	case "模糊", "blur", "透明", "alpha": //copylint:ignore 解析关键字
		if index+1 >= len(tokens) {
			return "", "", 0, usererror.Misuse(i18n.M("profile.bg.adjust_usage"))
		}
		return profileBGTokenKind(token), tokens[index+1], 1, nil
	default:
		if strings.HasPrefix(token, "模糊") { //copylint:ignore 解析关键字
			return "blur", strings.TrimPrefix(token, "模糊"), 0, nil //copylint:ignore 解析关键字
		}
		if strings.HasPrefix(token, "透明") { //copylint:ignore 解析关键字
			return "alpha", strings.TrimPrefix(token, "透明"), 0, nil //copylint:ignore 解析关键字
		}
		return "", "", 0, usererror.BadParam(token, i18n.M("profile.bg.param_unknown"))
	}
}

func profileBGTokenKind(token string) string {
	if strings.EqualFold(token, "blur") || token == "模糊" { //copylint:ignore 解析关键字
		return "blur"
	}
	return "alpha"
}

func profileBGValueLimit(kind string) int {
	if kind == "blur" {
		return 10
	}
	return 100
}

func parseProfileBGInt(raw string, minValue, maxValue int) (int, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return 0, usererror.BadParam(value, i18n.M("common.param.integer"))
	}
	n := 0
	for _, ch := range value {
		if ch < '0' || ch > '9' {
			return 0, usererror.BadParam(value, i18n.M("common.param.integer"))
		}
		n = n*10 + int(ch-'0')
	}
	if n < minValue || n > maxValue {
		return 0, usererror.OutOfRange(i18n.M("common.param_name.value"), minValue, maxValue)
	}
	return n, nil
}

func resolveProfileBGSelector(ctx HarrukiSekaiHandlerContext) (string, error) {
	uidArg := strings.TrimSpace(ctx.UIDArg())
	if uidArg == "" {
		return "", nil
	}
	if isBindingSelector(uidArg) {
		return uidArg, nil
	}
	return "", usererror.Forbidden(i18n.M("profile.settings.self_only"))
}

func (sekaiHandlers) ProfileUploadBGHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Commands: []string{
			"/pjsk upload profile bg", "/pjsk upload profile background",
			"/上传个人信息背景", "/上传个人信息图片", "/上传个人背景", "/上传个人信息", "/上传背景",
		},
		Path:        "profile/bg/upload",
		ParseUIDArg: common.BoolPtr(true),
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			imageURL := extractFirstImageURL(ctx)
			if imageURL == "" {
				return nil, usererror.Misuse(i18n.M("profile.bg.image_required"))
			}
			selector, err := resolveSettingsSelector(ctx)
			if err != nil {
				return nil, err
			}
			params := newProfileSettingsParams(ctx, selector)
			params.ImageURL = imageURL
			return makeCommandRequestWithParams(ctx, parser.ModuleProfile, accountdata.ProfileModeBGUpload, params), nil
		},
	}, func(fs *commandFamilies) *profileFamily { return fs.profile }, (*profileFamily).executeProfile)
}

func (sekaiHandlers) ProfileClearBGHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Commands: []string{
			"/pjsk clear profile bg", "/pjsk clear profile background",
			"/清空个人信息背景", "/清除个人信息背景", "/清空个人信息图片", "/清除个人信息图片", "/清除背景",
		},
		Path:        "profile/bg/clear",
		ParseUIDArg: common.BoolPtr(true),
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			selector, err := resolveSettingsSelector(ctx)
			if err != nil {
				return nil, err
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleProfile, accountdata.ProfileModeBGClear, newProfileSettingsParams(ctx, selector)), nil
		},
	}, func(fs *commandFamilies) *profileFamily { return fs.profile }, (*profileFamily).executeProfile)
}

func (sekaiHandlers) ProfileAdjustBGHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Commands: []string{
			"/pjsk adjust profile", "/pjsk adjust profile bg", "/pjsk adjust profile background",
			"/调整个人信息背景", "/调整个人信息", "/设置个人信息", "/设置个人信息背景", "/调整背景",
		},
		Path:        "profile/bg/adjust",
		ParseUIDArg: common.BoolPtr(true),
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			selector, err := resolveProfileBGSelector(ctx)
			if err != nil {
				return nil, err
			}
			params := newProfileSettingsParams(ctx, selector)
			adjustParams, err := parseProfileBGAdjustArgs(ctx.GetArgs())
			if err != nil {
				return nil, err
			}
			params.Blur = adjustParams.Blur
			params.Alpha = adjustParams.Alpha
			params.Vertical = adjustParams.Vertical
			return makeCommandRequestWithParams(ctx, parser.ModuleProfile, accountdata.ProfileModeBGAdjust, params), nil
		},
	}, func(fs *commandFamilies) *profileFamily { return fs.profile }, (*profileFamily).executeProfile)
}
