package drawing

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"haruki-cloud/internal/core/urlhost"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/pjsk/drawsite"
)

const overseasHost = "https://overseas.example.com"

func overseasHosts(t *testing.T) *urlhost.Set {
	t.Helper()
	hosts, err := urlhost.New(map[string]string{"node-1": overseasHost}, urlhost.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return hosts
}

// twoSites returns a client in China with an overseas site behind it.
func twoSites(t *testing.T, chinaURL, overseasURL string, options ...ClientOption) *HarukiDrawingClient {
	t.Helper()
	client := failoverClient(t, []string{chinaURL})
	client.SetOverseas(failoverClient(t, []string{overseasURL}, options...), overseasHosts(t))
	return client
}

func overseasRequest(t *testing.T) context.Context {
	return drawsite.WithRequest(t.Context(), "qq", drawsite.Overseas)
}

func statusServer(t *testing.T, status int, body string) *countingServer {
	return newCountingServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})
}

// renderBoth runs a cached and an uncached endpoint.
func renderBoth(t *testing.T, client *HarukiDrawingClient, id string) {
	t.Helper()
	if _, err := client.GenerateProfileImage(&ProfileRequest{Profile: BasicProfile{ID: id}}); err != nil {
		t.Fatalf("cached render: %v", err)
	}
	if _, err := client.GenerateAliasListImage(&AliasListRequest{}); err != nil {
		t.Fatalf("uncached render: %v", err)
	}
}

func TestPicturesLeaveChinaOnlyWhenAllowed(t *testing.T) {
	captured := func(consent string) func(context.Context) {
		return func(ctx context.Context) {
			answer := http.Header{}
			if consent != "" {
				answer.Set("X-Haruki-Abroad-Render", consent)
			}
			drawsite.NoteCapturedRead(ctx, answer)
		}
	}
	for _, tc := range []struct {
		name     string
		ctx      func(*testing.T) context.Context
		reads    func(context.Context)
		overseas bool
	}{
		{name: "no request", ctx: func(t *testing.T) context.Context { return t.Context() }},
		{name: "no wish", ctx: func(t *testing.T) context.Context { return drawsite.WithRequest(t.Context(), "qq", "") }},
		{name: "no captured data", ctx: overseasRequest, overseas: true},
		{name: "captured with consent", ctx: overseasRequest, reads: captured("allowed"), overseas: true},
		{name: "captured without consent", ctx: overseasRequest, reads: captured("")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			china, overseas := okServer(t), okServer(t)
			ctx := tc.ctx(t)
			if tc.reads != nil {
				tc.reads(ctx)
			}
			renderBoth(t, twoSites(t, china.URL, overseas.URL).WithContext(ctx), "1")
			wantChina, wantOverseas := int64(2), int64(0)
			if tc.overseas {
				wantChina, wantOverseas = 0, 2
			}
			if china.hits.Load() != wantChina || overseas.hits.Load() != wantOverseas {
				t.Fatalf("requests: china %d, overseas %d; want %d, %d", china.hits.Load(), overseas.hits.Load(), wantChina, wantOverseas)
			}
		})
	}
}

func TestUploadedBackgroundStaysInChina(t *testing.T) {
	china, overseas := okServer(t), okServer(t)
	client := twoSites(t, china.URL, overseas.URL).WithContext(overseasRequest(t))
	path := "asset/profile_bg/1.png"
	if _, err := client.GenerateProfileImage(&ProfileRequest{BgSettings: &ProfileBgSettings{ImgPath: &path}}); err != nil {
		t.Fatal(err)
	}
	if overseas.hits.Load() != 0 || china.hits.Load() != 1 {
		t.Fatalf("requests: china %d, overseas %d", china.hits.Load(), overseas.hits.Load())
	}
}

func TestOverseasFailureFallsBackToChina(t *testing.T) {
	slow := func(t *testing.T) string {
		return newCountingServer(t, func(_ http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
		}).URL
	}
	for name, url := range map[string]func(*testing.T) string{
		"refused": refusedURL,
		"status":  func(t *testing.T) string { return statusServer(t, http.StatusInternalServerError, `{}`).URL },
		"timeout": slow,
	} {
		t.Run(name, func(t *testing.T) {
			china := okServer(t)
			client := twoSites(t, china.URL, url(t), WithTimeout(100*time.Millisecond))
			ctx, trace := commandtrace.WithNewTrace(overseasRequest(t))
			image, err := client.WithContext(ctx).GenerateProfileImage(&ProfileRequest{})
			if err != nil {
				t.Fatal(err)
			}
			if data, _ := image.Bytes(ctx); string(data) != "png-bytes" || image.Hosts() != nil || china.hits.Load() != 1 {
				t.Fatalf("image = %q from %v, china hits %d", data, image.Hosts(), china.hits.Load())
			}
			if ops := traceOps(trace); ops["drawing.overseas_fallback"] != 1 {
				t.Fatalf("trace ops = %v", ops)
			}
		})
	}
}

func TestChinaNeverFallsBackToOverseas(t *testing.T) {
	china, overseas := statusServer(t, http.StatusInternalServerError, `{}`), okServer(t)
	ctx := overseasRequest(t)
	drawsite.KeepInChina(ctx)
	if _, err := twoSites(t, china.URL, overseas.URL).WithContext(ctx).GenerateProfileImage(&ProfileRequest{}); err == nil {
		t.Fatal("want the error of the node in China")
	}
	if overseas.hits.Load() != 0 {
		t.Fatal("a picture that must stay in China was sent overseas")
	}
}

func TestOverseasCallerThatLeftIsNotRetried(t *testing.T) {
	china := okServer(t)
	client := twoSites(t, china.URL, refusedURL(t))
	ctx, cancel := context.WithCancel(overseasRequest(t))
	cancel()
	if _, err := client.WithContext(ctx).GenerateProfileImage(&ProfileRequest{}); err == nil {
		t.Fatal("want an error")
	}
	if china.hits.Load() != 0 || client.overseas.failures != 0 {
		t.Fatalf("china hits %d, counted failures %d", china.hits.Load(), client.overseas.failures)
	}
}

func TestOverseasIsLeftAloneAfterRepeatedFailures(t *testing.T) {
	china := okServer(t)
	overseas := statusServer(t, http.StatusBadGateway, `{}`)
	client := twoSites(t, china.URL, overseas.URL)
	now := time.Now()
	client.overseas.now = func() time.Time { return now }
	render := func() {
		t.Helper()
		if _, err := client.WithContext(overseasRequest(t)).GenerateAliasListImage(&AliasListRequest{}); err != nil {
			t.Fatal(err)
		}
	}
	for range overseasPauseAfter + 2 {
		render()
	}
	if overseas.hits.Load() != overseasPauseAfter || china.hits.Load() != overseasPauseAfter+2 {
		t.Fatalf("requests: china %d, overseas %d", china.hits.Load(), overseas.hits.Load())
	}
	now = now.Add(overseasPause)
	render()
	if overseas.hits.Load() != overseasPauseAfter+1 {
		t.Fatal("overseas was not tried again after the pause")
	}
}

func TestInsufficientDataIsNotDrawnAgain(t *testing.T) {
	china, client := okServer(t), (*HarukiDrawingClient)(nil)
	client = twoSites(t, china.URL, okServer(t).URL).WithContext(overseasRequest(t))
	_, err := client.atSite("/x", nil, func(c *HarukiDrawingClient) (ImageResult, error) {
		if c == client {
			t.Error("drawn again in China")
		}
		return ImageResult{}, &StatusError{StatusCode: http.StatusBadRequest, insufficient: true}
	})
	if !errors.Is(err, ErrDrawingDataInsufficient) {
		t.Fatalf("error = %v", err)
	}
}

func TestOverseasPictureNamesItsHosts(t *testing.T) {
	china, overseas := okServer(t), okServer(t)
	client := twoSites(t, china.URL, overseas.URL).WithContext(overseasRequest(t))
	ref := &ArtifactRef{NodeName: "node-1", CDNPath: "a/b.png"}
	image, err := client.atSite("/x", nil, func(*HarukiDrawingClient) (ImageResult, error) { return ImageArtifact(ref), nil })
	if err != nil {
		t.Fatal(err)
	}
	if url, ok := image.Hosts().URL(ref.NodeName, ref.CDNPath); !ok || url != overseasHost+"/a/b.png" {
		t.Fatalf("url = %q, %v", url, ok)
	}
	// Bytes are stored in China like any others.
	image, err = client.atSite("/x", nil, func(*HarukiDrawingClient) (ImageResult, error) { return ImageBytes([]byte("x")), nil })
	if err != nil || image.Hosts() != nil {
		t.Fatalf("hosts = %v, %v", image.Hosts(), err)
	}
}

func TestSetOverseasNeedsHosts(t *testing.T) {
	client := failoverClient(t, []string{"http://127.0.0.1:1"})
	client.SetOverseas(failoverClient(t, []string{"http://127.0.0.1:1"}), nil)
	client.SetOverseas(nil, overseasHosts(t))
	if client.overseas != nil {
		t.Fatal("an overseas site without hosts or client is in use")
	}
}
