package handler

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"haruki-cloud/internal/i18n"
	json "haruki-cloud/internal/jsonutil"

	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/accountdata"
	"haruki-cloud/internal/pjsk/drawing"
	"haruki-cloud/internal/pjsk/parser"
	renderregion "haruki-cloud/internal/pjsk/region"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	rendermysekai "haruki-cloud/internal/pjsk/render/mysekai"
	rendersnapshot "haruki-cloud/internal/pjsk/render/snapshot"
	"haruki-cloud/internal/testutil"
	"haruki-cloud/utils/imagecache"
	"haruki-cloud/utils/usererror"
)

func newInfoPanelDrawingServer(t *testing.T, gotPath *string, body *map[string]any) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*gotPath = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, body)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte{0x89, 'P', 'N', 'G'})
	}))
	t.Cleanup(server.Close)
	return server
}

func TestProfileInfoPanelHandleRoutesEachSource(t *testing.T) {
	h := sekaiHandlers{}.ProfileInfoPanelHandle()
	h.Regions = AllRegions

	cases := []struct {
		args   string
		module parser.TargetModule
		mode   string
	}{
		{"su", parser.ModuleProfile, profileModeInfoPanel},
		{"SUITE", parser.ModuleProfile, profileModeInfoPanel},
		{"u2 ms", parser.ModuleMysekai, mySekaiInfoPanelCommand},
		{"mysekai", parser.ModuleMysekai, mySekaiInfoPanelCommand},
		{"all", parser.ModuleMysekai, mySekaiInfoPanelAllCommand},
		{"u2 ALL", parser.ModuleMysekai, mySekaiInfoPanelAllCommand},
	}
	for _, tc := range cases {
		request, err := h.Handle(&PjskHandlerContext{
			Context: context.Background(), Platform: "qq", UserId: "12345",
			TriggerCmd: "/信息面板", ArgText: tc.args,
		})
		if err != nil || request == nil {
			t.Fatalf("Handle(%q) = %+v, %v", tc.args, request, err)
		}
		if request.Module != tc.module || request.Mode != tc.mode {
			t.Fatalf("Handle(%q) = module %v mode %q", tc.args, request.Module, request.Mode)
		}
		var params userQueryParams
		if err := json.Unmarshal(request.Params, &params); err != nil {
			t.Fatalf("params: %v", err)
		}
		if params.Mode != "self" || params.Platform != "qq" || params.PlatformUserID != "12345" {
			t.Fatalf("Handle(%q) params = %+v", tc.args, params)
		}
		if strings.HasPrefix(tc.args, "u2") && params.Selector != "u2" {
			t.Fatalf("Handle(%q) selector = %q", tc.args, params.Selector)
		}
	}
}

func TestProfileInfoPanelHandleRequiresASource(t *testing.T) {
	h := sekaiHandlers{}.ProfileInfoPanelHandle()
	h.Regions = AllRegions
	for _, args := range []string{"", "suite ms", "其他"} {
		_, err := h.Handle(&PjskHandlerContext{
			Context: context.Background(), Platform: "qq", UserId: "12345",
			TriggerCmd: "/信息面板", ArgText: args,
		})
		testutil.RequireUserError(t, err, usererror.CodeUsage, "common.unrecognized_args")
	}
}

// newSuiteInfoPanelRequest is the MySekai family and a self Suite info
// panel request of a bound CN account, over a Drawing server at drawingURL.
func newSuiteInfoPanelRequest(t *testing.T, drawingURL string) (*mysekaiFamily, *RequestContext) {
	t.Helper()
	ctx := context.Background()
	service := newHandlerTestBindingServiceWithValidator(t, handlerEducationRegionValidator{})
	if _, err := service.Bind(ctx, "qq", "42", "12345678901234"); err != nil {
		t.Fatalf("bind: %v", err)
	}
	rt := NewRuntime(&renderapp.App{
		Config:     renderapp.Config{UserSnapshot: renderapp.UserSnapshotConfig{AllowFallback: true}},
		Drawing:    drawing.NewHarukiDrawingClient(drawingURL),
		Bindings:   service,
		Snapshots:  rendersnapshot.NewStaticSnapshotProvider(mustBridgeEducationSnapshot(t)),
		ImageCache: imagecache.New("https://example.com", t.TempDir()),
	})
	rc := rt.NewRequestContext(ctx, &CommandRequest{
		Module:            parser.ModuleProfile,
		Mode:              profileModeInfoPanel,
		Params:            []byte(`{"mode":"self","platform":"qq","platform_user_id":"42"}`),
		RequesterPlatform: "qq",
		RequesterUserID:   "42",
	})
	rc.Region = renderregion.CN
	rc.RegionStr = "cn"
	return rt.families.mysekai, rc
}

func TestExecuteSuiteInfoPanelRendersTheSuiteCard(t *testing.T) {
	var gotPath string
	var body map[string]any
	server := newInfoPanelDrawingServer(t, &gotPath, &body)
	family, rc := newSuiteInfoPanelRequest(t, server.URL)

	message, err := family.executeInfoPanel(rc)
	if err != nil || len(message) != 1 || message[0].Type != onebot11.TypeImage {
		t.Fatalf("executeInfoPanel = %+v, %v; want one image", message, err)
	}
	if gotPath != drawing.InfoPanelEndpoint {
		t.Fatalf("drawing path = %q, want %q", gotPath, drawing.InfoPanelEndpoint)
	}
	sources, _ := body["data_sources"].([]any)
	if len(sources) != 1 {
		t.Fatalf("data_sources = %#v, want the Suite source", body["data_sources"])
	}
	if name, _ := sources[0].(map[string]any)["name"].(string); name != i18n.T("profile.data_source.suite") {
		t.Fatalf("data source = %q, want the suite label", name)
	}
	if _, ok := body["dt"]; !ok {
		t.Fatal("request carries no dt for the watermark")
	}
}

func TestExecuteInfoPanelRejectsUnknownModes(t *testing.T) {
	rc := &RequestContext{Ctx: context.Background(), Cmd: &CommandRequest{Mode: "profile-render"}}
	if _, err := appFamilies(nil).mysekai.executeInfoPanel(rc); err == nil {
		t.Fatal("executeInfoPanel(unknown mode) error = nil")
	}
}

func TestExecuteSuiteInfoPanelRefusesWithoutDrawingOrVisibleSuite(t *testing.T) {
	ctx := context.Background()
	undrawn := NewRuntime(&renderapp.App{})
	if _, err := undrawn.families.mysekai.executeSuiteInfoPanel(undrawn.NewRequestContext(ctx, &CommandRequest{})); err == nil {
		t.Fatal("executeSuiteInfoPanel without drawing error = nil")
	}

	service := newHandlerTestBindingServiceWithValidator(t, handlerEducationRegionValidator{})
	rt := NewRuntime(&renderapp.App{Drawing: drawing.NewHarukiDrawingClient("http://127.0.0.1:1"), Bindings: service})
	rc := rt.NewRequestContext(ctx, &CommandRequest{Mode: profileModeInfoPanel, Region: "jp"})
	rc.Platform = "qq"
	rc.PlatformUserID = "1"
	rc.binding = &accountdata.ResolvedBinding{PJSKUserID: "1234567890", SuiteVisible: false}
	rc.bindingOnce.Do(func() {})
	message, err := rt.families.mysekai.executeSuiteInfoPanel(rc)
	if err == nil || message != nil {
		t.Fatalf("hidden suite = %+v, %v; want the suite-missing error", message, err)
	}
}

func TestMysekaiInfoPanelModeRendersTheMySekaiCard(t *testing.T) {
	if fields := mysekaiSuiteFields(mySekaiInfoPanelCommand); !containsString(fields, "userMysekaiGamedata") || !containsString(fields, "userPlayerFrames") {
		t.Fatalf("suite fields = %v, want MySekai gamedata and the profile set", fields)
	}
	if opts := mysekaiRenderContextOptionsForMode(mySekaiInfoPanelCommand); !opts.NeedProfile || opts.MySekaiPayloadOnly {
		t.Fatalf("render options = %+v, want the snapshot path with a profile", opts)
	}

	var gotPath string
	var body map[string]any
	server := newInfoPanelDrawingServer(t, &gotPath, &body)
	controller := rendermysekai.NewController(drawing.NewHarukiDrawingClient(server.URL), nil, renderregion.JP, nil,
		rendermysekai.MasterdataOptions{LocalDir: t.TempDir(), AllowFallback: true}).
		WithMySekaiData([]byte(`{"upload_time":1790841600,"updatedResources":{"userMysekaiGamedata":{"mysekaiRank":7}}}`))
	rt := NewRuntime(&renderapp.App{ImageCache: imagecache.New("https://example.com", t.TempDir())})
	rc := rt.NewRequestContext(context.Background(), &CommandRequest{Module: parser.ModuleMysekai, Mode: mySekaiInfoPanelCommand, Region: "jp"})
	message, err := rt.families.mysekai.executeResolvedMysekaiMode(rc, mySekaiRenderContext{
		Controller: controller,
		Region:     "jp",
		Profile: &drawing.ProfileCardRequest{
			Profile: &drawing.BasicProfile{ID: "1", Region: "JP", Nickname: "Panel", LeaderImagePath: "leader.png"},
		},
	})
	if err != nil || len(message) != 1 || message[0].Type != onebot11.TypeImage {
		t.Fatalf("mysekai info panel = %+v, %v; want one image", message, err)
	}
	if gotPath != drawing.InfoPanelEndpoint {
		t.Fatalf("drawing path = %q", gotPath)
	}
	if level, _ := body["mysekai_level"].(float64); level != 7 {
		t.Fatalf("mysekai_level = %#v, want 7", body["mysekai_level"])
	}
}

func TestInfoPanelGuards(t *testing.T) {
	if _, err := appFamilies(nil).mysekai.executeInfoPanel(nil); err == nil {
		t.Fatal("executeInfoPanel(nil) error = nil")
	}
	// the MySekai source runs through the MySekai executor, which needs its controller
	rt := NewRuntime(&renderapp.App{})
	rc := rt.NewRequestContext(context.Background(), &CommandRequest{Mode: mySekaiInfoPanelCommand})
	if _, err := rt.families.mysekai.executeInfoPanel(rc); err == nil {
		t.Fatal("mysekai info panel without a MySekai controller error = nil")
	}

	h := sekaiHandlers{}.ProfileInfoPanelHandle()
	h.Regions = AllRegions
	if _, err := h.Handle(&PjskHandlerContext{
		Context: context.Background(), Platform: "qq", UserId: "12345",
		TriggerCmd: "/信息面板", ArgText: "12345678901234 su",
	}); err == nil {
		t.Fatal("another player's UID error = nil, want the self-only error")
	}
}

func TestExecuteSuiteInfoPanelSurfacesDrawingFailures(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	t.Cleanup(server.Close)
	family, rc := newSuiteInfoPanelRequest(t, server.URL)
	if message, err := family.executeSuiteInfoPanel(rc); err == nil || message != nil {
		t.Fatalf("failed render = %+v, %v; want the drawing error", message, err)
	}
}

// newAllInfoPanelController is a MySekai controller over a merged Suite+MySekai snapshot,
// the shape the MySekai snapshot path hands the combined panel.
func newAllInfoPanelController(t *testing.T, drawingURL string) *rendermysekai.Controller {
	t.Helper()
	snap, err := rendersnapshot.NewFromBytesWithContext(t.Context(), nil, nil, renderregion.JP, []byte(`{"upload_time":1790841600,"source":"toolbox","userGamedata":{"userId":1},"userMysekaiGamedata":{"mysekaiRank":9}}`), nil, nil)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	return rendermysekai.NewController(drawing.NewHarukiDrawingClient(drawingURL), nil, renderregion.JP, nil,
		rendermysekai.MasterdataOptions{LocalDir: t.TempDir(), AllowFallback: true}).WithSnapshot(snap)
}

// allInfoPanelRequest is the MySekai family and a combined info panel
// request whose binding is already resolved.
func allInfoPanelRequest(t *testing.T, suiteVisible bool) (*mysekaiFamily, *RequestContext) {
	t.Helper()
	rt := NewRuntime(&renderapp.App{ImageCache: imagecache.New("https://example.com", t.TempDir())})
	rc := rt.NewRequestContext(context.Background(), &CommandRequest{Module: parser.ModuleMysekai, Mode: mySekaiInfoPanelAllCommand, Region: "jp"})
	rc.Platform = "qq"
	rc.PlatformUserID = "42"
	rc.binding = &accountdata.ResolvedBinding{PJSKUserID: "1", SuiteVisible: suiteVisible, MySekaiVisible: true}
	rc.bindingOnce.Do(func() {})
	return rt.families.mysekai, rc
}

func allInfoPanelProfile() *drawing.ProfileCardRequest {
	suiteTime := int64(1790838000000)
	return &drawing.ProfileCardRequest{
		Profile:     &drawing.BasicProfile{ID: "1", Region: "JP", Nickname: "Panel", LeaderImagePath: "leader.png"},
		DataSources: []drawing.ProfileDataSource{{Name: i18n.T("profile.data_source.suite"), UpdateTime: &suiteTime}},
	}
}

func TestInfoPanelAllRendersBothSourcesWithMySekaiLevel(t *testing.T) {
	if fields := mysekaiSuiteFields(mySekaiInfoPanelAllCommand); !containsString(fields, "userMysekaiGamedata") || !containsString(fields, "userPlayerFrames") {
		t.Fatalf("suite fields = %v, want MySekai gamedata and the profile set", fields)
	}
	if opts := mysekaiRenderContextOptionsForMode(mySekaiInfoPanelAllCommand); !opts.NeedProfile || opts.MySekaiPayloadOnly || opts.PreferMySekaiPayload {
		t.Fatalf("render options = %+v, want the merged snapshot path with a profile", opts)
	}
	var gotPath string
	var body map[string]any
	server := newInfoPanelDrawingServer(t, &gotPath, &body)
	family, rc := allInfoPanelRequest(t, true)
	message, err := family.executeResolvedMysekaiMode(rc, mySekaiRenderContext{
		Controller: newAllInfoPanelController(t, server.URL), Region: "jp", Profile: allInfoPanelProfile(),
	})
	if err != nil || len(message) != 1 || message[0].Type != onebot11.TypeImage {
		t.Fatalf("all info panel = %+v, %v; want one image", message, err)
	}
	if gotPath != drawing.InfoPanelEndpoint {
		t.Fatalf("drawing path = %q", gotPath)
	}
	sources, _ := body["data_sources"].([]any)
	var names []string
	for _, source := range sources {
		name, _ := source.(map[string]any)["name"].(string)
		names = append(names, name)
	}
	if strings.Join(names, ",") != i18n.T("profile.data_source.suite")+","+i18n.T("profile.data_source.mysekai") {
		t.Fatalf("data sources = %v, want Suite then MySekai", names)
	}
	if level, _ := body["mysekai_level"].(float64); level != 9 {
		t.Fatalf("mysekai_level = %#v, want 9", body["mysekai_level"])
	}
}

func TestInfoPanelAllRequiresVisibleSuite(t *testing.T) {
	var gotPath string
	var body map[string]any
	server := newInfoPanelDrawingServer(t, &gotPath, &body)
	family, rc := allInfoPanelRequest(t, false)
	message, err := family.executeResolvedMysekaiMode(rc, mySekaiRenderContext{
		Controller: newAllInfoPanelController(t, server.URL), Region: "jp", Profile: allInfoPanelProfile(),
	})
	if message != nil {
		t.Fatalf("hidden suite = %+v, %v; want the suite reply", message, err)
	}
	testutil.RequireUserError(t, err, usererror.CodeSetup, "")
	if want := suiteDataNotFoundError(rc.binding); err.Error() != want.Error() {
		t.Fatalf("reply = %q, want the /信息面板 su reply %q", err, want)
	}
	if gotPath != "" {
		t.Fatalf("rendered %q although the suite is hidden", gotPath)
	}
}

func TestInfoPanelAllFollowsTheMySekaiCNGate(t *testing.T) {
	run := func(mode string) onebot11.Message {
		rt := NewRuntime(&renderapp.App{
			MySekai: rendermysekai.NewController(nil, nil, renderregion.JP, nil, rendermysekai.MasterdataOptions{AllowFallback: true}),
		})
		message, err := rt.families.mysekai.executeInfoPanel(rt.NewRequestContext(context.Background(), &CommandRequest{
			Module: parser.ModuleMysekai, Mode: mode, Region: "cn",
		}))
		if err != nil {
			t.Fatalf("%s: error = %v", mode, err)
		}
		return message
	}
	ms, all := run(mySekaiInfoPanelCommand), run(mySekaiInfoPanelAllCommand)
	if got := rejectionText(t, all); got != cnMySekaiNotice() || got != rejectionText(t, ms) {
		t.Fatalf("all = %q, ms = %q; want the same CN MySekai warning", got, rejectionText(t, ms))
	}
}
