package mysekai

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

func TestFixtureFriendcodeSourceDefaults(t *testing.T) {
	source := newFixtureFriendcodeSource(FixtureFriendcodeConfig{})
	if source.url != DefaultFixtureFriendcodeURL || source.label != DefaultFixtureFriendcodeLabel ||
		source.ttl != DefaultFixtureFriendcodeTTL || source.failureTTL != DefaultFixtureFriendcodeFailureTTL ||
		source.client.Timeout != DefaultFixtureFriendcodeTimeout || source.client.Transport == nil {
		t.Fatalf("defaults = %+v", source)
	}
	var nilSource *fixtureFriendcodeSource
	if codes := nilSource.load(context.Background(), 1); codes != nil {
		t.Fatalf("nil source returned %v", codes)
	}
	if _, ok := nilSource.localIndexFor("x"); ok {
		t.Fatal("nil source has a local index entry")
	}
}

func TestFixtureFriendcodeSourceDisabledSkipsRemote(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer server.Close()
	source := newFixtureFriendcodeSource(FixtureFriendcodeConfig{Disabled: true, URL: server.URL})
	if codes := source.load(context.Background(), 1); codes != nil || hits.Load() != 0 {
		t.Fatalf("disabled source = %v after %d requests", codes, hits.Load())
	}
}

func TestFixtureFriendcodeSourceNegativelyCachesFailures(t *testing.T) {
	var hits atomic.Int32
	var healthy atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		if !healthy.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(`{"fixtures":[{"id":7,"friendCodes":["X1"]}]}`))
	}))
	defer server.Close()

	source := newFixtureFriendcodeSource(FixtureFriendcodeConfig{
		URL: server.URL, TTL: time.Hour, FailureTTL: time.Hour, Transport: server.Client().Transport,
	})
	for range 3 {
		if codes := source.load(context.Background(), 7); codes != nil {
			t.Fatalf("failed source returned %v", codes)
		}
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("upstream requests during the failure window = %d, want 1", got)
	}

	// Once the failure window passes, the next lookup refetches and the
	// success is cached for TTL.
	healthy.Store(true)
	source.mu.Lock()
	source.failedUntil = time.Now().Add(-time.Second)
	source.mu.Unlock()
	for range 2 {
		if codes := source.load(context.Background(), 7); !reflect.DeepEqual(codes, []string{"X1"}) {
			t.Fatalf("recovered source returned %v", codes)
		}
	}
	if got := hits.Load(); got != 2 {
		t.Fatalf("upstream requests after recovery = %d, want 2", got)
	}
}

func TestFixtureFriendcodeSourceTimeoutBoundsFetch(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	defer close(release)

	source := newFixtureFriendcodeSource(FixtureFriendcodeConfig{
		URL: server.URL, Timeout: 50 * time.Millisecond, Transport: server.Client().Transport,
	})
	started := time.Now()
	if codes := source.load(context.Background(), 1); codes != nil {
		t.Fatalf("timed out source returned %v", codes)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("fetch took %v, want it bounded by the source timeout", elapsed)
	}
	source.mu.Lock()
	failed := source.failedUntil.After(time.Now())
	source.mu.Unlock()
	if !failed {
		t.Fatal("timeout was not negatively cached")
	}
}

func TestFixtureFriendcodeSourceServesStaleIndexDuringFailure(t *testing.T) {
	var healthy atomic.Bool
	healthy.Store(true)
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		if !healthy.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"fixtures":[{"id":7,"friendCodes":["S1"]}]}`))
	}))
	defer server.Close()

	source := newFixtureFriendcodeSource(FixtureFriendcodeConfig{
		URL: server.URL, TTL: time.Hour, FailureTTL: time.Hour, Transport: server.Client().Transport,
	})
	if codes := source.load(context.Background(), 7); !reflect.DeepEqual(codes, []string{"S1"}) {
		t.Fatalf("initial codes = %v", codes)
	}
	healthy.Store(false)
	source.mu.Lock()
	source.fetchedAt = time.Now().Add(-2 * time.Hour) // expire the good index
	source.mu.Unlock()
	for range 2 {
		if codes := source.load(context.Background(), 7); !reflect.DeepEqual(codes, []string{"S1"}) {
			t.Fatalf("stale codes during failure = %v", codes)
		}
	}
	if got := hits.Load(); got != 2 {
		t.Fatalf("upstream requests = %d, want 2 (one success, one failure)", got)
	}
}
