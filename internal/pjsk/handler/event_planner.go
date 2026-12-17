package handler

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/accountdata"
	"haruki-cloud/internal/pjsk/drawing"
	"haruki-cloud/internal/pjsk/parser"
	renderregion "haruki-cloud/internal/pjsk/region"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	renderdeck "haruki-cloud/internal/pjsk/render/deck"
	renderprovider "haruki-cloud/internal/pjsk/render/provider"
	"haruki-cloud/utils/usererror"
)

// eventPlannerSongSelection is the song choice the planner command carries
// in its params; the planner itself lives in render/deck.
type eventPlannerSongSelection = renderdeck.EventPlannerSongSelection

type eventPlannerCommandParams struct {
	Selector        string                      `json:"selector,omitempty"`
	EventID         int                         `json:"event_id,omitempty"`
	TargetPoint     int64                       `json:"target_point,omitempty"`
	TargetRank      int                         `json:"target_rank,omitempty"`
	CurrentPoint    int64                       `json:"current_point,omitempty"`
	CurrentPointSet bool                        `json:"current_point_set,omitempty"`
	TotalRanking    bool                        `json:"total_ranking,omitempty"`
	Deck            deckAutoQueryParams         `json:"deck,omitempty"`
	Songs           []eventPlannerSongSelection `json:"songs,omitempty"`
	Boosts          []int                       `json:"boosts,omitempty"`
}

//copylint:ignore-block 解析关键字
var (
	eventPlannerTargetRankRE = regexp.MustCompile(`(?i)(?:^|\s)t\s*([0-9]+)|([0-9]+)\s*名`)
	//copylint:ignore-block 解析关键字
	eventPlannerTargetPointRE = regexp.MustCompile(`(?i)(?:目标pt|目标|pt|打到)\s*([0-9][0-9,._]*(?:万|億|亿|w|k)?)`)
	//copylint:ignore-block 解析关键字
	eventPlannerCurrentPointRE = regexp.MustCompile(`(?i)(?:当前pt|已有pt|已打|现在pt)\s*([0-9][0-9,._]*(?:万|億|亿|w|k)?)`)
	//copylint:ignore-block 解析关键字
	eventPlannerBoostRE = regexp.MustCompile(`([0-9]{1,2})\s*火`)
	//copylint:ignore-block 解析关键字
	eventPlannerTotalRankingRE = regexp.MustCompile(`(?i)(?:总榜|總榜|total|overall)`)
)

func (sekaiHandlers) EventPlannerHandle() HarukiSekaiCommandHandler {
	return bindRequestExecutor(HarukiSekaiCommandHandler{
		Path: "event/planner",
		Commands: []string{
			"/活动规划", "/pjsk event planner", "/event-planner",
		},
		Regions: AllRegions,
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			params, err := parseEventPlannerParams(ctx.GetArgs(), ctx.originalTriggerCmd)
			if err != nil {
				return nil, err
			}
			query, err := resolveSelfOnlyQueryParams(ctx)
			if err != nil {
				return nil, err
			}
			params.Selector = query.Selector
			return makeCommandRequestWithParams(ctx, parser.ModuleEvent, "event-planner", params), nil
		},
	}, executeEvent)
}

func parseEventPlannerParams(args string, trigger string) (eventPlannerCommandParams, error) {
	args = strings.TrimSpace(args)
	if args == "" {
		return eventPlannerCommandParams{}, usererror.Misuse(i18n.M("event.planner.target_required"))
	}

	params := eventPlannerCommandParams{
		Boosts: []int{5, 10},
	}
	if eventPlannerTotalRankingRE.MatchString(args) {
		params.TotalRanking = true
		args = normalizeDeckSpaces(eventPlannerTotalRankingRE.ReplaceAllString(args, " "))
	}
	params.TargetRank = parseEventPlannerRank(args)
	if value, ok := parseEventPlannerPointWithRE(eventPlannerCurrentPointRE, args); ok {
		params.CurrentPoint = value
		params.CurrentPointSet = true
	}
	targetArgs := eventPlannerCurrentPointRE.ReplaceAllString(args, " ")
	if value, ok := parseEventPlannerPointWithRE(eventPlannerTargetPointRE, targetArgs); ok {
		params.TargetPoint = value
	}
	deckArgs := eventPlannerCurrentPointRE.ReplaceAllString(args, " ")
	deckArgs = eventPlannerTargetPointRE.ReplaceAllString(deckArgs, " ")
	deckArgs = eventPlannerTargetRankRE.ReplaceAllString(deckArgs, " ")
	if params.TargetPoint == 0 {
		var bareTarget int64
		bareTarget, deckArgs = parseEventPlannerBareTargetPoint(deckArgs)
		params.TargetPoint = bareTarget
	}
	var err error
	params.Boosts, deckArgs, err = parseEventPlannerBoosts(deckArgs, params.Boosts)
	if err != nil {
		return eventPlannerCommandParams{}, err
	}
	params.Songs, deckArgs = parseEventPlannerSongs(deckArgs)
	if len(params.Songs) > 0 {
		renderdeck.ApplyEventPlannerSongDefaults(params.Songs)
	}
	if err := parseEventPlannerDeckParams(deckArgs, &params.Deck, trigger); err != nil {
		return eventPlannerCommandParams{}, err
	}
	if params.Deck.EventID != nil {
		params.EventID = *params.Deck.EventID
	}

	if params.TargetPoint == 0 && params.TargetRank == 0 {
		return eventPlannerCommandParams{}, usererror.Misuse(i18n.M("event.planner.target_required"))
	}
	return params, nil
}

func parseEventPlannerDeckParams(args string, params *deckAutoQueryParams, trigger string) error {
	if params == nil {
		return nil
	}
	args = strings.TrimSpace(strings.ToLower(args))
	var err error
	args, err = buildEventDeckParams(args, params, trigger)
	if err != nil {
		return err
	}
	if err := validateDeckQueryParams(params); err != nil {
		return err
	}
	if args = strings.TrimSpace(args); args != "" {
		params.Args = args
	}
	return nil
}

// executeEventPlanner resolves the requester's account and the deck query's
// character text, then hands the parsed command to the deck controller,
// which resolves the event, target and current point, recommends the decks
// and assembles the Drawing request.
func executeEventPlanner(rc *RequestContext) (onebot11.Message, error) {
	var params eventPlannerCommandParams
	mergeParams(rc.Cmd.Params, &params)

	if rc.App == nil || rc.App.Decks == nil {
		return nil, usererror.Misconfigured(errors.New("deck service unavailable: deck controller not configured"))
	}
	if rc.App.Music == nil {
		return nil, usererror.Misconfigured(errors.New("music service unavailable: music controller not configured"))
	}
	if rc.App.Drawing == nil {
		return nil, drawing.ErrNotConfigured
	}

	binding, snap, err := rc.requireVisibleSuiteSnapshot()
	if err != nil {
		if errors.Is(err, accountdata.ErrNoBinding) {
			return nil, bindingRequiredError(err, rc.tempBindingNotice())
		}
		return nil, err
	}
	if snap == nil {
		return nil, suiteDataNotFoundError(binding)
	}

	finishBuild := measureCommandOperation(rc.Ctx, "event_planner.build")
	defer finishBuild()
	region := renderregion.WithDefault(renderregion.Normalize(resolvedTargetRegion(rc.RegionStr, ResolvedGameTarget{Binding: binding})))
	baseQuery := buildEventPlannerBaseDeckQuery(region, params.Deck)
	if err := resolveDeckCharacterSelections(rc.Ctx, &baseQuery, rc.App); err != nil {
		return nil, err
	}
	deckCtrl := rc.App.Decks.WithContext(rc.Ctx).WithSnapshot(snap)
	req, err := deckCtrl.BuildEventPlannerRequest(
		eventPlannerInput(region, baseQuery, params, binding),
		eventPlannerSources(rc, region),
	)
	if err != nil {
		return nil, err
	}

	finishBuild()
	data, err := rc.App.Decks.WithContext(rc.Ctx).RenderEventPlannerImage(req)
	if err != nil {
		return nil, err
	}
	return rc.RenderedImageMessage(data)
}

func eventPlannerInput(region renderregion.Value, query renderdeck.AutoQuery, params eventPlannerCommandParams, binding *accountdata.ResolvedBinding) renderdeck.EventPlannerInput {
	input := renderdeck.EventPlannerInput{
		Region:          region,
		Query:           query,
		TargetPoint:     params.TargetPoint,
		TargetRank:      params.TargetRank,
		CurrentPoint:    params.CurrentPoint,
		CurrentPointSet: params.CurrentPointSet,
		TotalRanking:    params.TotalRanking,
		Songs:           params.Songs,
		Boosts:          params.Boosts,
	}
	if binding != nil {
		input.UserID = binding.PJSKUserID
	}
	return input
}

// eventPlannerSources hands the planner the region's event provider, the
// request-bound tracker and the deck command's song resolver.
func eventPlannerSources(rc *RequestContext, region renderregion.Value) renderdeck.EventPlannerSources {
	var sources renderdeck.EventPlannerSources
	if rc == nil || rc.App == nil {
		return sources
	}
	app := rc.App
	if provider := eventPlannerProvider(app, region); provider != nil {
		if events := provider.Events(); events != nil {
			sources.Events = events
		}
	}
	if app.Tracker != nil {
		sources.Tracker = app.Tracker.WithContext(rc.Ctx)
	}
	sources.ResolveMusic = func(query *renderdeck.AutoQuery) error {
		return resolveDeckMusicSelection(query, app)
	}
	return sources
}

func buildEventPlannerBaseDeckQuery(region renderregion.Value, params deckAutoQueryParams) renderdeck.AutoQuery {
	query := renderdeck.AutoQuery{
		Region:                       region.String(),
		RecommendType:                "event",
		EventID:                      params.EventID,
		Limit:                        1,
		TargetBonuses:                slices.Clone(params.TargetBonuses),
		AreaItemLevel:                params.AreaItemLevel,
		UnitFilter:                   params.UnitFilter,
		AttrFilter:                   params.AttrFilter,
		ExcludedCards:                slices.Clone(params.ExcludedCards),
		UseCurrentDeck:               params.UseCurrentDeck,
		MaxProfile:                   params.MaxProfile,
		SubMaxProfile:                params.SubMaxProfile,
		SupportMasterMax:             params.SupportMasterMax,
		SupportSkillMax:              params.SupportSkillMax,
		SpecificSkillOrder:           slices.Clone(params.SpecificSkillOrder),
		Args:                         params.Args,
		Algorithm:                    params.Algorithm,
		LiveType:                     params.LiveType,
		Target:                       params.Target,
		MusicQuery:                   params.MusicQuery,
		MusicID:                      params.MusicID,
		MusicDiff:                    params.MusicDiff,
		EventAttr:                    params.EventAttr,
		EventUnit:                    params.EventUnit,
		WorldBloomCharacterID:        params.WorldBloomCharacterID,
		WorldBloomCharacterQuery:     params.WorldBloomCharacterQuery,
		WorldBloomEventTurn:          params.WorldBloomEventTurn,
		WorldBloomFinaleTurn:         params.WorldBloomFinaleTurn,
		ForcedLeaderCharacterID:      params.ForcedLeaderCharacterID,
		ForcedLeaderCharacterQuery:   params.ForcedLeaderCharacterQuery,
		ChallengeLiveCharacterID:     params.ChallengeLiveCharacterID,
		ChallengeLiveCharacterQuery:  params.ChallengeLiveCharacterQuery,
		FixedCards:                   slices.Clone(params.FixedCards),
		FixedCharacters:              slices.Clone(params.FixedCharacters),
		FixedCharacterQueries:        slices.Clone(params.FixedCharacterQueries),
		Rarity1Config:                params.Rarity1Config,
		Rarity2Config:                params.Rarity2Config,
		Rarity3Config:                params.Rarity3Config,
		Rarity4Config:                params.Rarity4Config,
		RarityBirthdayConfig:         params.RarityBirthdayConfig,
		SingleCardConfigs:            slices.Clone(params.SingleCardConfigs),
		MultiLiveTeammatePower:       params.MultiLiveTeammatePower,
		MultiLiveTeammateScoreUp:     params.MultiLiveTeammateScoreUp,
		MultiLiveScoreUpLowerBound:   params.MultiLiveScoreUpLowerBound,
		SkillOrderChooseStrategy:     params.SkillOrderChooseStrategy,
		SkillReferenceChooseStrategy: params.SkillReferenceChooseStrategy,
		KeepAfterTrainingState:       params.KeepAfterTrainingState,
	}
	if query.Algorithm == "" {
		query.Algorithm = "rl"
	}
	if query.LiveType == "" {
		query.LiveType = "multi"
	}
	if query.Target == "" {
		query.Target = "score"
	}
	if query.UseCurrentDeck {
		query.UseExactCardState = true
	}
	return query
}

func eventPlannerProvider(app *renderapp.App, region renderregion.Value) renderprovider.MasterDataProvider {
	if app == nil {
		return nil
	}
	region = renderregion.WithDefault(region)
	if app.Providers != nil {
		if provider := app.Providers[region]; provider != nil {
			return provider
		}
	}
	if app.Provider != nil && app.Provider.Region() == region {
		return app.Provider
	}
	return app.Provider
}

func parseEventPlannerRank(args string) int {
	match := eventPlannerTargetRankRE.FindStringSubmatch(args)
	if len(match) < 2 {
		return 0
	}
	for _, group := range match[1:] {
		if group == "" {
			continue
		}
		value, _ := strconv.Atoi(group)
		return value
	}
	return 0
}

func parseEventPlannerPointWithRE(re *regexp.Regexp, text string) (int64, bool) {
	match := re.FindStringSubmatch(text)
	if len(match) < 2 || match[1] == "" {
		return 0, false
	}
	value, err := parseEventPlannerHumanNumber(match[1])
	return value, err == nil
}

func parseEventPlannerBareTargetPoint(args string) (int64, string) {
	fields := strings.Fields(args)
	remaining := make([]string, 0, len(fields))
	var target int64
	inFixedTargets := false
	for _, token := range fields {
		clean := strings.Trim(token, " ,，。")
		if clean == "" {
			remaining = append(remaining, token)
			continue
		}
		if strings.HasPrefix(clean, "#") {
			inFixedTargets = true
		}
		if inFixedTargets {
			remaining = append(remaining, token)
			continue
		}
		lower := strings.ToLower(clean)
		if strings.HasPrefix(lower, "t") || strings.Contains(lower, "火") || //copylint:ignore 解析关键字
			strings.HasPrefix(lower, "event") || strings.HasPrefix(lower, "活动") { //copylint:ignore 解析关键字
			remaining = append(remaining, token)
			continue
		}
		value, err := parseEventPlannerHumanNumber(clean)
		if err == nil && value >= 10000 && target == 0 {
			target = value
			continue
		}
		remaining = append(remaining, token)
	}
	return target, strings.TrimSpace(strings.Join(remaining, " "))
}

func parseEventPlannerHumanNumber(raw string) (int64, error) {
	clean := strings.ToLower(strings.TrimSpace(raw))
	clean = strings.NewReplacer(",", "", "_", "", "，", "", " ", "").Replace(clean)
	if clean == "" {
		return 0, fmt.Errorf("empty number")
	}
	multiplier := float64(1)
	for _, suffix := range []struct {
		text string
		mul  float64
	}{
		{"亿", 100000000}, {"億", 100000000}, {"万", 10000}, {"w", 10000}, {"k", 1000}, //copylint:ignore 解析关键字
	} {
		if strings.HasSuffix(clean, suffix.text) {
			multiplier = suffix.mul
			clean = strings.TrimSuffix(clean, suffix.text)
			break
		}
	}
	value, err := strconv.ParseFloat(clean, 64)
	if err != nil || value < 0 {
		return 0, fmt.Errorf("invalid number %q", raw)
	}
	return int64(value*multiplier + 0.5), nil
}

func parseEventPlannerBoosts(args string, fallback []int) ([]int, string, error) {
	matches := eventPlannerBoostRE.FindAllStringSubmatch(args, -1)
	if len(matches) == 0 {
		return fallback, args, nil
	}
	seen := map[int]struct{}{}
	boosts := make([]int, 0, len(matches))
	for _, match := range matches {
		value, _ := strconv.Atoi(match[1])
		if value < 1 || value > 10 {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		boosts = append(boosts, value)
	}
	if len(boosts) == 0 {
		return nil, "", usererror.Invalid(i18n.M("event.planner.boost_range"))
	}
	return boosts, eventPlannerBoostRE.ReplaceAllString(args, " "), nil
}

func parseEventPlannerSongs(args string) ([]eventPlannerSongSelection, string) {
	if prefix, after, ok := eventPlannerAfterSongMarker(args); ok {
		songs, remaining := eventPlannerSongSelectionsFromText(after)
		return songs, normalizeDeckSpaces(strings.TrimSpace(prefix + " " + remaining))
	}
	return nil, args
}

func eventPlannerAfterSongMarker(args string) (string, string, bool) {
	markers := []string{"歌曲", "歌", "曲"} //copylint:ignore 解析关键字
	best := -1
	markerLen := 0
	for _, marker := range markers {
		if idx := strings.Index(args, marker); idx >= 0 && (best < 0 || idx < best) {
			best = idx
			markerLen = len(marker)
		}
	}
	if best < 0 {
		return "", "", false
	}
	return strings.TrimSpace(args[:best]), strings.TrimSpace(args[best+markerLen:]), true
}

func eventPlannerSongSelectionsFromText(text string) ([]eventPlannerSongSelection, string) {
	text = strings.NewReplacer("/", " ", "|", " ", "，", " ", ",", " ", "、", " ").Replace(text)
	var songs []eventPlannerSongSelection
	var remaining []string
	for _, token := range strings.Fields(text) {
		token = strings.Trim(token, " ,，。")
		if !eventPlannerLooksLikeSongToken(token) {
			remaining = append(remaining, token)
			continue
		}
		query, diff := splitEventPlannerDifficulty(token)
		if query == "" {
			remaining = append(remaining, token)
			continue
		}
		songs = append(songs, eventPlannerSongSelection{Query: query, Difficulty: diff})
	}
	return songs, strings.TrimSpace(strings.Join(remaining, " "))
}

func eventPlannerLooksLikeSongToken(token string) bool {
	if token == "" || strings.HasPrefix(token, "#") {
		return false
	}
	lower := strings.ToLower(token)
	if strings.Contains(lower, "火") || strings.HasPrefix(lower, "event") || strings.HasPrefix(lower, "活动") || //copylint:ignore 解析关键字
		strings.HasPrefix(lower, "pt") {
		return false
	}
	switch lower {
	case "solo", "单人", "auto", "自动", "multi", "多人", "协力": //copylint:ignore 解析关键字
		return false
	}
	if strings.HasPrefix(lower, "t") && len(lower) > 1 && eventPlannerIsDigits(lower[1:]) {
		return false
	}
	if eventPlannerContainsAny(lower, "当前", "最优", "最佳", "目标", "已有", "现在", "卡组", "主队", "队友", "实效", "综合", "画布", "已读") { //copylint:ignore 解析关键字
		return false
	}
	if value, err := parseEventPlannerHumanNumber(lower); err == nil && value > 0 {
		return false
	}
	return true
}

func eventPlannerContainsAny(text string, needles ...string) bool {
	for _, needle := range needles {
		if needle != "" && strings.Contains(text, needle) {
			return true
		}
	}
	return false
}

func splitEventPlannerDifficulty(token string) (string, string) {
	lower := strings.ToLower(token)
	suffixes := []struct {
		raw  string
		diff string
	}{
		{"append", "append"}, {"apd", "append"}, {"app", "append"},
		{"master", "master"}, {"mas", "master"}, {"ma", "master"},
		{"expert", "expert"}, {"exp", "expert"}, {"ex", "expert"},
		{"hard", "hard"}, {"hd", "hard"},
		{"normal", "normal"}, {"nm", "normal"},
		{"easy", "easy"}, {"ez", "easy"},
	}
	for _, suffix := range suffixes {
		if strings.HasSuffix(lower, suffix.raw) && len(token) > len(suffix.raw) {
			return strings.TrimSpace(token[:len(token)-len(suffix.raw)]), suffix.diff
		}
	}
	return token, ""
}

func eventPlannerIsDigits(text string) bool {
	if text == "" {
		return false
	}
	for _, ch := range text {
		if ch < '0' || ch > '9' {
			return false
		}
	}
	return true
}
