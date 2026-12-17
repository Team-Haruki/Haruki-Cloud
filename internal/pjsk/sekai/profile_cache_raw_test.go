package sekai

import (
	"context"
	"net/http"
	"testing"
	"time"

	"haruki-cloud/internal/core/upstreamerr"
	"haruki-cloud/internal/observability/commandtrace"
)

// A miss caches the upstream body as received (unknown fields and key order
// included), not a re-encoding of the decoded response.
func TestProfileCacheStoresUpstreamBodyVerbatim(t *testing.T) {
	body := `{"zeta":1,"user":{"name":"raw","unmodelled":[1,2]},"userCards":[{"cardId":7,"level":60}]}`
	client, hits := newProfileCacheTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	})
	cache := NewProfileCache(ProfileCacheConfig{TTL: time.Minute})

	ctx, trace := commandtrace.WithNewTrace(context.Background())
	resp, err := cache.GetUserProfile(ctx, client, "jp", "1001")
	if err != nil || resp.User.Name != "raw" || len(resp.UserCards) != 1 || resp.UserCards[0].Level != 60 {
		t.Fatalf("first lookup = %#v, %v", resp, err)
	}
	if got := operationCount(trace, "sekai.profile_encode"); got != 0 {
		t.Fatalf("sekai.profile_encode recorded %d times, want none", got)
	}
	if operationCount(trace, "sekai.decode") == 0 || operationCount(trace, "sekai.profile_decode") == 0 {
		t.Fatalf("validation or caller decode missing: %+v", trace.Snapshot().Operations)
	}
	raw, ok, cachedErr := cache.loadRaw("jp:1001", time.Now())
	if !ok || cachedErr != nil || string(raw) != body {
		t.Fatalf("cached bytes = %q (ok %v, err %v), want the upstream body", raw, ok, cachedErr)
	}

	again, err := cache.GetUserProfile(context.Background(), client, "jp", "1001")
	if err != nil || again.User.Name != "raw" || again == resp {
		t.Fatalf("cached lookup = %#v, %v", again, err)
	}
	if hits.Load() != 1 {
		t.Fatalf("upstream calls = %d, want 1", hits.Load())
	}
}

// A body that does not decode as a profile is a bad response: returned to
// the caller and neither cached nor negatively cached.
func TestProfileCacheRejectsUndecodableUpstreamBody(t *testing.T) {
	client, hits := newProfileCacheTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"user":"not an object"}`))
	})
	cache := NewProfileCache(ProfileCacheConfig{TTL: time.Minute})
	for range 2 {
		_, err := cache.GetUserProfile(context.Background(), client, "jp", "1002")
		class, ok := upstreamerr.Classify(err)
		if err == nil || !ok || class.Kind != upstreamerr.KindBadResponse {
			t.Fatalf("lookup error = %v, want a bad-response error", err)
		}
	}
	if _, ok, _ := cache.loadRaw("jp:1002", time.Now()); ok {
		t.Fatal("undecodable body was cached")
	}
	if hits.Load() != 2 {
		t.Fatalf("upstream calls = %d, want 2 (no caching of a bad body)", hits.Load())
	}
}
