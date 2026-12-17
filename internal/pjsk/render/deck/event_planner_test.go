package deck

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"haruki-cloud/config"
	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/assets"
	"haruki-cloud/internal/pjsk/render/masterdata"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/internal/testutil"
	"haruki-cloud/utils/usererror"
)

type plannerEventSource struct {
	events map[int]*masterdata.Event
	err    error
}

func (s *plannerEventSource) GetAll(context.Context) []*masterdata.Event {
	items := make([]*masterdata.Event, 0, len(s.events)+1)
	for _, item := range s.events {
		items = append(items, item)
	}
	return append(items, nil)
}

func (s *plannerEventSource) GetByID(_ context.Context, id int) (*masterdata.Event, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.events[id], nil
}

type plannerTrackerCall struct {
	method      string
	server      string
	eventID     int
	characterID *int
	ranks       []int
	userID      *int64
}

type plannerTracker struct {
	calls     []plannerTrackerCall
	lineScore int
	lineErr   error
	query     *sekaiapi.CloudRankQueryResponse
	queryErr  error
}

func (t *plannerTracker) GetCloudSKLine(server string, eventID int, characterID *int, ranks []int, userID *int64, _ bool, _ int64) (*sekaiapi.CloudLineResponse, error) {
	t.calls = append(t.calls, plannerTrackerCall{method: "line", server: server, eventID: eventID, characterID: characterID, ranks: ranks, userID: userID})
	if t.lineErr != nil {
		return nil, t.lineErr
	}
	resp := &sekaiapi.CloudLineResponse{}
	if t.lineScore > 0 {
		resp.Ranks = []sekaiapi.CloudRankInfo{{Rank: ranks[0], Score: t.lineScore}}
	}
	return resp, nil
}

func (t *plannerTracker) GetCloudSKQuery(server string, eventID int, characterID *int, ranks []int, userID *int64, _, _ bool, _ int64) (*sekaiapi.CloudRankQueryResponse, error) {
	t.calls = append(t.calls, plannerTrackerCall{method: "query", server: server, eventID: eventID, characterID: characterID, ranks: ranks, userID: userID})
	return t.query, t.queryErr
}

const plannerTestMusicMeta = `[` +
	`{"music_id":10000,"difficulty":"master","music_time":100,"event_rate":120,"base_score":1,"base_score_auto":1,"skill_score_solo":[1,1,1,1,1,1],"skill_score_auto":[1,1,1,1,1,1],"skill_score_multi":[1,1,1,1,1,1],"fever_score":1,"fever_end_time":1,"tap_count":100},` +
	`{"music_id":1,"difficulty":"expert","music_time":100,"event_rate":120,"base_score":1,"base_score_auto":1,"skill_score_solo":[1,1,1,1,1,1],"skill_score_auto":[1,1,1,1,1,1],"skill_score_multi":[1,1,1,1,1,1],"fever_score":1,"fever_end_time":1,"tap_count":100}` +
	`]`

func newPlannerTestController(t *testing.T) *Controller {
	t.Helper()
	server, masterdataRoot := newDeckRecommendStubServer(t)
	t.Cleanup(server.Close)
	return newTestDeckControllerWithMeta(t, RecommendConfig{
		Enabled:        true,
		ServiceBaseURL: server.URL,
		MasterdataDir:  masterdataRoot,
		DefaultAlgs:    []string{"ga"},
	}, &testMusicMetaSource{data: []byte(plannerTestMusicMeta)}).WithContext(context.Background())
}

func plannerTestEvents() *plannerEventSource {
	day := int64(24 * time.Hour / time.Millisecond)
	return &plannerEventSource{events: map[int]*masterdata.Event{
		7: {ID: 7, Name: "Deck Event", EventType: "marathon", AssetBundleName: "deck_event_banner", StartAt: 1_000_000, AggregateAt: 1_000_000 + 10*day},
	}}
}

func plannerTestBaseQuery() AutoQuery {
	return AutoQuery{Region: "jp", RecommendType: "event", Algorithm: "ga", LiveType: "multi", Target: "score", Limit: 1, MaxProfile: true, EventID: drawing.IntPtr(7)}
}

func TestBuildEventPlannerRequestAssemblesSongsAndDeck(t *testing.T) {
	controller := newPlannerTestController(t)
	resolverCalls := 0
	req, err := controller.BuildEventPlannerRequest(EventPlannerInput{
		Region:          renderregion.JP,
		Query:           plannerTestBaseQuery(),
		TargetPoint:     10_000_000,
		CurrentPoint:    1_000_000,
		CurrentPointSet: true,
		Songs:           []EventPlannerSongSelection{{Query: "野车"}},
		Boosts:          []int{1, 3, 10},
	}, EventPlannerSources{
		Events:       plannerTestEvents(),
		ResolveMusic: func(*AutoQuery) error { resolverCalls++; return nil },
	})
	if err != nil {
		t.Fatalf("BuildEventPlannerRequest: %v", err)
	}
	if resolverCalls != 0 {
		t.Fatalf("omakase song went through the song resolver %d times", resolverCalls)
	}
	if req.Title != i18n.T("event.planner.title") || req.Region != "jp" || req.EventID != 7 || req.EventName != "Deck Event" {
		t.Fatalf("planner header = %+v", req)
	}
	// The event closed long ago, so the daily point spreads the whole target
	// over the ten event days.
	if req.TargetPoint != 10_000_000 || req.CurrentPoint != 1_000_000 || req.RemainingPoint != 9_000_000 || req.DailyPoint != 1_000_000 {
		t.Fatalf("planner points = %+v", req)
	}
	if req.TargetSource != i18n.T("event.planner.source.input") || len(req.Warnings) != 0 {
		t.Fatalf("planner source = %q, warnings = %v", req.TargetSource, req.Warnings)
	}
	if len(req.Songs) != 1 {
		t.Fatalf("planner songs = %+v", req.Songs)
	}
	song := req.Songs[0]
	if song.MusicID != OmakaseMusicID || song.Query != "野车" || song.Difficulty != "master" || song.Title != i18n.T("deck.music.omakase") {
		t.Fatalf("planner song = %+v", song)
	}
	wantRows := []drawing.EventPlannerBoostRow{
		{Boost: 1, PointPerPlay: 1234567 * 5, Plays: 2, Energy: 2},
		{Boost: 3, PointPerPlay: 1234567 * 15, Plays: 1, Energy: 3},
		{Boost: 10, PointPerPlay: 1234567 * 35, Plays: 1, Energy: 10},
	}
	for i, row := range song.Rows {
		if row != wantRows[i] {
			t.Fatalf("row %d = %+v, want %+v", i, row, wantRows[i])
		}
	}
	if req.DeckRequest == nil || req.Profile != &req.DeckRequest.Profile || len(req.DeckCards) != 2 {
		t.Fatalf("planner deck details = %+v", req)
	}
	if req.DeckTotalPower != 345678 || req.DeckEventBonus != 25 || req.DeckSkillUp != 120 {
		t.Fatalf("planner deck totals = %d %v %v", req.DeckTotalPower, req.DeckEventBonus, req.DeckSkillUp)
	}
	if !strings.HasPrefix(req.DeckSummary, i18n.T("event.planner.deck.max_profile")+" / ") {
		t.Fatalf("planner deck summary = %q", req.DeckSummary)
	}
}

func TestBuildEventPlannerRequestResolvesSongsAndRankings(t *testing.T) {
	controller := newPlannerTestController(t)
	var resolved []AutoQuery
	tracker := &plannerTracker{lineScore: 5_000_000, query: &sekaiapi.CloudRankQueryResponse{Ranks: []sekaiapi.CloudRankInfo{{Rank: 42, Score: 2_000_000}}}}
	req, err := controller.BuildEventPlannerRequest(EventPlannerInput{
		Region:     renderregion.JP,
		Query:      plannerTestBaseQuery(),
		TargetRank: 100,
		Songs:      []EventPlannerSongSelection{{Query: " Song A ", Difficulty: "expert"}, {Query: "野车", Difficulty: "master", MusicID: OmakaseMusicID}},
		Boosts:     []int{5},
		UserID:     " 10001 ",
	}, EventPlannerSources{
		Events:  plannerTestEvents(),
		Tracker: tracker,
		ResolveMusic: func(query *AutoQuery) error {
			resolved = append(resolved, *query)
			query.MusicID = drawing.IntPtr(1)
			query.MusicTitle = "Song A"
			return nil
		},
	})
	if err != nil {
		t.Fatalf("BuildEventPlannerRequest: %v", err)
	}
	if len(resolved) != 1 || resolved[0].MusicQuery != "Song A" || resolved[0].MusicDiff != "expert" || resolved[0].MusicID != nil ||
		resolved[0].EventID == nil || *resolved[0].EventID != 7 || resolved[0].Limit != 1 || resolved[0].RecommendType != "event" {
		t.Fatalf("song resolver queries = %+v", resolved)
	}
	if len(req.Songs) != 2 || req.Songs[0].MusicID != 1 || req.Songs[0].Title != "Song A" || req.Songs[0].Query != " Song A " || req.Songs[1].MusicID != OmakaseMusicID {
		t.Fatalf("planner songs = %+v", req.Songs)
	}
	if req.TargetPoint != 5_000_000 || req.CurrentPoint != 2_000_000 || req.RemainingPoint != 3_000_000 ||
		req.TargetSource != i18n.T("event.planner.source.ranking", i18n.Data{"Rank": 100}) {
		t.Fatalf("planner ranking points = %+v", req)
	}
	if len(tracker.calls) != 2 || tracker.calls[0].method != "line" || tracker.calls[0].characterID != nil || tracker.calls[0].ranks[0] != 100 ||
		tracker.calls[1].method != "query" || tracker.calls[1].userID == nil || *tracker.calls[1].userID != 10001 {
		t.Fatalf("tracker calls = %+v", tracker.calls)
	}
}

func TestBuildEventPlannerRequestWarnsInOrderForCurrentEvent(t *testing.T) {
	controller := newPlannerTestController(t)
	now := time.UnixMilli(5_000_000)
	events := &plannerEventSource{events: map[int]*masterdata.Event{
		6: {ID: 6, Name: "Older Open", StartAt: 1_000_000, AggregateAt: 9_000_000},
		7: {ID: 7, Name: "Deck Event", StartAt: 2_000_000, AggregateAt: 9_000_000},
		8: {ID: 8, Name: "Closed", StartAt: 3_000_000, AggregateAt: 4_000_000},
	}}
	query := plannerTestBaseQuery()
	query.EventID = nil
	req, err := controller.BuildEventPlannerRequest(EventPlannerInput{
		Region:      renderregion.JP,
		Query:       query,
		TargetPoint: 1_000,
		Songs:       []EventPlannerSongSelection{{Query: "野车"}},
		Boosts:      []int{1},
	}, EventPlannerSources{Events: events, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatalf("BuildEventPlannerRequest: %v", err)
	}
	want := []string{
		i18n.T("event.planner.warn_current_event", i18n.Data{"Event": "Deck Event"}),
		i18n.T("event.planner.current_zero.unavailable"),
	}
	if req.EventID != 7 || len(req.Warnings) != 2 || req.Warnings[0] != want[0] || req.Warnings[1] != want[1] {
		t.Fatalf("current event = %d, warnings = %q", req.EventID, req.Warnings)
	}
	if req.DeckRequest == nil || req.DeckRequest.EventID == nil || *req.DeckRequest.EventID != 7 {
		t.Fatalf("deck request did not use the current event: %+v", req.DeckRequest)
	}
}

func TestBuildEventPlannerRequestErrors(t *testing.T) {
	var nilController *Controller
	if _, err := nilController.BuildEventPlannerRequest(EventPlannerInput{}, EventPlannerSources{}); usererror.CodeOf(err) != usererror.CodeMisconfigured {
		t.Fatalf("nil controller error = %v", err)
	}

	controller := newPlannerTestController(t)
	base := EventPlannerInput{Region: renderregion.JP, Query: plannerTestBaseQuery(), TargetPoint: 1_000, Boosts: []int{1}}

	if _, err := controller.BuildEventPlannerRequest(base, EventPlannerSources{}); usererror.CodeOf(err) != usererror.CodeUnavailable {
		t.Fatalf("missing event source error = %v", err)
	}
	lookupErr := errors.New("events offline")
	if _, err := controller.BuildEventPlannerRequest(base, EventPlannerSources{Events: &plannerEventSource{err: lookupErr}}); !errors.Is(err, lookupErr) {
		t.Fatalf("event lookup error = %v", err)
	}

	songInput := base
	songInput.Songs = []EventPlannerSongSelection{{Query: "Song A"}}
	if _, err := controller.BuildEventPlannerRequest(songInput, EventPlannerSources{Events: plannerTestEvents()}); usererror.CodeOf(err) != usererror.CodeMisconfigured {
		t.Fatalf("song without resolver error = %v", err)
	}
	resolveErr := errors.New("no such song")
	if _, err := controller.BuildEventPlannerRequest(songInput, EventPlannerSources{
		Events:       plannerTestEvents(),
		ResolveMusic: func(*AutoQuery) error { return resolveErr },
	}); !errors.Is(err, resolveErr) {
		t.Fatalf("song resolver error = %v", err)
	}

	rankInput := base
	rankInput.TargetPoint = 0
	rankInput.TargetRank = 100
	rankInput.Songs = []EventPlannerSongSelection{{Query: "野车"}}
	_, err := controller.BuildEventPlannerRequest(rankInput, EventPlannerSources{Events: plannerTestEvents(), Tracker: &plannerTracker{}})
	testutil.RequireUserError(t, err, usererror.CodeNotFound, "event.planner.no_line")

	engineless := &Controller{}
	if _, err := engineless.WithContext(context.Background()).BuildEventPlannerRequest(rankInput, EventPlannerSources{Events: plannerTestEvents(), Tracker: &plannerTracker{lineScore: 10}}); err == nil {
		t.Fatal("controller without a deck engine built a plan")
	}
}

func TestEventPlannerSongsForRequest(t *testing.T) {
	got := eventPlannerSongsForRequest([]EventPlannerSongSelection{{Query: "龙"}}, AutoQuery{})
	if len(got) != 1 || got[0].Difficulty != "hard" || got[0].MusicID != EventPlannerLostAndFoundMusicID {
		t.Fatalf("explicit songs = %+v", got)
	}
	explicit := []EventPlannerSongSelection{{Query: "虾"}}
	_ = eventPlannerSongsForRequest(explicit, AutoQuery{})
	if explicit[0].Difficulty != "" {
		t.Fatal("explicit songs were defaulted in place")
	}

	got = eventPlannerSongsForRequest(nil, AutoQuery{MusicID: drawing.IntPtr(42), MusicQuery: "id query"})
	if len(got) != 1 || got[0].MusicID != 42 || got[0].Difficulty != "master" || got[0].Query != "id query" {
		t.Fatalf("id song = %+v", got)
	}
	got = eventPlannerSongsForRequest(nil, AutoQuery{MusicQuery: " 龙 "})
	if len(got) != 1 || got[0].Query != "龙" || got[0].Difficulty != "hard" || got[0].MusicID != EventPlannerLostAndFoundMusicID {
		t.Fatalf("query song = %+v", got)
	}
	got = eventPlannerSongsForRequest(nil, AutoQuery{MusicQuery: "野车", MusicDiff: "expert"})
	if len(got) != 1 || got[0].Difficulty != "expert" || got[0].MusicID != OmakaseMusicID {
		t.Fatalf("query song with difficulty = %+v", got)
	}

	got = eventPlannerSongsForRequest(nil, AutoQuery{})
	want := []EventPlannerSongSelection{
		{Query: "虾", Difficulty: "expert"},
		{Query: "龙", Difficulty: "hard", MusicID: EventPlannerLostAndFoundMusicID},
		{Query: "野车", Difficulty: "master", MusicID: OmakaseMusicID},
	}
	if len(got) != len(want) {
		t.Fatalf("default songs = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("default song %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestEventPlannerSongDefaults(t *testing.T) {
	songs := []EventPlannerSongSelection{{Query: "虾"}, {Query: "龙", Difficulty: "expert"}, {Query: "野车"}, {Query: "other", MusicID: 9}}
	ApplyEventPlannerSongDefaults(songs)
	want := []EventPlannerSongSelection{
		{Query: "虾", Difficulty: "expert"},
		{Query: "龙", Difficulty: "expert", MusicID: EventPlannerLostAndFoundMusicID},
		{Query: "野车", Difficulty: "master", MusicID: OmakaseMusicID},
		{Query: "other", Difficulty: "master", MusicID: 9},
	}
	for i := range want {
		if songs[i] != want[i] {
			t.Fatalf("song %d = %+v, want %+v", i, songs[i], want[i])
		}
	}
	for query, id := range map[string]int{"龙": EventPlannerLostAndFoundMusicID, " OMAKASE ": OmakaseMusicID, "随机": OmakaseMusicID, "野车": OmakaseMusicID, "虾": 0} {
		if got := EventPlannerMusicIDOverride(query); got != id {
			t.Errorf("EventPlannerMusicIDOverride(%q) = %d, want %d", query, got, id)
		}
	}
}

func TestEventPlannerEventResolution(t *testing.T) {
	ctx := context.Background()
	now := time.UnixMilli(10_000)
	sources := EventPlannerSources{
		Events: &plannerEventSource{events: map[int]*masterdata.Event{
			1: {ID: 1, Name: "Old", StartAt: 1_000, AggregateAt: 20_000},
			2: {ID: 2, Name: "Current", StartAt: 5_000, AggregateAt: 20_000},
		}},
		Now: func() time.Time { return now },
	}
	event, warning, err := resolveEventPlannerEvent(ctx, sources, renderregion.JP, 1)
	if err != nil || event == nil || event.ID != 1 || warning != "" {
		t.Fatalf("explicit event = %+v, %q, %v", event, warning, err)
	}
	_, _, err = resolveEventPlannerEvent(ctx, sources, renderregion.JP, 999)
	testutil.RequireUserError(t, err, usererror.CodeNotFound, "")
	event, warning, err = resolveEventPlannerEvent(ctx, sources, renderregion.JP, 0)
	if err != nil || event == nil || event.ID != 2 || warning != i18n.T("event.planner.warn_current_event", i18n.Data{"Event": "Current"}) {
		t.Fatalf("current event = %+v, %q, %v", event, warning, err)
	}
	closed := EventPlannerSources{
		Events: &plannerEventSource{events: map[int]*masterdata.Event{3: {ID: 3, StartAt: 1_000, AggregateAt: 2_000}}},
		Now:    func() time.Time { return now },
	}
	_, _, err = resolveEventPlannerEvent(ctx, closed, renderregion.JP, 0)
	testutil.RequireUserError(t, err, usererror.CodeNotFound, "event.planner.no_current")

	turn := 3
	simulated, warning, err := resolveEventPlannerEventFromQuery(ctx, EventPlannerSources{Now: func() time.Time { return now }}, renderregion.JP, AutoQuery{WorldBloomEventTurn: &turn})
	if err != nil || simulated.ID != 0 || simulated.EventType != "world_bloom" ||
		simulated.Name != i18n.T("event.planner.simulated_wl", i18n.Data{"Turn": 3}) || warning != i18n.T("event.planner.warn_simulated") {
		t.Fatalf("simulated WL event = %+v, %q, %v", simulated, warning, err)
	}
	if simulated.StartAt != now.UnixMilli() || simulated.AggregateAt != now.Add(7*24*time.Hour).UnixMilli() {
		t.Fatalf("simulated WL period = %d..%d", simulated.StartAt, simulated.AggregateAt)
	}
	finale, _, err := resolveEventPlannerEventFromQuery(ctx, EventPlannerSources{}, renderregion.JP, AutoQuery{WorldBloomFinaleTurn: &turn})
	if err != nil || finale.EventType != "world_bloom" || finale.Name != i18n.T("event.planner.simulated_wl_finale", i18n.Data{"Turn": 3}) {
		t.Fatalf("simulated finale = %+v, %v", finale, err)
	}
	attr, _, err := resolveEventPlannerEventFromQuery(ctx, EventPlannerSources{}, renderregion.JP, AutoQuery{EventAttr: "cool"})
	if err != nil || attr.Name != i18n.T("event.planner.simulated") || attr.EventType != "" {
		t.Fatalf("attribute simulation = %+v, %v", attr, err)
	}
	if _, _, err := resolveEventPlannerEventFromQuery(ctx, EventPlannerSources{}, renderregion.JP, AutoQuery{}); err == nil {
		t.Fatal("expected missing provider error")
	}
	if eventPlannerSimulatedEventName(AutoQuery{}) != i18n.T("event.planner.simulated") || eventPlannerSimulatedEventType(AutoQuery{}) != "" {
		t.Fatal("regular simulated planner labels mismatch")
	}
}

func TestEventPlannerTargetPoint(t *testing.T) {
	event := &masterdata.Event{ID: 123, EventType: "world_bloom"}
	point, source, err := resolveEventPlannerTargetPoint(nil, renderregion.JP, event, AutoQuery{}, EventPlannerInput{TargetPoint: 99})
	if err != nil || point != 99 || source != i18n.T("event.planner.source.input") {
		t.Fatalf("direct target = %d %q %v", point, source, err)
	}
	_, _, err = resolveEventPlannerTargetPoint(nil, renderregion.JP, event, AutoQuery{}, EventPlannerInput{})
	testutil.RequireUserError(t, err, usererror.CodeUsage, "event.planner.target_required")
	_, _, err = resolveEventPlannerTargetPoint(nil, renderregion.JP, &masterdata.Event{}, AutoQuery{}, EventPlannerInput{TargetRank: 100})
	testutil.RequireUserError(t, err, usererror.CodeInput, "event.planner.simulated_rank")
	_, _, err = resolveEventPlannerTargetPoint(nil, renderregion.JP, event, AutoQuery{}, EventPlannerInput{TargetRank: 100})
	if usererror.CodeOf(err) != usererror.CodeMisconfigured {
		t.Fatalf("rank target without tracker = %v", err)
	}
	_, _, err = resolveEventPlannerTargetPoint(&plannerTracker{lineScore: 1}, renderregion.JP, event, AutoQuery{}, EventPlannerInput{TargetRank: 100})
	testutil.RequireUserError(t, err, usererror.CodeUsage, "event.planner.wl_character_required")

	tracker := &plannerTracker{}
	_, _, err = resolveEventPlannerTargetPoint(tracker, renderregion.JP, event, AutoQuery{WorldBloomCharacterID: drawing.IntPtr(17)}, EventPlannerInput{TargetRank: 100})
	testutil.RequireUserError(t, err, usererror.CodeNotFound, "event.planner.no_line_wl")
	lineErr := errors.New("tracker offline")
	if _, _, err := resolveEventPlannerTargetPoint(&plannerTracker{lineErr: lineErr}, renderregion.JP, event, AutoQuery{}, EventPlannerInput{TargetRank: 100, TotalRanking: true}); !errors.Is(err, lineErr) {
		t.Fatalf("tracker line error = %v", err)
	}
}

func TestEventPlannerCurrentPoint(t *testing.T) {
	event := &masterdata.Event{ID: 123, EventType: "world_bloom"}
	point, known, warning := resolveEventPlannerCurrentPoint(nil, "", renderregion.JP, event, AutoQuery{}, EventPlannerInput{CurrentPoint: 77, CurrentPointSet: true})
	if point != 77 || !known || warning != "" {
		t.Fatalf("explicit current = %d %v %q", point, known, warning)
	}
	for _, tc := range []struct {
		name    string
		tracker EventPlannerTracker
		userID  string
		event   *masterdata.Event
		query   AutoQuery
		input   EventPlannerInput
		warning string
	}{
		{"no tracker", nil, "1", event, AutoQuery{}, EventPlannerInput{}, i18n.T("event.planner.current_zero.unavailable")},
		{"simulated", &plannerTracker{}, "1", &masterdata.Event{}, AutoQuery{}, EventPlannerInput{}, i18n.T("event.planner.current_zero.simulated")},
		{"invalid uid", &plannerTracker{}, "invalid", event, AutoQuery{}, EventPlannerInput{}, i18n.T("event.planner.current_zero.uid_invalid")},
		{"wl chapter unknown", &plannerTracker{}, "1", event, AutoQuery{}, EventPlannerInput{}, i18n.T("event.planner.current_zero.wl_chapter_unknown")},
		{"wl not ranked", &plannerTracker{queryErr: sekaiapi.ErrRankingNotFound}, "1", event, AutoQuery{WorldBloomCharacterID: drawing.IntPtr(17)}, EventPlannerInput{}, i18n.T("event.planner.current_zero.not_ranked_wl")},
		{"total read failed", &plannerTracker{queryErr: errors.New("offline")}, "1", event, AutoQuery{}, EventPlannerInput{TotalRanking: true}, i18n.T("event.planner.current_zero.read_failed")},
	} {
		point, known, warning := resolveEventPlannerCurrentPoint(tc.tracker, tc.userID, renderregion.JP, tc.event, tc.query, tc.input)
		if point != 0 || !known || warning != tc.warning {
			t.Errorf("%s: current = %d %v %q, want warning %q", tc.name, point, known, warning, tc.warning)
		}
	}
}

// The planner reads World Link chapter rankings by default and the
// event-wide ranking for 总榜; these pin the tracker paths it ends up on.
func TestEventPlannerTrackerPaths(t *testing.T) {
	wlEvent := &masterdata.Event{ID: 170, EventType: "world_bloom"}
	wlQuery := AutoQuery{WorldBloomCharacterID: drawing.IntPtr(17)}
	for _, tc := range []struct {
		name     string
		path     string
		body     string
		total    bool
		current  bool
		wantPt   int64
		wantText string
	}{
		{"wl line", "/api/v2/cloud/events/jp/170/leaderboards/world-bloom/17/sk/line",
			`{"meta":{"server":"jp","eventId":170,"scope":"world_bloom","characterId":17,"fetchedAt":1},"ranks":[{"rank":100,"score":456789,"timestamp":1}]}`,
			false, false, 456789, i18n.T("event.planner.source.ranking_wl", i18n.Data{"Rank": 100})},
		{"total line", "/api/v2/cloud/events/jp/170/leaderboards/total/sk/line",
			`{"meta":{"server":"jp","eventId":170,"scope":"total","fetchedAt":1},"ranks":[{"rank":100,"score":987654,"timestamp":1}]}`,
			true, false, 987654, i18n.T("event.planner.source.ranking", i18n.Data{"Rank": 100})},
		{"wl query", "/api/v2/cloud/events/jp/170/leaderboards/world-bloom/17/sk/query",
			`{"meta":{"server":"jp","eventId":170,"scope":"world_bloom","characterId":17,"fetchedAt":1},"ranks":[{"rank":42,"userId":"12345678901234","name":"tester","score":765432,"timestamp":1}]}`,
			false, true, 765432, ""},
		{"total query", "/api/v2/cloud/events/jp/170/leaderboards/total/sk/query",
			`{"meta":{"server":"jp","eventId":170,"scope":"total","fetchedAt":1},"ranks":[{"rank":88,"userId":"12345678901234","name":"tester","score":654321,"timestamp":1}]}`,
			true, true, 654321, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gotPath string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotPath = r.URL.Path
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			tracker := sekaiapi.NewTrackerClient(&config.TrackerConfig{BaseURL: server.URL}).WithContext(context.Background())
			input := EventPlannerInput{TargetRank: 100, TotalRanking: tc.total}
			var point int64
			var text string
			if tc.current {
				var known bool
				point, known, text = resolveEventPlannerCurrentPoint(tracker, "12345678901234", renderregion.JP, wlEvent, wlQuery, input)
				if !known {
					t.Fatal("current point unknown")
				}
			} else {
				var err error
				point, text, err = resolveEventPlannerTargetPoint(tracker, renderregion.JP, wlEvent, wlQuery, input)
				if err != nil {
					t.Fatalf("target point: %v", err)
				}
			}
			if gotPath != tc.path || point != tc.wantPt || text != tc.wantText {
				t.Fatalf("path %s, point %d, text %q", gotPath, point, text)
			}
		})
	}

	server := httptest.NewServer(http.HandlerFunc(http.NotFound))
	defer server.Close()
	tracker := sekaiapi.NewTrackerClient(&config.TrackerConfig{BaseURL: server.URL}).WithContext(context.Background())
	point, known, warning := resolveEventPlannerCurrentPoint(tracker, "12345678901234", renderregion.JP, &masterdata.Event{ID: 170}, AutoQuery{}, EventPlannerInput{})
	if point != 0 || !known || warning != i18n.T("event.planner.current_zero.not_ranked") {
		t.Fatalf("tracker miss = %d %v %q", point, known, warning)
	}
}

func TestEventPlannerRankingHelpers(t *testing.T) {
	event := &masterdata.Event{ID: 123, EventType: "World_Bloom"}
	if eventPlannerUseWorldBloomRanking(nil, false) || eventPlannerUseWorldBloomRanking(event, true) || !eventPlannerUseWorldBloomRanking(event, false) {
		t.Fatal("world bloom ranking classification mismatch")
	}
	for raw, want := range map[string]int64{"": 0, "invalid": 0, "-5": 0, " 123 ": 123} {
		uid, ok := eventPlannerUserID(raw)
		if uid != want || ok != (want > 0) {
			t.Errorf("eventPlannerUserID(%q) = %d %v", raw, uid, ok)
		}
	}
	primary, metadata := 9, 10
	if id, ok := eventPlannerWorldBloomCharacterID(AutoQuery{WorldBloomCharacterID: &primary, MetadataWorldBloomCharacterID: &metadata}); !ok || id != 9 {
		t.Fatalf("primary character = %d %v", id, ok)
	}
	if id, ok := eventPlannerWorldBloomCharacterID(AutoQuery{MetadataWorldBloomCharacterID: &metadata}); !ok || id != 10 {
		t.Fatalf("metadata character = %d %v", id, ok)
	}
	if _, ok := eventPlannerWorldBloomCharacterID(AutoQuery{}); ok {
		t.Fatal("unexpected character")
	}
	if got := eventPlannerCurrentPointTrackerWarning(errors.New("offline"), true); got != i18n.T("event.planner.current_zero.read_failed_wl") {
		t.Fatalf("WL read failure warning = %q", got)
	}
	if got := eventPlannerCurrentPointTrackerWarning(sekaiapi.ErrRankingNotFound, false); got != i18n.T("event.planner.current_zero.not_ranked") {
		t.Fatalf("not ranked warning = %q", got)
	}
}

func TestEventPlannerBoostMultiplierMatchesDeckBoostDisplay(t *testing.T) {
	want := map[int]int64{0: 1, 1: 5, 2: 10, 3: 15, 4: 20, 5: 25, 6: 27, 7: 29, 8: 31, 9: 33, 10: 35, 99: 1, -1: 1}
	for boost, multiplier := range want {
		if got := eventPlannerBoostMultiplier(boost); got != multiplier {
			t.Errorf("eventPlannerBoostMultiplier(%d) = %d, want %d", boost, got, multiplier)
		}
	}
	rows := eventPlannerBoostRows(100, []int{0, 2}, 0)
	if len(rows) != 2 || rows[0].Plays != 0 || rows[1].PointPerPlay != 1_000 || rows[1].Energy != 0 {
		t.Fatalf("rows without remaining points = %+v", rows)
	}
}

func TestEventPlannerDailyPoint(t *testing.T) {
	day := int64(24 * time.Hour / time.Millisecond)
	startAt := int64(1_000_000)
	aggregateAt := startAt + 10*day
	now := startAt + 4*day
	for _, tc := range []struct {
		name                                   string
		target, current, start, aggregate, now int64
		known                                  bool
		want                                   int64
	}{
		{"remaining time when current known", 10_000_000, 1_000_000, startAt, aggregateAt, now, true, 1_500_000},
		{"full time when current unknown", 10_000_000, 1_000_000, startAt, aggregateAt, now, false, 1_000_000},
		{"half-day rounding", 1_000, 100, 0, 2 * day, day, true, 900},
		{"zero target", 0, 0, 0, day, 0, false, 0},
		{"empty period", 100, 0, day, day, 0, false, 0},
		{"target reached", 100, 200, 0, day, day / 2, true, 0},
		{"after aggregate", 100, 0, 0, day, 2 * day, true, 100},
	} {
		if got := eventPlannerDailyPoint(tc.target, tc.current, tc.start, tc.aggregate, tc.now, tc.known); got != tc.want {
			t.Errorf("%s: daily point = %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestEventPlannerDeckFormatting(t *testing.T) {
	cards := eventPlannerDeckCards([]drawing.DeckCardData{{
		CardThumbnail:  drawing.CardFullThumbnailRequest{CardID: 1, CardThumbnailPath: "a"},
		SkillLevel:     "2",
		SkillRate:      3.5,
		EventBonusRate: 4.5,
	}})
	if len(cards) != 1 || cards[0].CardThumbnail.CardThumbnailPath != "a" || cards[0].SkillLevel != "2" || cards[0].SkillRate != 3.5 || cards[0].EventBonusRate != 4.5 {
		t.Fatalf("deck cards = %+v", cards)
	}
	for _, tt := range []struct {
		query AutoQuery
		label string
	}{
		{query: AutoQuery{FixedCards: []int{1}, UseCurrentDeck: true}, label: i18n.T("event.planner.deck.fixed")},
		{query: AutoQuery{FixedCharacters: []int{1}}, label: i18n.T("event.planner.deck.fixed")},
		{query: AutoQuery{UseCurrentDeck: true, MaxProfile: true}, label: i18n.T("event.planner.deck.current")},
		{query: AutoQuery{MaxProfile: true}, label: i18n.T("event.planner.deck.max_profile")},
		{query: AutoQuery{SubMaxProfile: true}, label: i18n.T("event.planner.deck.sub_max_profile")},
		{query: AutoQuery{}, label: i18n.T("event.planner.deck.optimal")},
	} {
		got := buildEventPlannerDeckSummary(tt.query, 123456, 12.34, 45)
		if !strings.HasPrefix(got, tt.label+" / ") || !strings.Contains(got, "123,456") || !strings.Contains(got, "12.3%") {
			t.Errorf("summary = %q", got)
		}
	}
	if got := buildEventPlannerDeckSummary(AutoQuery{}, 0, 0, 0); got != i18n.T("event.planner.deck.optimal") {
		t.Fatalf("summary without totals = %q", got)
	}

	value, rate, text := 7, 1.25, " title "
	if eventPlannerIntValue(nil) != 0 || eventPlannerIntValue(&value) != 7 {
		t.Fatal("int pointer helper mismatch")
	}
	if eventPlannerFloatValue(nil) != 0 || eventPlannerFloatValue(&rate) != 1.25 {
		t.Fatal("float pointer helper mismatch")
	}
	if eventPlannerStringValue(nil, "fallback") != "fallback" || eventPlannerStringValue(new(string), "fallback") != "fallback" || eventPlannerStringValue(&text, "fallback") != text {
		t.Fatal("string pointer helper mismatch")
	}

	helper := assets.NewAssetHelper(t.TempDir(), nil)
	if got := eventPlannerEventBannerPath(helper, renderregion.JP, nil); got != "" {
		t.Fatalf("nil event banner = %q", got)
	}
	if got := eventPlannerEventBannerPath(helper, renderregion.JP, &masterdata.Event{}); got != "" {
		t.Fatalf("event without bundle banner = %q", got)
	}
	if got := eventPlannerEventBannerPath(helper, renderregion.JP, &masterdata.Event{AssetBundleName: "bundle"}); !strings.Contains(got, "bundle/bundle.png") {
		t.Fatalf("event banner = %q", got)
	}
}
