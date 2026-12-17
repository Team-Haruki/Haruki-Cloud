package deck

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	json "haruki-cloud/internal/jsonutil"
	renderregion "haruki-cloud/internal/pjsk/region"
)

func TestNormalizeRecommendAlgorithmAcceptsXBB(t *testing.T) {
	for _, raw := range []string{"xbb", "XBB", " Xbb "} {
		if got := normalizeRecommendAlgorithm(raw); got != "xbb" {
			t.Fatalf("normalizeRecommendAlgorithm(%q) = %q, want xbb", raw, got)
		}
	}
	if got := displayRecommendAlgorithm("xbb"); got != "XBB" {
		t.Fatalf("displayRecommendAlgorithm(xbb) = %q, want XBB", got)
	}
	// The engine's XBB search covers every target, so unlike dfs it is not
	// rewritten for the skill target.
	for _, target := range []string{"score", "power", "skill", "bonus", "mysekai"} {
		if got := normalizeRecommendAlgorithmForTarget("xbb", target); got != "xbb" {
			t.Fatalf("normalizeRecommendAlgorithmForTarget(xbb, %s) = %q, want xbb", target, got)
		}
	}
	if got := normalizeRecommendAlgorithmForTarget("dfs", "skill"); got != "dfs_ga" {
		t.Fatalf("normalizeRecommendAlgorithmForTarget(dfs, skill) = %q, want dfs_ga", got)
	}
	got := normalizeRecommendAlgorithmsForService([]string{"XBB", "rl", "xbb", "bogus"})
	if !slices.Equal(got, []string{"xbb", "rl"}) {
		t.Fatalf("normalizeRecommendAlgorithmsForService() = %v, want [xbb rl]", got)
	}
}

func newXBBTestRecommender(t *testing.T, defaultAlgs []string) PjskDeckRecommender {
	t.Helper()
	provider := newRemoteEngineProvider(RecommendConfig{
		ServiceBaseURL: "http://example.com",
		MasterdataDir:  "/masterdata",
		DefaultAlgs:    defaultAlgs,
	})
	recommender, err := provider.Get("jp")
	if err != nil {
		t.Fatalf("provider.Get() error = %v", err)
	}
	return recommender
}

func batchAlgorithms(options []map[string]any) []string {
	algs := make([]string, 0, len(options))
	for _, option := range options {
		algs = append(algs, optionString(option, "algorithm"))
	}
	return algs
}

func TestExpandRecommendBatchOptionsXBB(t *testing.T) {
	recommender := newXBBTestRecommender(t, []string{"xbb", "dfs", "dfs_ga", "rl"})
	tests := []struct {
		name    string
		recType string
		option  map[string]any
		want    []string
	}{
		{"explicit no-event", "no_event", map[string]any{"algorithm": "xbb", "live_type": "multi", "target": "score"}, []string{"xbb"}},
		{"explicit skill target", "no_event", map[string]any{"algorithm": "xbb", "live_type": "solo", "target": "skill"}, []string{"xbb"}},
		{"explicit challenge", "challenge", map[string]any{"algorithm": "xbb", "live_type": "challenge", "target": "score"}, []string{"xbb"}},
		{"explicit mysekai", "mysekai", map[string]any{"algorithm": "xbb", "live_type": "mysekai", "target": "score"}, []string{"xbb"}},
		{"explicit event keeps xbb", "event", map[string]any{"algorithm": "xbb", "live_type": "multi", "target": "score"}, []string{"xbb"}},
		{"event all runs xbb", "event", map[string]any{"algorithm": "all", "live_type": "multi", "target": "score"}, []string{"xbb"}},
		{"event no choice runs xbb", "event", map[string]any{"live_type": "multi", "target": "score"}, []string{"xbb"}},
		{"event explicit dfs_ga runs rl", "event", map[string]any{"algorithm": "dfs_ga", "live_type": "multi", "target": "score"}, []string{"rl"}},
		{"event explicit ga runs rl", "event", map[string]any{"algorithm": "ga", "live_type": "multi", "target": "score"}, []string{"rl"}},
		{"event explicit dfs runs rl", "event", map[string]any{"algorithm": "dfs", "live_type": "multi", "target": "score"}, []string{"rl"}},
		{"event explicit rl", "event", map[string]any{"algorithm": "rl", "live_type": "multi", "target": "score"}, []string{"rl"}},
		{"explicit non-event dfs_ga kept", "no_event", map[string]any{"algorithm": "dfs_ga", "live_type": "multi", "target": "score"}, []string{"dfs_ga"}},
		{"explicit challenge rl kept", "challenge", map[string]any{"algorithm": "rl", "live_type": "challenge", "target": "score"}, []string{"rl"}},
		{"bonus default xbb collapses to dfs", "bonus", map[string]any{"algorithm": "xbb", "live_type": "solo", "target": "bonus", "target_bonus_list": []int{120}}, []string{"dfs"}},
		// "all" drops dfs from the configured defaults and keeps xbb.
		{"all from default_algs", "no_event", map[string]any{"algorithm": "all", "live_type": "multi", "target": "score"}, []string{"xbb", "dfs_ga", "rl"}},
		{"all skill target", "no_event", map[string]any{"algorithm": "all", "live_type": "solo", "target": "skill"}, []string{"xbb", "dfs_ga", "rl"}},
		{"all honors a subset key", "challenge", map[string]any{"algorithm": "all", "live_type": "challenge", "target": "score", recommendAlgorithmSubsetKey: []string{"dfs_ga", "rl"}}, []string{"dfs_ga", "rl"}},
		{"mysekai rl fallback", "mysekai", map[string]any{"algorithm": "rl", "live_type": "mysekai", "target": "score"}, []string{"rl", "ga", "dfs_ga"}},
		{"bonus list collapses to dfs", "bonus", map[string]any{"algorithm": "xbb", "live_type": "multi", "target": "bonus", "target_bonus_list": []int{150}}, []string{"dfs"}},
		{"bonus all collapses to dfs", "bonus", map[string]any{"algorithm": "all", "live_type": "multi", "target": "bonus", recommendAlgorithmSubsetKey: []string{"xbb", "rl"}}, []string{"dfs"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			options := expandRecommendBatchOptions(recommender, tt.recType, tt.option)
			if got := batchAlgorithms(options); !slices.Equal(got, tt.want) {
				t.Fatalf("batch algorithms = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestAggregateRemoteRecommendResultsLabelsXBB(t *testing.T) {
	deck := remoteRecommendDeck{Score: 100, LiveScore: 100, TotalPower: 10, Cards: []remoteRecommendCard{{CardID: 1}}}
	other := remoteRecommendDeck{Score: 90, LiveScore: 90, TotalPower: 9, Cards: []remoteRecommendCard{{CardID: 2}}}
	options := []map[string]any{
		{"algorithm": "xbb", "target": "score", "limit": 5},
		{"algorithm": "dfs_ga", "target": "score", "limit": 5},
	}
	results := []remoteBatchRecommendResult{
		{Alg: "xbb", CostTime: 0.002, Result: &remoteRecommendResult{Decks: []remoteRecommendDeck{deck}}},
		{Alg: "dfs_ga", CostTime: 0.4, Result: &remoteRecommendResult{Decks: []remoteRecommendDeck{deck, other}}},
	}
	result, err := aggregateRemoteRecommendResults("no_event", options, results)
	if err != nil {
		t.Fatalf("aggregateRemoteRecommendResults() error = %v", err)
	}
	if !slices.Equal(result.DeckAlgs, []string{"DGA+XBB", "DGA"}) {
		t.Fatalf("DeckAlgs = %v", result.DeckAlgs)
	}
	if result.CostTimes["XBB"] != 0.002 || result.CostTimes["DGA"] != 0.4 {
		t.Fatalf("CostTimes = %v", result.CostTimes)
	}
}

func TestBuildAutoRecommendRequestSendsExplicitXBB(t *testing.T) {
	var mu sync.Mutex
	var captured []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		switch r.URL.Path {
		case "/update/masterdata", "/update/musicmetas/string":
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case "/cache_userdata":
			var payloads [][]byte
			if err := decodeDeckMultipartPayload(r.Body, &payloads); err != nil {
				t.Errorf("decode cache_userdata payload: %v", err)
			}
			_, _ = w.Write([]byte(`{"userdata_hash":"test-userdata-hash"}`))
		case "/recommend":
			var payloads [][]byte
			if err := decodeDeckMultipartPayload(r.Body, &payloads); err != nil {
				t.Errorf("decode recommend payload: %v", err)
				return
			}
			var payload map[string]any
			if err := json.Unmarshal(payloads[0], &payload); err != nil {
				t.Errorf("decode recommend json: %v", err)
				return
			}
			mu.Lock()
			for _, option := range testJSONArrayObjects(payload["batch_options"]) {
				captured = append(captured, optionString(option, "algorithm"))
			}
			mu.Unlock()
			_, _ = w.Write([]byte(`[{"alg":"xbb","cost_time":0.003,"result":{"decks":[{"score":123,"live_score":123,"total_power":456,"event_bonus_rate":0,"multi_live_score_up":110,"cards":[{"card_id":1001,"level":50,"master_rank":1,"skill_level":4,"skill_score_up":100,"episode1_read":true,"episode2_read":true,"after_training":false,"default_image":"normal"}]}]}}]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	masterdataRoot := t.TempDir()
	if err := os.Mkdir(filepath.Join(masterdataRoot, "jp"), 0o755); err != nil {
		t.Fatalf("mkdir masterdata: %v", err)
	}

	controller := newTestDeckControllerWithMeta(t, RecommendConfig{
		Enabled:        true,
		ServiceBaseURL: server.URL,
		MasterdataDir:  masterdataRoot,
		DefaultAlgs:    []string{"ga"},
	}, &testMusicMetaSource{
		data: []byte(`[{"music_id":10000,"difficulty":"master","music_time":100,"event_rate":120,"base_score":1,"base_score_auto":1,"skill_score_solo":[1,1,1,1,1,1],"skill_score_auto":[1,1,1,1,1,1],"skill_score_multi":[1,1,1,1,1,1],"fever_score":1,"fever_end_time":1,"tap_count":100}]`),
	})
	for _, target := range []string{"score", "skill"} {
		mu.Lock()
		captured = nil
		mu.Unlock()
		request, err := controller.BuildAutoRecommendRequest(AutoQuery{
			Region:        "jp",
			RecommendType: "no_event",
			Algorithm:     "xbb",
			Target:        target,
			Limit:         1,
		})
		if err != nil {
			t.Fatalf("target %s: BuildAutoRecommendRequest() error = %v", target, err)
		}
		mu.Lock()
		got := slices.Clone(captured)
		mu.Unlock()
		if !slices.Equal(got, []string{"xbb"}) {
			t.Fatalf("target %s: batch algorithms = %v, want [xbb]", target, got)
		}
		if len(request.ModelName) != 1 || request.ModelName[0] != "XBB" {
			t.Fatalf("target %s: ModelName = %v, want [XBB]", target, request.ModelName)
		}
	}
}

// Every recommendation type runs a single xbb request when the caller names no
// algorithm, even with the legacy production default_algs; bonus target lists
// stay on DFS. Explicit choices follow the per-type rules.
func TestRecommendTypeAlgorithmDefaults(t *testing.T) {
	legacyAlgs := []string{"dfs", "ga", "dfs_ga", "rl"}
	controller := newTestDeckController(t, RecommendConfig{DefaultAlgs: legacyAlgs})
	recommender := newXBBTestRecommender(t, legacyAlgs)
	tests := []struct {
		name    string
		recType string
		query   AutoQuery
		want    []string
	}{
		{"event marathon", "event", AutoQuery{EventID: new(7)}, []string{"xbb"}},
		{"event world bloom chapter", "event", AutoQuery{EventID: new(180), WorldBloomCharacterID: new(20)}, []string{"xbb"}},
		{"event world bloom finale", "event", AutoQuery{EventID: new(999), MetadataWorldBloomFinale: true}, []string{"xbb"}},
		{"event skill target", "event", AutoQuery{Target: "skill"}, []string{"xbb"}},
		{"event explicit all", "event", AutoQuery{Algorithm: "all"}, []string{"xbb"}},
		{"event explicit dfs_ga", "event", AutoQuery{Algorithm: "dfs_ga"}, []string{"rl"}},
		{"event explicit xbb", "event", AutoQuery{Algorithm: "xbb"}, []string{"xbb"}},
		{"challenge", "challenge", AutoQuery{}, []string{"xbb"}},
		{"challenge character", "challenge", AutoQuery{ChallengeLiveCharacterID: new(21)}, []string{"xbb"}},
		{"challenge explicit dfs_ga", "challenge", AutoQuery{Algorithm: "dfs_ga"}, []string{"dfs_ga"}},
		{"challenge explicit all", "challenge", AutoQuery{Algorithm: "all"}, []string{"ga", "dfs_ga", "rl"}},
		{"no_event", "no_event", AutoQuery{}, []string{"xbb"}},
		{"no_event skill target", "no_event", AutoQuery{Target: "skill"}, []string{"xbb"}},
		{"no_event explicit rl", "no_event", AutoQuery{Algorithm: "rl"}, []string{"rl"}},
		{"mysekai", "mysekai", AutoQuery{}, []string{"xbb"}},
		{"mysekai explicit rl keeps fallback", "mysekai", AutoQuery{Algorithm: "rl"}, []string{"rl", "ga", "dfs_ga"}},
		{"bonus list", "bonus", AutoQuery{Args: "150 160"}, []string{"dfs"}},
		{"bonus explicit xbb", "bonus", AutoQuery{Algorithm: "xbb", TargetBonuses: []int{150}}, []string{"dfs"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			query := tt.query
			query.Region = "jp"
			query.RecommendType = tt.recType
			option, err := controller.buildRecommendOption(renderregion.JP, tt.recType, query)
			if err != nil {
				t.Fatalf("buildRecommendOption() error = %v", err)
			}
			options := expandRecommendBatchOptions(recommender, tt.recType, option)
			if got := batchAlgorithms(options); !slices.Equal(got, tt.want) {
				t.Fatalf("batch algorithms = %v, want %v", got, tt.want)
			}
		})
	}
}
