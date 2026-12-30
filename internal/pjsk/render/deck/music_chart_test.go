package deck

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	json "haruki-cloud/internal/jsonutil"
	"haruki-cloud/internal/pjsk/drawing"
	"haruki-cloud/utils/logger"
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

func newChartTestServer(t *testing.T, recommend http.HandlerFunc) *httptest.Server {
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
	return server
}

func newChartTestRecommender(t *testing.T, recommend http.HandlerFunc) *RemoteDeckRecommender {
	t.Helper()
	server := newChartTestServer(t, recommend)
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

func TestRemoteLegacyRequestLogsARefusedChartOnce(t *testing.T) {
	recommender := newChartTestRecommender(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.Header.Get("Content-Type"), "application/octet-stream") {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"decks":[{"score":1,"score_source":"music_metas"}],"chart_error":"bad line","chart_error_code":"parse_failed"}`))
	})
	var logs bytes.Buffer
	recommender.logger = logger.NewLogger("DeckRemoteChart", "WARN", &logs)
	if _, err := recommender.Recommend(chartTestRequest("broken")); err != nil {
		t.Fatalf("Recommend() error = %v", err)
	}
	if got := strings.Count(logs.String(), "code=parse_failed"); got != 1 {
		t.Fatalf("refusal logged %d times: %s", got, logs.String())
	}
}

func TestChartScoringIsOffByDefault(t *testing.T) {
	option := map[string]any{"live_type": "solo"}
	applyRecommendOptionOverrides(option, "no_event", AutoQuery{MicroTiming: true})
	if _, ok := option[microOptionsKey]; ok {
		t.Fatal("micro options were sent without chart scoring")
	}
	micro := 910
	result := &RecommendResult{Decks: []RecommendDeck{{ScoreSource: scoreSourceChart, ChartScore: &ChartScore{Score: 900, MicroScore: &micro}}}}
	request := &drawing.DeckRequest{DeckData: make([]drawing.DeckData, 1)}
	applyChartScoring(request, option, AutoQuery{}, result)
	encoded, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "chart_scor") || strings.Contains(string(encoded), "micro") {
		t.Fatalf("a request without chart scoring changed: %s", encoded)
	}
}

// The request to deck-service and the picture have to name the same numbers,
// and leaving them out has to give what was sent before they existed.
func TestMicroOptionsReachTheRequestAndThePicture(t *testing.T) {
	number := func(value int) *int { return &value }
	for name, test := range map[string]struct {
		options       *MicroOptions
		sent, drawing string
	}{
		"none": {
			sent:    `{"enabled":true,"fps":120,"hit_bias_ms":0,"hit_sigma_ms":13}`,
			drawing: `{"fps":120,"hit_sigma_ms":13,"hit_bias_ms":0,"success_rate":null}`,
		},
		"one of them": {
			options: &MicroOptions{FPS: number(60)},
			sent:    `{"enabled":true,"fps":60,"hit_bias_ms":0,"hit_sigma_ms":13}`,
			drawing: `{"fps":60,"hit_sigma_ms":13,"hit_bias_ms":0,"success_rate":null}`,
		},
		"early, no scatter": {
			options: &MicroOptions{FPS: number(60), HitSigmaMs: number(0), HitBiasMs: number(-5)},
			sent:    `{"enabled":true,"fps":60,"hit_bias_ms":-5,"hit_sigma_ms":0}`,
			drawing: `{"fps":60,"hit_sigma_ms":0,"hit_bias_ms":-5,"success_rate":null}`,
		},
		"one rate": {
			options: &MicroOptions{SuccessPercent: number(80)},
			sent:    `{"enabled":true,"fps":120,"hit_bias_ms":0,"hit_sigma_ms":13,"success_rate":0.8}`,
			drawing: `{"fps":120,"hit_sigma_ms":13,"hit_bias_ms":0,"success_rate":0.8}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			query := AutoQuery{ChartScoring: true, MicroTiming: true, MicroOptions: test.options}
			option := map[string]any{"live_type": "solo"}
			applyRecommendOptionOverrides(option, "no_event", query)
			sent, err := json.Marshal(option[microOptionsKey])
			if err != nil || string(sent) != test.sent {
				t.Fatalf("sent %s (%v), want %s", sent, err, test.sent)
			}
			request := &drawing.DeckRequest{DeckData: make([]drawing.DeckData, 1)}
			applyChartScoring(request, option, query, &RecommendResult{Decks: []RecommendDeck{{ScoreSource: scoreSourceChart, ChartScore: &ChartScore{Score: 900}}}})
			drawn, err := json.Marshal(request.ChartScoring.Micro)
			if err != nil || string(drawn) != test.drawing {
				t.Fatalf("drawn %s (%v), want %s", drawn, err, test.drawing)
			}
		})
	}
}

func TestApplyChartScoring(t *testing.T) {
	micro := 910
	chartDeck := RecommendDeck{ScoreSource: scoreSourceChart, ChartScore: &ChartScore{Score: 900, ScoreMin: 800, ScoreMax: 950, MicroScore: &micro}}
	points := []MicroPoint{{Time: 12.5, NoteType: "tap", SkillIndex: 5, AimMs: -20}}
	apply := func(liveType string, query AutoQuery, decks ...RecommendDeck) *drawing.DeckRequest {
		request := &drawing.DeckRequest{DeckData: make([]drawing.DeckData, len(decks))}
		query.ChartScoring = true
		applyChartScoring(request, map[string]any{"live_type": liveType}, query, &RecommendResult{Decks: decks, MicroPoints: points})
		return request
	}

	solo := apply("solo", AutoQuery{MicroTiming: true}, chartDeck)
	if !solo.ChartScoring.Exact || solo.ChartScoring.RoomOwner || solo.ChartScoring.Micro == nil || solo.ChartScoring.Notice != nil ||
		len(solo.ChartScoring.MicroPoints) != 1 || solo.DeckData[0].ChartScore.ScoreMin != 800 || *solo.DeckData[0].ChartScore.MicroScore != 910 {
		t.Fatalf("solo = %+v, deck %+v", solo.ChartScoring, solo.DeckData[0].ChartScore)
	}
	multi := apply("multi", AutoQuery{MicroTiming: true, RoomOwner: true}, chartDeck)
	if multi.ChartScoring.Exact || !multi.ChartScoring.RoomOwner {
		t.Fatalf("multi = %+v", multi.ChartScoring)
	}
	plain := apply("challenge", AutoQuery{}, chartDeck)
	if !plain.ChartScoring.Exact || plain.ChartScoring.Micro != nil || plain.ChartScoring.MicroPoints != nil {
		t.Fatalf("challenge = %+v", plain.ChartScoring)
	}
	// One compared song has no chart: only the other one is marked.
	compared := apply("solo", AutoQuery{MusicCompare: true, MicroTiming: true}, chartDeck, RecommendDeck{ScoreSource: "music_metas"})
	if compared.DeckData[0].ChartScore == nil || compared.DeckData[1].ChartScore != nil || compared.ChartScoring.MicroPoints != nil {
		t.Fatalf("comparison = %+v", compared.ChartScoring)
	}
	// An older deck-service answers without a score source.
	fallback := apply("solo", AutoQuery{MicroTiming: true}, RecommendDeck{})
	if fallback.ChartScoring.Notice == nil || fallback.ChartScoring.Micro != nil || fallback.DeckData[0].ChartScore != nil {
		t.Fatalf("fallback = %+v", fallback.ChartScoring)
	}
}

// A command without the keywords must send what it sent before the feature
// existed, for every kind of recommendation, and must not even read a chart.
func TestAutoRecommendWithoutChartScoringSendsNoChart(t *testing.T) {
	var body string
	server := newChartTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		var payloads [][]byte
		if err := decodeDeckMultipartPayload(r.Body, &payloads); err != nil {
			t.Errorf("decode payload: %v", err)
			return
		}
		body = string(payloads[0])
		_, _ = w.Write([]byte(`[{"alg":"xbb","result":` + chartScoredDecks + `}]`))
	})
	masterdata := t.TempDir()
	if err := os.Mkdir(filepath.Join(masterdata, "jp"), 0o755); err != nil {
		t.Fatal(err)
	}
	controller := newTestDeckControllerWithMeta(t, RecommendConfig{Enabled: true, ServiceBaseURL: server.URL, MasterdataDir: masterdata},
		&testMusicMetaSource{data: []byte(`[{"music_id":1,"difficulty":"master"}]`)})
	source := &chartSourceStub{charts: map[int]string{1: "#BPM01:128"}}
	controller.SetMusicChartSource(source)
	musicID, characterID := 1, 1

	run := func(query AutoQuery) string {
		t.Helper()
		query.Region, query.MusicID, query.MusicDiff, query.Algorithm = "jp", &musicID, "master", "xbb"
		request, err := controller.BuildAutoRecommendRequest(query)
		if err != nil {
			t.Fatalf("BuildAutoRecommendRequest(%s) error = %v", query.RecommendType, err)
		}
		encoded, err := json.Marshal(request)
		if err != nil {
			t.Fatal(err)
		}
		return string(encoded)
	}
	for _, query := range []AutoQuery{
		{RecommendType: "event"},
		{RecommendType: "no_event", LiveType: "solo"},
		{RecommendType: "challenge", ChallengeLiveCharacterID: &characterID},
		{RecommendType: "no_event", MusicCompare: true, MusicCompareSelections: []MusicCompareSelection{{MusicID: 1, MusicDiff: "master"}}},
	} {
		picture := run(query)
		for _, word := range []string{"chart", "micro"} {
			if strings.Contains(body, word) || strings.Contains(picture, word) {
				t.Fatalf("%s: %q appeared without being asked for\nrequest: %s\npicture: %s", query.RecommendType, word, body, picture)
			}
		}
	}
	if source.calls != 0 {
		t.Fatalf("%d charts were read without being asked for", source.calls)
	}

	picture := run(AutoQuery{RecommendType: "no_event", LiveType: "solo", ChartScoring: true, MicroTiming: true})
	if source.calls != 1 || !strings.Contains(body, `"music_chart_ref":"1-master"`) || !strings.Contains(body, `"micro_options"`) ||
		!strings.Contains(picture, `"chart_score":{`) || !strings.Contains(picture, `"micro_points":[{`) {
		t.Fatalf("chart scoring was not applied\nrequest: %s\npicture: %s", body, picture)
	}
}
