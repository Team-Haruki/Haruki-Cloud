package deck

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	json "haruki-cloud/internal/jsonutil"
)

type chartSourceStub struct {
	charts map[int]string
	err    error
	calls  int
}

func (s *chartSourceStub) ChartText(_ context.Context, _ string, musicID int, _ string) (string, bool, error) {
	s.calls++
	text, found := s.charts[musicID]
	return text, found, s.err
}

func TestAttachMusicChart(t *testing.T) {
	const chart = "#BPM01:128\r\n#00008:01"
	for name, test := range map[string]struct {
		recType string
		option  map[string]any
		err     error
		want    bool
	}{
		"challenge":       {recType: "challenge", option: map[string]any{"music_id": 1, "music_diff": "master"}, want: true},
		"event":           {recType: "event", option: map[string]any{"music_id": 1, "music_diff": "master"}, want: true},
		"no chart":        {recType: "event", option: map[string]any{"music_id": 2, "music_diff": "master"}},
		"random song":     {recType: "event", option: map[string]any{"music_id": omakaseMusicID, "music_diff": "master"}},
		"no difficulty":   {recType: "event", option: map[string]any{"music_id": 1}},
		"bonus decks":     {recType: "bonus", option: map[string]any{"music_id": 1, "music_diff": "master"}},
		"MySekai":         {recType: "mysekai", option: map[string]any{"music_id": 1, "music_diff": "master"}},
		"unreadable file": {recType: "event", option: map[string]any{"music_id": 1, "music_diff": "master"}, err: errors.New("storage")},
	} {
		t.Run(name, func(t *testing.T) {
			controller := &Controller{}
			controller.SetMusicChartSource(&chartSourceStub{charts: map[int]string{1: chart, omakaseMusicID: chart}, err: test.err})
			req := RecommendRequest{Region: "jp", RecommendType: test.recType}
			controller.attachMusicChart(t.Context(), &req, test.option)
			ref, _ := test.option[musicChartRefKey].(string)
			if got := req.MusicCharts[ref] == chart && ref != ""; got != test.want {
				t.Fatalf("ref %q, charts %v", ref, req.MusicCharts)
			}
			if !test.want && (ref != "" || len(req.MusicCharts) != 0) {
				t.Fatalf("a song without a chart changed the request: ref %q, charts %v", ref, req.MusicCharts)
			}
		})
	}
	option := map[string]any{"music_id": 1, "music_diff": "master"}
	(&Controller{}).attachMusicChart(t.Context(), &RecommendRequest{RecommendType: "event"}, option)
	if _, ok := option[musicChartRefKey]; ok {
		t.Fatal("a controller without a chart source named a chart")
	}
}

const chartScoredDecks = `{"decks":[{"score":900,"live_score":900,"total_power":200,"multi_live_score_up":110,` +
	`"chart_score":{"score":900,"score_min":800,"score_max":950,"micro_score":910,"micro_score_max":960},` +
	`"cards":[{"card_id":1001,"level":60,"default_image":"normal"}]}],` +
	`"score_source":"chart","chart_error":null,"chart_error_code":null,` +
	`"micro_points":[{"time":12.5,"note_type":"tap","critical":true,"skill_index":5,"aim_ms":-20.5,"earliest_ms":-40,"latest_ms":-2,"success_rate":0.8,"skill_score":0.01}]}`

func newChartTestRecommender(t *testing.T, recommend http.HandlerFunc) *RemoteDeckRecommender {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch strings.TrimSuffix(r.URL.Path, "/") {
		case "/update/masterdata", "/update/musicmetas/string":
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case "/cache_userdata":
			_, _ = w.Write([]byte(`{"userdata_hash":"test-userdata-hash"}`))
		case "/recommend":
			recommend(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	recommender := newStandaloneTestRemoteDeckRecommender(server.URL, server.Client())
	recommender.masterdataDir = "/masterdata"
	recommender.region = "jp"
	recommender.maxRetries = 0
	return recommender
}

func chartTestRequest(chart string) RecommendRequest {
	option := func(character int) map[string]any {
		return map[string]any{"algorithm": "xbb", "limit": 1, "challenge_live_character_id": character, musicChartRefKey: "1-master"}
	}
	return RecommendRequest{
		Region: "jp", RecommendType: "challenge",
		UserData: []byte(`{"user":"ok"}`), MusicMeta: []byte(`[{"music_id":1}]`),
		MusicCharts: map[string]string{"1-master": chart},
		BatchOption: []map[string]any{option(1), option(2)},
	}
}

func TestRemoteBatchSendsOneChartForAllOptions(t *testing.T) {
	const chart = "#BPM01:128\r\n#00008:01"
	recommender := newChartTestRecommender(t, func(w http.ResponseWriter, r *http.Request) {
		var payloads [][]byte
		if err := decodeDeckMultipartPayload(r.Body, &payloads); err != nil {
			t.Errorf("decode payload: %v", err)
			return
		}
		var body struct {
			Charts  map[string]string `json:"music_charts"`
			Options []map[string]any  `json:"batch_options"`
		}
		if err := json.Unmarshal(payloads[0], &body); err != nil {
			t.Errorf("decode body: %v", err)
			return
		}
		if len(body.Charts) != 1 || body.Charts["1-master"] != chart {
			t.Errorf("music_charts = %q", body.Charts)
		}
		for _, option := range body.Options {
			if option[musicChartRefKey] != "1-master" || option[musicChartKey] != nil {
				t.Errorf("option = %v", option)
			}
		}
		_, _ = w.Write([]byte(`[{"alg":"xbb","result":` + chartScoredDecks + `},{"alg":"xbb","result":` + chartScoredDecks + `}]`))
	})

	result, err := recommender.Recommend(chartTestRequest(chart))
	if err != nil {
		t.Fatalf("Recommend() error = %v", err)
	}
	deck := result.Decks[0]
	if deck.ScoreSource != scoreSourceChart || deck.ChartScore == nil || deck.ChartScore.ScoreMax != 950 ||
		deck.ChartScore.MicroScore == nil || *deck.ChartScore.MicroScore != 910 {
		t.Fatalf("deck = %+v, chart score %+v", deck, deck.ChartScore)
	}
	if len(result.MicroPoints) != 1 || result.MicroPoints[0].SkillIndex != 5 || result.MicroPoints[0].AimMs != -20.5 {
		t.Fatalf("micro points = %+v", result.MicroPoints)
	}
}

func TestRemoteLegacyRequestCarriesTheChartInline(t *testing.T) {
	const chart = "#BPM01:128\r\n#00008:01"
	recommender := newChartTestRecommender(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.Header.Get("Content-Type"), "application/octet-stream") {
			http.NotFound(w, r)
			return
		}
		var option map[string]any
		if err := json.NewDecoder(r.Body).Decode(&option); err != nil {
			t.Errorf("decode option: %v", err)
			return
		}
		if option[musicChartKey] != chart || option[musicChartRefKey] != nil {
			t.Errorf("option = %v", option)
		}
		_, _ = w.Write([]byte(chartScoredDecks))
	})
	req := chartTestRequest(chart)
	result, err := recommender.Recommend(req)
	if err != nil {
		t.Fatalf("Recommend() error = %v", err)
	}
	if result.Decks[0].ScoreSource != scoreSourceChart {
		t.Fatalf("score source = %q", result.Decks[0].ScoreSource)
	}
	if req.BatchOption[0][musicChartRefKey] != "1-master" {
		t.Fatal("the shared option was changed")
	}
}
