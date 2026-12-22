package handler

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/displaytime"
	"haruki-cloud/internal/pjsk/drawing"
	"haruki-cloud/internal/pjsk/parser"
	renderregion "haruki-cloud/internal/pjsk/region"
	rendermysekai "haruki-cloud/internal/pjsk/render/mysekai"

	"haruki-cloud/internal/core/upstreamerr"
	"haruki-cloud/internal/i18n"
	"haruki-cloud/utils/usererror"

	"golang.org/x/sync/errgroup"
)

// mysekaiCharacterUsageError is the reply when the blueprint or talk list
// arguments are neither a character name nor empty.
// mysekaiPhotoFetchError is the reply for a failed photo download.
func mysekaiPhotoFetchError(err error) error {
	if typed := upstreamerr.UserError(err); typed != nil {
		return typed
	}
	return usererror.Wrap(usererror.CodeUnavailable, i18n.M("mysekai.photo.fetch_failed"), err)
}

func mysekaiCharacterUsageError() error {
	return usererror.Misuse(i18n.M("mysekai.character_or_none"))
}

func applyMysekaiStaticFixtureListParams(params map[string]any, onlyCraftable bool) {
	params["show_id"] = true
	params["only_craftable"] = onlyCraftable
	params["show_profile"] = false
	params["show_progress"] = false
	params["show_obtained"] = false
}

func (sekaiHandlers) MysekaiResourceHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "mysekai/resource",
		Commands: []string{
			"/pjsk mysekai res", "/mysekai-resource", "/mysekai资源", "/烤森资源", "/msa",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			args := strings.TrimSpace(ctx.GetArgs())
			params := map[string]any{}
			if strings.Contains(strings.ToLower(args), "all") {
				params["show_harvested"] = true
			}
			params["check_time"] = !hasMysekaiForceFlag(args)
			if err := embedSelfQuery(params, ctx); err != nil {
				return nil, err
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleMysekai, mySekaiResourceCommand, params), nil
		},
	}, func(fs *commandFamilies) *mysekaiFamily { return fs.mysekai }, (*mysekaiFamily).executeMysekai)
}

func (sekaiHandlers) MysekaiOverviewHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "mysekai/overview",
		Commands: []string{
			"/pjsk mysekai overview", "/mysekai-overview", "/mysekai总览", "/烤森总览", "/msam",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			args := strings.TrimSpace(ctx.GetArgs())
			params := map[string]any{}
			if strings.Contains(strings.ToLower(args), "all") {
				params["show_harvested"] = true
			}
			params["check_time"] = !hasMysekaiForceFlag(args)
			mapIDs, parseErr := parseMysekaiMapIDs(args)
			if parseErr != nil {
				return nil, parseErr
			}
			if len(mapIDs) > 0 {
				params["map_ids"] = mapIDs
			}
			if err := embedSelfQuery(params, ctx); err != nil {
				return nil, err
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleMysekai, mySekaiResourceMapCommand, params), nil
		},
	}, func(fs *commandFamilies) *mysekaiFamily { return fs.mysekai }, (*mysekaiFamily).executeMysekai)
}

func (sekaiHandlers) MysekaiMapHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "mysekai/map",
		Commands: []string{
			"/pjsk mysekai map", "/mysekai-map", "/mysekai地图", "/烤森地图", "/msm", "/msmap",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			args := strings.TrimSpace(ctx.GetArgs())
			params := map[string]any{}
			if strings.Contains(strings.ToLower(args), "all") {
				params["show_harvested"] = true
			}
			params["check_time"] = !hasMysekaiForceFlag(args)
			mapIDs, parseErr := parseMysekaiMapIDs(args)
			if parseErr != nil {
				return nil, parseErr
			}
			if len(mapIDs) > 0 {
				params["map_ids"] = mapIDs
			}
			if err := embedSelfQuery(params, ctx); err != nil {
				return nil, err
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleMysekai, mySekaiMapCommand, params), nil
		},
	}, func(fs *commandFamilies) *mysekaiFamily { return fs.mysekai }, (*mysekaiFamily).executeMysekai)
}

func (sekaiHandlers) MysekaiTalkListHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "mysekai/talk-list",
		Commands: []string{
			"/mysekai-talk-list", "/mysekai对话列表", "/烤森对话列表",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			selfParams := map[string]any{}
			if err := embedSelfQuery(selfParams, ctx); err != nil {
				return nil, err
			}

			args := strings.TrimSpace(ctx.GetArgs())
			if ids := parseMysekaiFixtureIDs(args); len(ids) > 0 {
				return nil, mysekaiCharacterUsageError()
			}
			query, unit, showAllTalks := parseMysekaiBlueprintArgs(args)
			if query == "" {
				selfParams["show_id"] = true
				selfParams["only_craftable"] = true
				selfParams["obtained_source"] = "blueprint"
				return makeCommandRequestWithParams(ctx, parser.ModuleMysekai, mySekaiFixtureListCommand, selfParams), nil
			}
			if _, ok := rendermysekai.ResolveNicknameCharacterID(query); !ok {
				return nil, mysekaiCharacterUsageError()
			}
			selfParams["show_id"] = true
			selfParams["show_all_talks"] = showAllTalks
			resolved := makeCommandRequestWithParams(ctx, parser.ModuleMysekai, mySekaiTalkListCommand, selfParams)
			resolved.Query = buildMysekaiTalkQuery(unit, query)
			return resolved, nil
		},
	}, func(fs *commandFamilies) *mysekaiFamily { return fs.mysekai }, (*mysekaiFamily).executeMysekai)
}

func (sekaiHandlers) MysekaiFixtureListHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "mysekai/fixture-list",
		Commands: []string{
			"/mysekai-fixture-list", "/mysekai家具列表", "/烤森家具列表",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			args := strings.TrimSpace(ctx.GetArgs())
			fullList, cleanedArgs := extractMysekaiFullOnlyFlag(args)
			args = cleanedArgs
			showID := !strings.Contains(strings.ToLower(args), "noid")
			onlyCraftable := false
			if strings.Contains(strings.ToLower(args), "craft") {
				onlyCraftable = true
			}
			category := mysekaiFixtureListCategory(args)
			showProfile := false
			showProgress := false
			showObtained := false
			params := map[string]any{
				"show_id":        showID,
				"only_craftable": onlyCraftable,
				"show_profile":   showProfile,
				"show_progress":  showProgress,
				"show_obtained":  showObtained,
			}
			if fullList {
				params["only_craftable"] = false
			}
			if category != "" {
				params["category_query"] = category
			}
			if err := embedSelfQuery(params, ctx); err != nil {
				return nil, err
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleMysekai, mySekaiFixtureListCommand, params), nil
		},
	}, func(fs *commandFamilies) *mysekaiFamily { return fs.mysekai }, (*mysekaiFamily).executeMysekai)
}

func (sekaiHandlers) MysekaiFurnitureHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "mysekai/fixture-detail",
		Commands: []string{
			"/pjsk mysekai furniture", "/pjsk mysekai fixture",
			"/msf", "/mysekai 家具", "/家具列表",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			args := strings.TrimSpace(ctx.GetArgs())

			selfParams := map[string]any{}
			if err := embedSelfQuery(selfParams, ctx); err != nil {
				return nil, err
			}

			if ids := parseMysekaiFixtureIDs(args); len(ids) > 0 {
				resolved := makeCommandRequestWithParams(ctx, parser.ModuleMysekai, mySekaiFixtureDetailCommand, selfParams)
				resolved.Query = strings.Join(strings.Fields(args), " ")
				return resolved, nil
			}

			fullList, cleaned := extractMysekaiFullFlag(args)
			if fullList {
				applyMysekaiStaticFixtureListParams(selfParams, false)
				if cleaned != "" {
					selfParams["category_query"] = cleaned
				}
				return makeCommandRequestWithParams(ctx, parser.ModuleMysekai, mySekaiFixtureListCommand, selfParams), nil
			}

			cleaned = cleanMysekaiArgs(cleaned)
			selfParams["show_id"] = true
			selfParams["obtained_source"] = "fixture"
			if cleaned != "" {
				selfParams["category_query"] = cleaned
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleMysekai, mySekaiFixtureListCommand, selfParams), nil
		},
	}, func(fs *commandFamilies) *mysekaiFamily { return fs.mysekai }, (*mysekaiFamily).executeMysekai)
}

func (sekaiHandlers) MysekaiFirstCraftHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "mysekai/first-craft",
		Commands: []string{
			"/pjsk mysekai firstcraft", "/mysekai-first-craft", "/mysekai首次制作", "/烤森首次制作", "/msfc",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			showAll, cleaned := extractMysekaiFullFlag(strings.TrimSpace(ctx.GetArgs()))
			params := map[string]any{}
			if err := embedSelfQuery(params, ctx); err != nil {
				return nil, err
			}
			if showAll {
				params["show_all"] = true
			}
			if category := cleanMysekaiArgs(cleaned); category != "" {
				params["category_query"] = category
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleMysekai, mySekaiFirstCraftCommand, params), nil
		},
	}, func(fs *commandFamilies) *mysekaiFamily { return fs.mysekai }, (*mysekaiFamily).executeMysekai)
}

func (sekaiHandlers) MysekaiDoorUpgradeHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "mysekai/door-upgrade",
		Commands: []string{
			"/pjsk mysekai gate", "/mysekai-door-upgrade", "/mysekai大门升级", "/烤森大门升级", "/msg", "/msgate",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			args := strings.TrimSpace(ctx.GetArgs())
			showFull, cleanedArgs := extractMysekaiFullOnlyFlag(args)
			args = cleanedArgs
			showAll, cleanedArgs := extractMysekaiAllFlag(args)
			args = cleanedArgs
			ctx.SetArgs(args)
			params := map[string]any{}
			if err := embedSelfQuery(params, ctx); err != nil {
				return nil, err
			}
			if showFull {
				params["show_full"] = true
			}
			if showAll {
				params["show_all"] = true
			}
			if gateID, cleaned := extractMysekaiGateID(args); gateID != 0 {
				resolved := makeCommandRequestWithParams(ctx, parser.ModuleMysekai, mySekaiDoorUpgradeCommand, params)
				resolved.Query = strconv.Itoa(gateID)
				if cleaned != "" {
					resolved.Query = strings.TrimSpace(resolved.Query + " " + cleaned)
				}
				return resolved, nil
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleMysekai, mySekaiDoorUpgradeCommand, params), nil
		},
	}, func(fs *commandFamilies) *mysekaiFamily { return fs.mysekai }, (*mysekaiFamily).executeMysekai)
}

func (sekaiHandlers) MysekaiMusicRecordHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "mysekai/music-record",
		Commands: []string{
			"/pjsk mysekai musicrecord", "/mysekai-music-record", "/mysekai唱片", "/烤森唱片", "/mss", "/msr", "/mssong",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			args := strings.TrimSpace(ctx.GetArgs())
			params := map[string]any{}
			if err := embedSelfQuery(params, ctx); err != nil {
				return nil, err
			}
			showID := strings.Contains(strings.ToLower(args), "id")
			if showID {
				cleaned := strings.TrimSpace(strings.ReplaceAll(strings.ToLower(args), "id", ""))
				ctx.SetArgs(cleaned)
				params["show_id"] = true
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleMysekai, mySekaiMusicRecordCommand, params), nil
		},
	}, func(fs *commandFamilies) *mysekaiFamily { return fs.mysekai }, (*mysekaiFamily).executeMysekai)
}

func (sekaiHandlers) MysekaiBlueprintHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "mysekai/talk-list",
		Commands: []string{
			"/pjsk mysekai blueprint", "/mysekai blueprint",
			"/msb", "/mysekai 蓝图", "/烤森蓝图",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			selfParams := map[string]any{}
			if err := embedSelfQuery(selfParams, ctx); err != nil {
				return nil, err
			}

			args := strings.TrimSpace(ctx.GetArgs())
			if ids := parseMysekaiFixtureIDs(args); len(ids) > 0 {
				return nil, mysekaiCharacterUsageError()
			}
			query, unit, showAllTalks := parseMysekaiBlueprintArgs(args)
			if query == "" {
				selfParams["show_id"] = true
				selfParams["only_craftable"] = true
				selfParams["obtained_source"] = "blueprint"
				return makeCommandRequestWithParams(ctx, parser.ModuleMysekai, mySekaiFixtureListCommand, selfParams), nil
			}
			if _, ok := rendermysekai.ResolveNicknameCharacterID(query); !ok {
				return nil, mysekaiCharacterUsageError()
			}
			selfParams["show_id"] = true
			selfParams["show_all_talks"] = showAllTalks
			resolved := makeCommandRequestWithParams(ctx, parser.ModuleMysekai, mySekaiTalkListCommand, selfParams)
			resolved.Query = buildMysekaiTalkQuery(unit, query)
			return resolved, nil
		},
	}, func(fs *commandFamilies) *mysekaiFamily { return fs.mysekai }, (*mysekaiFamily).executeMysekai)
}

func (sekaiHandlers) MysekaiShopHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "mysekai/shop",
		Commands: []string{
			"/pjsk mysekai shop", "/mysekai-shop", "/mysekai商店", "/烤森商店", "/msshop",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			params, err := parseMysekaiShopArgs(ctx.GetArgs())
			if err != nil {
				return nil, err
			}
			if err := embedSelfQuery(params, ctx); err != nil {
				return nil, err
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleMysekai, mySekaiShopCommand, params), nil
		},
	}, func(fs *commandFamilies) *mysekaiFamily { return fs.mysekai }, (*mysekaiFamily).executeMysekai)
}

func (sekaiHandlers) MysekaiBlueprintTermHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "mysekai/blueprint-term",
		Commands: []string{
			"/pjsk mysekai blueprintterm", "/mysekai-blueprint-term", "/mysekai限时蓝图", "/烤森限时蓝图", "/msterm",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			params := map[string]any{}
			if showAll, _ := extractMysekaiAllFlag(strings.TrimSpace(ctx.GetArgs())); showAll {
				params["show_all"] = true
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleMysekai, mySekaiBlueprintTermCommand, params), nil
		},
	}, func(fs *commandFamilies) *mysekaiFamily { return fs.mysekai }, (*mysekaiFamily).executeMysekai)
}

func (sekaiHandlers) MysekaiHousingSKHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "mysekai/housing-sk",
		Commands: []string{
			"/百景sk", "/百景SK", "/烤森百景sk", "/烤森百景SK",
			"/mysekai-housing-sk", "/mshsk", "/bjsk",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			query, err := parseMysekaiHousingSKArgs(strings.TrimSpace(ctx.GetArgs()))
			if err != nil {
				return nil, unrecognizedUnlessTyped(err)
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleMysekai, "mysekai-housing-sk", query), nil
		},
	}, func(fs *commandFamilies) *mysekaiFamily { return fs.mysekai }, (*mysekaiFamily).executeMysekai)
}

func (sekaiHandlers) MysekaiPhotoHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "mysekai/photo",
		Commands: []string{
			"/pjsk mysekai photo", "/pjsk mysekai picture",
			"/msp", "/mysekai 照片",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			args := strings.TrimSpace(ctx.GetArgs())
			seq, err := strconv.Atoi(args)
			if err != nil || seq == 0 {
				return nil, usererror.Misuse(i18n.M("mysekai.photo.index_invalid"))
			}
			params := map[string]any{
				"seq": seq,
			}
			if err := embedSelfQuery(params, ctx); err != nil {
				return nil, err
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleMysekai, mySekaiPhotoCommand, params), nil
		},
	}, func(fs *commandFamilies) *mysekaiFamily { return fs.mysekai }, (*mysekaiFamily).executeMysekai)
}

type concurrentMessageJob func(context.Context) (onebot11.Message, error)

func isStaticMySekaiFixtureListQuery(q rendermysekai.FixtureListQuery) bool {
	showProfile := true
	if q.ShowProfile != nil {
		showProfile = *q.ShowProfile
	}
	showProgress := true
	if q.ShowProgress != nil {
		showProgress = *q.ShowProgress
	}
	showObtained := true
	if q.ShowObtained != nil {
		showObtained = *q.ShowObtained
	}
	return !showProfile && !showProgress && !showObtained
}

func isStaticMySekaiDoorUpgradeQuery(q rendermysekai.DoorUpgradeQuery) bool {
	return q.ShowFull != nil && *q.ShowFull
}

func shouldCheckMysekaiExpiry(params []byte) bool {
	var payload struct {
		CheckTime *bool `json:"check_time,omitempty"`
	}
	mergeParams(params, &payload)
	if payload.CheckTime == nil {
		return true
	}
	return *payload.CheckTime
}

func hasMysekaiForceFlag(args string) bool {
	fields := strings.Fields(strings.ToLower(strings.TrimSpace(args)))
	for _, field := range fields {
		if field == "force" {
			return true
		}
	}
	return false
}

func parseMysekaiHousingSKArgs(args string) (rendermysekai.HousingCompetitionLineQuery, error) {
	query := rendermysekai.HousingCompetitionLineQuery{}
	fields := strings.Fields(strings.TrimSpace(args))
	rankTokens := make([]string, 0, len(fields))
	for _, field := range fields {
		clean := strings.Trim(strings.TrimSpace(field), ",，")
		if clean == "" {
			continue
		}
		handled, err := applyMysekaiHousingOption(&query, clean)
		if err != nil {
			return query, err
		}
		if !handled {
			rankTokens = append(rankTokens, clean)
		}
	}
	rankTokens = inferMysekaiHousingID(&query, rankTokens)
	if len(rankTokens) > 0 {
		ranks, err := parseMysekaiHousingRankTokens(rankTokens)
		if err != nil {
			return query, err
		}
		query.Ranks = ranks
	}
	ranks, err := rendermysekai.NormalizeHousingCompetitionRanks(query.Ranks)
	if err != nil {
		return query, err
	}
	query.Ranks = ranks
	return query, nil
}

func applyMysekaiHousingOption(query *rendermysekai.HousingCompetitionLineQuery, field string) (bool, error) {
	key, value, ok := strings.Cut(field, "=")
	if !ok {
		return false, nil
	}
	parsed, err := strconv.Atoi(strings.TrimSpace(value))
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "id", "housing_id":
		if err != nil || parsed <= 0 {
			return true, usererror.BadParam(value, i18n.M("mysekai.housing.id_invalid"))
		}
		query.HousingID = parsed
	case "sample", "samples", "count":
		if err != nil || parsed <= 0 {
			return true, usererror.BadParam(value, i18n.M("mysekai.housing.sample_invalid"))
		}
		query.SampleCount = parsed
	case "interval", "interval_ms":
		if err != nil {
			return true, usererror.BadParam(value, i18n.M("mysekai.housing.interval_invalid"))
		}
		query.SampleIntervalMillis = parsed
	default:
		return false, nil
	}
	return true, nil
}

func inferMysekaiHousingID(query *rendermysekai.HousingCompetitionLineQuery, rankTokens []string) []string {
	if len(rankTokens) <= 1 || query.HousingID != 0 {
		return rankTokens
	}
	if !isPositiveIntegerToken(rankTokens[0]) || !isMysekaiHousingRankRangeToken(rankTokens[1]) {
		return rankTokens
	}
	query.HousingID, _ = strconv.Atoi(rankTokens[0])
	return rankTokens[1:]
}

func parseMysekaiHousingRankTokens(tokens []string) ([]int, error) {
	var ranks []int
	for _, token := range tokens {
		for _, part := range splitMysekaiHousingRankToken(token) {
			parsed, err := parseMysekaiHousingRankPart(part)
			if err != nil {
				return nil, err
			}
			ranks = append(ranks, parsed...)
			if len(ranks) > rendermysekai.MaxHousingCompetitionRankCount {
				return nil, usererror.Invalid(i18n.M("mysekai.housing.too_many", i18n.Data{"Max": rendermysekai.MaxHousingCompetitionRankCount}))
			}
		}
	}
	return ranks, nil
}

func splitMysekaiHousingRankToken(token string) []string {
	return strings.FieldsFunc(token, func(r rune) bool {
		return r == ',' || r == '，' || r == '、'
	})
}

func parseMysekaiHousingRankPart(part string) ([]int, error) {
	normalized := normalizeMysekaiHousingRankPart(part)
	if normalized == "" {
		return nil, nil
	}
	if isMysekaiHousingRankInterval(normalized) {
		return parseMysekaiHousingRankInterval(normalized)
	}
	rank, err := parsePositiveMysekaiHousingRank(normalized)
	if err != nil {
		return nil, err
	}
	return []int{rank}, nil
}

func normalizeMysekaiHousingRankPart(part string) string {
	return strings.NewReplacer(
		"～", "-",
		"~", "-",
		"－", "-",
		"—", "-",
		"–", "-",
		"..", "-",
		"到", "-", //copylint:ignore 解析关键字
		"至", "-", //copylint:ignore 解析关键字
	).Replace(strings.TrimSpace(part))
}

func isMysekaiHousingRankInterval(part string) bool {
	return strings.Count(part, "-") == 1 && !strings.HasPrefix(part, "-") && !strings.HasSuffix(part, "-")
}

func parseMysekaiHousingRankInterval(interval string) ([]int, error) {
	parts := strings.Split(interval, "-")
	start, err := parsePositiveMysekaiHousingRank(parts[0])
	if err != nil {
		return nil, err
	}
	end, err := parsePositiveMysekaiHousingRank(parts[1])
	if err != nil {
		return nil, err
	}
	if end < start {
		start, end = end, start
	}
	if end-start+1 > rendermysekai.MaxHousingCompetitionRankCount {
		return nil, usererror.Invalid(i18n.M("mysekai.housing.too_many", i18n.Data{"Max": rendermysekai.MaxHousingCompetitionRankCount}))
	}
	out := make([]int, 0, end-start+1)
	for rank := start; rank <= end; rank++ {
		out = append(out, rank)
	}
	return out, nil
}

func parsePositiveMysekaiHousingRank(value string) (int, error) {
	rank, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || rank <= 0 {
		return 0, usererror.BadParam(value, i18n.M("mysekai.housing.rank_invalid"))
	}
	return rank, nil
}

func isPositiveIntegerToken(token string) bool {
	if token == "" {
		return false
	}
	for _, r := range token {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func isMysekaiHousingRankRangeToken(token string) bool {
	return strings.ContainsAny(token, "-~～－—–") || strings.Contains(token, "到") || strings.Contains(token, "至") || strings.Contains(token, "..") //copylint:ignore 解析关键字
}

func shouldEnforceMysekaiExpiry(mode string) bool {
	switch mode {
	case mySekaiResourceCommand, mySekaiResourceMapCommand, mySekaiMapCommand:
		return true
	default:
		return false
	}
}

func mysekaiRenderContextOptionsForMode(mode string) mySekaiRenderContextOptions {
	switch mode {
	case mySekaiMapCommand, mySekaiPhotoCommand:
		return mySekaiRenderContextOptions{
			NeedProfile:          false,
			PreferMySekaiPayload: true,
			MySekaiPayloadOnly:   true,
		}
	case mySekaiResourceCommand, mySekaiResourceMapCommand, mySekaiFixtureListCommand,
		mySekaiMusicRecordCommand, mySekaiFirstCraftCommand:
		return mySekaiRenderContextOptions{
			NeedProfile:          true,
			PreferMySekaiPayload: true,
			MySekaiPayloadOnly:   true,
		}
	case mySekaiDoorUpgradeCommand:
		return mySekaiRenderContextOptions{
			NeedProfile:       true,
			SuiteOnlySnapshot: true,
			SuiteFields:       mysekaiSuiteFields(mode),
		}
	case mySekaiShopCommand, mySekaiTalkListCommand, mySekaiInfoPanelCommand, mySekaiInfoPanelAllCommand:
		return mySekaiRenderContextOptions{NeedProfile: true, SuiteFields: mysekaiSuiteFields(mode)}
	default:
		return mySekaiRenderContextOptions{NeedProfile: true}
	}
}

// mysekaiExpiredError is the reply for outdated MySekai data. It has the
// same structure, terms and time format as the /sud and /msd replies
// (executeCheckData): the account line, then the uploadedLine.
func mysekaiExpiredError(rc *RequestContext, renderCtx mySekaiRenderContext, status rendermysekai.SnapshotStatus) error {
	timeZone := rc.svc().prefs.timeZone(rc.Ctx, renderCtx.HarukiUserID)
	if renderCtx.HarukiUserID <= 0 {
		timeZone = rc.svc().prefs.requesterTimeZone(rc.Ctx, rc.Platform, rc.PlatformUserID)
	}
	uploaded := uploadedLine(status.LastUpdatedAt, timeZone)
	account, ok := bindingAccountLabel(renderCtx.Binding)
	if !ok {
		return usererror.Setup(i18n.M("profile.data_status.mysekai_expired_current", i18n.Data{"Uploaded": uploaded}))
	}
	return usererror.Setup(i18n.M("profile.data_status.mysekai_expired", i18n.Data{"Account": account, "Uploaded": uploaded}))
}

// uploadedLine is the "上次上传：…" line of the data status replies (/sud,
// /msd) and the expired MySekai data reply, in the user's time zone.
func uploadedLine(uploadedAt time.Time, timeZone string) i18n.Message {
	loc, _ := displaytime.LoadLocation(timeZone)
	return i18n.UploadedLine(uploadedAt, time.Now(), loc)
}

func mysekaiNoRemainingMaterialMessage(region string) onebot11.Message {
	return onebot11.Message{onebot11.Text(i18n.T("mysekai.map.no_remaining", i18n.Data{"Region": i18n.RegionLabel(regionWithDefault(region))}))}
}

func mysekaiMapHasRemainingMaterials(renderCtx mySekaiRenderContext, params []byte) (bool, error) {
	q := rendermysekai.MapQuery{Region: renderCtx.Region}
	mergeParams(params, &q)
	showHarvested := q.ShowHarvested != nil && *q.ShowHarvested
	if showHarvested {
		return true, nil
	}
	return renderCtx.Controller.HasRemainingHarvestResources(q)
}

func executeConcurrentMessages(ctx context.Context, jobs ...concurrentMessageJob) (onebot11.Message, error) {
	if len(jobs) == 0 {
		return nil, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	group, groupCtx := errgroup.WithContext(ctx)
	messages := make([]onebot11.Message, len(jobs))
	for i, job := range jobs {
		i, job := i, job
		group.Go(func() error {
			message, err := job(groupCtx)
			if err != nil {
				return err
			}
			messages[i] = message
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}

	combined := make(onebot11.Message, 0, len(messages))
	for _, message := range messages {
		combined = append(combined, message...)
	}
	return combined, nil
}

func (f *mysekaiFamily) executeMysekai(rc *RequestContext) (message onebot11.Message, err error) {
	defer func() {
		mode := ""
		if rc != nil && rc.Cmd != nil {
			mode = rc.Cmd.Mode
		}
		err = normalizeMySekaiUserFacingError(err, mode, rc.tempBindingNotice())
	}()

	if f.mysekai == nil {
		return nil, usererror.Misconfigured(errors.New("mysekai service unavailable: mysekai controller is not configured"))
	}

	if !rc.svc().mysekaiGate.isModeRegionAllowed(rc.Cmd, regionWithDefault(rc.Cmd.Region)) {
		return rc.svc().mysekaiGate.reject(rc)
	}

	regionStr := rc.RegionStr
	if rc.Cmd.Mode == "mysekai-housing-sk" {
		return f.executeMysekaiHousingSK(rc, regionWithDefault(regionStr))
	}

	if staticMessage, handled, staticErr := f.executeStaticMysekaiMode(rc, regionStr); handled {
		return staticMessage, staticErr
	}

	p := mysekaiUserQueryParams(rc)
	renderCtx, err := f.data.resolveRenderContextWithOptions(rc.Ctx, rc.svc(), rc.Assets(), p, regionStr, rc.Cmd.RegionExplicit, mysekaiRenderContextOptionsForMode(rc.Cmd.Mode))
	if err != nil {
		return nil, err
	}
	if !rc.svc().mysekaiGate.isRegionAllowed(rc.Cmd, renderCtx.Region) {
		return rc.svc().mysekaiGate.reject(rc)
	}

	if err := validateMysekaiSnapshotExpiry(rc, renderCtx); err != nil {
		return nil, err
	}
	return f.executeResolvedMysekaiMode(rc, renderCtx)
}

func mysekaiUserQueryParams(rc *RequestContext) userQueryParams {
	var params userQueryParams
	mergeParams(rc.Cmd.Params, &params)
	if params.Mode == "" {
		params.Mode = "self"
		params.Platform = rc.Platform
		params.PlatformUserID = rc.PlatformUserID
	}
	return params
}

func (f *mysekaiFamily) executeStaticMysekaiMode(rc *RequestContext, region string) (onebot11.Message, bool, error) {
	switch rc.Cmd.Mode {
	case mySekaiConvertRecipeCommand:
		message, err := f.executeMysekaiConvertRecipes(rc, region)
		return message, true, err
	case mySekaiFixtureListCommand:
		query := rendermysekai.FixtureListQuery{Region: region}
		mergeParams(rc.Cmd.Params, &query)
		if !isStaticMySekaiFixtureListQuery(query) {
			return nil, false, nil
		}
		query.Region = defaultMysekaiQueryRegion(query.Region, region)
		data, err := f.mysekai.WithContext(rc.Ctx).RenderFixtureListImage(query)
		message, err := mysekaiRenderedImageResult(rc, data, err)
		return message, true, err
	case mySekaiFixtureDetailCommand:
		query := rendermysekai.FixtureDetailQuery{Region: region, Query: rc.Cmd.Query}
		mergeParams(rc.Cmd.Params, &query)
		query.Region = defaultMysekaiQueryRegion(query.Region, region)
		controller := f.mysekaiFixtureDetailController(rc, query.Region)
		query.WithUserData = controller != nil
		if controller == nil {
			controller = f.mysekai.WithContext(rc.Ctx)
		}
		data, err := controller.RenderFixtureDetailImage(query)
		message, err := mysekaiRenderedImageResult(rc, data, err)
		return message, true, err
	case mySekaiBlueprintTermCommand:
		query := rendermysekai.BlueprintTermQuery{Region: region}
		mergeParams(rc.Cmd.Params, &query)
		query.Region = defaultMysekaiQueryRegion(query.Region, region)
		data, err := f.mysekai.WithContext(rc.Ctx).RenderBlueprintTermImage(query)
		message, err := mysekaiRenderedImageResult(rc, data, err)
		return message, true, err
	case mySekaiDoorUpgradeCommand:
		query := rendermysekai.DoorUpgradeQuery{Region: region, Query: rc.Cmd.Query}
		mergeParams(rc.Cmd.Params, &query)
		if !isStaticMySekaiDoorUpgradeQuery(query) {
			return nil, false, nil
		}
		query.Region = defaultMysekaiQueryRegion(query.Region, region)
		data, err := f.mysekai.WithContext(rc.Ctx).RenderDoorUpgradeImage(query)
		message, err := mysekaiRenderedImageResult(rc, data, err)
		return message, true, err
	default:
		return nil, false, nil
	}
}

func defaultMysekaiQueryRegion(queryRegion, fallback string) string {
	if strings.TrimSpace(queryRegion) == "" {
		return regionWithDefault(fallback)
	}
	return queryRegion
}

func validateMysekaiSnapshotExpiry(rc *RequestContext, renderCtx mySekaiRenderContext) error {
	if !shouldEnforceMysekaiExpiry(rc.Cmd.Mode) || !shouldCheckMysekaiExpiry(rc.Cmd.Params) {
		return nil
	}
	status, err := renderCtx.Controller.SnapshotStatus(renderCtx.Region, time.Now())
	if err != nil {
		return err
	}
	if status.Expired {
		return mysekaiExpiredError(rc, renderCtx, status)
	}
	return nil
}

func (f *mysekaiFamily) executeResolvedMysekaiMode(rc *RequestContext, renderCtx mySekaiRenderContext) (onebot11.Message, error) {
	switch rc.Cmd.Mode {
	case mySekaiShopCommand:
		query := rendermysekai.ShopQuery{}
		mergeParams(rc.Cmd.Params, &query)
		query.Region = renderCtx.Region
		query.Profile = renderCtx.Profile
		query.ResourceBox = f.mysekaiShopResourceBoxes(rc, renderregion.Normalize(renderCtx.Region))
		finishBuild := measurePayloadBuild(rc.Ctx)
		request, err := renderCtx.Controller.BuildShopRequest(query)
		finishBuild()
		if err != nil {
			return nil, err
		}
		if len(request.Shops) == 0 {
			if query.ShowAll {
				return onebot11.Message{onebot11.Text(i18n.T("mysekai.shop.empty"))}, nil
			}
			if request.PassActive != nil && !*request.PassActive {
				return onebot11.Message{onebot11.Text(i18n.T("mysekai.shop.pass_inactive"))}, nil
			}
			return onebot11.Message{onebot11.Text(i18n.T("mysekai.shop.none_buyable"))}, nil
		}
		data, err := renderCtx.Controller.RenderShopRequestImage(request)
		return mysekaiRenderedImageResult(rc, data, err)
	case mySekaiResourceCommand:
		return executeMysekaiResource(rc, renderCtx)
	case mySekaiResourceMapCommand:
		return executeMysekaiResourceMap(rc, renderCtx)
	case mySekaiMapCommand:
		return executeMysekaiMap(rc, renderCtx)
	case mySekaiFixtureListCommand:
		query := rendermysekai.FixtureListQuery{Region: renderCtx.Region}
		mergeParams(rc.Cmd.Params, &query)
		query.Profile = renderCtx.Profile
		data, err := renderCtx.Controller.RenderFixtureListImage(query)
		return mysekaiRenderedImageResult(rc, data, err)
	case mySekaiFirstCraftCommand:
		return executeMysekaiFirstCraft(rc, renderCtx)
	case mySekaiDoorUpgradeCommand:
		query := rendermysekai.DoorUpgradeQuery{Region: renderCtx.Region, Query: rc.Cmd.Query}
		mergeParams(rc.Cmd.Params, &query)
		query.Profile = renderCtx.Profile
		data, err := renderCtx.Controller.RenderDoorUpgradeImage(query)
		return mysekaiRenderedImageResult(rc, data, err)
	case mySekaiMusicRecordCommand:
		query := rendermysekai.MusicRecordQuery{Region: renderCtx.Region}
		mergeParams(rc.Cmd.Params, &query)
		query.Profile = renderCtx.Profile
		data, err := renderCtx.Controller.RenderMusicRecordImage(query)
		return mysekaiRenderedImageResult(rc, data, err)
	case mySekaiPhotoCommand:
		return f.executeMysekaiPhoto(rc, renderCtx)
	case mySekaiInfoPanelCommand:
		return executeMysekaiInfoPanel(rc, renderCtx)
	case mySekaiInfoPanelAllCommand:
		return executeMysekaiInfoPanelAll(rc, renderCtx)
	case mySekaiTalkListCommand:
		query := rendermysekai.TalkListQuery{Region: renderCtx.Region, Query: rc.Cmd.Query}
		mergeParams(rc.Cmd.Params, &query)
		query.Profile = renderCtx.Profile
		data, err := renderCtx.Controller.RenderTalkListImage(query)
		return mysekaiRenderedImageResult(rc, data, err)
	default:
		return nil, unsupportedModeError("mysekai", rc.Cmd.Mode)
	}
}

// executeMysekaiFirstCraft replies with the first-craft summary and, when
// anything is left to draw, the fixture grid.
func executeMysekaiFirstCraft(rc *RequestContext, renderCtx mySekaiRenderContext) (onebot11.Message, error) {
	query := rendermysekai.FirstCraftListQuery{Region: renderCtx.Region}
	mergeParams(rc.Cmd.Params, &query)
	query.Region = renderCtx.Region
	query.Profile = renderCtx.Profile
	finishBuild := measurePayloadBuild(rc.Ctx)
	list, err := renderCtx.Controller.BuildFirstCraftList(query)
	finishBuild()
	if err != nil {
		return nil, err
	}
	summary := onebot11.Text(i18n.LinesText(rendermysekai.FirstCraftSummaryLines(list.Summary)))
	if list.Request == nil {
		return onebot11.Message{summary}, nil
	}
	data, err := renderCtx.Controller.RenderFirstCraftList(list)
	image, err := mysekaiRenderedImageResult(rc, data, err)
	if err != nil {
		return nil, err
	}
	return append(onebot11.Message{summary}, image...), nil
}

// mysekaiFixtureDetailController is the controller with the requester's
// MySekai data for the fixture detail's first-craft tag, or nil when there is
// none to use (not bound, nothing uploaded, another region, any failure): the
// detail itself never needs user data.
func (f *mysekaiFamily) mysekaiFixtureDetailController(rc *RequestContext, region string) *rendermysekai.Controller {
	if rc == nil || f.mysekai == nil || rc.Cmd == nil {
		return nil
	}
	if !rc.svc().mysekaiGate.isModeRegionAllowed(rc.Cmd, region) {
		return nil
	}
	renderCtx, err := f.data.resolveRenderContextWithOptions(rc.Ctx, rc.svc(), rc.Assets(), mysekaiUserQueryParams(rc), region, rc.Cmd.RegionExplicit, mySekaiRenderContextOptions{
		PreferMySekaiPayload: true,
		MySekaiPayloadOnly:   true,
	})
	if err != nil || renderCtx.Controller == nil || renderCtx.Binding == nil {
		return nil
	}
	if !strings.EqualFold(renderCtx.Region, region) {
		return nil
	}
	return renderCtx.Controller
}

func executeMysekaiResource(rc *RequestContext, renderCtx mySekaiRenderContext) (onebot11.Message, error) {
	hasRemaining, err := mysekaiMapHasRemainingMaterials(renderCtx, rc.Cmd.Params)
	if err != nil {
		return nil, err
	}
	if !hasRemaining {
		return mysekaiNoRemainingMaterialMessage(renderCtx.Region), nil
	}
	query := rendermysekai.ResourceQuery{Region: renderCtx.Region}
	mergeParams(rc.Cmd.Params, &query)
	query.Profile = renderCtx.Profile
	data, err := renderCtx.Controller.RenderResourceImage(query)
	return mysekaiRenderedImageResult(rc, data, err)
}

func executeMysekaiResourceMap(rc *RequestContext, renderCtx mySekaiRenderContext) (onebot11.Message, error) {
	resourceQuery := rendermysekai.ResourceQuery{Region: renderCtx.Region}
	mergeParams(rc.Cmd.Params, &resourceQuery)
	resourceQuery.Profile = renderCtx.Profile
	mapQuery := rendermysekai.MapQuery{Region: renderCtx.Region}
	mergeParams(rc.Cmd.Params, &mapQuery)
	mapPayload, err := buildMysekaiMapPayload(rc.Ctx, renderCtx.Controller, mapQuery)
	if err != nil {
		return nil, err
	}
	if mysekaiMapHasNoRemainingResources(mapQuery, mapPayload) {
		return mysekaiNoRemainingMaterialMessage(renderCtx.Region), nil
	}
	return executeConcurrentMessages(
		rc.Ctx,
		mysekaiResourceMessageJob(rc, renderCtx, resourceQuery),
		mysekaiMapMessageJob(rc, renderCtx, mapPayload),
	)
}

func buildMysekaiMapPayload(ctx context.Context, controller *rendermysekai.Controller, query rendermysekai.MapQuery) (*drawing.MysekaiMsrMapRequest, error) {
	finishBuild := measurePayloadBuild(ctx)
	payload, err := controller.BuildMapRequest(query)
	finishBuild()
	return payload, err
}

func mysekaiMapHasNoRemainingResources(query rendermysekai.MapQuery, payload *drawing.MysekaiMsrMapRequest) bool {
	showHarvested := query.ShowHarvested != nil && *query.ShowHarvested
	return !showHarvested && !rendermysekai.MapRequestHasRemainingHarvestResources(payload)
}

func mysekaiResourceMessageJob(rc *RequestContext, renderCtx mySekaiRenderContext, query rendermysekai.ResourceQuery) concurrentMessageJob {
	return func(ctx context.Context) (onebot11.Message, error) {
		data, err := renderCtx.Controller.WithContext(ctx).RenderResourceImage(query)
		return mysekaiRenderedImageResultWithContext(ctx, rc, data, err)
	}
}

func mysekaiMapMessageJob(rc *RequestContext, renderCtx mySekaiRenderContext, payload *drawing.MysekaiMsrMapRequest) concurrentMessageJob {
	return func(ctx context.Context) (onebot11.Message, error) {
		data, err := renderCtx.Controller.WithContext(ctx).RenderMapRequestImage(payload)
		return mysekaiRenderedImageResultWithContext(ctx, rc, data, err)
	}
}

func executeMysekaiMap(rc *RequestContext, renderCtx mySekaiRenderContext) (onebot11.Message, error) {
	query := rendermysekai.MapQuery{Region: renderCtx.Region}
	mergeParams(rc.Cmd.Params, &query)
	mapPayload, err := buildMysekaiMapPayload(rc.Ctx, renderCtx.Controller, query)
	if err != nil {
		return nil, err
	}
	if mysekaiMapHasNoRemainingResources(query, mapPayload) {
		return mysekaiNoRemainingMaterialMessage(renderCtx.Region), nil
	}
	data, err := renderCtx.Controller.RenderMapRequestImage(mapPayload)
	message, err := mysekaiRenderedImageResult(rc, data, err)
	if err != nil {
		return nil, err
	}
	return append(message, onebot11.At(rc.PlatformUserID)), nil
}

func (f *mysekaiFamily) executeMysekaiPhoto(rc *RequestContext, renderCtx mySekaiRenderContext) (onebot11.Message, error) {
	query := rendermysekai.PhotoQuery{Region: renderCtx.Region}
	mergeParams(rc.Cmd.Params, &query)
	result, err := renderCtx.Controller.ResolvePhoto(query)
	if err != nil {
		return nil, err
	}
	data, err := f.sekaiAPI.WithContext(rc.Ctx).GetMySekaiImage(result.Region, result.ImagePath)
	if err != nil {
		return nil, mysekaiPhotoFetchError(err)
	}
	image, err := rc.svc().images.imageMessage(rc.Ctx, data, BotModulePJSK)
	if err != nil {
		return nil, err
	}
	return append(image, onebot11.Text(i18n.T("mysekai.photo.taken_at", i18n.Data{"Time": mysekaiPhotoTime(rc, renderCtx.HarukiUserID, result.ObtainedAt)}))), nil
}

func mysekaiPhotoTime(rc *RequestContext, harukiUserID int, obtainedAt time.Time) i18n.Message {
	if obtainedAt.IsZero() {
		return i18n.FormatUserTime(obtainedAt, nil)
	}
	timeZone := rc.svc().prefs.timeZone(rc.Ctx, harukiUserID)
	loc, _ := displaytime.LoadLocation(timeZone)
	return i18n.FormatUserTime(obtainedAt, loc)
}

// mysekaiShopResourceBoxes resolves mysekai_shop resource boxes through the
// region's education provider (the MySekai master store has no resource
// boxes). nil when the region has no provider.
func (f *mysekaiFamily) mysekaiShopResourceBoxes(rc *RequestContext, region renderregion.Value) func(int) []rendermysekai.ShopResource {
	if rc == nil {
		return nil
	}
	source := f.masterdata.ForRegion(region)
	if source == nil {
		return nil
	}
	education := source.Education()
	if education == nil {
		return nil
	}
	ctx := rc.Ctx
	return func(resourceBoxID int) []rendermysekai.ShopResource {
		box := education.GetResourceBoxByPurpose(ctx, "mysekai_shop", resourceBoxID)
		if box == nil {
			return nil
		}
		out := make([]rendermysekai.ShopResource, 0, len(box.Details))
		for _, detail := range box.Details {
			out = append(out, rendermysekai.ShopResource{
				ResourceType: detail.ResourceType,
				ResourceID:   detail.ResourceID,
				Quantity:     detail.ResourceQuantity,
			})
		}
		return out
	}
}

func mysekaiRenderedImageResult(rc *RequestContext, image drawing.ImageResult, err error) (onebot11.Message, error) {
	return mysekaiRenderedImageResultWithContext(rc.Ctx, rc, image, err)
}

func mysekaiRenderedImageResultWithContext(ctx context.Context, rc *RequestContext, image drawing.ImageResult, err error) (onebot11.Message, error) {
	if err != nil {
		return nil, err
	}
	return rc.svc().images.renderedImageMessage(ctx, image)
}
