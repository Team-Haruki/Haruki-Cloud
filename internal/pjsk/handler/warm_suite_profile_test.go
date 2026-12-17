package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"haruki-cloud/config"
	json "haruki-cloud/internal/jsonutil"
	"haruki-cloud/internal/pjsk/accountdata"
	renderregion "haruki-cloud/internal/pjsk/region"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	rendermysekai "haruki-cloud/internal/pjsk/render/mysekai"
	renderprofile "haruki-cloud/internal/pjsk/render/profile"
	rendersnapshot "haruki-cloud/internal/pjsk/render/snapshot"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/internal/testutil"
	"haruki-cloud/utils/usererror"
)

const warmTestOverlapWait = 2 * time.Second

// warmOverlapProbe lets a snapshot resolve and a profile fetch each record
// whether the other one was in flight at the same time. A serial caller makes
// both sides time out instead of deadlocking.
type warmOverlapProbe struct {
	snapshotStarted chan struct{}
	profileStarted  chan struct{}
	snapshotOnce    sync.Once
	profileOnce     sync.Once
	snapshotSawPeer atomic.Bool
	profileSawPeer  atomic.Bool
}

func newWarmOverlapProbe() *warmOverlapProbe {
	return &warmOverlapProbe{snapshotStarted: make(chan struct{}), profileStarted: make(chan struct{})}
}

func (p *warmOverlapProbe) enterSnapshot() {
	p.snapshotOnce.Do(func() { close(p.snapshotStarted) })
	select {
	case <-p.profileStarted:
		p.snapshotSawPeer.Store(true)
	case <-time.After(warmTestOverlapWait):
	}
}

func (p *warmOverlapProbe) enterProfile() {
	p.profileOnce.Do(func() { close(p.profileStarted) })
	select {
	case <-p.snapshotStarted:
		p.profileSawPeer.Store(true)
	case <-time.After(warmTestOverlapWait):
	}
}

type warmSnapshotProviderStub struct {
	probe    *warmOverlapProbe
	snapshot rendersnapshot.Snapshot
	err      error
	calls    atomic.Int32
}

func (p *warmSnapshotProviderStub) Resolve(context.Context, rendersnapshot.Selector, rendersnapshot.ResolveOptions) (rendersnapshot.Snapshot, error) {
	p.calls.Add(1)
	if p.probe != nil {
		p.probe.enterSnapshot()
	}
	if p.err != nil {
		return nil, p.err
	}
	return p.snapshot, nil
}

type warmProfileServer struct {
	server *httptest.Server
	// sekai points the SekaiAPI client of a test App at server.
	sekai *config.SekaiAPIConfig
	probe *warmOverlapProbe
	calls atomic.Int32
	fail  bool
}

func newWarmProfileServer(t *testing.T, uid string, probe *warmOverlapProbe, fail bool) *warmProfileServer {
	t.Helper()
	s := &warmProfileServer{probe: probe, fail: fail}
	s.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/jp/"+uid+"/profile" {
			http.NotFound(w, r)
			return
		}
		s.calls.Add(1)
		if s.probe != nil {
			s.probe.enterProfile()
		}
		if s.fail {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(sekaiapi.GetAnotherProfileResponse{
			User: sekaiapi.AnotherUser{UserID: 12345678901234, Name: "Warm User"},
		})
	}))
	t.Cleanup(s.server.Close)

	s.sekai = &config.SekaiAPIConfig{BaseURL: s.server.URL, Token: "test-token"}
	return s
}

// newWarmTestRequestContext builds a request for the bound account uid
// whose snapshot chain is provider (the real chain when provider is nil).
func newWarmTestRequestContext(t *testing.T, server *warmProfileServer, uid string, suiteVisible bool, provider rendersnapshot.HarukiSnapshotProvider) *RequestContext {
	t.Helper()
	return newWarmTestRequestContextOn(newWarmTestApp(t, server, uid, suiteVisible), uid, provider)
}

// newWarmTestApp is an App with the requester "warm-<uid>" bound to uid,
// its suite visible or hidden, and a SekaiAPI client pointed at server.
func newWarmTestApp(t *testing.T, server *warmProfileServer, uid string, suiteVisible bool) *renderapp.App {
	t.Helper()
	ctx := context.Background()
	service := newHandlerTestBindingServiceWithValidator(t, handlerMultiRegionBindingValidator{
		profiles: map[string]map[string]string{"jp": {uid: "Warm User"}},
	})
	if _, err := service.Bind(ctx, "qq", "warm-"+uid, uid); err != nil {
		t.Fatalf("bind: %v", err)
	}
	if !suiteVisible {
		if _, err := service.SetBindingSuiteVisible(ctx, "qq", "warm-"+uid, "jp", false); err != nil {
			t.Fatalf("hide suite: %v", err)
		}
	}
	return &renderapp.App{
		Config:   renderapp.Config{UserSnapshot: renderapp.UserSnapshotConfig{Provider: "toolbox"}},
		Bindings: service,
		SekaiAPI: sekaiapi.NewSekaiAPIClient(server.sekai),
	}
}

// newWarmTestRequestContextOn is the request of "warm-<uid>" on a runtime
// built from app, its snapshot chain replaced by provider when set.
func newWarmTestRequestContextOn(app *renderapp.App, uid string, provider rendersnapshot.HarukiSnapshotProvider) *RequestContext {
	rt := NewRuntime(app)
	if provider != nil {
		rt.services.snapshots.providers = fixedSnapshotProviders(provider)
	}
	return rt.NewRequestContext(context.Background(), &CommandRequest{
		Region:            "jp",
		RequesterPlatform: "qq",
		RequesterUserID:   "warm-" + uid,
	})
}

func TestWarmSuiteAndPublicProfileOverlapsBothFetches(t *testing.T) {
	const uid = "20000000000001"
	probe := newWarmOverlapProbe()
	server := newWarmProfileServer(t, uid, probe, false)
	provider := &warmSnapshotProviderStub{probe: probe, snapshot: &runtimeSnapshotStub{}}
	rc := newWarmTestRequestContext(t, server, uid, true, provider)

	rc.warmSuiteAndPublicProfile(false)

	if !probe.snapshotSawPeer.Load() || !probe.profileSawPeer.Load() {
		t.Fatalf("expected snapshot and profile fetches to overlap, snapshot saw profile=%t profile saw snapshot=%t",
			probe.snapshotSawPeer.Load(), probe.profileSawPeer.Load())
	}
	binding, snap, err := rc.requireVisibleSuiteSnapshot()
	if err != nil || binding == nil || snap == nil {
		t.Fatalf("requireVisibleSuiteSnapshot() = %v, %v, %v", binding, snap, err)
	}
	if resp := rc.GetPublicProfileResponse(); resp == nil || resp.User.Name != "Warm User" {
		t.Fatalf("unexpected public profile: %+v", resp)
	}
	if provider.calls.Load() != 1 || server.calls.Load() != 1 {
		t.Fatalf("expected memoized single fetches, got snapshot=%d profile=%d", provider.calls.Load(), server.calls.Load())
	}
}

func TestWarmSuiteAndPublicProfileKeepsSnapshotErrorAndProfile(t *testing.T) {
	const uid = "20000000000002"
	server := newWarmProfileServer(t, uid, nil, false)
	provider := &warmSnapshotProviderStub{err: sekaiapi.ErrGameDataNotFound}

	warmed := newWarmTestRequestContext(t, server, uid, true, provider)
	warmed.warmSuiteAndPublicProfile(false)
	_, _, warmedErr := warmed.requireVisibleSuiteSnapshot()

	// The snapshot failure must surface exactly as the serial path reports it,
	// and must not have cancelled the profile fetch that ran next to it.
	serial := newWarmTestRequestContext(t, server, uid, true, provider)
	_, _, serialErr := serial.requireVisibleSuiteSnapshot()
	if warmedErr == nil || serialErr == nil || warmedErr.Error() != serialErr.Error() {
		t.Fatalf("snapshot error changed: warmed=%v serial=%v", warmedErr, serialErr)
	}
	testutil.RequireUserError(t, warmedErr, "", "")
	if resp := warmed.GetPublicProfileResponse(); resp == nil {
		t.Fatal("expected profile fetch to complete despite snapshot failure")
	}
	if server.calls.Load() != 1 {
		t.Fatalf("expected one profile fetch from the warm-up, got %d", server.calls.Load())
	}
}

func TestWarmSuiteAndPublicProfileKeepsSnapshotWhenProfileFails(t *testing.T) {
	const uid = "20000000000003"
	server := newWarmProfileServer(t, uid, nil, true)
	provider := &warmSnapshotProviderStub{snapshot: &runtimeSnapshotStub{}}
	rc := newWarmTestRequestContext(t, server, uid, true, provider)

	rc.warmSuiteAndPublicProfile(false)

	if _, snap, err := rc.requireVisibleSuiteSnapshot(); err != nil || snap == nil {
		t.Fatalf("expected snapshot despite profile failure, got %v, %v", snap, err)
	}
	if resp := rc.GetPublicProfileResponse(); resp != nil {
		t.Fatalf("expected no public profile, got %+v", resp)
	}
}

func TestWarmSuiteAndPublicProfileSkipsWhenNothingWouldBeFetched(t *testing.T) {
	const uid = "20000000000004"
	server := newWarmProfileServer(t, uid, nil, false)
	provider := &warmSnapshotProviderStub{snapshot: &runtimeSnapshotStub{}}

	hiddenApp := newWarmTestApp(t, server, uid, false)
	hidden := newWarmTestRequestContextOn(hiddenApp, uid, provider)
	hidden.warmSuiteAndPublicProfile(false)
	if binding, snap, err := hidden.requireVisibleSuiteSnapshot(); err != nil || binding == nil || snap != nil {
		t.Fatalf("hidden suite = %v, %v, %v", binding, snap, err)
	}

	unboundRuntime := NewRuntime(hiddenApp)
	unboundRuntime.services.snapshots.providers = fixedSnapshotProviders(provider)
	unbound := unboundRuntime.NewRequestContext(context.Background(), &CommandRequest{
		Region: "jp", RequesterPlatform: "qq", RequesterUserID: "warm-unbound",
	})
	unbound.warmSuiteAndPublicProfile(false)
	if _, _, err := unbound.requireVisibleSuiteSnapshot(); !errors.Is(err, accountdata.ErrNoBinding) {
		t.Fatalf("unbound error = %v", err)
	}

	var nilRC *RequestContext
	nilRC.warmSuiteAndPublicProfile(false)
	(&RequestContext{}).warmSuiteAndPublicProfile(false)

	if provider.calls.Load() != 0 || server.calls.Load() != 0 {
		t.Fatalf("expected no upstream calls, got snapshot=%d profile=%d", provider.calls.Load(), server.calls.Load())
	}
}

func TestFetchProfileAndTargetSnapshotOverlapsAndKeepsProfileErrorFatal(t *testing.T) {
	const uid = "20000000000005"
	target := ResolvedGameTarget{
		PJSKUserID: uid,
		Binding:    &accountdata.ResolvedBinding{Server: "jp", PJSKUserID: uid, SuiteVisible: true},
	}
	selfQuery := userQueryParams{Mode: "self", Platform: "qq", PlatformUserID: "warm-" + uid}

	t.Run("overlap", func(t *testing.T) {
		probe := newWarmOverlapProbe()
		server := newWarmProfileServer(t, uid, probe, false)
		rc := newWarmTestRequestContext(t, server, uid, true, &warmSnapshotProviderStub{probe: probe, snapshot: &runtimeSnapshotStub{}})
		resp, snap, err := fetchProfileAndTargetSnapshot(rc, selfQuery, target, "jp")
		if err != nil || resp == nil || snap == nil {
			t.Fatalf("fetchProfileAndTargetSnapshot() = %v, %v, %v", resp, snap, err)
		}
		if !probe.snapshotSawPeer.Load() || !probe.profileSawPeer.Load() {
			t.Fatal("expected profile and snapshot fetches to overlap")
		}
	})

	t.Run("snapshot error is optional", func(t *testing.T) {
		server := newWarmProfileServer(t, uid, nil, false)
		rc := newWarmTestRequestContext(t, server, uid, true, &warmSnapshotProviderStub{err: errors.New("toolbox down")})
		resp, snap, err := fetchProfileAndTargetSnapshot(rc, selfQuery, target, "jp")
		if err != nil || resp == nil || snap != nil {
			t.Fatalf("fetchProfileAndTargetSnapshot() = %v, %v, %v", resp, snap, err)
		}
	})

	t.Run("profile error is fatal", func(t *testing.T) {
		server := newWarmProfileServer(t, uid, nil, true)
		rc := newWarmTestRequestContext(t, server, uid, true, &warmSnapshotProviderStub{snapshot: &runtimeSnapshotStub{}})
		resp, snap, err := fetchProfileAndTargetSnapshot(rc, selfQuery, target, "jp")
		if !errors.Is(err, sekaiapi.ErrUserNotFound) || resp != nil || snap != nil {
			t.Fatalf("fetchProfileAndTargetSnapshot() = %v, %v, %v", resp, snap, err)
		}
	})

	t.Run("no snapshot outside self mode", func(t *testing.T) {
		server := newWarmProfileServer(t, uid, nil, false)
		provider := &warmSnapshotProviderStub{snapshot: &runtimeSnapshotStub{}}
		rc := newWarmTestRequestContext(t, server, uid, true, provider)
		resp, snap, err := fetchProfileAndTargetSnapshot(rc, userQueryParams{Mode: "uid", PJSKUserID: uid}, target, "jp")
		if err != nil || resp == nil || snap != nil || provider.calls.Load() != 0 {
			t.Fatalf("fetchProfileAndTargetSnapshot() = %v, %v, %v (snapshot calls %d)", resp, snap, err, provider.calls.Load())
		}
	})
}

type warmMySekaiPayloadProvider struct {
	probe *warmOverlapProbe
	err   error
}

func (p warmMySekaiPayloadProvider) Resolve(context.Context, rendersnapshot.Selector, bool) ([]byte, error) {
	if p.probe != nil {
		p.probe.enterSnapshot()
	}
	if p.err != nil {
		return nil, p.err
	}
	return []byte(`{"updatedResources":{}}`), nil
}

func TestResolveMySekaiRenderContextPrefetchesProfile(t *testing.T) {
	const uid = "20000000000006"
	params := userQueryParams{Mode: "self", Platform: "qq", PlatformUserID: "warm-" + uid}
	opts := mySekaiRenderContextOptions{NeedProfile: true, PreferMySekaiPayload: true, MySekaiPayloadOnly: true}
	newApp := func(t *testing.T, server *warmProfileServer, payloads rendersnapshot.MySekaiPayloadProvider) *renderapp.App {
		app := newWarmTestApp(t, server, uid, true)
		app.MySekai = rendermysekai.NewController(nil, nil, renderregion.JP, nil, rendermysekai.MasterdataOptions{AllowFallback: true})
		app.Profiles = renderprofile.NewController(runtimeProfileDataSourceStub{region: renderregion.JP}, nil, nil, nil)
		app.MySekaiPayloads = payloads
		return app
	}

	t.Run("overlap", func(t *testing.T) {
		probe := newWarmOverlapProbe()
		server := newWarmProfileServer(t, uid, probe, false)
		app := newApp(t, server, warmMySekaiPayloadProvider{probe: probe})
		result, err := appMysekaiResolver(app).resolveRenderContextWithOptions(context.Background(), params, "jp", false, opts)
		if err != nil {
			t.Fatalf("resolveRenderContextWithOptions() error = %v", err)
		}
		if result.Profile == nil || result.Profile.Profile == nil || result.Profile.Profile.ID != uid {
			t.Fatalf("unexpected profile: %+v", result.Profile)
		}
		if !probe.snapshotSawPeer.Load() || !probe.profileSawPeer.Load() {
			t.Fatal("expected mysekai payload and profile fetches to overlap")
		}
	})

	t.Run("payload error wins over profile error", func(t *testing.T) {
		server := newWarmProfileServer(t, uid, nil, true)
		app := newApp(t, server, warmMySekaiPayloadProvider{err: sekaiapi.ErrGameDataNotFound})
		_, err := appMysekaiResolver(app).resolveRenderContextWithOptions(context.Background(), params, "jp", false, opts)
		testutil.RequireUserError(t, err, usererror.CodeSetup, "binding.data.not_found_account")
	})

	t.Run("profile error after payload", func(t *testing.T) {
		server := newWarmProfileServer(t, uid, nil, true)
		app := newApp(t, server, warmMySekaiPayloadProvider{})
		_, err := appMysekaiResolver(app).resolveRenderContextWithOptions(context.Background(), params, "jp", false, opts)
		testutil.RequireUserError(t, err, usererror.CodeNotFound, "upstream.game_data.player_not_found")
	})
}
