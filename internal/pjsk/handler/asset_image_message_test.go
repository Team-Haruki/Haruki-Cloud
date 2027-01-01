package handler

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"haruki-cloud/internal/core/chatapp"
	"haruki-cloud/internal/core/urlhost"
	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/drawsite"
	renderregion "haruki-cloud/internal/pjsk/region"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	"haruki-cloud/internal/pjsk/render/assets"
	renderstamp "haruki-cloud/internal/pjsk/render/stamp"
	"haruki-cloud/internal/storage"
	"haruki-cloud/internal/storage/storagetest"
	"haruki-cloud/utils/imagecache"
)

func imageSegmentFile(t *testing.T, message onebot11.Message) string {
	t.Helper()
	if len(message) != 1 || message[0].Type != onebot11.TypeImage {
		t.Fatalf("message = %+v", message)
	}
	data, ok := message[0].Data.(onebot11.ImageData)
	if !ok {
		t.Fatalf("image data = %#v", message[0].Data)
	}
	return data.File
}

// testAssetImageMessage runs the image service of NewRuntime(app) with the
// App's asset helper as the request-bound one.
func testAssetImageMessage(ctx context.Context, path string, app *renderapp.App, group string) (onebot11.Message, error) {
	var requestAssets *assets.AssetHelper
	if app != nil {
		requestAssets = app.Assets
	}
	return NewRuntime(app).services.images.assetImageMessage(ctx, path, requestAssets, group)
}

func TestAssetImageMessageUsesTheHostsOfTheRequest(t *testing.T) {
	const path, file = "/srv/assets/jp-assets/startapp/music/jacket/j/j.png", "/jp-assets/startapp/music/jacket/j/j.png"
	app := &renderapp.App{AssetHosts: urlhost.Single("https://cn.example"), OverseasAssetHosts: urlhost.Single("https://overseas.example")}
	overseas := drawsite.WithRequest(t.Context(), "qq", drawsite.Overseas)
	for name, tc := range map[string]struct {
		ctx  context.Context
		app  *renderapp.App
		want string
	}{
		"overseas request":             {overseas, app, "https://overseas.example"},
		"request in China":             {drawsite.WithRequest(t.Context(), "qq", ""), app, "https://cn.example"},
		"no request":                   {t.Context(), app, "https://cn.example"},
		"no overseas hosts configured": {overseas, &renderapp.App{AssetHosts: app.AssetHosts}, "https://cn.example"},
	} {
		message, err := testAssetImageMessage(tc.ctx, path, tc.app, BotModulePJSK)
		if err != nil {
			t.Errorf("%s: %v", name, err)
		} else if got := imageSegmentFile(t, message); got != tc.want+file {
			t.Errorf("%s: %s", name, got)
		}
	}
}

type namedImageStore string

func (s namedImageStore) StoreAndGetURL(context.Context, []byte, string) (string, error) {
	return string(s), nil
}

func TestClosedPlatformImagesAreStoredApart(t *testing.T) {
	closed := drawsite.WithRequest(t.Context(), chatapp.Discord, "")
	for name, tc := range map[string]struct {
		ctx   context.Context
		apart imageStore
		want  string
	}{
		"closed platform":            {closed, namedImageStore("apart"), "apart"},
		"other platform":             {drawsite.WithRequest(t.Context(), "qq", drawsite.Overseas), namedImageStore("apart"), "ordinary"},
		"no request":                 {t.Context(), namedImageStore("apart"), "ordinary"},
		"no separate store wanted":   {closed, nil, "ordinary"},
		"separate store not working": {closed, (*imagecache.Client)(nil), ""},
	} {
		images := &imageOutput{store: namedImageStore("ordinary"), closedPlatformStore: tc.apart, storesClosedApart: tc.apart != nil}
		message, err := images.imageMessage(tc.ctx, []byte("x"), BotModulePJSK)
		switch {
		case tc.want == "":
			if err == nil {
				t.Errorf("%s: the picture was sent: %+v", name, message)
			}
		case err != nil:
			t.Errorf("%s: %v", name, err)
		default:
			if got := imageSegmentFile(t, message); got != tc.want {
				t.Errorf("%s: stored in %q", name, got)
			}
		}
	}
	if NewRuntime(&renderapp.App{}).services.images.storesClosedApart {
		t.Error("a separate store is used without an overseas chain")
	}
	if !NewRuntime(&renderapp.App{Config: renderapp.Config{Overseas: &renderapp.OverseasConfig{}}}).services.images.storesClosedApart {
		t.Error("closed platforms share the image cache while their store does not work")
	}
}

func TestAssetImageMessageUsesPublicAssetURL(t *testing.T) {
	hosts, err := urlhost.FromList([]string{"https://assets-cn09.example/", "https://assets-cn01.example"}, urlhost.Options{})
	if err != nil {
		t.Fatal(err)
	}
	app := &renderapp.App{AssetHosts: hosts}
	ctx := context.Background()
	seen := map[string]bool{}
	for range 2 {
		message, err := testAssetImageMessage(ctx, "/srv/assets/jp-assets/startapp/music/jacket/j/j.png", app, BotModulePJSK)
		if err != nil {
			t.Fatal(err)
		}
		seen[imageSegmentFile(t, message)] = true
	}
	if !seen["https://assets-cn09.example/jp-assets/startapp/music/jacket/j/j.png"] || !seen["https://assets-cn01.example/jp-assets/startapp/music/jacket/j/j.png"] {
		t.Fatalf("host rotation urls = %v", seen)
	}
	if _, err := testAssetImageMessage(ctx, "../etc/passwd", app, BotModulePJSK); err == nil {
		t.Fatal("traversal path must be rejected")
	}
	message, err := testAssetImageMessage(ctx, "https://cdn.example/x.png", nil, BotModulePJSK)
	if err != nil || imageSegmentFile(t, message) != "https://cdn.example/x.png" {
		t.Fatalf("passthrough = %+v, %v", message, err)
	}
	if _, err := testAssetImageMessage(ctx, "asset/jp-assets/x.png", nil, BotModulePJSK); err == nil {
		t.Fatal("nil app must fail")
	}
	if _, err := testAssetImageMessage(ctx, " ", app, BotModulePJSK); err == nil {
		t.Fatal("empty path must fail")
	}
}

func TestAssetImageMessageReadsBytesThroughReader(t *testing.T) {
	ctx := context.Background()
	memory := storagetest.NewMemory()
	memory.Seed(map[string][]byte{"jp-assets/startapp/stamp/a/a.png": []byte("png")})
	app := &renderapp.App{
		AssetReader: assets.NewAssetReader(nil, memory),
		ImageCache:  imagecache.New("https://image-cache.test", t.TempDir()),
	}
	message, err := testAssetImageMessage(ctx, "asset/jp-assets/startapp/stamp/a/a.png", app, BotModulePJSK)
	if err != nil || !strings.HasPrefix(imageSegmentFile(t, message), "https://image-cache.test/") {
		t.Fatalf("store bytes message = %+v, %v", message, err)
	}
	if _, err := testAssetImageMessage(ctx, "asset/jp-assets/startapp/stamp/b/b.png", app, BotModulePJSK); !errors.Is(err, storage.ErrNotExist) {
		t.Fatalf("store miss = %v", err)
	}

	root := t.TempDir()
	full := filepath.Join(root, "jp-assets", "startapp", "stamp", "c", "c.png")
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}
	legacy := &renderapp.App{Assets: assets.NewAssetHelper(root, nil), ImageCache: imagecache.New("https://image-cache.test", t.TempDir())}
	for _, path := range []string{full, "asset/jp-assets/startapp/stamp/c/c.png"} {
		if _, err := testAssetImageMessage(ctx, path, legacy, BotModulePJSK); err != nil {
			t.Fatalf("legacy read %q: %v", path, err)
		}
	}
}

func TestDirectStampURLPath(t *testing.T) {
	cases := []struct {
		region renderregion.Value
		in     string
		want   string
	}{
		{"", "stamp/a/a.png", "asset/jp-assets/startapp/stamp/a/a.png"},
		{renderregion.TW, "/stamp/a/a.png", "asset/tw-assets/startapp/stamp/a/a.png"},
		{renderregion.EN, "jp-assets/ondemand/stamp/a/a.png", "jp-assets/ondemand/stamp/a/a.png"},
		{renderregion.JP, "https://cdn.example/a.png", "https://cdn.example/a.png"},
	}
	for _, tc := range cases {
		if got := directStampURLPath(tc.region, tc.in); got != tc.want {
			t.Fatalf("directStampURLPath(%q, %q) = %q, want %q", tc.region, tc.in, got, tc.want)
		}
	}
}

// The stamp Drawing field keeps the controller's string while the direct-send
// URL uses the startapp-first candidate.
func TestResolveDirectStampImageUsesStartappURL(t *testing.T) {
	ctx, controller, app, _ := newStampExecutionFixture(t)
	req, err := controller.BuildStampListRequest(renderstamp.ListQuery{IDs: []int{1}, Region: renderregion.JP})
	if err != nil || req == nil || len(req.Stamps) != 1 || req.Stamps[0].ImagePath != "stamp/stamp_a/stamp_a.png" {
		t.Fatalf("drawing request = %+v, %v", req, err)
	}
	rt := NewRuntime(app)
	message, ok, err := rt.families.stamp.resolveDirectStampImage(ctx, controller, rt.services.images, app.Assets, renderstamp.ListQuery{IDs: []int{1}, Region: renderregion.JP})
	if !ok || err != nil {
		t.Fatalf("direct stamp = %v %v", ok, err)
	}
	if got := imageSegmentFile(t, message); got != "https://cdn.example/jp-assets/startapp/stamp/stamp_a/stamp_a.png" {
		t.Fatalf("direct stamp url = %q", got)
	}
}
