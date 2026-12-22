package deck

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

const testDeckRecommendResponse = `[{"alg":"ga","cost_time":0.1,"wait_time":0.0,"result":{"decks":[{"score":100,"live_score":100,"mysekai_event_point":0,"total_power":200,"event_bonus_rate":20,"support_deck_bonus_rate":0,"multi_live_score_up":110,"cards":[{"card_id":1001,"level":60,"master_rank":5,"skill_level":4,"skill_score_up":120,"event_bonus_rate":20,"episode1_read":true,"episode2_read":true,"after_training":true,"default_image":"special_training","has_canvas_bonus":false}]}]}}]`

// TestRemoteAdminTokenOnlyOnUpdateRoutes checks that the configured
// deck-service admin token rides on /update/* calls and never on recommend
// traffic, and that no Authorization header is sent without a token.
func TestRemoteAdminTokenOnlyOnUpdateRoutes(t *testing.T) {
	const token = "deck-admin-token-0123456789"
	for _, tc := range []struct {
		name       string
		adminToken string
		wantUpdate string
	}{
		{name: "token", adminToken: token, wantUpdate: "Bearer " + token},
		{name: "no token", adminToken: "", wantUpdate: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			seen := map[string][]string{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer r.Body.Close()
				path := strings.TrimSuffix(r.URL.Path, "/")
				mu.Lock()
				seen[path] = append(seen[path], r.Header.Get("Authorization"))
				mu.Unlock()
				switch path {
				case "/update/musicmetas/string":
					_, _ = w.Write([]byte(`{"status":"ok"}`))
				case "/cache_userdata":
					_, _ = w.Write([]byte(`{"userdata_hash":"test-userdata-hash"}`))
				case "/recommend":
					_, _ = w.Write([]byte(testDeckRecommendResponse))
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			recommender := newStandaloneTestRemoteDeckRecommender(server.URL, server.Client())
			recommender.defaultAlgs = []string{"ga"}
			recommender.masterdataDir = "/masterdata"
			recommender.region = "jp"
			recommender.maxRetries = 0
			recommender.adminToken = tc.adminToken
			state := testRemoteTargetState(t, recommender)
			state.masterdataReady = true

			result, err := recommender.Recommend(RecommendRequest{
				Region:    "jp",
				UserData:  []byte(`{"user":"ok"}`),
				MusicMeta: []byte(`[{"music_id":10000,"difficulty":"master"}]`),
				BatchOption: []map[string]any{
					{"algorithm": "ga", "target": "score", "live_type": "multi", "limit": 1},
				},
			})
			if err != nil {
				t.Fatalf("Recommend() error = %v", err)
			}
			if result == nil || len(result.Decks) != 1 {
				t.Fatalf("unexpected recommend result: %+v", result)
			}

			mu.Lock()
			defer mu.Unlock()
			updates := seen["/update/musicmetas/string"]
			if len(updates) == 0 {
				t.Fatalf("expected a music metas push, saw %v", seen)
			}
			for _, got := range updates {
				if got != tc.wantUpdate {
					t.Fatalf("update Authorization = %q, want %q", got, tc.wantUpdate)
				}
			}
			if len(seen["/recommend"]) == 0 {
				t.Fatalf("expected a recommend call, saw %v", seen)
			}
			for path, values := range seen {
				if strings.HasPrefix(path, "/update/") {
					continue
				}
				for _, got := range values {
					if got != "" {
						t.Fatalf("%s carried Authorization %q", path, got)
					}
				}
			}
		})
	}
}
