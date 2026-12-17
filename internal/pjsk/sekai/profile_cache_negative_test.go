package sekai

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"haruki-cloud/config"
	"haruki-cloud/internal/observability/commandtrace"
)

// newProfileCacheTestClient serves every request with handler and disables
// retries so each lookup is one upstream call.
func newProfileCacheTestClient(t *testing.T, handler http.HandlerFunc) (*HarukiSekaiAPIClient, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	client := NewSekaiAPIClient(&config.SekaiAPIConfig{BaseURL: server.URL})
	client.http.SetRetryCount(0)
	return client, &hits
}

func profileOK(w http.ResponseWriter, _ *http.Request) {
	_, _ = w.Write([]byte(`{"user":{"name":"fresh"}}`))
}

func operationCount(trace *commandtrace.Trace, name string) int {
	for _, op := range trace.Snapshot().Operations {
		if op.Name == name {
			return op.Count
		}
	}
	return 0
}

func TestProfileCacheNotFoundIsCachedWithSameError(t *testing.T) {
	client, hits := newProfileCacheTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	cache := NewProfileCache(ProfileCacheConfig{TTL: time.Minute})

	if _, err := cache.GetUserProfile(context.Background(), client, "jp", "1001"); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("first lookup error = %v, want ErrUserNotFound", err)
	}
	ctx, trace := commandtrace.WithNewTrace(context.Background())
	_, err := cache.GetUserProfile(ctx, client, "jp", "1001")
	if !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("cached lookup error = %v, want ErrUserNotFound", err)
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("upstream calls = %d, want 1 (second lookup must hit the negative entry)", got)
	}
	if operationCount(trace, "sekai.profile_neg_hit") != 1 {
		t.Fatalf("operations = %+v, want one sekai.profile_neg_hit", trace.Snapshot().Operations)
	}
}

func TestProfileCacheFailureIsCachedUntilFailureTTL(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)
	client, hits := newProfileCacheTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		profileOK(w, r)
	})
	cache := NewProfileCache(ProfileCacheConfig{TTL: time.Minute, FailureTTL: 80 * time.Millisecond})

	_, firstErr := cache.GetUserProfile(context.Background(), client, "tw", "2002")
	apiErr, ok := errors.AsType[*APIError](firstErr)
	if !ok || apiErr.StatusCode != http.StatusBadGateway {
		t.Fatalf("first lookup error = %v, want a 502 APIError", firstErr)
	}
	_, cachedErr := cache.GetUserProfile(context.Background(), client, "tw", "2002")
	if cachedErr != firstErr {
		t.Fatalf("cached error = %v, want the same error value %v", cachedErr, firstErr)
	}
	if hits.Load() != 1 {
		t.Fatalf("upstream calls = %d, want 1", hits.Load())
	}

	fail.Store(false)
	time.Sleep(120 * time.Millisecond)
	resp, err := cache.GetUserProfile(context.Background(), client, "tw", "2002")
	if err != nil || resp.User.Name != "fresh" {
		t.Fatalf("lookup after failure TTL = %+v, %v; want a fresh fetch", resp, err)
	}
	if hits.Load() != 2 {
		t.Fatalf("upstream calls = %d, want 2", hits.Load())
	}
}

func TestProfileCacheNegativeTTLClassification(t *testing.T) {
	cache := NewProfileCache(ProfileCacheConfig{TTL: time.Minute})
	cases := []struct {
		name string
		err  error
		want time.Duration
	}{
		{"not found", ErrUserNotFound, DefaultProfileNotFoundTTL},
		{"maintenance", ErrServerMaintenance, DefaultProfileFailureTTL},
		{"5xx", &APIError{StatusCode: http.StatusInternalServerError}, DefaultProfileFailureTTL},
		{"timeout", requestContextError("", context.DeadlineExceeded), DefaultProfileFailureTTL},
		{"transport", sanitizeNetworkError("", "sekai api", errors.New("connection reset by peer")), DefaultProfileFailureTTL},
		{"4xx", &APIError{StatusCode: http.StatusBadRequest}, 0},
		{"cancelled", requestContextError("", context.Canceled), 0},
		{"plain", errors.New("decode failed"), 0},
	}
	for _, tc := range cases {
		if got := cache.negativeTTL(tc.err); got != tc.want {
			t.Errorf("%s: negativeTTL = %v, want %v", tc.name, got, tc.want)
		}
	}
	disabled := NewProfileCache(ProfileCacheConfig{TTL: time.Minute, NotFoundTTL: -1, FailureTTL: -1})
	if disabled.negativeTTL(ErrUserNotFound) != 0 || disabled.negativeTTL(ErrServerMaintenance) != 0 {
		t.Fatal("negative TTLs < 0 must disable negative caching")
	}
}

func TestProfileCacheCallerCancellationIsNotCached(t *testing.T) {
	release := make(chan struct{})
	var slow atomic.Bool
	slow.Store(true)
	client, hits := newProfileCacheTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if slow.Load() {
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		profileOK(w, r)
	})
	cache := NewProfileCache(ProfileCacheConfig{TTL: time.Minute})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := cache.GetUserProfile(ctx, client, "jp", "3003"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled lookup error = %v, want context.Canceled", err)
	}
	// The detached shared fetch still completes and is cached as a success.
	slow.Store(false)
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, ok, cachedErr := cache.loadRaw("jp:3003", time.Now()); ok {
			if cachedErr != nil {
				t.Fatalf("caller cancellation was cached as %v", cachedErr)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("shared fetch never filled the cache")
		}
		time.Sleep(5 * time.Millisecond)
	}
	resp, err := cache.GetUserProfile(context.Background(), client, "jp", "3003")
	if err != nil || resp.User.Name != "fresh" {
		t.Fatalf("lookup after cancellation = %+v, %v", resp, err)
	}
	if hits.Load() != 1 {
		t.Fatalf("upstream calls = %d, want 1", hits.Load())
	}
}

func TestProfileCacheSoftDeadlineFallsBackAndFillsInBackground(t *testing.T) {
	release := make(chan struct{})
	client, hits := newProfileCacheTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		profileOK(w, r)
	})
	cache := NewProfileCache(ProfileCacheConfig{TTL: time.Minute, SoftDeadline: 50 * time.Millisecond})
	if cache.SoftDeadline() != 50*time.Millisecond {
		t.Fatalf("SoftDeadline = %v", cache.SoftDeadline())
	}

	ctx, trace := commandtrace.WithNewTrace(context.Background())
	startedAt := time.Now()
	_, err := cache.GetUserProfile(ctx, client, "tw", "4004", WithSoftDeadline(cache.SoftDeadline()))
	if !errors.Is(err, ErrProfileSoftTimeout) {
		t.Fatalf("soft lookup error = %v, want ErrProfileSoftTimeout", err)
	}
	if elapsed := time.Since(startedAt); elapsed > time.Second {
		t.Fatalf("soft lookup took %v, want about the 50ms soft deadline", elapsed)
	}
	if operationCount(trace, "sekai.profile_soft_timeout") != 1 {
		t.Fatalf("operations = %+v, want one sekai.profile_soft_timeout", trace.Snapshot().Operations)
	}
	if _, ok, _ := cache.loadRaw("tw:4004", time.Now()); ok {
		t.Fatal("soft timeout left a cache entry")
	}

	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, ok, _ := cache.loadRaw("tw:4004", time.Now()); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("background fetch never filled the cache")
		}
		time.Sleep(5 * time.Millisecond)
	}
	resp, err := cache.GetUserProfile(context.Background(), client, "tw", "4004", WithSoftDeadline(cache.SoftDeadline()))
	if err != nil || resp.User.Name != "fresh" {
		t.Fatalf("lookup after background fill = %+v, %v", resp, err)
	}
	if hits.Load() != 1 {
		t.Fatalf("upstream calls = %d, want 1", hits.Load())
	}
}

func TestProfileCacheWithoutSoftDeadlineWaitsForSlowFetch(t *testing.T) {
	client, hits := newProfileCacheTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(150 * time.Millisecond)
		profileOK(w, r)
	})
	cache := NewProfileCache(ProfileCacheConfig{TTL: time.Minute, SoftDeadline: 20 * time.Millisecond})

	resp, err := cache.GetUserProfile(context.Background(), client, "jp", "5005")
	if err != nil || resp.User.Name != "fresh" {
		t.Fatalf("fresh lookup = %+v, %v; want to wait past the soft deadline", resp, err)
	}
	if hits.Load() != 1 {
		t.Fatalf("upstream calls = %d, want 1", hits.Load())
	}
}

func TestProfileCacheConfigDefaults(t *testing.T) {
	cache := NewProfileCache(ProfileCacheConfig{TTL: time.Minute})
	if cache.notFoundTTL != DefaultProfileNotFoundTTL || cache.failureTTL != DefaultProfileFailureTTL ||
		cache.SoftDeadline() != DefaultProfileSoftDeadline || cache.maxEntries != DefaultProfileCacheMaxEntries {
		t.Fatalf("defaults = %+v", cache)
	}
	off := NewProfileCache(ProfileCacheConfig{TTL: time.Minute, SoftDeadline: -1})
	if off.SoftDeadline() != 0 {
		t.Fatalf("negative soft deadline = %v, want 0", off.SoftDeadline())
	}
	var nilCache *ProfileCache
	if nilCache.SoftDeadline() != 0 || NewProfileCache(ProfileCacheConfig{}).SoftDeadline() != 0 {
		t.Fatal("nil or disabled cache reports a soft deadline")
	}
}
