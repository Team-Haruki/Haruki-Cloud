package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	harukiConfig "haruki-cloud/config"
	"haruki-cloud/internal/core/urlhost"
	json "haruki-cloud/internal/jsonutil"
	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	rendermysekai "haruki-cloud/internal/pjsk/render/mysekai"
	renderprofile "haruki-cloud/internal/pjsk/render/profile"
	renderprovider "haruki-cloud/internal/pjsk/render/provider"
	rendersnapshot "haruki-cloud/internal/pjsk/render/snapshot"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/utils/imagecache"
)

// mysekaiPayloadsFunc is a mysekaiPayloadResolver fake.
type mysekaiPayloadsFunc func(ctx context.Context, selector rendersnapshot.Selector, preferGlobalDefault bool) ([]byte, error)

func (f mysekaiPayloadsFunc) Resolve(ctx context.Context, selector rendersnapshot.Selector, preferGlobalDefault bool) ([]byte, error) {
	return f(ctx, selector, preferGlobalDefault)
}

// A populated App wires the MySekai controller, profile controller, payload
// provider, region set, Drawing and SekaiAPI clients into the MySekai family
// and its private data resolver, and sets hasPayloads.
func TestNewRuntimeWiresMysekaiFamily(t *testing.T) {
	drawingClient := drawing.NewHarukiDrawingClient("http://drawing.invalid")
	controller := rendermysekai.NewController(drawingClient, nil, renderregion.JP, nil, rendermysekai.MasterdataOptions{})
	profiles := renderprofile.NewController(nil, drawingClient, nil, nil)
	payloads := &recordingMySekaiPayloadProvider{payload: []byte(`{}`)}
	sekaiClient := sekaiapi.NewSekaiAPIClient(&harukiConfig.SekaiAPIConfig{BaseURL: "http://sekai.invalid"})
	source := renderprovider.NewLocalProvider(t.TempDir(), renderregion.JP)
	app := &renderapp.App{
		MySekai:         controller,
		Profiles:        profiles,
		MySekaiPayloads: payloads,
		Drawing:         drawingClient,
		SekaiAPI:        sekaiClient,
		Providers:       map[renderregion.Value]renderprovider.MasterDataProvider{renderregion.JP: source},
	}
	rt := NewRuntime(app)
	requireRuntimeWiring(t, "mysekai app", rt, map[string]bool{
		"Runtime.families.profile.hasSekaiAPI":      true,
		"Runtime.families.mysekai.data.hasPayloads": true,
	})
	family := rt.families.mysekai
	if family.mysekai != controller || family.drawing != drawingClient || family.sekaiAPI != sekaiClient {
		t.Fatalf("mysekai family = %+v", family)
	}
	if family.masterdata.ForRegion(renderregion.JP) != source {
		t.Fatal("mysekai family does not hold the App's region set")
	}
	data := family.data
	if data.mysekai != controller || data.profiles != profiles || data.payloads != mysekaiPayloadResolver(payloads) || !data.hasPayloads {
		t.Fatalf("mysekai data = %+v", data)
	}

	for _, tt := range []struct {
		name string
		app  *renderapp.App
	}{
		{name: "nil app", app: nil},
		{name: "empty app", app: &renderapp.App{}},
	} {
		empty := NewRuntime(tt.app).families.mysekai
		if empty == nil || empty.data == nil || empty.mysekai != nil || empty.drawing != nil || empty.sekaiAPI != nil ||
			empty.masterdata.ForRegion(renderregion.JP) != nil {
			t.Fatalf("%s: mysekai family = %+v", tt.name, empty)
		}
		if empty.data.mysekai != nil || empty.data.profiles != nil || empty.data.payloads != nil || empty.data.hasPayloads {
			t.Fatalf("%s: mysekai data = %+v", tt.name, empty.data)
		}
	}
}

// Without a payload provider the data resolver reports no payload and never
// calls one; with one it passes the selector through, treats an empty
// payload as none and returns provider errors.
func TestMysekaiDataResolvePayloadBySelector(t *testing.T) {
	selector := rendersnapshot.Selector{IMPlatform: "qq", IMUserID: "42", Region: renderregion.JP, PJSKUserID: "1"}
	unset := &mysekaiData{}
	if payload, err := unset.resolvePayloadBySelector(t.Context(), selector, false); payload != nil || err != nil {
		t.Fatalf("unset provider = %q, %v", payload, err)
	}

	var gotSelector rendersnapshot.Selector
	var gotPrefer bool
	result := []byte(`{"upload_time":1}`)
	var resultErr error
	data := &mysekaiData{hasPayloads: true, payloads: mysekaiPayloadsFunc(func(_ context.Context, sel rendersnapshot.Selector, prefer bool) ([]byte, error) {
		gotSelector, gotPrefer = sel, prefer
		return result, resultErr
	})}
	payload, err := data.resolvePayloadBySelector(t.Context(), selector, true)
	if err != nil || string(payload) != string(result) || gotSelector != selector || !gotPrefer {
		t.Fatalf("payload = %q, %v; selector %+v, prefer %t", payload, err, gotSelector, gotPrefer)
	}
	result = []byte{}
	if payload, err := data.resolvePayloadBySelector(t.Context(), selector, false); payload != nil || err != nil {
		t.Fatalf("empty payload = %q, %v", payload, err)
	}
	resultErr = errors.New("toolbox down")
	if _, err := data.resolvePayloadBySelector(t.Context(), selector, false); !errors.Is(err, resultErr) {
		t.Fatalf("provider error = %v", err)
	}
}

// writeMySekaiMapMasterdata writes the minimal MySekai master data a map
// render of one wood harvest fixture needs, and returns its directory.
func writeMySekaiMapMasterdata(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	write := func(name string, data any) {
		t.Helper()
		raw, err := json.Marshal(data)
		if err != nil {
			t.Fatalf("marshal %s: %v", name, err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), raw, 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	write("mysekaiSiteHarvestFixtures.json", []map[string]any{{
		"id":                                  1001,
		"assetbundleName":                     "mdl_site_wood_common_fieldtree01",
		"mysekaiSiteHarvestFixtureType":       "wood",
		"mysekaiSiteHarvestFixtureRarityType": "rarity_1",
	}})
	for _, name := range []string{"mysekaiMaterials.json", "mysekaiItems.json", "mysekaiFixtures.json", "mysekaiMusicRecords.json", "gameCharacters.json"} {
		write(name, []map[string]any{})
	}
	return dir
}

func mySekaiMapPayload(t *testing.T) []byte {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"upload_time": time.Now().UnixMilli(),
		"updatedResources": map[string]any{
			"userMysekaiHarvestMaps": []map[string]any{{
				"mysekaiSiteId": 5,
				"userMysekaiSiteHarvestFixtures": []map[string]any{{
					"mysekaiSiteHarvestFixtureId":         1001,
					"userMysekaiSiteHarvestFixtureStatus": "spawned",
					"positionX":                           0,
					"positionZ":                           0,
				}},
				"userMysekaiSiteHarvestResourceDrops": []map[string]any{},
			}},
		},
	})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	return payload
}

// RenderMySekaiMap refuses with ErrMySekaiMapRenderUnavailable unless a
// MySekai renderer and image hosting (image cache or image hosts) are
// configured, exactly as the birthday monitor push did.
func TestRenderMySekaiMapRequiresRendererAndImageHosting(t *testing.T) {
	controller := rendermysekai.NewController(nil, nil, renderregion.JP, nil, rendermysekai.MasterdataOptions{})
	for _, tt := range []struct {
		name string
		rt   *Runtime
	}{
		{name: "nil runtime", rt: nil},
		{name: "nil app", rt: NewRuntime(nil)},
		{name: "no renderer", rt: NewRuntime(&renderapp.App{ImageCache: imagecache.New("https://cache.invalid", t.TempDir())})},
		{name: "no image hosting", rt: NewRuntime(&renderapp.App{MySekai: controller})},
		{name: "empty image hosts", rt: NewRuntime(&renderapp.App{MySekai: controller, ImageHosts: &urlhost.Set{}})},
	} {
		message, err := tt.rt.RenderMySekaiMap(t.Context(), "jp", []byte(`{}`), []int{1})
		if !errors.Is(err, ErrMySekaiMapRenderUnavailable) || message != nil {
			t.Fatalf("%s: RenderMySekaiMap = %+v, %v; want ErrMySekaiMapRenderUnavailable", tt.name, message, err)
		}
	}

	// Image hosts alone count as image hosting: the render itself runs (and
	// fails here on the empty payload) instead of the sentinel.
	rt := NewRuntime(&renderapp.App{MySekai: controller, ImageHosts: urlhost.Single("https://images.example")})
	if _, err := rt.RenderMySekaiMap(t.Context(), "jp", []byte(`{}`), nil); err == nil || errors.Is(err, ErrMySekaiMapRenderUnavailable) {
		t.Fatalf("image hosts only: error = %v, want the render error", err)
	}
}

// RenderMySekaiMap renders the payload's map in the requested region and
// returns it as one image message.
func TestRenderMySekaiMapRendersThePayloadMap(t *testing.T) {
	var requests int
	drawingServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path != "/api/pjsk/mysekai/map" {
			t.Errorf("unexpected drawing path: %s", r.URL.Path)
		}
		var req drawing.MysekaiMsrMapRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Maps) != 1 {
			t.Errorf("drawing request = %+v, %v; want one map", req, err)
		}
		_, _ = w.Write([]byte("mysekai-map"))
	}))
	t.Cleanup(drawingServer.Close)

	rt := NewRuntime(&renderapp.App{
		MySekai: rendermysekai.NewController(drawing.NewHarukiDrawingClient(drawingServer.URL), nil, renderregion.JP, nil,
			rendermysekai.MasterdataOptions{LocalDir: writeMySekaiMapMasterdata(t), AllowFallback: true}),
		ImageCache: imagecache.New("https://image-cache.test", t.TempDir()),
	})
	message, err := rt.RenderMySekaiMap(t.Context(), "jp", mySekaiMapPayload(t), []int{12, 13})
	if err != nil {
		t.Fatalf("RenderMySekaiMap: %v", err)
	}
	if len(message) != 1 || message[0].Type != onebot11.TypeImage || requests != 1 {
		t.Fatalf("message = %+v after %d drawing requests; want one image", message, requests)
	}
}
