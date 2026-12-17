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
	rendersnapshot "haruki-cloud/internal/pjsk/render/snapshot"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
)

// newSlowProfileServer answers every profile request after release is
// closed (or the request is cancelled).
func newSlowProfileServer(t *testing.T, release <-chan struct{}) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		_ = json.NewEncoder(w).Encode(sekaiapi.GetAnotherProfileResponse{
			User: sekaiapi.AnotherUser{UserID: 20000000000101, Name: "Slow User"},
		})
	}))
	t.Cleanup(server.Close)
	return server, &hits
}

func TestPublicProfileFallsBackAfterSoftDeadline(t *testing.T) {
	const uid = "20000000000101"
	release := make(chan struct{})
	server, hits := newSlowProfileServer(t, release)
	app := newWarmTestApp(t, &warmProfileServer{sekai: &config.SekaiAPIConfig{BaseURL: server.URL}}, uid, true)
	app.SekaiProfiles = sekaiapi.NewProfileCache(sekaiapi.ProfileCacheConfig{TTL: time.Minute, SoftDeadline: 50 * time.Millisecond})

	rc := newWarmTestRequestContextOn(app, uid, &warmSnapshotProviderStub{snapshot: &runtimeSnapshotStub{}})
	startedAt := time.Now()
	if resp := rc.GetPublicProfileResponse(); resp != nil {
		t.Fatalf("public profile = %+v, want nil after the soft deadline", resp)
	}
	if elapsed := time.Since(startedAt); elapsed > time.Second {
		t.Fatalf("public profile waited %v, want about the 50ms soft deadline", elapsed)
	}
	if !rc.publicProfileSoftTimeout.Load() {
		t.Fatal("soft timeout was not recorded")
	}
	// The snapshot fallback must not wait for the same profile again.
	rc.resolveProfiles()
	if elapsed := time.Since(startedAt); elapsed > time.Second {
		t.Fatalf("profile resolution waited %v after the soft timeout", elapsed)
	}

	// The background fetch fills the cache for the next command.
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for {
		next := newWarmTestRequestContextOn(app, uid, &warmSnapshotProviderStub{snapshot: &runtimeSnapshotStub{}})
		if resp := next.GetPublicProfileResponse(); resp != nil {
			if resp.User.Name != "Slow User" {
				t.Fatalf("cached profile = %+v", resp)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("background fetch never filled the cache")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if hits.Load() != 1 {
		t.Fatalf("upstream calls = %d, want the one shared fetch", hits.Load())
	}
}

func TestFreshProfileFetchIgnoresSoftDeadline(t *testing.T) {
	release := make(chan struct{})
	server, hits := newSlowProfileServer(t, release)
	client := sekaiapi.NewSekaiAPIClient(&config.SekaiAPIConfig{BaseURL: server.URL})
	fetcher := &sekaiProfileFetcher{
		client: client,
		cache:  sekaiapi.NewProfileCache(sekaiapi.ProfileCacheConfig{TTL: time.Minute, SoftDeadline: 20 * time.Millisecond}),
	}

	if _, err := fetcher.fetchWithFallback(context.Background(), "jp", "20000000000102"); !errors.Is(err, sekaiapi.ErrProfileSoftTimeout) {
		t.Fatalf("fallback fetch error = %v, want ErrProfileSoftTimeout", err)
	}
	resp, err := awaitReleasedProfile(t, release, hits, 2, func() (*sekaiapi.GetAnotherProfileResponse, error) {
		return fetcher.fetch(context.Background(), "jp", "20000000000103")
	})
	if err != nil || resp == nil || resp.User.Name != "Slow User" {
		t.Fatalf("fresh fetch = %+v, %v; want it to wait for the slow upstream", resp, err)
	}
	if _, err := (*sekaiProfileFetcher)(nil).fetchWithFallback(context.Background(), "jp", "1"); !errors.Is(err, sekaiapi.ErrClientNotConfigured) {
		t.Fatalf("nil fetcher error = %v", err)
	}
}

// awaitReleasedProfile runs lookup, which must reach the slow upstream as
// its wantHits-th request, and releases the upstream only once the lookup
// has waited well past any soft deadline of the test (a few ms). A loaded
// machine only makes the wait longer, so the check cannot pass by luck.
func awaitReleasedProfile(t *testing.T, release chan struct{}, hits *atomic.Int32, wantHits int32, lookup func() (*sekaiapi.GetAnotherProfileResponse, error)) (*sekaiapi.GetAnotherProfileResponse, error) {
	t.Helper()
	type result struct {
		resp *sekaiapi.GetAnotherProfileResponse
		err  error
	}
	done := make(chan result, 1)
	go func() {
		resp, err := lookup()
		done <- result{resp, err}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for hits.Load() < wantHits {
		if time.Now().After(deadline) {
			t.Fatalf("upstream saw %d requests, want %d", hits.Load(), wantHits)
		}
		time.Sleep(time.Millisecond)
	}
	select {
	case got := <-done:
		t.Fatalf("lookup returned %+v, %v before the upstream answered", got.resp, got.err)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	select {
	case got := <-done:
		return got.resp, got.err
	case <-time.After(5 * time.Second):
		t.Fatal("lookup never returned after the upstream answered")
		return nil, nil
	}
}

func TestDeckCurrentDeckWaitsForPublicProfile(t *testing.T) {
	const uid = "20000000000104"
	release := make(chan struct{})
	server, hits := newSlowProfileServer(t, release)
	app := newWarmTestApp(t, &warmProfileServer{sekai: &config.SekaiAPIConfig{BaseURL: server.URL}}, uid, true)
	app.SekaiProfiles = sekaiapi.NewProfileCache(sekaiapi.ProfileCacheConfig{TTL: time.Minute, SoftDeadline: 10 * time.Millisecond})
	rt := NewRuntime(app)
	rt.services.snapshots.providers = fixedSnapshotProviders(&warmSnapshotProviderStub{snapshot: &runtimeSnapshotStub{}})
	rc := rt.NewRequestContext(context.Background(), &CommandRequest{
		Region:            "jp",
		RequesterPlatform: "qq",
		RequesterUserID:   "warm-" + uid,
	})

	// use_current_deck: the live profile is the only source of the current
	// deck, so the lookup ignores the soft deadline.
	var publicResp *sekaiapi.GetAnotherProfileResponse
	_, err := awaitReleasedProfile(t, release, hits, 1, func() (*sekaiapi.GetAnotherProfileResponse, error) {
		_, snap, _, resp, err := rt.families.deck.resolveRenderProfileSnapshotAndPublic(rc, "", true)
		if err == nil && snap == nil {
			t.Error("deck resolution returned no snapshot")
		}
		publicResp = resp
		return resp, err
	})
	if err != nil || publicResp == nil || publicResp.User.Name != "Slow User" {
		t.Fatalf("current-deck profile = %+v, %v; want the slow profile", publicResp, err)
	}
}

func TestMySekaiDeckCurrentDeckWaitsForPublicProfile(t *testing.T) {
	const uid = "20000000000105"
	release := make(chan struct{})
	server, hits := newSlowProfileServer(t, release)
	app := newWarmTestApp(t, &warmProfileServer{sekai: &config.SekaiAPIConfig{BaseURL: server.URL}}, uid, true)
	app.SekaiProfiles = sekaiapi.NewProfileCache(sekaiapi.ProfileCacheConfig{TTL: time.Minute, SoftDeadline: 10 * time.Millisecond})
	rc := newWarmTestRequestContextOn(app, uid, nil)

	target := ResolvedGameTarget{PJSKUserID: uid}
	if resp := resolveDeckPublicProfileForTarget(rc, target, "jp", profileWait{}); resp != nil {
		t.Fatalf("soft lookup = %+v, want nil after the soft deadline", resp)
	}
	resp, err := awaitReleasedProfile(t, release, hits, 1, func() (*sekaiapi.GetAnotherProfileResponse, error) {
		return resolveDeckPublicProfileForTarget(rc, target, "jp", profileWait{full: true}), nil
	})
	if err != nil || resp == nil || resp.User.Name != "Slow User" {
		t.Fatalf("current-deck profile = %+v, %v; want the slow profile", resp, err)
	}
}

// gatedSnapshotProvider resolves once gate is closed.
type gatedSnapshotProvider struct {
	gate <-chan struct{}
}

func (p *gatedSnapshotProvider) Resolve(ctx context.Context, _ rendersnapshot.Selector, _ rendersnapshot.ResolveOptions) (rendersnapshot.Snapshot, error) {
	select {
	case <-p.gate:
		return &runtimeSnapshotStub{}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestWarmPublicProfileWaitsForSlowerSnapshot(t *testing.T) {
	const uid = "20000000000106"
	served := make(chan struct{})
	var once sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Answer well after the 10ms soft deadline.
		time.Sleep(100 * time.Millisecond)
		_ = json.NewEncoder(w).Encode(sekaiapi.GetAnotherProfileResponse{
			User: sekaiapi.AnotherUser{UserID: 20000000000106, Name: "Slow User"},
		})
		once.Do(func() { close(served) })
	}))
	t.Cleanup(server.Close)
	app := newWarmTestApp(t, &warmProfileServer{sekai: &config.SekaiAPIConfig{BaseURL: server.URL}}, uid, true)
	app.SekaiProfiles = sekaiapi.NewProfileCache(sekaiapi.ProfileCacheConfig{TTL: time.Minute, SoftDeadline: 10 * time.Millisecond})
	// The snapshot (Toolbox) is slower still: it finishes only after the
	// profile was served, so the profile wait costs the command nothing.
	rc := newWarmTestRequestContextOn(app, uid, &gatedSnapshotProvider{gate: served})

	rc.warmSuiteAndPublicProfile(false)
	if resp := rc.GetPublicProfileResponse(); resp == nil || resp.User.Name != "Slow User" {
		t.Fatalf("public profile = %+v, want the profile that arrived before the snapshot", resp)
	}
	if rc.publicProfileSoftTimeout.Load() {
		t.Fatal("soft timeout recorded although the snapshot was still running")
	}
}
