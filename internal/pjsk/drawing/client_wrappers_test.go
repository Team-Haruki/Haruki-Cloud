package drawing

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"haruki-cloud/internal/core/upstream"
	"haruki-cloud/internal/testutil"
)

func TestDrawingClientConstructorsAndNilBehavior(t *testing.T) {
	if got := NewHarukiDrawingClientWithTargets("", nil); got != nil {
		t.Fatalf("strict client without targets = %#v", got)
	}
	client := NewHarukiDrawingClient("", nil, WithTimeout(3*time.Second), WithRetryCount(2))
	if client == nil || client.client.GetClient().Timeout != 3*time.Second || client.client.RetryCount != 2 {
		t.Fatalf("configured client = %#v", client)
	}
	if _, err := client.postPrepared("/render", map[string]any{}); err == nil || !strings.Contains(testutil.ErrorDetail(err), "base_url is empty") {
		t.Fatalf("empty base URL error = %v", err)
	}
	client.SetRenderCache(nil)
	var nilClient *HarukiDrawingClient
	nilClient.SetRenderCache(nil)
	if nilClient.WithContext(context.Background()) != nil {
		t.Fatal("nil client context clone is non-nil")
	}
	if _, err := nilClient.postPrepared("/render", nil); err == nil {
		t.Fatal("nil client post succeeded")
	}
	data, err := testRenderWithCache(nilClient, "/api/pjsk/profile", map[string]any{"id": 1}, func(any) ([]byte, error) {
		return []byte("nil-render"), nil
	})
	if err != nil || string(data) != "nil-render" {
		t.Fatalf("nil client custom render = %q, %v", data, err)
	}
	wantErr := errors.New("prepare failed")
	_, err = testRenderWithCacheAndPrepare(nilClient, "/api/pjsk/profile", map[string]any{"id": 2}, func(any) error {
		return wantErr
	}, func(any) ([]byte, error) {
		return nil, nil
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("nil client prepare error = %v", err)
	}

	targetClient := NewHarukiDrawingClientWithTargetsAndResources("", []upstream.TargetConfig{{BaseURL: "http://drawing.invalid"}}, nil)
	if targetClient == nil || targetClient.baseURL != "http://drawing.invalid" {
		t.Fatalf("target client = %#v", targetClient)
	}
}

func TestDrawingClientEndpointWrappers(t *testing.T) {
	var mu sync.Mutex
	seen := make(map[string]int)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		mu.Lock()
		seen[request.URL.RequestURI()]++
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("image"))
	}))
	defer server.Close()
	client := NewHarukiDrawingClient(server.URL).WithContext(context.Background())

	calls := []struct {
		name string
		call func() ([]byte, error)
	}{
		{"music detail", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateMusicDetailImage(nil)) }},
		{"music brief", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateMusicBriefListImage(nil)) }},
		{"music list", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateMusicListImage(nil, true, false)) }},
		{"music progress", func() ([]byte, error) { return testutil.ImageBytes(client.GeneratePlayProgressImage(nil)) }},
		{"music rewards detail", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateDetailMusicRewardsImage(nil)) }},
		{"profile", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateProfileImage(nil)) }},
		{"custom profile", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateCustomProfileCardImage(nil)) }},
		{"card detail", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateCardDetailImage(nil)) }},
		{"card list", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateCardListImage(nil)) }},
		{"card box", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateCardBoxImage(nil)) }},
		{"costume context prepared", func() ([]byte, error) {
			return testutil.ImageBytes(client.GenerateCostumeDetailWithContextPrepareImage(map[string]any{"variant": 2}, nil, func(context.Context, any) error { return nil }))
		}},
		{"deck", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateDeckRecommendationImage(nil)) }},
		{"challenge", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateChallengeLiveDetailsImage(nil)) }},
		{"power bonus", func() ([]byte, error) { return testutil.ImageBytes(client.GeneratePowerBonusDetailImage(nil)) }},
		{"area item", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateAreaItemUpgradeMaterialsImage(nil)) }},
		{"bonds", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateBondsImage(nil)) }},
		{"leader count", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateLeaderCountImage(nil)) }},
		{"mission overview", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateCharacterMissionOverviewImage(nil)) }},
		{"mission all", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateCharacterMissionAllImage(nil)) }},
		{"inventory", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateInventoryListImage(nil)) }},
		{"event detail", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateEventDetailImage(nil)) }},
		{"event record", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateEventRecordImage(nil)) }},
		{"event list", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateEventListImage(nil)) }},
		{"event planner", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateEventPlannerImage(nil)) }},
		{"vlive", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateVLiveListImage(nil)) }},
		{"gacha list", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateGachaListImage(nil)) }},
		{"gacha detail", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateGachaDetailImage(nil)) }},
		{"birthday", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateCharacterBirthdayImage(nil)) }},
		{"alias", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateAliasListImage(nil)) }},
		{"help", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateCommandHelpImage(nil)) }},
		{"mysekai resource", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateMysekaiResourceImage(nil)) }},
		{"mysekai map", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateMysekaiMapImage(nil)) }},
		{"fixture list", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateMysekaiFixtureListImage(nil)) }},
		{"fixture detail", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateMysekaiFixtureDetailImage(nil)) }},
		{"door upgrade", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateMysekaiDoorUpgradeImage(nil)) }},
		{"music record", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateMysekaiMusicRecordImage(nil)) }},
		{"talk list", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateMysekaiTalkListImage(nil)) }},
		{"housing", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateMysekaiHousingCompetitionImage(nil)) }},
		{"score control", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateScoreControlImage(nil)) }},
		{"custom room", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateCustomRoomScoreImage(nil)) }},
		{"music meta", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateMusicMetaImage(nil)) }},
		{"music board", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateMusicBoardImage(nil)) }},
		{"stamp", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateStampListImage(nil)) }},
		{"chart", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateMusicChartImage(nil)) }},
		{"sk line", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateSKLineImage(nil, true)) }},
		{"sk query", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateSKQueryImage(nil)) }},
		{"sk room", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateSKCheckRoomImage(nil)) }},
		{"sk csb", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateSKCSBImage(nil)) }},
		{"sk speed", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateSKSpeedImage(nil)) }},
		{"sk player trace", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateSKPlayerTraceImage(nil)) }},
		{"sk rank trace", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateSKRankTraceImage(nil)) }},
		{"sk winrate", func() ([]byte, error) { return testutil.ImageBytes(client.GenerateSKWinRateImage(nil)) }},
	}
	for _, item := range calls {
		t.Run(item.name, func(t *testing.T) {
			data, err := item.call()
			if err != nil || string(data) != "image" {
				t.Fatalf("result = %q, %v", data, err)
			}
		})
	}
	mu.Lock()
	defer mu.Unlock()
	for _, path := range []string{
		"/api/pjsk/music/list?show_id=true&show_leak=false",
		"/api/pjsk/profile",
		"/api/pjsk/event/detail",
		"/api/pjsk/mysekai/housing-competition",
		"/api/pjsk/sk/line?full=true",
	} {
		if seen[path] == 0 {
			t.Fatalf("endpoint %q was not requested; seen=%v", path, seen)
		}
	}
}

func TestDrawingResponseClassificationHelpers(t *testing.T) {
	if got := drawingResponseErrorDetail([]byte("not json")); got != "" {
		t.Fatalf("invalid detail = %q", got)
	}
	if got := drawingResponseErrorDetail([]byte(`{"detail":""}`)); got != "" {
		t.Fatalf("empty detail = %q", got)
	}
	got := drawingResponseErrorDetail([]byte(`{"detail":"line\nbreak\t` + strings.Repeat("x", 600) + `"}`))
	if strings.ContainsAny(got, "\n\t") || !strings.HasSuffix(got, "...") || len(got) > drawingErrorDetailMaxBytes+3 {
		t.Fatalf("bounded detail = %q (len=%d)", got, len(got))
	}
	for _, body := range []string{"DATA INSUFFICIENT", "not enough data", "数据不足", "index out of range"} {
		if !drawingResponseIndicatesInsufficientData("", []byte(body)) {
			t.Fatalf("insufficient marker %q not detected", body)
		}
	}
	if drawingResponseIndicatesInsufficientData("", []byte("ordinary error")) {
		t.Fatal("ordinary error classified as insufficient data")
	}
	// A code decides on its own: the text is not read.
	if !drawingResponseIndicatesInsufficientData("data_insufficient", []byte("anything")) {
		t.Fatal("data_insufficient code not detected")
	}
	if drawingResponseIndicatesInsufficientData("asset_missing", []byte("not enough data")) {
		t.Fatal("a code other than data_insufficient must win over the text")
	}
	for body, want := range map[string]string{
		`{"detail":"x","code":"asset_missing"}`:       "asset_missing",
		`{"detail":"x","code":" content_too_large "}`: "content_too_large",
		`{"detail":"x","code":"made_up"}`:             "",
		`{"detail":"x"}`:                              "",
		`not json`:                                    "",
	} {
		if got := drawingResponseErrorCode([]byte(body)); got != want {
			t.Fatalf("drawingResponseErrorCode(%s) = %q, want %q", body, got, want)
		}
	}
}

// testRenderWithCache drives the shared render pipeline (cache, version
// directive, permit) with a custom render function and resolves the bytes.
func testRenderWithCache(c *HarukiDrawingClient, endpoint string, request any, render func(any) ([]byte, error)) ([]byte, error) {
	return testRenderPipeline(c, endpoint, request, request, nil, render, true)
}

func testRenderWithCacheAndPrepare(c *HarukiDrawingClient, endpoint string, request any, prepare func(any) error, render func(any) ([]byte, error)) ([]byte, error) {
	return testRenderPipeline(c, endpoint, request, request, prepare, render, true)
}

func testRenderWithCacheRequestAndPrepare(c *HarukiDrawingClient, endpoint string, cacheRequest any, renderRequest any, prepare func(any) error, render func(any) ([]byte, error)) ([]byte, error) {
	return testRenderPipeline(c, endpoint, cacheRequest, renderRequest, prepare, render, false)
}

func testRenderPipeline(c *HarukiDrawingClient, endpoint string, cacheRequest any, renderRequest any, prepare func(any) error, render func(any) ([]byte, error), sameRequest bool) ([]byte, error) {
	var prepareHook func(context.Context, any) error
	if prepare != nil {
		prepareHook = func(_ context.Context, prepared any) error { return prepare(prepared) }
	}
	image, err := c.renderImageWithCacheRequestAndPrepare(endpoint, cacheRequest, renderRequest, prepareHook, func(_ context.Context, prepared any) ([]byte, error) {
		return render(prepared)
	}, sameRequest)
	if err != nil {
		return nil, err
	}
	var ctx context.Context
	if c != nil {
		ctx = c.requestCtx
	}
	return image.Bytes(ctx)
}

func TestDrawingTransportDropsIdleConnectionsBeforeGranian(t *testing.T) {
	const granianIdleLimit = 30 * time.Second // --http1-header-read-timeout default
	client := NewHarukiDrawingClient("http://drawing.invalid", nil)
	transport, ok := client.client.GetClient().Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport = %T, want *http.Transport", client.client.GetClient().Transport)
	}
	if transport.IdleConnTimeout != drawingIdleConnTimeout || transport.IdleConnTimeout >= granianIdleLimit {
		t.Fatalf("IdleConnTimeout = %s, want %s (< %s)", transport.IdleConnTimeout, drawingIdleConnTimeout, granianIdleLimit)
	}
}
