package music

import (
	"errors"
	"fmt"
	"iter"
	"maps"
	"slices"
	"sort"
	"strings"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/assets"
	"haruki-cloud/internal/pjsk/render/common"
	"haruki-cloud/internal/pjsk/render/masterdata"
	"haruki-cloud/utils/usererror"
)

func (c *Controller) ResolveMusicCoverByTitleOrAlias(query Query) (*CoverResult, error) {
	if c == nil {
		return nil, usererror.Misconfigured(errors.New("music controller is not configured"))
	}
	region, source, builder, err := c.resolveBuilder(query.Region)
	if err != nil {
		return nil, err
	}
	allowUnreleased := c.shouldAllowLookupLeaks(query.Region, query.AllowUnreleased)
	musicInfo, err := c.resolveMusicTitleQuery(source, query.Query, allowUnreleased)
	if err != nil {
		return nil, fmt.Errorf("failed to search music by title or alias: %w", err)
	}

	jacketPath := builder.BuildMusicJacketPath(musicInfo.AssetBundleName, region)
	if strings.TrimSpace(jacketPath) == "" {
		return nil, usererror.New(usererror.CodeNotFound, i18n.M("music.no_jacket"))
	}

	return &CoverResult{
		Music: &masterdata.Music{
			ID:                 musicInfo.ID,
			Seq:                musicInfo.Seq,
			ReleaseConditionID: musicInfo.ReleaseConditionID,
			Categories:         slices.Clone(musicInfo.Categories),
			Title:              builder.buildDisplayMusicTitle(musicInfo, region),
			Pronunciation:      musicInfo.Pronunciation,
			Lyricist:           musicInfo.Lyricist,
			Composer:           musicInfo.Composer,
			Arranger:           musicInfo.Arranger,
			DancerCount:        musicInfo.DancerCount,
			SelfDancerCount:    musicInfo.SelfDancerCount,
			AssetBundleName:    musicInfo.AssetBundleName,
			PublishedAt:        musicInfo.PublishedAt,
			DigitizedAt:        musicInfo.DigitizedAt,
			IsFullLength:       musicInfo.IsFullLength,
		},
		JacketPath: jacketPath,
	}, nil
}

// BuildMusicDetailRequest builds the song detail payload. Its stages are
// traced separately (music.detail_*) so the part of payload.build not spent
// in the database is attributable; the stage timings are inclusive of any
// database or asset reads they make.
func (c *Controller) BuildMusicDetailRequest(query Query) (*drawing.MusicDetailRequest, error) {
	ctx := c.contextOrBackground()
	finishResolve := commandtrace.MeasureOperation(ctx, "music.detail_resolve_source")
	region, source, builder, err := c.resolveBuilder(query.Region)
	finishResolve()
	if err != nil {
		return nil, err
	}
	if IsCustomChartIDQuery(query.Query) {
		return c.buildCustomMusicDetailRequest(query, source, builder, region)
	}
	allowUnreleased := c.shouldAllowLookupLeaks(query.Region, query.AllowUnreleased)
	finishParse := commandtrace.MeasureOperation(ctx, "music.detail_query_parse")
	searcher := c.newSearchService(source, allowUnreleased)
	info, err := searcher.parser.Parse(query.Query)
	finishParse()
	if err != nil {
		return nil, fmt.Errorf("failed to search music: %w", err)
	}
	if info != nil && strings.TrimSpace(info.Difficulty) == "" && strings.TrimSpace(query.Difficulty) != "" {
		info.Diff = normalizeDifficulty(query.Difficulty)
		info.Difficulty = info.Diff
	}
	finishSearch := commandtrace.MeasureOperation(ctx, "music.detail_search")
	musicInfo, err := searcher.SearchInfo(info)
	finishSearch()
	if err != nil {
		return nil, fmt.Errorf("failed to search music: %w", err)
	}
	finishBase := commandtrace.MeasureOperation(ctx, "music.detail_base_build")
	req, err := builder.BuildMusicDetailRequest(musicInfo, region)
	finishBase()
	if err != nil {
		return nil, err
	}
	finishAliases := commandtrace.MeasureOperation(ctx, "music.detail_aliases")
	c.appendApprovedMusicAliases(req, musicInfo.ID)
	finishAliases()
	var difficulty string
	if info != nil {
		difficulty = info.Difficulty
	}
	c.enrichMusicDetailRequest(req, region, source, builder, musicInfo, difficulty)
	return req, nil
}

func (c *Controller) RenderMusicDetailImage(query Query) (drawing.ImageResult, error) {
	if c == nil {
		return drawing.ImageResult{}, drawing.ErrNotConfigured
	}
	return common.RenderImage(c.contextOrBackground(), c.drawing, c.BuildMusicDetailRequest, query, c.drawing.GenerateMusicDetailImage)
}

func (c *Controller) BuildMusicBriefListRequest(query BriefListQuery) (*drawing.MusicBriefListRequest, error) {
	region, _, builder, err := c.resolveBuilder(query.Region)
	if err != nil {
		return nil, err
	}
	var payload *drawing.MusicBriefListRequest
	switch {
	case len(query.Items) > 0:
		payload, err = builder.BuildMusicBriefListRequestFromItems(query.Items, region)
	case len(query.MusicIDs) > 0:
		payload, err = builder.BuildMusicBriefListRequest(query.MusicIDs, query.Difficulty, region)
	default:
		return nil, usererror.Misuse(i18n.M("music.query_required"))
	}
	if err != nil {
		return nil, err
	}
	payload.Title = query.Title
	payload.TitleStyle = query.TitleStyle
	payload.TitleShadow = query.TitleShadow
	return payload, nil
}

func (c *Controller) RenderMusicBriefListImage(query BriefListQuery) (drawing.ImageResult, error) {
	if c == nil {
		return drawing.ImageResult{}, drawing.ErrNotConfigured
	}
	return common.RenderImage(c.contextOrBackground(), c.drawing, c.BuildMusicBriefListRequest, query, c.drawing.GenerateMusicBriefListImage)
}

func (c *Controller) BuildMusicListRequest(query ListQuery) (*drawing.MusicListRequest, error) {
	return c.buildMusicListRequest(query, c.musicListOptions(query))
}

func (c *Controller) buildMusicListRequest(query ListQuery, options musicListBuildOptions) (*drawing.MusicListRequest, error) {
	region, source, builder, err := c.resolveBuilder(query.Region)
	if err != nil {
		return nil, err
	}
	if query.Owned != nil && options.ownedIDs == nil {
		return nil, usererror.Setup(i18n.M("music.collection.missing_data"))
	}
	filterMusicID, keyword, err := c.resolveMusicListKeywordFilter(source, query.Keyword, options.includeLeaks)
	if err != nil {
		return nil, err
	}
	var list []map[string]any
	var jackets map[int]string
	if len(query.Items) > 0 {
		list, jackets = c.buildMusicListEntriesFromItems(source, builder, region, options.difficulty, query.Items, options.includeLeaks)
	} else {
		list, jackets = buildFilteredMusicListEntries(source, builder, region, options, filterMusicID, keyword)
	}

	if err := c.contextOrBackground().Err(); err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, usererror.New(usererror.CodeNotFound, i18n.M("music.no_match"))
	}

	sortMusicListEntries(list)
	if options.difficulty == "" {
		options.difficulty = normalizedDifficultyValue(list[0]["difficulty_type"])
	}

	// The jacket index has one key per displayed song, including missing
	// jackets. Only send scores for those songs and count each ID once.
	songIDs := maps.Keys(jackets)
	req := &drawing.MusicListRequest{
		UserResults:          drawingMusicListUserResults(options.userResults, songIDs),
		MusicList:            list,
		JacketsPathList:      jackets,
		RequiredDifficulties: options.difficulty,
		Profile:              c.resolveMusicListProfileForQuery(query, region),
		Title:                query.Title,
		TitleStyle:           query.TitleStyle,
		TitleShadow:          query.TitleShadow,
	}
	if len(req.UserResults) > 0 {
		req.PlayResultIconPathMap = c.buildPlayResultIconMap(region)
	}
	if options.ownedIDs != nil {
		req.Collection = musicCollectionSummary(source, songIDs, options.ownedIDs)
	}
	return req, nil
}

type musicListBuildOptions struct {
	difficulty   string
	levels       LevelRange
	resultFilter string
	userResults  map[int]string
	ownedIDs     map[int]bool
	ownedFilter  *bool
	includeLeaks bool
}

func (c *Controller) musicListOptions(query ListQuery) musicListBuildOptions {
	options := musicListBuildOptions{resultFilter: normalizeMusicListResultFilter(query.ResultFilter), includeLeaks: query.IncludeLeaks}
	if query.Full {
		options.resultFilter = ""
	}
	if strings.TrimSpace(query.Difficulty) != "" || len(query.Items) == 0 {
		options.difficulty = normalizeDifficulty(query.Difficulty)
	}
	options.levels = normalizedMusicListLevels(query)
	var fallbackResults map[int]string
	if !query.Full {
		fallbackResults = c.buildUserResults(options.difficulty)
		options.userResults = buildMusicListUserResults(query.UserResults, fallbackResults)
		if len(query.Items) == 0 {
			options.ownedIDs = ownedMusicIDs(c.currentSnapshot())
			options.ownedFilter = query.Owned
		}
	}
	if options.ownedIDs != nil {
		options.includeLeaks = false
	} else if !options.includeLeaks && c.shouldIncludeMusicListLeaks(query, fallbackResults, options.resultFilter) {
		options.includeLeaks = true
	}
	return options
}

func normalizedMusicListLevels(query ListQuery) LevelRange {
	if query.Level > 0 {
		level := ChartLevel{Number: query.Level, IsPlus: query.LevelPlus}
		return LevelRange{Min: level, Max: level}
	}
	minimum := ChartLevel{Number: query.LevelMin, IsPlus: query.LevelMinPlus}
	maximum := ChartLevel{Number: query.LevelMax, IsPlus: query.LevelMaxPlus}
	return NewLevelRange(minimum, maximum)
}

func (c *Controller) shouldIncludeMusicListLeaks(query ListQuery, fallbackResults map[int]string, resultFilter string) bool {
	return c.resolveRegion(query.Region) != renderregion.JP &&
		(query.Full || query.DetailedProfile == nil) &&
		(query.Full || len(query.UserResults) == 0) &&
		len(fallbackResults) == 0 && resultFilter == ""
}

func buildFilteredMusicListEntries(source DataSource, builder *Builder, region renderregion.Value, options musicListBuildOptions, filterMusicID *int, keyword string) ([]map[string]any, map[int]string) {
	list := make([]map[string]any, 0)
	jackets := make(map[int]string)
	now := currentMusicVisibilityTime()
	var musics []*masterdata.Music
	if filterMusicID != nil {
		if musicInfo, err := source.GetMusicByID(*filterMusicID); err == nil && musicInfo != nil {
			musics = []*masterdata.Music{musicInfo}
		}
	} else {
		musics = source.GetMusics()
	}
	candidates := make([]*masterdata.Music, 0, len(musics))
	for _, musicInfo := range musics {
		if matchesMusicListMetadata(source, musicInfo, now, options, keyword, filterMusicID != nil) {
			candidates = append(candidates, musicInfo)
		}
	}
	if keyword == "" && len(candidates) > 1 {
		preloadMusicDifficulties(source)
	}
	tasks := make([]func(*assets.AssetHelper), 0, len(candidates))
	visible := make([]*masterdata.Music, 0, len(candidates))
	for _, musicInfo := range candidates {
		level := builder.GetDifficultyLevel(musicInfo.ID, options.difficulty)
		if !matchesMusicListOptions(musicInfo.ID, level, options) {
			continue
		}
		entry := musicListEntry(musicInfo, options.difficulty, level)
		if options.ownedIDs != nil {
			entry["is_owned"] = options.ownedIDs[musicInfo.ID]
		}
		list = append(list, entry)
		visible = append(visible, musicInfo)
		tasks = append(tasks, func(helper *assets.AssetHelper) {
			clone := *builder
			clone.assets = helper
			clone.BuildMusicJacketPath(musicInfo.AssetBundleName, region)
		})
	}
	if err := builder.assets.Prefetch(tasks); err != nil {
		return nil, nil
	}
	for _, musicInfo := range visible {
		jackets[musicInfo.ID] = builder.BuildMusicJacketPath(musicInfo.AssetBundleName, region)
	}
	return list, jackets
}

func matchesMusicListMetadata(source DataSource, musicInfo *masterdata.Music, now int64, options musicListBuildOptions, keyword string, resolvedID bool) bool {
	if options.ownedIDs != nil {
		if !isPermanentMusicAt(source, musicInfo, now) {
			return false
		}
		if options.ownedFilter != nil && options.ownedIDs[musicInfo.ID] != *options.ownedFilter {
			return false
		}
	} else if musicInfo == nil || (!options.includeLeaks && !isMusicVisibleAt(musicInfo, now)) {
		return false
	}
	return resolvedID || keyword == "" || matchesMusicKeyword(source, musicInfo, keyword)
}

func matchesMusicListOptions(musicID int, level ChartLevel, options musicListBuildOptions) bool {
	return options.levels.Contains(level) && matchesMusicListResultFilter(options.resultFilter, options.userResults[musicID])
}

func musicListEntry(info *masterdata.Music, difficulty string, level ChartLevel) map[string]any {
	entry := map[string]any{
		"id": info.ID, "difficulty": level.Number, "difficulty_type": difficulty,
		"release_at": musicListDisplayOrder(info),
	}
	if level.IsPlus {
		entry["is_plus"] = true
	}
	return entry
}

func musicListEntryLevel(entry map[string]any) ChartLevel {
	number, _ := entry["difficulty"].(int)
	plus, _ := entry["is_plus"].(bool)
	return ChartLevel{Number: number, IsPlus: plus}
}

func sortMusicListEntries(list []map[string]any) {
	sort.Slice(list, func(i, j int) bool {
		difficultyI := normalizedDifficultyValue(list[i]["difficulty_type"])
		difficultyJ := normalizedDifficultyValue(list[j]["difficulty_type"])
		if difficultyI != difficultyJ {
			return difficultyOrder(difficultyI) < difficultyOrder(difficultyJ)
		}
		if comparison := musicListEntryLevel(list[i]).Compare(musicListEntryLevel(list[j])); comparison != 0 {
			return comparison < 0
		}
		orderI, _ := list[i]["release_at"].(int64)
		orderJ, _ := list[j]["release_at"].(int64)
		if orderI != orderJ {
			return orderI < orderJ
		}
		idI, _ := list[i]["id"].(int)
		idJ, _ := list[j]["id"].(int)
		return idI < idJ
	})
}

func drawingMusicListUserResults(userResults map[int]string, songIDs iter.Seq[int]) map[int]any {
	result := make(map[int]any)
	for id := range songIDs {
		if value, ok := userResults[id]; ok {
			result[id] = value
		}
	}
	return result
}

func (c *Controller) buildMusicListEntriesFromItems(source DataSource, builder *Builder, region renderregion.Value, difficulty string, items []ListItemQuery, includeLeaks bool) ([]map[string]any, map[int]string) {
	now := currentMusicVisibilityTime()
	list := make([]map[string]any, 0, len(items))
	jackets := make(map[int]string, len(items))
	seen := make(map[string]struct{}, len(items))
	metadataBuilder := *builder
	metadataBuilder.assets = nil
	tasks := make([]func(*assets.AssetHelper), 0, len(items))
	visible := make([]*masterdata.Music, 0, len(items))

	for _, item := range items {
		entry, _, seenKey, ok := buildMusicListItemEntry(source, &metadataBuilder, region, difficulty, item, includeLeaks, now)
		if !ok {
			continue
		}
		if _, duplicate := seen[seenKey]; duplicate {
			continue
		}

		seen[seenKey] = struct{}{}
		list = append(list, entry)
		musicInfo, err := source.GetMusicByID(item.MusicID)
		if err != nil || musicInfo == nil {
			continue
		}
		visible = append(visible, musicInfo)
		tasks = append(tasks, func(helper *assets.AssetHelper) {
			clone := *builder
			clone.assets = helper
			clone.BuildMusicJacketPath(musicInfo.AssetBundleName, region)
		})
	}
	if err := builder.assets.Prefetch(tasks); err != nil {
		return nil, nil
	}
	for _, musicInfo := range visible {
		jackets[musicInfo.ID] = builder.BuildMusicJacketPath(musicInfo.AssetBundleName, region)
	}
	return list, jackets
}

func buildMusicListItemEntry(source DataSource, builder *Builder, region renderregion.Value, defaultDifficulty string, item ListItemQuery, includeLeaks bool, now int64) (map[string]any, string, string, bool) {
	if item.MusicID <= 0 {
		return nil, "", "", false
	}
	musicInfo, err := source.GetMusicByID(item.MusicID)
	if err != nil || musicInfo == nil || (!includeLeaks && !isMusicVisibleAt(musicInfo, now)) {
		return nil, "", "", false
	}
	difficulty := listItemDifficulty(defaultDifficulty, item.Difficulty)
	level := ChartLevel{Number: item.Level, IsPlus: item.IsPlus}
	if level.Number <= 0 {
		level = builder.GetDifficultyLevel(musicInfo.ID, difficulty)
	}
	if level.Number <= 0 {
		return nil, "", "", false
	}
	entry := musicListEntry(musicInfo, difficulty, level)
	seenKey := fmt.Sprintf("%d:%s", item.MusicID, difficulty)
	jacket := builder.BuildMusicJacketPath(musicInfo.AssetBundleName, region)
	return entry, jacket, seenKey, true
}

func listItemDifficulty(defaultDifficulty string, itemDifficulty string) string {
	if strings.TrimSpace(itemDifficulty) == "" {
		return defaultDifficulty
	}
	return normalizeDifficulty(itemDifficulty)
}

func (c *Controller) RenderMusicListImage(query ListQuery) (drawing.ImageResult, error) {
	if c == nil || c.drawing == nil {
		return drawing.ImageResult{}, drawing.ErrNotConfigured
	}
	finishBuild := commandtrace.MeasureOperation(c.contextOrBackground(), payloadBuildStage)
	options := c.musicListOptions(query)
	payload, err := c.buildMusicListRequest(query, options)
	finishBuild()
	if err != nil {
		return drawing.ImageResult{}, err
	}
	return c.drawing.GenerateMusicListImage(payload, query.ShowID, options.includeLeaks)
}

func buildMusicListUserResults(primary map[int]string, fallback map[int]string) map[int]string {
	if len(primary) == 0 && len(fallback) == 0 {
		return nil
	}
	result := make(map[int]string, len(primary)+len(fallback))
	for musicID, value := range fallback {
		result[musicID] = normalizeMusicListResultValue(value)
	}
	for musicID, value := range primary {
		result[musicID] = normalizeMusicListResultValue(value)
	}
	return result
}

func normalizeMusicListResultFilter(value string) string {
	normalized := strings.ToLower(strings.TrimSpace(value))
	switch normalized {
	case "ap", "fc", "clear", "not_ap", "not_fc", "not_clear":
		return normalized
	default:
		return ""
	}
}

func normalizeMusicListResultValue(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "ap":
		return "ap"
	case "fc":
		return "fc"
	case "clear":
		return "clear"
	default:
		return "not_clear"
	}
}

func matchesMusicListResultFilter(filter string, result string) bool {
	switch normalizeMusicListResultFilter(filter) {
	case "ap":
		return normalizeMusicListResultValue(result) == "ap"
	case "fc":
		status := normalizeMusicListResultValue(result)
		return status == "fc" || status == "ap"
	case "clear":
		return normalizeMusicListResultValue(result) != "not_clear"
	case "not_ap":
		return normalizeMusicListResultValue(result) != "ap"
	case "not_fc":
		switch normalizeMusicListResultValue(result) {
		case "ap", "fc":
			return false
		default:
			return true
		}
	case "not_clear":
		return normalizeMusicListResultValue(result) == "not_clear"
	default:
		return true
	}
}
