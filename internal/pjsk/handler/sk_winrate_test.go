package handler

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	renderregion "haruki-cloud/internal/pjsk/region"
	renderevent "haruki-cloud/internal/pjsk/render/event"
	"haruki-cloud/internal/pjsk/render/provider"
	rendersk "haruki-cloud/internal/pjsk/render/sk"
)

func TestWinRateCommandWithoutPrefilledTeams(t *testing.T) {
	now := time.Now().UnixMilli()
	dir := t.TempDir()
	for file, data := range map[string]string{
		"events.json": fmt.Sprintf(`[{"id":232,"name":"New Year","assetbundleName":"newyear","eventType":"cheerful_carnival","startAt":%d,"aggregateAt":%d}]`, now-60000, now+60000),
		"cheerfulCarnivalTeams.json": `[
 {"id":83,"eventId":219,"teamName":"Old","assetbundleName":"old"},
 {"id":85,"eventId":232,"teamName":"Shrine","assetbundleName":"shrine"},
 {"id":86,"eventId":232,"teamName":"Sunrise","assetbundleName":"sunrise"}]`,
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/cheerful_predict.json" {
			t.Errorf("wrong forecast path %s", r.URL.Path)
		}
		_, _ = fmt.Fprintf(w, `{"eventId":232,"timestamp":%d,"teams":[85,86],"predictRates":{"85":0.45,"86":0.55},"status":{"85":"none","86":"recruite"}}`, now)
	}))
	defer server.Close()
	app, _ := newExecutionCoverageApp(t)
	app.SK = rendersk.NewControllerWithConfig(app.Drawing, rendersk.ForecastConfig{
		Sources: rendersk.ForecastSourceURLs{ThirtyThreeKitCheerful: server.URL + "/cheerful_predict.json"},
	})
	app.SK.RegisterEventSource(renderevent.NewProviderAdapter(provider.NewLocalProvider(dir, renderregion.JP)))
	h := (sekaiHandlers{}).WinratePredictHandle()
	cmd, err := h.handleFunc(HarrukiSekaiHandlerContext{region: renderregion.JP})
	if err != nil {
		t.Fatal(err)
	}
	rc := NewRuntime(app).NewRequestContext(t.Context(), cmd)
	message, err := appFamilies(app).sk.executeSK(rc)
	if err != nil || len(message) != 1 {
		t.Fatalf("message=%v err=%v", message, err)
	}
}
