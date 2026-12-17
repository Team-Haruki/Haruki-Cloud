package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"haruki-cloud/config"
	json "haruki-cloud/internal/jsonutil"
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
	server, _ := newSlowProfileServer(t, release)
	client := sekaiapi.NewSekaiAPIClient(&config.SekaiAPIConfig{BaseURL: server.URL})
	fetcher := &sekaiProfileFetcher{
		client: client,
		cache:  sekaiapi.NewProfileCache(sekaiapi.ProfileCacheConfig{TTL: time.Minute, SoftDeadline: 20 * time.Millisecond}),
	}

	if _, err := fetcher.fetchWithFallback(context.Background(), "jp", "20000000000102"); !errors.Is(err, sekaiapi.ErrProfileSoftTimeout) {
		t.Fatalf("fallback fetch error = %v, want ErrProfileSoftTimeout", err)
	}
	time.AfterFunc(100*time.Millisecond, func() { close(release) })
	resp, err := fetcher.fetch(context.Background(), "jp", "20000000000103")
	if err != nil || resp == nil || resp.User.Name != "Slow User" {
		t.Fatalf("fresh fetch = %+v, %v; want it to wait for the slow upstream", resp, err)
	}
	if _, err := (*sekaiProfileFetcher)(nil).fetchWithFallback(context.Background(), "jp", "1"); !errors.Is(err, sekaiapi.ErrClientNotConfigured) {
		t.Fatalf("nil fetcher error = %v", err)
	}
}
