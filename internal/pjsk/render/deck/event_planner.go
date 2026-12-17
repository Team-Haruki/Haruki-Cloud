package deck

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/pjsk/drawing"
	"haruki-cloud/internal/pjsk/eventutil"
	"haruki-cloud/internal/pjsk/notfound"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/assets"
	"haruki-cloud/internal/pjsk/render/masterdata"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/utils/usererror"
)

// OmakaseMusicID is the pseudo music the deck service scores as the
// average over all songs; it needs no music lookup.
const OmakaseMusicID = 10000

// EventPlannerLostAndFoundMusicID is the song the planner's "龙" shorthand
// stands for.
const EventPlannerLostAndFoundMusicID = 226

// eventPlannerRankingInterval is the tracker sampling interval, in seconds,
// of the planner's ranking reads.
const eventPlannerRankingInterval = 3600

var eventPlannerBoostMultipliers = map[int]int64{
	0:  1,
	1:  5,
	2:  10,
	3:  15,
	4:  20,
	5:  25,
	6:  27,
	7:  29,
	8:  31,
	9:  33,
	10: 35,
}

// EventPlannerSongSelection is one song the planner plans for. The handler
// fills it from the command text and carries it in the command params.
type EventPlannerSongSelection struct {
	Query      string `json:"query"`
	Difficulty string `json:"difficulty,omitempty"`
	MusicID    int    `json:"music_id,omitempty"`
}

// EventPlannerInput is a parsed planner command.
type EventPlannerInput struct {
	Region renderregion.Value
	// Query is the base deck query, with character, World Link character
	// and fixed-character text already resolved to IDs.
	Query AutoQuery
	// TargetPoint wins over TargetRank; a rank target reads the tracker line.
	TargetPoint int64
	TargetRank  int
	// CurrentPoint is used as given when CurrentPointSet; otherwise the
	// tracker is asked for UserID's score.
	CurrentPoint    int64
	CurrentPointSet bool
	// TotalRanking reads the event-wide ranking of a World Link event
	// instead of the chapter ranking.
	TotalRanking bool
	// Songs are the explicit song choices; empty means the deck query's
	// song, else the default song set.
	Songs  []EventPlannerSongSelection
	Boosts []int
	// UserID is the bound PJSK user ID; empty or invalid skips the tracker.
	UserID string
}

// EventPlannerEventSource is the event master data the planner reads;
// provider.EventProvider satisfies it.
type EventPlannerEventSource interface {
	GetAll(ctx context.Context) []*masterdata.Event
	GetByID(ctx context.Context, id int) (*masterdata.Event, error)
}

// EventPlannerTracker reads the event rankings the planner needs;
// *sekaiapi.TrackerClient satisfies it. The caller binds the request
// context before passing it.
type EventPlannerTracker interface {
	GetCloudSKLine(server string, eventID int, characterID *int, ranks []int, userID *int64, skipMissing bool, intervalSeconds int64) (*sekaiapi.CloudLineResponse, error)
	GetCloudSKQuery(server string, eventID int, characterID *int, ranks []int, userID *int64, includeAdjacent, skipMissing bool, intervalSeconds int64) (*sekaiapi.CloudRankQueryResponse, error)
}

// EventPlannerSources are the data the planner reads besides the deck
// controller's own sources.
type EventPlannerSources struct {
	// Events is the region's event master data; nil fails event lookups
	// that need data.
	Events EventPlannerEventSource
	// Tracker is nil when no tracker is configured.
	Tracker EventPlannerTracker
	// ResolveMusic resolves a song query in the deck query to a music ID,
	// title and cover. It is required unless every song is omakase.
	ResolveMusic func(*AutoQuery) error
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

func (s EventPlannerSources) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// BuildEventPlannerRequest resolves the planner's event, target and current
// point, recommends a deck for every planned song and assembles the Drawing
// request. Event data is read only through sources.Events and rankings only
// through sources.Tracker.
func (c *Controller) BuildEventPlannerRequest(input EventPlannerInput, sources EventPlannerSources) (*drawing.EventPlannerRequest, error) {
	if c == nil {
		return nil, usererror.Misconfigured(errors.New("deck controller is not initialized"))
	}
	ctx := c.contextOrBackground()
	region := input.Region
	query := input.Query

	eventInfo, eventWarning, err := resolveEventPlannerEventFromQuery(ctx, sources, region, query)
	if err != nil {
		return nil, err
	}
	if query.EventID == nil || *query.EventID <= 0 {
		if eventInfo.ID > 0 {
			query.EventID = drawing.IntPtr(eventInfo.ID)
		}
	}
	targetPoint, targetSource, err := resolveEventPlannerTargetPoint(sources.Tracker, region, eventInfo, query, input)
	if err != nil {
		return nil, err
	}
	currentPoint, currentPointKnown, currentWarning := resolveEventPlannerCurrentPoint(sources.Tracker, input.UserID, region, eventInfo, query, input)

	songs := eventPlannerSongsForRequest(input.Songs, query)
	req := c.newEventPlannerDrawingRequest(region, eventInfo, targetPoint, targetSource, currentPoint, currentPointKnown, sources.now())
	for _, selection := range songs {
		planSong, deckReq, deckData, err := c.buildEventPlannerDrawingSong(sources, region, eventInfo.ID, query, selection, input.Boosts, req.RemainingPoint)
		if err != nil {
			return nil, err
		}
		req.Songs = append(req.Songs, planSong)
		if len(req.DeckCards) == 0 {
			applyEventPlannerDeckDetails(req, deckReq, deckData, query)
		}
	}
	if len(req.Songs) == 0 {
		return nil, usererror.New(usererror.CodeNotFound, i18n.M("event.planner.no_songs"))
	}
	if eventWarning != "" {
		req.Warnings = append(req.Warnings, eventWarning)
	}
	if currentWarning != "" {
		req.Warnings = append(req.Warnings, currentWarning)
	}
	return req, nil
}

// RenderEventPlannerImage renders a request BuildEventPlannerRequest built.
func (c *Controller) RenderEventPlannerImage(req *drawing.EventPlannerRequest) (drawing.ImageResult, error) {
	if c == nil || c.drawing == nil {
		return drawing.ImageResult{}, drawing.ErrNotConfigured
	}
	if req == nil {
		return drawing.ImageResult{}, errors.New("event planner request is nil")
	}
	return c.drawing.GenerateEventPlannerImage(req)
}

func (c *Controller) newEventPlannerDrawingRequest(
	region renderregion.Value,
	eventInfo *masterdata.Event,
	targetPoint int64,
	targetSource string,
	currentPoint int64,
	currentPointKnown bool,
	now time.Time,
) *drawing.EventPlannerRequest {
	remaining := max(targetPoint-currentPoint, 0)
	return &drawing.EventPlannerRequest{
		Title:           i18n.T("event.planner.title"),
		Region:          region.String(),
		EventID:         eventInfo.ID,
		EventName:       eventInfo.Name,
		EventBannerPath: eventPlannerEventBannerPath(c.assets, region, eventInfo),
		TargetPoint:     targetPoint,
		CurrentPoint:    currentPoint,
		RemainingPoint:  remaining,
		DailyPoint:      eventPlannerDailyPoint(targetPoint, currentPoint, eventInfo.StartAt, eventInfo.AggregateAt, now.UnixMilli(), currentPointKnown),
		TargetSource:    targetSource,
	}
}

func (c *Controller) buildEventPlannerDrawingSong(
	sources EventPlannerSources,
	region renderregion.Value,
	eventID int,
	baseQuery AutoQuery,
	selection EventPlannerSongSelection,
	boosts []int,
	remaining int64,
) (drawing.EventPlannerSong, *drawing.DeckRequest, drawing.DeckData, error) {
	deckReq, err := c.buildEventPlannerSongDeckRequest(sources, region, eventID, baseQuery, selection)
	if err != nil {
		return drawing.EventPlannerSong{}, nil, drawing.DeckData{}, err
	}
	if len(deckReq.DeckData) == 0 {
		return drawing.EventPlannerSong{}, nil, drawing.DeckData{}, usererror.New(usererror.CodeUnavailable, i18n.M("event.planner.no_deck", i18n.Data{"UserSong": i18n.EchoQuery(selection.Query)}))
	}
	deckData := deckReq.DeckData[0]
	basePoint := eventPlannerIntValue(deckData.Score)
	if basePoint <= 0 {
		return drawing.EventPlannerSong{}, nil, drawing.DeckData{}, usererror.New(usererror.CodeUnavailable, i18n.M("event.planner.no_deck", i18n.Data{"UserSong": i18n.EchoQuery(selection.Query)}))
	}
	planSong := drawing.EventPlannerSong{
		Query:          selection.Query,
		Title:          eventPlannerStringValue(deckReq.MusicTitle, selection.Query),
		Difficulty:     eventPlannerStringValue(deckReq.MusicDiff, selection.Difficulty),
		MusicCoverPath: eventPlannerStringValue(deckReq.MusicCoverPath, ""),
		Rows:           eventPlannerBoostRows(basePoint, boosts, remaining),
	}
	if deckReq.MusicID != nil {
		planSong.MusicID = *deckReq.MusicID
	}
	return planSong, deckReq, deckData, nil
}

func (c *Controller) buildEventPlannerSongDeckRequest(
	sources EventPlannerSources,
	region renderregion.Value,
	eventID int,
	baseQuery AutoQuery,
	selection EventPlannerSongSelection,
) (*drawing.DeckRequest, error) {
	query := baseQuery
	query.Region = region.String()
	query.RecommendType = "event"
	if eventID > 0 {
		query.EventID = drawing.IntPtr(eventID)
	} else if query.EventID != nil && *query.EventID <= 0 {
		query.EventID = nil
	}
	query.Limit = 1
	query.MusicCompare = false
	query.MusicCompareQueries = nil
	query.MusicCompareSelections = nil
	query.MusicID = nil
	query.MusicTitle = ""
	query.MusicCoverPath = ""
	query.MusicQuery = strings.TrimSpace(selection.Query)
	query.MusicDiff = strings.TrimSpace(selection.Difficulty)
	if selection.MusicID > 0 {
		query.MusicID = drawing.IntPtr(selection.MusicID)
		query.MusicQuery = ""
	} else if musicID := EventPlannerMusicIDOverride(selection.Query); musicID > 0 {
		query.MusicID = drawing.IntPtr(musicID)
		query.MusicQuery = ""
	}
	if query.MusicID == nil || *query.MusicID != OmakaseMusicID {
		if sources.ResolveMusic == nil {
			return nil, usererror.Misconfigured(errors.New("event planner: song resolver is not configured"))
		}
		if err := sources.ResolveMusic(&query); err != nil {
			return nil, err
		}
	}
	return c.BuildAutoRecommendRequest(query)
}

func eventPlannerBoostRows(basePoint int, boosts []int, remaining int64) []drawing.EventPlannerBoostRow {
	rows := make([]drawing.EventPlannerBoostRow, 0, len(boosts))
	for _, boost := range boosts {
		point := int64(basePoint) * eventPlannerBoostMultiplier(boost)
		plays := int64(0)
		if remaining > 0 && point > 0 {
			plays = int64(math.Ceil(float64(remaining) / float64(point)))
		}
		rows = append(rows, drawing.EventPlannerBoostRow{
			Boost:        boost,
			PointPerPlay: point,
			Plays:        plays,
			Energy:       plays * int64(boost),
		})
	}
	return rows
}

func applyEventPlannerDeckDetails(
	req *drawing.EventPlannerRequest,
	deckReq *drawing.DeckRequest,
	deckData drawing.DeckData,
	baseQuery AutoQuery,
) {
	req.DeckRequest = deckReq
	req.Profile = &deckReq.Profile
	if deckReq.EventBannerPath != nil && strings.TrimSpace(*deckReq.EventBannerPath) != "" {
		req.EventBannerPath = *deckReq.EventBannerPath
	}
	req.LiveName = eventPlannerStringValue(deckReq.LiveName, "")
	req.DeckCards = eventPlannerDeckCards(deckData.CardData)
	req.DeckTotalPower = eventPlannerIntValue(deckData.TotalPower)
	req.DeckEventBonus = eventPlannerFloatValue(deckData.EventBonusRate)
	req.DeckSkillUp = eventPlannerFloatValue(deckData.MultiLiveScoreUp)
	req.DeckSummary = buildEventPlannerDeckSummary(baseQuery, req.DeckTotalPower, req.DeckEventBonus, req.DeckSkillUp)
}

// eventPlannerSongsForRequest picks the planned songs: the explicit ones,
// else the deck query's song, else the default 虾/龙/野车 set.
func eventPlannerSongsForRequest(explicit []EventPlannerSongSelection, query AutoQuery) []EventPlannerSongSelection {
	if len(explicit) > 0 {
		songs := slices.Clone(explicit)
		ApplyEventPlannerSongDefaults(songs)
		return songs
	}
	if query.MusicID != nil && *query.MusicID > 0 {
		diff := strings.TrimSpace(query.MusicDiff)
		if diff == "" {
			diff = "master"
		}
		return []EventPlannerSongSelection{{Query: query.MusicQuery, Difficulty: diff, MusicID: *query.MusicID}}
	}
	if strings.TrimSpace(query.MusicQuery) != "" {
		selection := EventPlannerSongSelection{Query: strings.TrimSpace(query.MusicQuery), Difficulty: strings.TrimSpace(query.MusicDiff)}
		if selection.Difficulty == "" {
			selection.Difficulty = defaultEventPlannerSongDifficulty(selection.Query)
		}
		if musicID := EventPlannerMusicIDOverride(selection.Query); musicID > 0 {
			selection.MusicID = musicID
		}
		return []EventPlannerSongSelection{selection}
	}
	return []EventPlannerSongSelection{
		{Query: "虾", Difficulty: "expert"},                                         //copylint:ignore 歌曲昵称（解析关键字）
		{Query: "龙", Difficulty: "hard", MusicID: EventPlannerLostAndFoundMusicID}, //copylint:ignore 歌曲昵称（解析关键字）
		{Query: "野车", Difficulty: "master", MusicID: OmakaseMusicID},               //copylint:ignore 歌曲昵称（解析关键字）
	}
}

// ApplyEventPlannerSongDefaults fills each song's shorthand music ID and
// its default difficulty when the command left them out.
func ApplyEventPlannerSongDefaults(songs []EventPlannerSongSelection) {
	for i := range songs {
		if songs[i].MusicID <= 0 {
			songs[i].MusicID = EventPlannerMusicIDOverride(songs[i].Query)
		}
		if strings.TrimSpace(songs[i].Difficulty) != "" {
			continue
		}
		songs[i].Difficulty = defaultEventPlannerSongDifficulty(songs[i].Query)
	}
}

func defaultEventPlannerSongDifficulty(query string) string {
	switch strings.TrimSpace(strings.ToLower(query)) {
	case "虾": //copylint:ignore 解析关键字
		return "expert"
	case "龙": //copylint:ignore 解析关键字
		return "hard"
	default:
		return "master"
	}
}

// EventPlannerMusicIDOverride maps the planner's song shorthands to their
// music ID; it is zero for any other query.
func EventPlannerMusicIDOverride(query string) int {
	switch strings.TrimSpace(strings.ToLower(query)) {
	case "龙": //copylint:ignore 解析关键字
		return EventPlannerLostAndFoundMusicID
	case "野车", "omakase", "随机": //copylint:ignore 解析关键字
		return OmakaseMusicID
	default:
		return 0
	}
}

func eventPlannerEventBannerPath(helper *assets.AssetHelper, region renderregion.Value, eventInfo *masterdata.Event) string {
	if eventInfo == nil {
		return ""
	}
	return assets.ResolveEventBannerPath(helper, region.String(), eventInfo.AssetBundleName)
}

func eventPlannerDailyPoint(targetPoint, currentPoint, startAt, aggregateAt, now int64, currentPointKnown bool) int64 {
	if targetPoint <= 0 || aggregateAt <= startAt {
		return 0
	}
	point := targetPoint
	periodStart := startAt
	if currentPointKnown && startAt < now && now < aggregateAt {
		point = targetPoint - currentPoint
		if point < 0 {
			point = 0
		}
		periodStart = now
	}
	durationDays := float64(aggregateAt-periodStart) / float64(24*time.Hour/time.Millisecond)
	if durationDays <= 0 {
		return 0
	}
	return int64(math.Ceil(float64(point) / durationDays))
}

func resolveEventPlannerEvent(ctx context.Context, sources EventPlannerSources, region renderregion.Value, eventID int) (*masterdata.Event, string, error) {
	events := sources.Events
	if events == nil {
		return nil, "", usererror.Unavailable(i18n.FeatureGameData, fmt.Errorf("event planner: no event provider for region %s", region))
	}
	if eventID > 0 {
		eventInfo, err := events.GetByID(ctx, eventID)
		if err != nil {
			return nil, "", err
		}
		if eventInfo == nil {
			return nil, "", notfound.Event()
		}
		return eventInfo, "", nil
	}

	now := sources.now().UnixMilli()
	var current *masterdata.Event
	for _, item := range events.GetAll(ctx) {
		if item == nil || !eventutil.IsRankingOpen(item.StartAt, item.AggregateAt, now) {
			continue
		}
		if current == nil || item.StartAt > current.StartAt {
			current = item
		}
	}
	if current == nil {
		return nil, "", usererror.New(usererror.CodeNotFound, i18n.M("event.planner.no_current", i18n.Data{"Region": i18n.RegionLabel(region.String())}))
	}
	return current, i18n.T("event.planner.warn_current_event", i18n.Data{"Event": current.Name}), nil
}

// resolveEventPlannerEventFromQuery returns the deck query's event, a
// simulated event for an attribute, unit or World Link turn without an
// event, or the region's current event.
func resolveEventPlannerEventFromQuery(ctx context.Context, sources EventPlannerSources, region renderregion.Value, query AutoQuery) (*masterdata.Event, string, error) {
	if query.EventID != nil && *query.EventID > 0 {
		return resolveEventPlannerEvent(ctx, sources, region, *query.EventID)
	}
	if strings.TrimSpace(query.EventAttr) != "" || strings.TrimSpace(query.EventUnit) != "" ||
		(query.WorldBloomEventTurn != nil && *query.WorldBloomEventTurn > 0) ||
		(query.WorldBloomFinaleTurn != nil && *query.WorldBloomFinaleTurn > 0) {
		return &masterdata.Event{
			ID:          0,
			Name:        eventPlannerSimulatedEventName(query),
			EventType:   eventPlannerSimulatedEventType(query),
			StartAt:     sources.now().UnixMilli(),
			AggregateAt: sources.now().Add(7 * 24 * time.Hour).UnixMilli(),
		}, i18n.T("event.planner.warn_simulated"), nil
	}
	return resolveEventPlannerEvent(ctx, sources, region, 0)
}

func eventPlannerSimulatedEventName(query AutoQuery) string {
	if query.WorldBloomFinaleTurn != nil && *query.WorldBloomFinaleTurn > 0 {
		return i18n.T("event.planner.simulated_wl_finale", i18n.Data{"Turn": *query.WorldBloomFinaleTurn})
	}
	if query.WorldBloomEventTurn != nil && *query.WorldBloomEventTurn > 0 {
		return i18n.T("event.planner.simulated_wl", i18n.Data{"Turn": *query.WorldBloomEventTurn})
	}
	return i18n.T("event.planner.simulated")
}

func eventPlannerSimulatedEventType(query AutoQuery) string {
	if (query.WorldBloomEventTurn != nil && *query.WorldBloomEventTurn > 0) ||
		(query.WorldBloomFinaleTurn != nil && *query.WorldBloomFinaleTurn > 0) {
		return "world_bloom"
	}
	return ""
}

func resolveEventPlannerTargetPoint(
	tracker EventPlannerTracker,
	region renderregion.Value,
	eventInfo *masterdata.Event,
	query AutoQuery,
	input EventPlannerInput,
) (int64, string, error) {
	if input.TargetPoint > 0 {
		return input.TargetPoint, i18n.T("event.planner.source.input"), nil
	}
	if input.TargetRank <= 0 {
		return 0, "", usererror.Misuse(i18n.M("event.planner.target_required"))
	}
	if eventInfo == nil || eventInfo.ID <= 0 {
		return 0, "", usererror.Invalid(i18n.M("event.planner.simulated_rank", i18n.Data{"UserRank": i18n.UserNumber(input.TargetRank)}))
	}
	if tracker == nil {
		return 0, "", usererror.Misconfigured(fmt.Errorf("event planner: tracker is not configured (rank %d)", input.TargetRank))
	}
	characterID, worldBloom, err := eventPlannerTargetRankingScope(eventInfo, query, input)
	if err != nil {
		return 0, "", err
	}
	lines, err := tracker.GetCloudSKLine(
		region.String(), eventInfo.ID, characterID, []int{input.TargetRank}, nil, false, eventPlannerRankingInterval,
	)
	if err != nil {
		return 0, "", err
	}
	if lines == nil || len(lines.Ranks) == 0 || lines.Ranks[0].Score <= 0 {
		if worldBloom {
			return 0, "", usererror.New(usererror.CodeNotFound, i18n.M("event.planner.no_line_wl", i18n.Data{"UserRank": i18n.UserNumber(input.TargetRank)}))
		}
		return 0, "", usererror.New(usererror.CodeNotFound, i18n.M("event.planner.no_line", i18n.Data{"UserRank": i18n.UserNumber(input.TargetRank)}))
	}
	source := i18n.T("event.planner.source.ranking", i18n.Data{"Rank": input.TargetRank})
	if worldBloom {
		source = i18n.T("event.planner.source.ranking_wl", i18n.Data{"Rank": input.TargetRank})
	}
	return int64(lines.Ranks[0].Score), source, nil
}

// eventPlannerTargetRankingScope returns the World Link chapter character
// whose ranking a rank target reads, or nil for the event-wide ranking.
func eventPlannerTargetRankingScope(eventInfo *masterdata.Event, query AutoQuery, input EventPlannerInput) (*int, bool, error) {
	if !eventPlannerUseWorldBloomRanking(eventInfo, input.TotalRanking) {
		return nil, false, nil
	}
	characterID, ok := eventPlannerWorldBloomCharacterID(query)
	if !ok {
		return nil, false, usererror.Misuse(i18n.M("event.planner.wl_character_required"))
	}
	return &characterID, true, nil
}

func eventPlannerUseWorldBloomRanking(eventInfo *masterdata.Event, totalRanking bool) bool {
	return eventInfo != nil &&
		strings.EqualFold(eventInfo.EventType, "world_bloom") &&
		!totalRanking
}

// resolveEventPlannerCurrentPoint returns the current point, whether it is
// known, and a warning when the tracker could not supply it; a missing
// point counts as zero.
func resolveEventPlannerCurrentPoint(
	tracker EventPlannerTracker,
	userID string,
	region renderregion.Value,
	eventInfo *masterdata.Event,
	query AutoQuery,
	input EventPlannerInput,
) (int64, bool, string) {
	if input.CurrentPointSet {
		return input.CurrentPoint, true, ""
	}
	if tracker == nil {
		return 0, true, i18n.T("event.planner.current_zero.unavailable")
	}
	if eventInfo == nil || eventInfo.ID <= 0 {
		return 0, true, i18n.T("event.planner.current_zero.simulated")
	}
	uid, ok := eventPlannerUserID(userID)
	if !ok {
		return 0, true, i18n.T("event.planner.current_zero.uid_invalid")
	}

	if eventPlannerUseWorldBloomRanking(eventInfo, input.TotalRanking) {
		charID, ok := eventPlannerWorldBloomCharacterID(query)
		if !ok {
			return 0, true, i18n.T("event.planner.current_zero.wl_chapter_unknown")
		}
		resp, err := tracker.GetCloudSKQuery(region.String(), eventInfo.ID, &charID, nil, &uid, false, false, eventPlannerRankingInterval)
		if err == nil && resp != nil && len(resp.Ranks) > 0 {
			return int64(resp.Ranks[0].Score), true, ""
		}
		return 0, true, eventPlannerCurrentPointTrackerWarning(err, true)
	}

	resp, err := tracker.GetCloudSKQuery(region.String(), eventInfo.ID, nil, nil, &uid, false, false, eventPlannerRankingInterval)
	if err == nil && resp != nil && len(resp.Ranks) > 0 {
		return int64(resp.Ranks[0].Score), true, ""
	}
	return 0, true, eventPlannerCurrentPointTrackerWarning(err, false)
}

func eventPlannerUserID(raw string) (int64, bool) {
	uid, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || uid <= 0 {
		return 0, false
	}
	return uid, true
}

func eventPlannerWorldBloomCharacterID(query AutoQuery) (int, bool) {
	if query.WorldBloomCharacterID != nil && *query.WorldBloomCharacterID > 0 {
		return *query.WorldBloomCharacterID, true
	}
	if query.MetadataWorldBloomCharacterID != nil && *query.MetadataWorldBloomCharacterID > 0 {
		return *query.MetadataWorldBloomCharacterID, true
	}
	return 0, false
}

func eventPlannerCurrentPointTrackerWarning(err error, worldBloom bool) string {
	notRanked := errors.Is(err, sekaiapi.ErrRankingNotFound)
	switch {
	case notRanked && worldBloom:
		return i18n.T("event.planner.current_zero.not_ranked_wl")
	case notRanked:
		return i18n.T("event.planner.current_zero.not_ranked")
	case worldBloom:
		return i18n.T("event.planner.current_zero.read_failed_wl")
	default:
		return i18n.T("event.planner.current_zero.read_failed")
	}
}

func eventPlannerBoostMultiplier(boost int) int64 {
	if value := eventPlannerBoostMultipliers[boost]; value > 0 {
		return value
	}
	return 1
}

func eventPlannerDeckCards(cards []drawing.DeckCardData) []drawing.EventPlannerDeckCard {
	result := make([]drawing.EventPlannerDeckCard, 0, len(cards))
	for _, card := range cards {
		result = append(result, drawing.EventPlannerDeckCard{
			CardThumbnail:  card.CardThumbnail,
			SkillLevel:     card.SkillLevel,
			SkillRate:      card.SkillRate,
			EventBonusRate: card.EventBonusRate,
		})
	}
	return result
}

func buildEventPlannerDeckSummary(query AutoQuery, totalPower int, eventBonus, skillUp float64) string {
	label := i18n.M("event.planner.deck.optimal")
	switch {
	case len(query.FixedCards) > 0 || len(query.FixedCharacters) > 0:
		label = i18n.M("event.planner.deck.fixed")
	case query.UseCurrentDeck:
		label = i18n.M("event.planner.deck.current")
	case query.MaxProfile:
		label = i18n.M("event.planner.deck.max_profile")
	case query.SubMaxProfile:
		label = i18n.M("event.planner.deck.sub_max_profile")
	}
	parts := []string{label.String()}
	if totalPower > 0 {
		parts = append(parts, i18n.T("event.planner.deck.power", i18n.Data{"Power": i18n.Thousands(int64(totalPower))}))
	}
	if eventBonus > 0 {
		parts = append(parts, i18n.T("event.planner.deck.bonus", i18n.Data{"Bonus": i18n.Percent(eventBonus)}))
	}
	if skillUp > 0 {
		parts = append(parts, i18n.T("event.planner.deck.skill_up", i18n.Data{"SkillUp": i18n.Percent(skillUp)}))
	}
	return strings.Join(parts, " / ")
}

func eventPlannerIntValue(value *int) int {
	if value == nil {
		return 0
	}
	return *value
}

func eventPlannerFloatValue(value *float64) float64 {
	if value == nil {
		return 0
	}
	return *value
}

func eventPlannerStringValue(value *string, fallback string) string {
	if value == nil || strings.TrimSpace(*value) == "" {
		return fallback
	}
	return *value
}
