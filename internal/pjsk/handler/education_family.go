package handler

import (
	"context"
	"errors"
	"strings"
	"time"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/displaytime"
	"haruki-cloud/internal/pjsk/drawing"
	"haruki-cloud/internal/pjsk/filteralias"
	"haruki-cloud/internal/pjsk/parser"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/cachefill"
	"haruki-cloud/internal/pjsk/render/education"
	"haruki-cloud/internal/pjsk/render/snapshot"
	"haruki-cloud/utils/usererror"
)

func (sekaiHandlers) ChallengeInfoHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "education/challenge",
		Commands: []string{
			"/pjsk challenge info", "/pjsk_challenge_info",
			"/挑战信息", "/挑战详情", "/挑战进度", "/挑战一览", "/每日挑战",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			params, err := newSelfQueryParamsMap(ctx)
			if err != nil {
				return nil, err
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleEducation, "education-challenge", params), nil
		},
	}, func(fs *commandFamilies) *educationFamily { return fs.education }, (*educationFamily).executeEducation)
}

func (sekaiHandlers) PowerBonusInfoHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "education/power",
		Commands: []string{
			"/pjsk power bonus info", "/pjsk_power_bonus_info",
			"/加成信息", "/加成详情", "/加成进度", "/加成一览", "/角色加成",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			params, err := newSelfQueryParamsMap(ctx)
			if err != nil {
				return nil, err
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleEducation, "education-power", params), nil
		},
	}, func(fs *commandFamilies) *educationFamily { return fs.education }, (*educationFamily).executeEducation)
}

func (sekaiHandlers) AreaItemHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "education/area",
		Commands: []string{
			"/pjsk area item", "/area item",
			"/区域道具", "/区域道具升级", "/区域道具升级材料",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			query, err := buildEducationAreaQuery(ctx.GetArgs(), ctx.originalTriggerCmd)
			if err != nil {
				return nil, err
			}
			params, err := educationAreaParams(ctx, query)
			if err != nil {
				return nil, err
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleEducation, educationAreaCommand, params), nil
		},
	}, func(fs *commandFamilies) *educationFamily { return fs.education }, (*educationFamily).executeEducation)
}

func educationAreaParams(ctx HarrukiSekaiHandlerContext, query education.AreaItemQuery) (map[string]any, error) {
	params, err := newSelfQueryParamsMap(ctx)
	if err != nil {
		return nil, err
	}
	if query.ShowFull {
		params["show_full"] = true
	}
	if query.Unit != "" {
		params["unit"] = query.Unit
	}
	if query.Cid > 0 {
		params["cid"] = query.Cid
	}
	if query.CharacterQuery != "" {
		params["character_query"] = query.CharacterQuery
	}
	if query.Attr != "" {
		params["attr"] = query.Attr
	}
	if query.Tree {
		params["tree"] = true
	}
	if query.Flower {
		params["flower"] = true
	}
	if query.AllCharacter {
		params["all_character"] = true
	}
	return params, nil
}

func (sekaiHandlers) BondsHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "education/bonds",
		Commands: []string{
			"/pjsk bonds", "/pjsk bond",
			"/羁绊", "/羁绊等级", "/角色羁绊", "/羁绊信息",
			"/牵绊等级", "/牵绊", "/角色牵绊", "/牵绊信息",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			params, err := newSelfQueryParamsMap(ctx)
			if err != nil {
				return nil, err
			}
			if query := strings.TrimSpace(ctx.GetArgs()); query != "" {
				params["character_query"] = query
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleEducation, "education-bonds", params), nil
		},
	}, func(fs *commandFamilies) *educationFamily { return fs.education }, (*educationFamily).executeEducation)
}

func (sekaiHandlers) LeaderCountHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "education/leader",
		Commands: []string{
			"/队长统计", "/领队统计", "/角色领队", "/pjsk leader count",
			"/队长次数", "/角色次数", "/队长游玩次数", "/角色游玩次数",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			params, err := newSelfQueryParamsMap(ctx)
			if err != nil {
				return nil, err
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleEducation, "education-leader", params), nil
		},
	}, func(fs *commandFamilies) *educationFamily { return fs.education }, (*educationFamily).executeEducation)
}

func educationCharacterMissionUsageError(triggerCmd string) error {
	return usererror.Misuse(i18n.M("education.character_mission.usage"))
}

func (sekaiHandlers) CharacterMissionHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "education/character-mission",
		Commands: []string{
			"/cr任务", "/角色等级任务",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			args := strings.TrimSpace(ctx.GetArgs())
			if args == "" {
				return nil, educationCharacterMissionUsageError(ctx.originalTriggerCmd)
			}

			params, err := newSelfQueryParamsMap(ctx)
			if err != nil {
				return nil, err
			}

			all, remaining := education.ExtractCharacterMissionAllFlag(args)
			query, rest := splitFirstArg(strings.TrimSpace(remaining))
			if strings.TrimSpace(query) == "" {
				return nil, educationCharacterMissionUsageError(ctx.originalTriggerCmd)
			}

			params["character_query"] = query

			if all {
				missionType, unresolved := education.ExtractCharacterMissionType(rest)
				if strings.TrimSpace(missionType) == "" || strings.TrimSpace(unresolved) != "" {
					return nil, educationCharacterMissionUsageError(ctx.originalTriggerCmd)
				}
				params["show_all"] = true
				params["mission_type"] = missionType
			} else if strings.TrimSpace(rest) != "" {
				return nil, educationCharacterMissionUsageError(ctx.originalTriggerCmd)
			}

			return makeCommandRequestWithParams(ctx, parser.ModuleEducation, "education-character-mission", params), nil
		},
	}, func(fs *commandFamilies) *educationFamily { return fs.education }, (*educationFamily).executeEducation)
}

func splitFirstArg(args string) (string, string) {
	fields := strings.Fields(strings.TrimSpace(args))
	if len(fields) == 0 {
		return "", ""
	}
	if len(fields) == 1 {
		return fields[0], ""
	}
	return fields[0], strings.TrimSpace(strings.Join(fields[1:], " "))
}

var educationAreaUnitAliases = filteralias.UnitMap()

func buildEducationAreaQuery(args string, triggerCmd string) (education.AreaItemQuery, error) {
	args = strings.TrimSpace(args)
	full, args := extractEducationAreaFullFlag(args)
	if args == "" {
		if full {
			return education.AreaItemQuery{}, educationAreaFullUsageError(triggerCmd)
		}
		return education.AreaItemQuery{}, educationAreaUsageError(triggerCmd)
	}

	allCharacter, args := extractEducationAreaFlag(args, educationAreaAllCharacterAliases...)
	plant, args := extractEducationAreaFlag(args, "花树", "树花", "植物") //copylint:ignore 解析关键字
	tree, args := extractEducationAreaFlag(args, "树", "tree")       //copylint:ignore 解析关键字
	flower, args := extractEducationAreaFlag(args, "花", "flower")   //copylint:ignore 解析关键字
	unit, args := extractEducationAreaUnit(args)
	attr, args := extractEducationAreaAttr(args)
	cid, characterQuery, args := extractEducationAreaCharacter(args)

	if args != "" {
		return education.AreaItemQuery{}, educationAreaUsageError(triggerCmd)
	}

	return education.AreaItemQuery{
		ShowFull:       full,
		Unit:           unit,
		Cid:            cid,
		CharacterQuery: characterQuery,
		Attr:           attr,
		Tree:           tree || plant,
		Flower:         flower || plant,
		AllCharacter:   allCharacter,
	}, nil
}

// educationAreaAllCharacterAliases select the every-character area item
// (JP 7.0.0 想いの大樹).
//
//copylint:ignore-block 解析关键字
var educationAreaAllCharacterAliases = []string{"大树", "大樹", "想いの大樹", "想いの大树", "思念之树", "全角色", "全员"}

// normalizeEducationAreaError turns a filter for an area item the region
// does not have yet, or whose upgrades are not on sale yet, into a
// user-facing reply.
func normalizeEducationAreaError(ctx context.Context, err error) error {
	if errors.Is(err, education.ErrAreaItemNotInRegion) {
		return usererror.New(usererror.CodeNotFound, i18n.M("education.area.big_tree_unavailable"))
	}
	if notReleased, ok := errors.AsType[*education.AreaItemNotReleasedError](err); ok {
		if notReleased.OpensAtMs <= 0 {
			return usererror.New(usererror.CodeNotFound, i18n.M("education.area.not_on_sale"))
		}
		opensAt := i18n.FormatUserTime(time.UnixMilli(notReleased.OpensAtMs), displaytime.RequestLocation(ctx))
		return usererror.New(usererror.CodeNotFound, i18n.M("education.area.opens_at", i18n.Data{"OpensAt": opensAt}))
	}
	return err
}

func educationAreaUsageError(triggerCmd string) error {
	return usererror.Misuse(i18n.M("education.area.usage"))
}

func educationAreaFullUsageError(triggerCmd string) error {
	return usererror.Misuse(i18n.M("education.area.full_usage"))
}

func extractEducationAreaFullFlag(args string) (bool, string) {
	fields := strings.Fields(args)
	if len(fields) == 0 {
		return false, strings.TrimSpace(args)
	}

	full := false
	remaining := make([]string, 0, len(fields))
	for _, field := range fields {
		switch strings.ToLower(strings.TrimSpace(field)) {
		case "full", "全部": //copylint:ignore 解析关键字
			full = true
		default:
			remaining = append(remaining, field)
		}
	}
	return full, strings.TrimSpace(strings.Join(remaining, " "))
}

func extractEducationAreaCharacter(args string) (int, string, string) {
	args = strings.TrimSpace(args)
	if args == "" {
		return 0, "", ""
	}
	return 0, args, ""
}

func extractEducationAreaFlag(args string, aliases ...string) (bool, string) {
	fields := strings.Fields(args)
	if len(fields) == 0 {
		return false, strings.TrimSpace(args)
	}

	aliasSet := make(map[string]struct{}, len(aliases))
	for _, alias := range aliases {
		aliasSet[strings.ToLower(strings.TrimSpace(alias))] = struct{}{}
	}

	found := false
	remaining := make([]string, 0, len(fields))
	for _, field := range fields {
		if _, ok := aliasSet[strings.ToLower(strings.TrimSpace(field))]; ok {
			found = true
			continue
		}
		remaining = append(remaining, field)
	}
	return found, strings.TrimSpace(strings.Join(remaining, " "))
}

func extractEducationAreaUnit(args string) (string, string) {
	fields := strings.Fields(args)
	if len(fields) == 0 {
		return "", strings.TrimSpace(args)
	}

	remaining := make([]string, 0, len(fields))
	unit := ""
	for _, field := range fields {
		lower := strings.ToLower(strings.TrimSpace(field))
		if resolved, ok := educationAreaUnitAliases[lower]; ok && unit == "" {
			unit = resolved
			continue
		}
		remaining = append(remaining, field)
	}
	return unit, strings.TrimSpace(strings.Join(remaining, " "))
}

func extractEducationAreaAttr(args string) (string, string) {
	ext := parser.NewExtractor(nil)
	res := ext.ExtractAttribute(args)
	if !res.Found {
		return "", strings.TrimSpace(args)
	}
	return res.Value, strings.TrimSpace(res.Remaining)
}

// educationDeps are the dependencies of the education family.
type educationDeps struct {
	// edu renders the education (challenge, bonds, leader, mission, power,
	// area item) images; nil when the Sekai client is not configured.
	edu *education.Controller
}

// educationFamily executes the education commands.
type educationFamily struct {
	edu *education.Controller
}

func newEducationFamily(deps educationDeps) *educationFamily {
	return &educationFamily{edu: deps.edu}
}

func (f *educationFamily) executeEducation(rc *RequestContext) (message onebot11.Message, err error) {
	if f.edu == nil {
		return nil, unsupportedModeError("education", rc.Cmd.Mode)
	}
	eduCtrl := f.edu.WithContext(rc.Ctx)
	if data, handled, renderErr := renderFullEducationArea(rc, eduCtrl); handled {
		if renderErr != nil {
			return nil, renderErr
		}
		return rc.RenderedImageMessage(data)
	}

	rc.warmSuiteAndPublicProfile(false)
	binding, suiteSnapshot, suiteErr := rc.requireVisibleSuiteSnapshot()
	if suiteErr != nil {
		return nil, suiteErr
	}
	publicDetailedProfile, _ := resolveCommandDisplayProfiles(rc, suiteSnapshot)
	execution := &educationExecution{
		rc:         rc,
		controller: eduCtrl,
		snapshot:   suiteSnapshot,
		profile:    publicDetailedProfile,
	}
	if binding != nil {
		execution.pjskUserID = binding.PJSKUserID
		execution.platform = rc.Platform
		execution.platformUserID = rc.PlatformUserID
		execution.hasMySekaiData = hasUsableMySekaiData(binding)
	}
	data, err := execution.render()
	if err != nil {
		return nil, err
	}
	return rc.RenderedImageMessage(data)
}

func renderFullEducationArea(rc *RequestContext, controller *education.Controller) (drawing.ImageResult, bool, error) {
	if rc.Cmd.Mode != educationAreaCommand {
		return drawing.ImageResult{}, false, nil
	}
	query := education.AreaItemQuery{Region: rc.Region}
	mergeParams(rc.Cmd.Params, &query)
	setDefaultEducationRegion(&query.Region, rc.Region)
	if !query.ShowFull {
		return drawing.ImageResult{}, false, nil
	}
	if err := resolveEducationAreaQueryCharacter(rc, &query); err != nil {
		return drawing.ImageResult{}, true, err
	}
	request, err := controller.BuildAreaItemUpgradeMaterialsRequestFull(query)
	if err != nil {
		return drawing.ImageResult{}, true, normalizeEducationAreaError(rc.Ctx, err)
	}
	data, err := controller.RenderAreaItemUpgradeMaterialsImage(*request)
	return data, true, err
}

type educationExecution struct {
	rc             *RequestContext
	controller     *education.Controller
	snapshot       snapshot.Snapshot
	profile        *drawing.DetailedProfileCardRequest
	pjskUserID     string
	platform       string
	platformUserID string
	hasMySekaiData bool
}

func (e *educationExecution) render() (drawing.ImageResult, error) {
	switch e.rc.Cmd.Mode {
	case "education-challenge":
		return e.renderChallenge()
	case "education-bonds":
		return e.renderBonds()
	case "education-leader":
		return e.renderLeader()
	case "education-character-mission":
		return e.renderCharacterMission()
	case "education-power":
		return e.renderPower()
	case educationAreaCommand:
		return e.renderArea()
	default:
		return drawing.ImageResult{}, unsupportedModeError("education", e.rc.Cmd.Mode)
	}
}

func (e *educationExecution) renderChallenge() (drawing.ImageResult, error) {
	query := education.ChallengeLiveQuery{Region: e.rc.Region}
	mergeParams(e.rc.Cmd.Params, &query)
	setDefaultEducationRegion(&query.Region, e.rc.Region)
	query.Profile = e.profile
	query.Snapshot = e.snapshot
	return e.controller.RenderChallengeLiveDetailsImage(query)
}

func (e *educationExecution) renderBonds() (drawing.ImageResult, error) {
	query := education.BondsQuery{Region: e.rc.Region}
	mergeParams(e.rc.Cmd.Params, &query)
	setDefaultEducationRegion(&query.Region, e.rc.Region)
	if err := resolveEducationBondsQueryCharacter(e.rc, &query); err != nil {
		return drawing.ImageResult{}, err
	}
	request := drawing.BondsRequest{}
	mergeParams(e.rc.Cmd.Params, &request)
	if len(request.Bonds) == 0 && e.snapshot != nil {
		query.Profile = e.profile
		query.Snapshot = e.snapshot
		if built, err := e.controller.BuildBondsRequestFromSnapshot(query); err == nil {
			request = *built
		}
	}
	return e.controller.RenderBondsImage(request)
}

func (e *educationExecution) renderLeader() (drawing.ImageResult, error) {
	request := drawing.LeaderCountRequest{}
	mergeParams(e.rc.Cmd.Params, &request)
	if len(request.LeaderCounts) == 0 && e.snapshot != nil {
		built, err := e.controller.BuildLeaderCountRequestFromSnapshot(education.LeaderCountQuery{
			Region:   e.rc.Region,
			Profile:  e.profile,
			Snapshot: e.snapshot,
		})
		switch {
		case err == nil:
			request = *built
		case errors.Is(err, cachefill.ErrUnavailable):
			return drawing.ImageResult{}, err
		}
	}
	return e.controller.RenderLeaderCountImage(request)
}

func (e *educationExecution) renderCharacterMission() (drawing.ImageResult, error) {
	query := education.CharacterMissionQuery{Region: e.rc.Region}
	mergeParams(e.rc.Cmd.Params, &query)
	setDefaultEducationRegion(&query.Region, e.rc.Region)
	if err := resolveEducationMissionQueryCharacter(e.rc, &query); err != nil {
		return drawing.ImageResult{}, err
	}
	query.Profile = e.profile
	query.Snapshot = e.snapshot
	if query.ShowAll {
		request, err := e.controller.BuildCharacterMissionAllRequestFromSnapshot(query)
		if err != nil {
			return drawing.ImageResult{}, err
		}
		return e.controller.RenderCharacterMissionAllImage(*request)
	}
	request, err := e.controller.BuildCharacterMissionOverviewRequestFromSnapshot(query)
	if err != nil {
		return drawing.ImageResult{}, err
	}
	return e.controller.RenderCharacterMissionOverviewImage(*request)
}

func (e *educationExecution) renderPower() (drawing.ImageResult, error) {
	request := drawing.PowerBonusDetailRequest{}
	mergeParams(e.rc.Cmd.Params, &request)
	if powerRequestPopulated(request) {
		return e.controller.RenderPowerBonusDetailImage(request)
	}
	snap := e.powerSnapshot()
	if snap == nil {
		return e.controller.RenderPowerBonusDetailImage(request)
	}
	built, err := e.controller.BuildPowerBonusDetailRequestFromSnapshot(education.PowerBonusQuery{
		Region:   e.rc.Region,
		Profile:  e.profile,
		Snapshot: snap,
	})
	if err != nil {
		return drawing.ImageResult{}, err
	}
	return e.controller.RenderPowerBonusDetailImage(*built)
}

func powerRequestPopulated(request drawing.PowerBonusDetailRequest) bool {
	return len(request.CharaBonuses) > 0 || len(request.UnitBonuses) > 0 || len(request.AttrBonuses) > 0
}

func (e *educationExecution) powerSnapshot() snapshot.Snapshot {
	if !e.hasMySekaiData {
		return e.snapshot
	}
	full := e.rc.svc().snapshots.resolveTarget(e.rc.Ctx, e.rc.Assets(), e.rc.RegionStr, e.platform, e.platformUserID, e.pjskUserID, true)
	if full != nil {
		return full
	}
	return e.snapshot
}

func (e *educationExecution) renderArea() (drawing.ImageResult, error) {
	query := education.AreaItemQuery{Region: e.rc.Region}
	mergeParams(e.rc.Cmd.Params, &query)
	setDefaultEducationRegion(&query.Region, e.rc.Region)
	if err := resolveEducationAreaQueryCharacter(e.rc, &query); err != nil {
		return drawing.ImageResult{}, err
	}
	query.Profile = e.profile
	if e.snapshot == nil {
		return e.controller.RenderAreaItemUpgradeMaterialsImage(drawing.AreaItemUpgradeMaterialsRequest{})
	}
	query.Snapshot = e.snapshot
	request, err := e.controller.BuildAreaItemUpgradeMaterialsRequestFromSnapshot(query)
	if err != nil {
		return drawing.ImageResult{}, normalizeEducationAreaError(e.rc.Ctx, err)
	}
	return e.controller.RenderAreaItemUpgradeMaterialsImage(*request)
}

func setDefaultEducationRegion(region *renderregion.Value, fallback renderregion.Value) {
	if region.IsZero() {
		*region = fallback
	}
}

func resolveEducationAreaQueryCharacter(rc *RequestContext, query *education.AreaItemQuery) error {
	if query.Cid > 0 || strings.TrimSpace(query.CharacterQuery) == "" {
		return nil
	}
	characterID, err := rc.svc().characters.resolveEducationAreaCharacterID(rc.Ctx, rc.Region, query.CharacterQuery)
	if err != nil {
		return err
	}
	query.Cid = characterID
	return nil
}

func resolveEducationBondsQueryCharacter(rc *RequestContext, query *education.BondsQuery) error {
	if query.Cid > 0 || strings.TrimSpace(query.CharacterQuery) == "" {
		return nil
	}
	characterID, err := rc.svc().characters.resolveEducationBondsCharacterID(rc.Ctx, rc.Region, query.CharacterQuery)
	if err != nil {
		return err
	}
	query.Cid = characterID
	return nil
}

func resolveEducationMissionQueryCharacter(rc *RequestContext, query *education.CharacterMissionQuery) error {
	if query.Cid > 0 || strings.TrimSpace(query.CharacterQuery) == "" {
		return nil
	}
	characterID, err := rc.svc().characters.resolveEducationBondsCharacterID(rc.Ctx, rc.Region, query.CharacterQuery)
	if err != nil {
		return err
	}
	query.Cid = characterID
	return nil
}
