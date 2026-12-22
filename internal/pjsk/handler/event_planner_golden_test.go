package handler

import (
	"bytes"
	"context"
	stdjson "encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"haruki-cloud/config"
	json "haruki-cloud/internal/jsonutil"
	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	renderdeck "haruki-cloud/internal/pjsk/render/deck"
	"haruki-cloud/internal/pjsk/render/masterdata"
	"haruki-cloud/internal/pjsk/render/provider"
	rendersnapshot "haruki-cloud/internal/pjsk/render/snapshot"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/utils/usererror"
)

// eventPlannerGoldenPath holds the Drawing payloads and user errors the
// event planner produced before its computation moved out of the handler;
// the move must not change a byte of either. Regenerate only for an
// intended output change: HARUKI_UPDATE_GOLDEN=1 go test ./internal/pjsk/handler -run TestEventPlannerPayloadGolden
const eventPlannerGoldenPath = "testdata/event_planner_payload.golden.json"

// eventPlannerGoldenEventStart is a fixed, long-past start so the daily
// point of explicit-event cases does not depend on the clock.
const eventPlannerGoldenEventStart = int64(1_700_000_000_000)

type eventPlannerGoldenCase struct {
	name   string
	params eventPlannerCommandParams
	// tracker answers a tracker API path with a status and JSON body.
	tracker func(path string) (int, string)
	// clockDependent cases pick or simulate an event relative to now, so
	// their daily point is dropped before comparison.
	clockDependent bool
}

type eventPlannerGoldenResult struct {
	Payload   json.RawMessage `json:"payload,omitempty"`
	Error     string          `json:"error,omitempty"`
	ErrorCode string          `json:"error_code,omitempty"`
}

func TestEventPlannerPayloadGolden(t *testing.T) {
	omakase := []eventPlannerSongSelection{{Query: "野车", Difficulty: "master", MusicID: renderdeck.OmakaseMusicID}}
	trackerLine := func(score int) func(string) (int, string) {
		return func(path string) (int, string) {
			switch {
			case strings.HasSuffix(path, "/sk/line"):
				return http.StatusOK, `{"meta":{"server":"jp","eventId":100,"fetchedAt":1},"ranks":[{"rank":100,"score":` + strconv.Itoa(score) + `,"timestamp":1}]}`
			case strings.HasSuffix(path, "/sk/query"):
				if strings.Contains(path, "/world-bloom/") {
					return http.StatusOK, `{"meta":{"server":"jp","eventId":100,"fetchedAt":1},"ranks":[{"rank":42,"userId":"12345678901234","name":"tester","score":123456,"timestamp":1}]}`
				}
				return http.StatusNotFound, `{}`
			}
			return http.StatusNotFound, `{}`
		}
	}
	cases := []eventPlannerGoldenCase{
		{
			name: "explicit_event_point_and_current",
			params: eventPlannerCommandParams{
				TargetPoint: 25_000, CurrentPoint: 1_000, CurrentPointSet: true,
				Deck:  deckAutoQueryParams{EventID: drawing.IntPtr(90), MaxProfile: true},
				Songs: omakase, Boosts: []int{1, 5, 10},
			},
		},
		{
			name: "explicit_event_tracker_failure_sub_max_profile",
			params: eventPlannerCommandParams{
				TargetPoint: 3_000_000,
				Deck:        deckAutoQueryParams{EventID: drawing.IntPtr(90), SubMaxProfile: true},
				Songs:       omakase, Boosts: []int{5, 10},
			},
			tracker: func(string) (int, string) { return http.StatusInternalServerError, `{}` },
		},
		{
			name: "world_link_rank_target_tracker_current",
			params: eventPlannerCommandParams{
				TargetRank: 100,
				Deck:       deckAutoQueryParams{EventID: drawing.IntPtr(100), WorldBloomCharacterID: drawing.IntPtr(21), MaxProfile: true},
				Songs:      omakase, Boosts: []int{3, 10},
			},
			tracker: trackerLine(456_789),
		},
		{
			name: "world_link_total_ranking_not_ranked",
			params: eventPlannerCommandParams{
				TargetRank: 100, TotalRanking: true,
				Deck:  deckAutoQueryParams{EventID: drawing.IntPtr(100), WorldBloomCharacterID: drawing.IntPtr(21), MaxProfile: true},
				Songs: omakase, Boosts: []int{10},
			},
			tracker: trackerLine(987_654),
		},
		{
			name: "world_link_rank_without_character",
			params: eventPlannerCommandParams{
				TargetRank: 100,
				Deck:       deckAutoQueryParams{EventID: drawing.IntPtr(100), MaxProfile: true},
				Songs:      omakase, Boosts: []int{10},
			},
			tracker: trackerLine(1),
		},
		{
			name: "rank_target_without_line",
			params: eventPlannerCommandParams{
				TargetRank: 100,
				Deck:       deckAutoQueryParams{EventID: drawing.IntPtr(90), MaxProfile: true},
				Songs:      omakase, Boosts: []int{10},
			},
			tracker: func(path string) (int, string) {
				return http.StatusOK, `{"meta":{"server":"jp","eventId":90,"fetchedAt":1},"ranks":[]}`
			},
		},
		{
			name: "auto_current_event",
			params: eventPlannerCommandParams{
				TargetPoint: 50_000, CurrentPoint: 500, CurrentPointSet: true,
				Deck:  deckAutoQueryParams{MaxProfile: true},
				Songs: omakase, Boosts: []int{5},
			},
			clockDependent: true,
		},
		{
			name: "simulated_attribute_event",
			params: eventPlannerCommandParams{
				TargetPoint: 70_000,
				Deck:        deckAutoQueryParams{EventAttr: "cute", MaxProfile: true},
				Songs:       omakase, Boosts: []int{5},
			},
			clockDependent: true,
		},
		{
			name: "simulated_rank_target",
			params: eventPlannerCommandParams{
				TargetRank: 100,
				Deck:       deckAutoQueryParams{EventAttr: "cute", MaxProfile: true},
				Songs:      omakase, Boosts: []int{5},
			},
		},
		{
			name: "default_songs",
			params: eventPlannerCommandParams{
				TargetPoint: 50_000, CurrentPoint: 0, CurrentPointSet: true,
				Deck:   deckAutoQueryParams{EventID: drawing.IntPtr(90), MaxProfile: true},
				Boosts: []int{5, 10},
			},
		},
		{
			name: "song_query_through_music_resolver",
			params: eventPlannerCommandParams{
				TargetPoint: 50_000, CurrentPoint: 10, CurrentPointSet: true,
				Deck:   deckAutoQueryParams{EventID: drawing.IntPtr(90), MaxProfile: true},
				Songs:  []eventPlannerSongSelection{{Query: "おまかせ", Difficulty: "master"}},
				Boosts: []int{2},
			},
		},
		{
			name: "deck_music_query_song",
			params: eventPlannerCommandParams{
				TargetPoint: 50_000, CurrentPoint: 10, CurrentPointSet: true,
				Deck:   deckAutoQueryParams{EventID: drawing.IntPtr(90), MaxProfile: true, MusicQuery: "おまかせ"},
				Boosts: []int{2},
			},
		},
		{
			name: "unknown_event",
			params: eventPlannerCommandParams{
				TargetPoint: 50_000,
				Deck:        deckAutoQueryParams{EventID: drawing.IntPtr(999), MaxProfile: true},
				Songs:       omakase,
			},
		},
	}

	results := make(map[string]eventPlannerGoldenResult, len(cases))
	for _, tc := range cases {
		results[tc.name] = runEventPlannerGoldenCase(t, tc)
	}
	got, err := json.MarshalIndent(results, "", "  ")
	if err != nil {
		t.Fatalf("marshal golden results: %v", err)
	}
	got = append(got, '\n')
	if os.Getenv("HARUKI_UPDATE_GOLDEN") == "1" {
		if err := os.MkdirAll(filepath.Dir(eventPlannerGoldenPath), 0o755); err != nil {
			t.Fatalf("mkdir testdata: %v", err)
		}
		if err := os.WriteFile(eventPlannerGoldenPath, got, 0o644); err != nil {
			t.Fatalf("write golden: %v", err)
		}
	}
	want, err := os.ReadFile(eventPlannerGoldenPath)
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("event planner output drifted from %s\n--- got ---\n%s", eventPlannerGoldenPath, got)
	}
}

func runEventPlannerGoldenCase(t *testing.T, tc eventPlannerGoldenCase) eventPlannerGoldenResult {
	t.Helper()
	ctx := context.Background()

	var mu sync.Mutex
	var payload []byte
	drawingHandler := func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path == "/api/pjsk/event/planner" {
			mu.Lock()
			payload = body
			mu.Unlock()
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("planner-render"))
	}

	app, _ := newExecutionCoverageApp(t)
	// Distinct start times keep the deck controller's choice of template
	// event for simulated events independent of map order.
	day := int64(24 * time.Hour / time.Millisecond)
	app.Decks = newHandlerTestDeckControllerWithDrawing(t, renderregion.JP, map[int]*masterdata.Event{
		90: {ID: 90, Name: "Golden Marathon", EventType: "marathon", AssetBundleName: "event_golden_90",
			StartAt: eventPlannerGoldenEventStart, AggregateAt: eventPlannerGoldenEventStart + 8*day},
		100: {ID: 100, Name: "Golden World Link", EventType: "world_bloom", AssetBundleName: "event_golden_100",
			StartAt: eventPlannerGoldenEventStart + 20*day, AggregateAt: eventPlannerGoldenEventStart + 30*day},
	}, drawingHandler)
	app.Music = newHandlerTestMusicController(t)
	src := newEventPlannerGoldenProvider(t)
	app.Provider = src
	app.Providers = map[renderregion.Value]provider.MasterDataProvider{renderregion.JP: src}
	app.Bindings = newHandlerTestBindingService(t)
	if _, err := app.Bindings.Bind(ctx, "qq", "planner", "12345678901234"); err != nil {
		t.Fatalf("bind planner user: %v", err)
	}
	app.Snapshots = rendersnapshot.NewStaticSnapshotProvider(&runtimeSnapshotStub{})
	app.Config.UserSnapshot.AllowFallback = true
	if tc.tracker != nil {
		trackerServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			status, body := tc.tracker(r.URL.Path)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))
		t.Cleanup(trackerServer.Close)
		app.Tracker = sekaiapi.NewTrackerClient(&config.TrackerConfig{BaseURL: trackerServer.URL})
	}

	rc := executionCoverageContext(t, app, "event-planner", tc.params)
	rc.Platform = "qq"
	rc.PlatformUserID = "planner"
	rc.Cmd.RequesterPlatform = "qq"
	rc.Cmd.RequesterUserID = "planner"
	_, err := appFamilies(app).eventPlanner.executeEventPlanner(rc)
	if err != nil {
		result := eventPlannerGoldenResult{Error: err.Error()}
		if ue, ok := usererror.As(err); ok {
			result.ErrorCode = string(ue.Code)
		}
		return result
	}
	mu.Lock()
	defer mu.Unlock()
	if len(payload) == 0 {
		t.Fatalf("%s: planner did not post to Drawing", tc.name)
	}
	return eventPlannerGoldenResult{Payload: normalizeEventPlannerGoldenPayload(t, payload, tc.clockDependent)}
}

// normalizeEventPlannerGoldenPayload re-encodes the payload with sorted
// keys and exact numbers and masks timestamps; clock-dependent cases also
// drop daily_point.
func normalizeEventPlannerGoldenPayload(t *testing.T, raw []byte, clockDependent bool) json.RawMessage {
	t.Helper()
	decoder := stdjson.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var decoded map[string]any
	if err := decoder.Decode(&decoded); err != nil {
		t.Fatalf("decode planner payload: %v\n%s", err, raw)
	}
	if clockDependent {
		delete(decoded, "daily_point")
	}
	maskEventPlannerGoldenClock(decoded)
	out, err := stdjson.Marshal(decoded)
	if err != nil {
		t.Fatalf("encode planner payload: %v", err)
	}
	return out
}

// maskEventPlannerGoldenClock replaces the request and profile timestamps,
// which Cloud stamps with the current time, wherever they appear.
func maskEventPlannerGoldenClock(value any) {
	switch typed := value.(type) {
	case map[string]any:
		for key, item := range typed {
			if key == "dt" || key == "update_time" {
				typed[key] = "<clock>"
				continue
			}
			maskEventPlannerGoldenClock(item)
		}
	case []any:
		for _, item := range typed {
			maskEventPlannerGoldenClock(item)
		}
	}
}

func newEventPlannerGoldenProvider(t *testing.T) provider.MasterDataProvider {
	t.Helper()
	root := t.TempDir()
	day := int64(24 * time.Hour / time.Millisecond)
	now := time.Now().UnixMilli()
	writeJSONFile(t, root+"/events.json", []map[string]any{
		{"id": 90, "eventType": "marathon", "unit": "idol", "name": "Golden Marathon", "assetbundleName": "event_golden_90",
			"startAt": eventPlannerGoldenEventStart, "aggregateAt": eventPlannerGoldenEventStart + 8*day, "closedAt": eventPlannerGoldenEventStart + 9*day},
		{"id": 100, "eventType": "world_bloom", "unit": "", "name": "Golden World Link", "assetbundleName": "event_golden_100",
			"startAt": eventPlannerGoldenEventStart + 20*day, "aggregateAt": eventPlannerGoldenEventStart + 30*day, "closedAt": eventPlannerGoldenEventStart + 31*day},
		{"id": 110, "eventType": "marathon", "unit": "street", "name": "Golden Current", "assetbundleName": "event_golden_110",
			"startAt": now - day, "aggregateAt": now + 6*day, "closedAt": now + 7*day},
	})
	writeJSONFile(t, root+"/worldBlooms.json", []map[string]any{
		{"id": 1, "eventId": 100, "gameCharacterId": 21, "worldBloomChapterType": "normal", "chapterNo": 1,
			"chapterStartAt": eventPlannerGoldenEventStart + 20*day, "aggregateAt": eventPlannerGoldenEventStart + 25*day},
		{"id": 2, "eventId": 100, "gameCharacterId": 5, "worldBloomChapterType": "normal", "chapterNo": 2,
			"chapterStartAt": eventPlannerGoldenEventStart + 25*day, "aggregateAt": eventPlannerGoldenEventStart + 30*day},
	})
	return provider.NewLocalProvider(root, renderregion.JP)
}
