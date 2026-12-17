package handler

import (
	"errors"
	"strings"

	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/parser"
	rendermysekai "haruki-cloud/internal/pjsk/render/mysekai"
	"haruki-cloud/utils/usererror"
)

// The standalone info panel: the profile card that tops other renders, on its
// own as a transparent PNG, built from the data source the user picks.
const (
	profileModeInfoPanel       = "profile-info-panel"
	mySekaiInfoPanelCommand    = "mysekai-info-panel"
	mySekaiInfoPanelAllCommand = "mysekai-info-panel-all"
)

func (sekaiHandlers) ProfileInfoPanelHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "profile/info-panel",
		Commands: []string{
			"/信息面板", "/pjsk info panel", "/info-panel",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			self, err := resolveSelfOnlyQueryParams(ctx)
			if err != nil {
				return nil, err
			}
			mode, module, err := parseInfoPanelSource(ctx.GetArgs(), ctx.originalTriggerCmd)
			if err != nil {
				return nil, err
			}
			params := userQueryParams{
				Mode:           self.Mode,
				Platform:       self.Platform,
				PlatformUserID: self.PlatformUserID,
				Selector:       self.Selector,
			}
			return makeCommandRequestWithParams(ctx, module, mode, params), nil
		},
	}, func(fs *commandFamilies) *mysekaiFamily { return fs.mysekai }, (*mysekaiFamily).executeInfoPanel)
}

// parseInfoPanelSource maps the one argument to its mode; MySekai (and the
// combined "all") runs as a MySekai command so the MySekai module switch and
// region gate apply to it, exactly as for the other mixed Suite+MySekai renders.
func parseInfoPanelSource(args, trigger string) (string, parser.TargetModule, error) {
	switch strings.ToLower(strings.TrimSpace(args)) {
	case "su", "suite":
		return profileModeInfoPanel, parser.ModuleProfile, nil
	case "ms", "mysekai":
		return mySekaiInfoPanelCommand, parser.ModuleMysekai, nil
	case "all":
		return mySekaiInfoPanelAllCommand, parser.ModuleMysekai, nil
	default:
		return "", parser.ModuleProfile, usererror.Unrecognized()
	}
}

func (f *mysekaiFamily) executeInfoPanel(rc *RequestContext) (onebot11.Message, error) {
	if rc == nil || rc.Cmd == nil {
		return nil, unsupportedModeError("profile", "")
	}
	switch rc.Cmd.Mode {
	case profileModeInfoPanel:
		return f.executeSuiteInfoPanel(rc)
	case mySekaiInfoPanelCommand, mySekaiInfoPanelAllCommand:
		return f.executeMysekai(rc)
	default:
		return nil, unsupportedModeError("profile", rc.Cmd.Mode)
	}
}

// executeSuiteInfoPanel renders the card suite-backed commands show: the public
// profile (censored name, current leader) with the Suite source and frame.
func (f *mysekaiFamily) executeSuiteInfoPanel(rc *RequestContext) (onebot11.Message, error) {
	if f.drawing == nil {
		return nil, usererror.Misconfigured(errors.New("drawing service unavailable"))
	}
	rc.warmSuiteAndPublicProfile(false)
	binding, snap, err := rc.requireVisibleSuiteSnapshot()
	if err != nil {
		return nil, err
	}
	if snap == nil {
		return nil, suiteDataNotFoundError(binding)
	}
	_, card := resolveCommandDisplayProfiles(rc, snap)
	if card == nil {
		return nil, suiteDataNotFoundError(binding)
	}
	data, err := f.drawing.WithContext(rc.Ctx).GenerateInfoPanelImage(card)
	if err != nil {
		return nil, err
	}
	return rc.RenderedImageMessage(data)
}

func executeMysekaiInfoPanel(rc *RequestContext, renderCtx mySekaiRenderContext) (onebot11.Message, error) {
	data, err := renderCtx.Controller.RenderInfoPanelImage(rendermysekai.InfoPanelQuery{
		Region:  renderCtx.Region,
		Profile: renderCtx.Profile,
	})
	return mysekaiRenderedImageResult(rc, data, err)
}

// executeMysekaiInfoPanelAll renders the combined panel the mixed MySekai
// renders (shop, talk list) carry: Suite and MySekai sources with MySekai Lv.
// The MySekai gates (module switch, CN gate, MySekai data) already ran in
// executeMysekai; the Suite half still needs Suite visibility, with the same
// reply /信息面板 su gives.
func executeMysekaiInfoPanelAll(rc *RequestContext, renderCtx mySekaiRenderContext) (onebot11.Message, error) {
	if binding, _ := rc.GetBinding(); binding != nil && !hasUsableSuiteData(binding) {
		return nil, suiteDataNotFoundError(binding)
	}
	data, err := renderCtx.Controller.RenderInfoPanelImage(rendermysekai.InfoPanelQuery{
		Region:       renderCtx.Region,
		Profile:      renderCtx.Profile,
		IncludeSuite: true,
	})
	return mysekaiRenderedImageResult(rc, data, err)
}
