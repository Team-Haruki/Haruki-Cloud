package handler

import (
	"errors"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/parser"
	rendermusic "haruki-cloud/internal/pjsk/render/music"
	rendersnapshot "haruki-cloud/internal/pjsk/render/snapshot"
	"haruki-cloud/utils/usererror"
)

func (sekaiHandlers) MusicListHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "music/list",
		Commands: []string{
			"/歌曲列表", "/歌曲一览", "/乐曲列表", "/乐曲一览", "/难度排行", "/定数表", "/歌曲定数", "/查乐曲", "/music-list", "/pjsk music list",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			args := strings.TrimSpace(ctx.GetArgs())
			params, err := newSelfQueryParamsMap(ctx)
			if err != nil {
				return nil, err
			}
			if full, cleaned := extractMusicListFullFlag(args); full {
				args = cleaned
				params["full"] = true
			}
			if resultFilter, cleaned, ok := extractMusicListResultFilter(args); ok {
				args = cleaned
				params["result_filter"] = resultFilter
			}
			if diff, cleaned := extractMusicDifficulty(args); diff != "" {
				args = cleaned
				params["difficulty"] = diff
			}
			if levelParams, cleaned, ok := extractMusicListLevelArgs(args); ok {
				args = cleaned
				for key, value := range levelParams {
					params[key] = value
				}
			}
			if strings.TrimSpace(args) != "" {
				return nil, usererror.Unrecognized()
			}
			ctx.SetArgs(args)
			return makeCommandRequestWithParams(ctx, parser.ModuleMusic, "music-list", params), nil
		},
	}, func(fs *commandFamilies) *musicFamily { return fs.music }, (*musicFamily).executeMusic)
}

func (sekaiHandlers) MusicRewardsHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "music/rewards",
		Commands: []string{
			"/曲目奖励", "/歌曲奖励", "/music rewards", "/music-rewards", "/pjsk music rewards",
			"/打歌奖励", "/歌曲挖矿", "/打歌挖矿", "/pjsk 曲目奖励",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			params, err := newSelfQueryParamsMap(ctx)
			if err != nil {
				return nil, err
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleMusic, "music-rewards", params), nil
		},
	}, func(fs *commandFamilies) *musicFamily { return fs.music }, (*musicFamily).executeMusic)
}

func (sekaiHandlers) MusicProgressHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "music/progress",
		Commands: []string{
			"/打歌进度", "/歌曲进度", "/打歌信息", "/pjsk进度", "/progress", "/music-progress", "/pjsk music progress", "/pjsk progress",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			args := strings.TrimSpace(ctx.GetArgs())
			params, err := newSelfQueryParamsMap(ctx)
			if err != nil {
				return nil, err
			}
			if diff, cleaned := extractMusicDifficulty(args); diff != "" {
				ctx.SetArgs(cleaned)
				params["difficulty"] = diff
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleMusic, "music-progress", params), nil
		},
	}, func(fs *commandFamilies) *musicFamily { return fs.music }, (*musicFamily).executeMusic)
}

func (sekaiHandlers) SongHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "music",
		Commands: []string{
			"/pjsk song", "/pjsk music", "/song", "/music",
			"/查曲", "/查歌", "/歌曲", "/查歌曲",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			query := strings.TrimSpace(ctx.GetArgs())
			if query == "" {
				return nil, usererror.Misuse(i18n.M("music.query_required"))
			}
			if diff, cleaned := extractMusicDifficulty(query); diff != "" {
				ctx.SetArgs(cleaned)
				return makeCommandRequestWithParams(ctx, parser.ModuleMusic, musicDetailCommand, map[string]any{
					"difficulty": diff,
				}), nil
			}
			return makeCommandRequest(ctx, parser.ModuleMusic, musicDetailCommand), nil
		},
	}, func(fs *commandFamilies) *musicFamily { return fs.music }, (*musicFamily).executeMusic)
}

func (sekaiHandlers) NoteNumHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "music/note-count",
		Commands: []string{
			"/pjsk note num", "/pjsk note count",
			"/物量", "/查物量",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			args := strings.TrimSpace(ctx.GetArgs())
			params := map[string]any{}
			if diff, cleaned := extractMusicDifficulty(args); diff != "" {
				args = cleaned
				params["difficulty"] = diff
			}
			args = strings.TrimSpace(args)
			noteCount, err := strconv.Atoi(args)
			if err != nil {
				return nil, usererror.Misuse(i18n.M("music.note_count.required"))
			}
			ctx.SetArgs(args)
			params["note_count"] = noteCount
			return makeCommandRequestWithParams(ctx, parser.ModuleMusic, "music-note-count", params), nil
		},
	}, func(fs *commandFamilies) *musicFamily { return fs.music }, (*musicFamily).executeMusic)
}

func (sekaiHandlers) BPMHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "music/bpm",
		Commands: []string{
			"/pjsk bpm", "/查bpm", "/查BPM",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			query := strings.TrimSpace(ctx.GetArgs())
			if query == "" {
				return nil, usererror.Misuse(i18n.M("music.bpm.query_required"))
			}
			params := map[string]any{}
			if diff, cleaned := extractMusicDifficulty(query); diff != "" {
				query = cleaned
				params["difficulty"] = diff
			}
			query = strings.TrimSpace(query)
			if query == "" {
				return nil, usererror.Misuse(i18n.M("music.bpm.query_required"))
			}
			ctx.SetArgs(query)
			return makeCommandRequestWithParams(ctx, parser.ModuleMusic, "music-bpm-detail", params), nil
		},
	}, func(fs *commandFamilies) *musicFamily { return fs.music }, (*musicFamily).executeMusic)
}

func (sekaiHandlers) BPMSearchHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "music/bpm-search",
		Commands: []string{
			"/bpms", "/bpm搜索", "/BPM搜索", "/pjsk bpms", "/pjsk bpm search",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			query := strings.TrimSpace(ctx.GetArgs())
			if query == "" {
				return nil, usererror.Misuse(i18n.M("music.bpm.value_required"))
			}
			params := map[string]any{}
			if diff, cleaned := extractMusicDifficulty(query); diff != "" {
				query = cleaned
				params["difficulty"] = diff
			}
			query = strings.TrimSpace(query)
			bpmValue, err := strconv.ParseFloat(query, 64)
			if err != nil || bpmValue <= 0 {
				return nil, usererror.BadParam(query, i18n.M("music.bpm.value_invalid"))
			}
			ctx.SetArgs(query)
			params["bpm"] = bpmValue
			return makeCommandRequestWithParams(ctx, parser.ModuleMusic, "music-bpm", params), nil
		},
	}, func(fs *commandFamilies) *musicFamily { return fs.music }, (*musicFamily).executeMusic)
}

func (sekaiHandlers) MusicCoverHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "music/cover",
		Commands: []string{
			"/pjsk music cover",
			"/查曲绘", "/曲绘",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			query := strings.TrimSpace(ctx.GetArgs())
			if query == "" {
				return nil, usererror.Misuse(i18n.M("music.query_required"))
			}
			return makeCommandRequest(ctx, parser.ModuleMusic, "music-cover"), nil
		},
	}, func(fs *commandFamilies) *musicFamily { return fs.music }, (*musicFamily).executeMusic)
}

func extractMusicListResultFilter(args string) (string, string, bool) {
	tokens := strings.Fields(strings.TrimSpace(args))
	for idx, token := range tokens {
		if filter := normalizeMusicListResultFilterToken(token); filter != "" {
			return filter, joinMusicListTokensExcluding(tokens, idx), true
		}
	}
	return "", strings.TrimSpace(args), false
}

func normalizeMusicListResultFilterToken(token string) string {
	normalized := strings.ToLower(strings.TrimSpace(token))
	normalized = strings.ReplaceAll(normalized, "_", "")
	normalized = strings.ReplaceAll(normalized, "-", "")
	normalized = strings.ReplaceAll(normalized, " ", "")
	switch normalized {
	case "ap", "已ap", "已allperfect", "已全perfect", "已全p": //copylint:ignore 解析关键字
		return "ap"
	case "fc", "已fc", "已fullcombo": //copylint:ignore 解析关键字
		return "fc"
	case "clear", "已完成", "已clear", "已通关": //copylint:ignore 解析关键字
		return "clear"
	case "未ap", "未allperfect", "未全perfect", "未全p", "notap": //copylint:ignore 解析关键字
		return "not_ap"
	case "未fc", "未fullcombo", "notfc": //copylint:ignore 解析关键字
		return "not_fc"
	case "未完成", "未clear", "未通关", "notclear": //copylint:ignore 解析关键字
		return "not_clear"
	default:
		return ""
	}
}

func extractMusicListFullFlag(args string) (bool, string) {
	fields := strings.Fields(strings.TrimSpace(args))
	if len(fields) == 0 {
		return false, strings.TrimSpace(args)
	}

	full := false
	remaining := make([]string, 0, len(fields))
	for _, field := range fields {
		switch strings.ToLower(strings.TrimSpace(field)) {
		case "full", "-f", "--full", "全部": //copylint:ignore 解析关键字
			full = true
		default:
			remaining = append(remaining, field)
		}
	}
	return full, strings.TrimSpace(strings.Join(remaining, " "))
}

func extractMusicDifficulty(args string) (string, string) {
	return rendermusic.ExtractMusicDifficulty(args)
}

func extractMusicListLevelArgs(args string) (map[string]any, string, bool) {
	tokens := strings.Fields(strings.TrimSpace(args))
	for i := 0; i+2 < len(tokens); i++ {
		left, okLeft := parseMusicListExactLevelToken(tokens[i])
		right, okRight := parseMusicListExactLevelToken(tokens[i+2])
		if !okLeft || !okRight || !isMusicListRangeSeparatorToken(tokens[i+1]) {
			continue
		}
		values := []int{left, right}
		sort.Ints(values)
		return map[string]any{
			"level_min": values[0],
			"level_max": values[1],
		}, joinMusicListTokensExcluding(tokens, i, i+1, i+2), true
	}

	for i := 0; i+1 < len(tokens); i++ {
		left, okLeft := parseMusicListExactLevelToken(tokens[i])
		right, okRight := parseMusicListExactLevelToken(tokens[i+1])
		if !okLeft || !okRight {
			continue
		}
		values := []int{left, right}
		sort.Ints(values)
		return map[string]any{
			"level_min": values[0],
			"level_max": values[1],
		}, joinMusicListTokensExcluding(tokens, i, i+1), true
	}

	for i, token := range tokens {
		levelParams, ok := parseMusicListLevelToken(strings.TrimSpace(token))
		if !ok {
			continue
		}
		return levelParams, joinMusicListTokensExcluding(tokens, i), true
	}
	return nil, strings.TrimSpace(args), false
}

func parseMusicListLevelToken(token string) (map[string]any, bool) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, false
	}
	if exact, ok := parseMusicListExactLevelToken(token); ok {
		return map[string]any{"level": exact}, true
	}

	if left, right, ok := parseMusicListRangeToken(token); ok {
		values := []int{left, right}
		sort.Ints(values)
		return map[string]any{
			"level_min": values[0],
			"level_max": values[1],
		}, true
	}
	return parseMusicListComparisonToken(token)
}

func parseMusicListComparisonToken(token string) (map[string]any, bool) {
	switch {
	case strings.HasPrefix(token, "<="):
		return parseMusicListComparisonValue(token, "<=", "level_max", 0, func(value int) bool { return value > 0 })
	case strings.HasPrefix(token, ">="):
		return parseMusicListComparisonValue(token, ">=", "level_min", 0, func(value int) bool { return value > 0 })
	case strings.HasPrefix(token, "<"):
		return parseMusicListComparisonValue(token, "<", "level_max", -1, func(value int) bool { return value > 1 })
	case strings.HasPrefix(token, ">"):
		return parseMusicListComparisonValue(token, ">", "level_min", 1, func(value int) bool { return value >= 0 })
	case strings.HasPrefix(token, "="):
		return parseMusicListComparisonValue(token, "=", "level", 0, func(value int) bool { return value > 0 })
	default:
		return nil, false
	}
}

func parseMusicListComparisonValue(
	token string,
	prefix string,
	key string,
	delta int,
	valid func(int) bool,
) (map[string]any, bool) {
	value, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(token, prefix)))
	if err != nil || !valid(value) {
		return nil, false
	}
	return map[string]any{key: value + delta}, true
}

var musicListRangeSeparators = regexp.MustCompile(`^(\d+)\s*(?:-|~|～|,|，|\.\.|到|至)\s*(\d+)$`) //copylint:ignore 解析关键字

func parseMusicListRangeToken(token string) (int, int, bool) {
	normalized := strings.TrimSpace(token)
	for _, pair := range [][2]string{
		{"[", "]"},
		{"(", ")"},
		{"【", "】"}, //copylint:ignore 解析关键字
		{"（", "）"},
	} {
		if strings.HasPrefix(normalized, pair[0]) && strings.HasSuffix(normalized, pair[1]) {
			normalized = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(normalized, pair[0]), pair[1]))
			break
		}
	}

	matches := musicListRangeSeparators.FindStringSubmatch(normalized)
	if len(matches) != 3 {
		return 0, 0, false
	}

	left, errLeft := strconv.Atoi(matches[1])
	right, errRight := strconv.Atoi(matches[2])
	if errLeft != nil || errRight != nil || left <= 0 || right <= 0 {
		return 0, 0, false
	}
	return left, right, true
}

func parseMusicListExactLevelToken(token string) (int, bool) {
	value, err := strconv.Atoi(strings.TrimSpace(token))
	if err != nil || value <= 0 {
		return 0, false
	}
	return value, true
}

func isMusicListRangeSeparatorToken(token string) bool {
	switch strings.TrimSpace(token) {
	case "-", "~", "～", ",", "，", "..", "到", "至": //copylint:ignore 解析关键字
		return true
	default:
		return false
	}
}

func joinMusicListTokensExcluding(tokens []string, skipIndexes ...int) string {
	if len(tokens) == 0 {
		return ""
	}
	skips := make(map[int]struct{}, len(skipIndexes))
	for _, idx := range skipIndexes {
		skips[idx] = struct{}{}
	}
	remaining := make([]string, 0, len(tokens))
	for idx, token := range tokens {
		if _, skip := skips[idx]; skip {
			continue
		}
		remaining = append(remaining, token)
	}
	return strings.TrimSpace(strings.Join(remaining, " "))
}

// musicDeps are the dependencies of the music family. It has none of its
// own: the music controller is the request-bound one (RequestContext.Music).
type musicDeps struct{}

// musicFamily executes the music commands, including the chart preview.
type musicFamily struct{}

func newMusicFamily(musicDeps) *musicFamily {
	return &musicFamily{}
}

func (f *musicFamily) executeMusic(rc *RequestContext) (message onebot11.Message, err error) {
	defer normalizeExecuteMusicError(rc, &err)

	if rc.Music() == nil {
		return nil, usererror.Misconfigured(errors.New("music service unavailable: music controller is not configured"))
	}
	musicCtrl := rc.Music().WithContext(rc.Ctx)
	switch rc.Cmd.Mode {
	case musicDetailCommand:
		return executeMusicDetail(rc, musicCtrl)
	case "music-list":
		return executeMusicListMessage(rc, musicCtrl)
	case "music-chart":
		q := rendermusic.ChartQuery{Query: rc.Cmd.Query, Region: rc.Cmd.Region}
		mergeParams(rc.Cmd.Params, &q)
		if strings.TrimSpace(q.Style) == "" {
			q.Style = rc.svc().prefs.requesterChartStyle(rc.Ctx, rc.Platform, rc.PlatformUserID)
		}
		return renderMusicChartMessage(rc, musicCtrl, q)
	case "music-progress":
		return executeMusicProgress(rc, musicCtrl)
	case "music-rewards":
		return renderMusicRewards(rc, musicCtrl)
	case "music-note-count":
		return executeMusicNoteCount(rc, musicCtrl)
	case "music-cover":
		return executeMusicCover(rc, musicCtrl)
	case "music-bpm-detail":
		return executeMusicBPMDetail(rc, musicCtrl)
	case "music-bpm":
		return executeMusicBPM(rc, musicCtrl)
	default:
		return nil, unsupportedModeError("music", rc.Cmd.Mode)
	}
}

func normalizeExecuteMusicError(rc *RequestContext, err *error) {
	region := ""
	query := ""
	if rc != nil {
		region = rc.RegionStr
		if rc.Cmd != nil {
			query = rc.Cmd.Query
		}
	}
	*err = normalizeMusicUserFacingErrorForLookup(*err, region, query, rc.tempBindingNotice())
}

func executeMusicDetail(rc *RequestContext, musicCtrl *rendermusic.Controller) (onebot11.Message, error) {
	q := rendermusic.Query{Query: rc.Cmd.Query, Region: rc.Cmd.Region}
	mergeParams(rc.Cmd.Params, &q)
	data, err := musicCtrl.RenderMusicDetailImage(q)
	if ids := rendermusic.ExtractAmbiguousMusicIDs(err); len(ids) > 1 {
		message, renderErr := renderAmbiguousMusicIDsMessages(rc, musicCtrl, q.Region, err, ids)
		return message, renderErr
	}
	if err != nil {
		return nil, err
	}
	message, err := rc.RenderedImageMessage(data)
	return message, err
}

func executeMusicListMessage(rc *RequestContext, musicCtrl *rendermusic.Controller) (onebot11.Message, error) {
	q := rendermusic.ListQuery{Region: rc.Cmd.Region}
	mergeParams(rc.Cmd.Params, &q)
	if strings.TrimSpace(rc.Cmd.Query) != "" || strings.TrimSpace(q.Keyword) != "" {
		return nil, usererror.Unrecognized()
	}
	suiteSnapshot, err := musicListSnapshot(rc, q.Full)
	if err != nil {
		return nil, err
	}
	if suiteSnapshot != nil {
		musicCtrl = musicCtrl.WithSnapshot(suiteSnapshot)
	}
	if !q.Full {
		q.DetailedProfile, _ = resolveCommandDisplayProfiles(rc, suiteSnapshot)
	}
	image, err := musicCtrl.RenderMusicListImage(q)
	if err != nil {
		return nil, err
	}
	return rc.RenderedImageMessage(image)
}

func musicListSnapshot(rc *RequestContext, full bool) (rendersnapshot.Snapshot, error) {
	if full {
		return nil, nil
	}
	rc.warmSuiteAndPublicProfile(false)
	_, snapshot, err := rc.requireVisibleSuiteSnapshot()
	return snapshot, err
}

func executeMusicProgress(rc *RequestContext, musicCtrl *rendermusic.Controller) (onebot11.Message, error) {
	rc.warmSuiteAndPublicProfile(false)
	_, suiteSnapshot, err := rc.requireVisibleSuiteSnapshot()
	if err != nil {
		return nil, err
	}
	q := rendermusic.ProgressQuery{Region: rc.Cmd.Region}
	mergeParams(rc.Cmd.Params, &q)
	_, profile := resolveCommandDisplayProfiles(rc, suiteSnapshot)
	image, err := musicCtrl.RenderMusicProgressFromSnapshotImage(q, suiteSnapshot, profile)
	if err != nil {
		return nil, err
	}
	return rc.RenderedImageMessage(image)
}

func executeMusicNoteCount(rc *RequestContext, musicCtrl *rendermusic.Controller) (onebot11.Message, error) {
	q := rendermusic.NoteCountQuery{Region: rc.Cmd.Region}
	mergeParams(rc.Cmd.Params, &q)
	matches, err := musicCtrl.FindMusicChartsByNoteCount(q)
	if err != nil {
		return nil, err
	}
	return renderNoteCountLookupListMessages(rc, musicCtrl, q, matches)
}

func executeMusicCover(rc *RequestContext, musicCtrl *rendermusic.Controller) (onebot11.Message, error) {
	q := rendermusic.Query{Query: rc.Cmd.Query, Region: rc.Cmd.Region}
	mergeParams(rc.Cmd.Params, &q)
	result, err := musicCtrl.ResolveMusicCover(q)
	if err != nil {
		return nil, err
	}
	image, err := rc.svc().images.assetImageMessage(rc.Ctx, result.JacketPath, rc.Assets(), BotModulePJSK)
	if err != nil {
		return nil, err
	}
	return append(image, onebot11.Text(i18n.T("music.caption", i18n.Data{"ID": result.Music.ID, "Title": result.Music.Title}))), nil
}

func executeMusicBPMDetail(rc *RequestContext, musicCtrl *rendermusic.Controller) (onebot11.Message, error) {
	q := rendermusic.Query{Query: rc.Cmd.Query, Region: rc.Cmd.Region}
	mergeParams(rc.Cmd.Params, &q)
	result, err := musicCtrl.ResolveMusicBPM(q)
	if ids := rendermusic.ExtractAmbiguousMusicIDs(err); len(ids) > 1 {
		return renderAmbiguousMusicBPMIDsMessages(rc, musicCtrl, q.Region, err, ids)
	}
	if err != nil {
		return nil, err
	}
	return renderMusicBPMDetailMessage(rc, result), nil
}

func executeMusicBPM(rc *RequestContext, musicCtrl *rendermusic.Controller) (onebot11.Message, error) {
	q := rendermusic.BPMQuery{Region: rc.Cmd.Region}
	mergeParams(rc.Cmd.Params, &q)
	if q.BPM <= 0 {
		q.BPM, _ = strconv.ParseFloat(strings.TrimSpace(rc.Cmd.Query), 64)
	}
	matches, err := musicCtrl.FindMusicChartsByBPM(q)
	if err != nil {
		return nil, err
	}
	return renderBPMLookupListMessages(rc, musicCtrl, q, matches)
}

func renderMusicBPMDetailMessage(rc *RequestContext, result *rendermusic.BPMResult) onebot11.Message {
	message := onebot11.Message{}
	if result != nil && strings.TrimSpace(result.JacketPath) != "" {
		if image, err := rc.svc().images.assetImageMessage(rc.Ctx, result.JacketPath, rc.Assets(), BotModulePJSK); err == nil {
			message = append(message, image...)
		}
	}
	return append(message, onebot11.Text(formatMusicBPMResult(result)))
}

// formatMusicBPMResult is the text reply of /查BPM: the song, then one line
// per known value.
func formatMusicBPMResult(result *rendermusic.BPMResult) string {
	if result == nil {
		return i18n.T("music.bpm.no_data")
	}
	lines := make([]string, 0, 6)
	if result.Music != nil {
		lines = append(lines, i18n.T("music.caption", i18n.Data{"ID": result.Music.ID, "Title": result.Music.Title}))
	} else {
		lines = append(lines, i18n.T("music.bpm.detail.title"))
	}
	if diff := formatMusicDifficultyLabel(result.Difficulty); diff != "" {
		lines = append(lines, i18n.T("music.bpm.detail.difficulty", i18n.Data{"Difficulty": diff}))
	}
	if result.MainBPM > 0 {
		lines = append(lines, i18n.T("music.bpm.detail.main", i18n.Data{"BPM": formatMusicBPM(result.MainBPM)}))
	}
	if sequence := formatMusicBPMSequence(result.Events); sequence != "" {
		lines = append(lines, i18n.T("music.bpm.detail.changes", i18n.Data{"Sequence": sequence}))
	}
	if result.Duration > 0 {
		lines = append(lines, i18n.T("music.bpm.detail.duration", i18n.Data{"Duration": formatMusicDuration(result.Duration)}))
	}
	if result.BarCount > 0 {
		lines = append(lines, i18n.T("music.bpm.detail.bars", i18n.Data{"Count": result.BarCount}))
	}
	return strings.Join(lines, "\n")
}

func formatMusicBPMSequence(events []rendermusic.BPMEvent) string {
	if len(events) == 0 {
		return ""
	}
	values := make([]string, 0, len(events))
	previous := ""
	for _, event := range events {
		current := formatMusicBPM(event.BPM)
		if current == "" || current == previous {
			continue
		}
		values = append(values, current)
		previous = current
	}
	return strings.Join(values, " / ")
}

func formatMusicDuration(seconds float64) i18n.Message {
	return i18n.FormatDuration(time.Duration(math.Round(seconds)) * time.Second)
}

func renderNoteCountLookupListMessages(rc *RequestContext, musicCtrl *rendermusic.Controller, query rendermusic.NoteCountQuery, matches []rendermusic.NoteCountMatch) (onebot11.Message, error) {
	items := make([]rendermusic.ListItemQuery, 0, len(matches))
	for _, item := range matches {
		if item.Music == nil {
			continue
		}
		items = append(items, rendermusic.ListItemQuery{
			MusicID:    item.Music.ID,
			Difficulty: item.Difficulty,
			Level:      item.PlayLevel,
		})
	}
	title := i18n.T("music.lookup_list.note_count", i18n.Data{"Count": query.NoteCount})
	if diff := formatMusicDifficultyLabel(query.Difficulty); diff != "" {
		title = i18n.T("music.lookup_list.note_count_difficulty", i18n.Data{"Count": query.NoteCount, "Difficulty": diff})
	}
	return renderMusicLookupListMessages(rc, musicCtrl, rc.Cmd.Region, title, query.Difficulty, items)
}

func renderBPMLookupListMessages(rc *RequestContext, musicCtrl *rendermusic.Controller, query rendermusic.BPMQuery, matches []rendermusic.BPMMatch) (onebot11.Message, error) {
	uniqueMatches := dedupeBPMMatchesByMusic(matches)
	items := make([]rendermusic.BriefListItemQuery, 0, len(uniqueMatches))
	for _, item := range uniqueMatches {
		if item.Music == nil {
			continue
		}
		items = append(items, rendermusic.BriefListItemQuery{
			MusicID: item.Music.ID,
		})
	}
	title := i18n.T("music.lookup_list.bpm", i18n.Data{"BPM": formatMusicBPM(query.BPM)})
	return renderMusicBriefLookupListMessages(rc, musicCtrl, rc.Cmd.Region, title, items)
}

func renderMusicLookupListMessages(rc *RequestContext, musicCtrl *rendermusic.Controller, region string, title string, requestDifficulty string, items []rendermusic.ListItemQuery) (onebot11.Message, error) {
	if len(items) == 0 {
		return nil, usererror.New(usererror.CodeNotFound, i18n.M("music.no_match"))
	}
	data, err := musicCtrl.RenderMusicListImage(rendermusic.ListQuery{
		Items:       items,
		Difficulty:  requestDifficulty,
		Region:      region,
		Title:       stringPtr(title),
		TitleShadow: true,
	})
	if err != nil {
		return nil, err
	}
	image, err := rc.RenderedImageMessage(data)
	if err != nil {
		return nil, err
	}
	return image, nil
}

func renderMusicBriefLookupListMessages(rc *RequestContext, musicCtrl *rendermusic.Controller, region string, title string, items []rendermusic.BriefListItemQuery) (onebot11.Message, error) {
	if len(items) == 0 {
		return nil, usererror.New(usererror.CodeNotFound, i18n.M("music.no_match"))
	}
	data, err := musicCtrl.RenderMusicBriefListImage(rendermusic.BriefListQuery{
		Items:       items,
		Region:      region,
		Title:       stringPtr(title),
		TitleShadow: true,
	})
	if err != nil {
		return nil, err
	}
	return rc.RenderedImageMessage(data)
}

func renderAmbiguousMusicDetailListMessages(rc *RequestContext, musicCtrl *rendermusic.Controller, region string, sourceErr error, items []rendermusic.BriefListItemQuery) (onebot11.Message, error) {
	if len(items) == 0 {
		return nil, usererror.New(usererror.CodeNotFound, i18n.M("music.no_match"))
	}
	title := buildAmbiguousMusicDetailListTitle()
	data, err := musicCtrl.RenderMusicBriefListImage(rendermusic.BriefListQuery{
		Items:       items,
		Region:      region,
		Title:       stringPtr(title),
		TitleShadow: true,
	})
	if err != nil {
		return nil, err
	}
	return rc.RenderedImageMessage(data)
}

func renderAmbiguousMusicIDsMessages(rc *RequestContext, musicCtrl *rendermusic.Controller, region string, sourceErr error, ids []int) (onebot11.Message, error) {
	items := make([]rendermusic.BriefListItemQuery, 0, len(ids))
	for _, musicID := range ids {
		items = append(items, rendermusic.BriefListItemQuery{MusicID: musicID})
	}
	return renderAmbiguousMusicDetailListMessages(rc, musicCtrl, region, sourceErr, items)
}

func renderAmbiguousMusicBPMIDsMessages(rc *RequestContext, musicCtrl *rendermusic.Controller, region string, sourceErr error, ids []int) (onebot11.Message, error) {
	items := make([]rendermusic.BriefListItemQuery, 0, len(ids))
	for _, musicID := range ids {
		items = append(items, rendermusic.BriefListItemQuery{MusicID: musicID})
	}
	if len(items) == 0 {
		return nil, usererror.New(usererror.CodeNotFound, i18n.M("music.no_match"))
	}
	data, err := musicCtrl.RenderMusicBriefListImage(rendermusic.BriefListQuery{
		Items:       items,
		Region:      region,
		Title:       stringPtr(buildAmbiguousMusicBPMListTitle()),
		TitleShadow: true,
	})
	if err != nil {
		return nil, err
	}
	return rc.RenderedImageMessage(data)
}

// buildAmbiguousMusicDetailListTitle is the title of the candidate list
// image for an ambiguous song query.
func buildAmbiguousMusicDetailListTitle() string {
	return i18n.T("music.ambiguous_list.detail")
}

// buildAmbiguousMusicBPMListTitle is the title of the candidate list image
// for an ambiguous BPM query.
func buildAmbiguousMusicBPMListTitle() string {
	return i18n.T("music.ambiguous_list.bpm")
}

func dedupeBPMMatchesByMusic(matches []rendermusic.BPMMatch) []rendermusic.BPMMatch {
	if len(matches) == 0 {
		return nil
	}
	result := make([]rendermusic.BPMMatch, 0, len(matches))
	seen := make(map[int]struct{}, len(matches))
	for _, match := range matches {
		if match.Music == nil {
			continue
		}
		if _, ok := seen[match.Music.ID]; ok {
			continue
		}
		seen[match.Music.ID] = struct{}{}
		result = append(result, match)
	}
	return result
}

// formatMusicDifficultyLabel is the display name of a known difficulty key
// (DifficultyLabel), "" for an empty or unknown key.
func formatMusicDifficultyLabel(difficulty string) string {
	switch key := strings.ToLower(strings.TrimSpace(difficulty)); key {
	case "easy", "normal", "hard", "expert", "master", "append":
		return i18n.DifficultyLabel(key).String()
	default:
		return ""
	}
}

func formatMusicBPM(value float64) string {
	if math.Abs(value-math.Round(value)) < 1e-9 {
		return strconv.FormatInt(int64(math.Round(value)), 10)
	}
	return strconv.FormatFloat(value, 'f', -1, 64)
}

func renderMusicRewards(rc *RequestContext, musicCtrl *rendermusic.Controller) (onebot11.Message, error) {
	rc.warmSuiteAndPublicProfile(false)
	binding, snapshot, err := rc.requireVisibleSuiteSnapshot()
	if err != nil {
		return nil, err
	}
	if snapshot == nil {
		return nil, suiteDataNotFoundError(binding)
	}

	detailQuery := rendermusic.RewardsDetailQuery{Region: rc.Cmd.Region}
	mergeParams(rc.Cmd.Params, &detailQuery)
	_, detailQuery.Profile = resolveCommandDisplayProfiles(rc, snapshot)
	finishBuild := measurePayloadBuild(rc.Ctx)
	payload, buildErr := musicCtrl.BuildMusicRewardsDetailRequestFromSnapshot(detailQuery, snapshot)
	finishBuild()
	if buildErr != nil {
		return nil, suiteDataNotFoundError(binding)
	}
	image, err := musicCtrl.RenderMusicRewardsDetailRequestImage(payload)
	if err != nil {
		return nil, err
	}
	return rc.RenderedImageMessage(image)
}
