package deck

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/utils/logger"
)

func TestRemoteUserdataReusesUploadAndRecoversEviction(t *testing.T) {
	var uploads, recommends atomic.Int32
	var available atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = io.Copy(io.Discard, req.Body)
		defer req.Body.Close()
		switch req.URL.Path {
		case "/cache_userdata":
			uploads.Add(1)
			available.Store(true)
			_, _ = w.Write([]byte(`{"userdata_hash":"same-hash"}`))
		case "/recommend":
			recommends.Add(1)
			if !available.Load() {
				http.Error(w, "userdata_hash user data not found", http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(`[]`))
		}
	}))
	defer server.Close()
	remote := newStandaloneTestRemoteDeckRecommender(server.URL, server.Client())
	remote.logger = logger.NewLogger("UserdataCacheTest", "ERROR", nil)
	exec := &remoteExecution{state: testRemoteTargetState(t, remote)}
	req := testRemoteRecommendRequest()
	for range 20 {
		if _, err := remote.doRecommendBatch(t.Context(), exec, req); err != nil {
			t.Fatal(err)
		}
	}
	if uploads.Load() != 1 || recommends.Load() != 20 {
		t.Fatalf("uploads=%d recommends=%d", uploads.Load(), recommends.Load())
	}
	traceCtx, trace := commandtrace.WithTrace(t.Context())
	if _, err := remote.doRecommendBatch(traceCtx, exec, req); err != nil {
		t.Fatal(err)
	}
	compress, ok := traceOperation(trace.Snapshot(), "deck.compress")
	if !ok || compress.Count != 1 {
		t.Fatalf("warm path should only compress recommendation options: %+v", compress)
	}
	available.Store(false)
	if _, err := remote.doRecommendBatch(t.Context(), exec, req); err != nil {
		t.Fatal(err)
	}
	if uploads.Load() != 2 || recommends.Load() != 23 {
		t.Fatalf("recovery uploads=%d recommends=%d", uploads.Load(), recommends.Load())
	}
	req.UserData = []byte(`{"user":"different-preset"}`)
	if _, err := remote.doRecommendBatch(t.Context(), exec, req); err != nil {
		t.Fatal(err)
	}
	if uploads.Load() != 3 {
		t.Fatal("changed payload reused upload")
	}
	// Even the same digest on another target state needs its own remote handle.
	other := newStandaloneTestRemoteDeckRecommender(server.URL, server.Client())
	other.logger = remote.logger
	if _, err := other.doRecommendBatch(t.Context(), &remoteExecution{state: testRemoteTargetState(t, other)}, req); err != nil {
		t.Fatal(err)
	}
	if uploads.Load() != 4 {
		t.Fatal("target switch reused another target's handle")
	}
}

type userdataWaitContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (c *userdataWaitContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}
func waitUserdataSignal(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal("userdata operation did not progress")
	}
}

func TestRemoteUserdataConcurrentUpload(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	var uploads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = io.Copy(io.Discard, req.Body)
		defer req.Body.Close()
		if uploads.Add(1) == 1 {
			close(started)
		}
		select {
		case <-release:
		case <-req.Context().Done():
			return
		}
		_, _ = w.Write([]byte(`{"userdata_hash":"shared"}`))
	}))
	defer server.Close()
	defer unblock()
	remote := newStandaloneTestRemoteDeckRecommender(server.URL, server.Client())
	remote.logger = logger.NewLogger("UserdataConcurrentTest", "ERROR", nil)
	state := testRemoteTargetState(t, remote)
	data := []byte(`{"user":"same"}`)
	key := remoteUserdataDigest(t.Context(), data)
	done := make(chan error, 16)
	for range 16 {
		ctx := &userdataWaitContext{Context: t.Context(), waiting: make(chan struct{})}
		go func() {
			entry, err := remote.cachedUserdata(ctx, &remoteExecution{state: state}, key, data, false)
			if err == nil && entry.hash != "shared" {
				err = errors.New("incorrect shared handle")
			}
			done <- err
		}()
		waitUserdataSignal(t, ctx.waiting)
	}
	waitUserdataSignal(t, started)
	unblock()
	for range 16 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if uploads.Load() != 1 {
		t.Fatalf("uploads=%d", uploads.Load())
	}
}

func TestRemoteUserdataCanceledLeaderRetriesForSurvivor(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	var uploads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = io.Copy(io.Discard, req.Body)
		defer req.Body.Close()
		if uploads.Add(1) == 1 {
			close(started)
			select {
			case <-req.Context().Done():
				return
			case <-release:
			}
		}
		_, _ = w.Write([]byte(`{"userdata_hash":"recovered"}`))
	}))
	defer server.Close()
	defer unblock()
	remote := newStandaloneTestRemoteDeckRecommender(server.URL, server.Client())
	remote.logger = logger.NewLogger("UserdataCancelTest", "ERROR", nil)
	state := testRemoteTargetState(t, remote)
	data := []byte(`{"user":"same"}`)
	key := remoteUserdataDigest(t.Context(), data)
	leader, cancel := context.WithCancel(t.Context())
	defer cancel()
	leaderDone := make(chan error, 1)
	go func() {
		_, err := remote.cachedUserdata(leader, &remoteExecution{state: state}, key, data, false)
		leaderDone <- err
	}()
	waitUserdataSignal(t, started)
	waiter := &userdataWaitContext{Context: t.Context(), waiting: make(chan struct{})}
	waiterDone := make(chan error, 1)
	go func() {
		_, err := remote.cachedUserdata(waiter, &remoteExecution{state: state}, key, data, false)
		waiterDone <- err
	}()
	waitUserdataSignal(t, waiter.waiting)
	cancel()
	select {
	case err := <-leaderDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("canceled upload did not stop")
	}
	select {
	case err := <-waiterDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("survivor did not retry")
	}
	if uploads.Load() != 2 {
		t.Fatalf("uploads=%d", uploads.Load())
	}
}

func TestRemoteUserdataCacheBoundsAndStaleInvalidation(t *testing.T) {
	var cache remoteUserdataCache
	key := remoteUserdataDigest(t.Context(), []byte("same"))
	old := cache.put(key, "same-hash")
	current := cache.put(key, "same-hash")
	cache.invalidate(key, old)
	if got, _ := cache.get(key); got != current {
		t.Fatal("old failure invalidated newer upload")
	}
	for i := 0; i < remoteUserdataCacheEntries+1; i++ {
		key := remoteUserdataDigest(t.Context(), []byte(fmt.Sprint(i)))
		cache.put(key, "handle")
	}
	if len(cache.items) != remoteUserdataCacheEntries {
		t.Fatal("entry bound exceeded")
	}
	if got, _ := cache.get(remoteUserdataDigest(t.Context(), []byte("0"))); got != nil {
		t.Fatal("oldest entry not evicted")
	}
}

func TestRemoteUserdataUploadFailureIsNotCached(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = io.Copy(io.Discard, req.Body)
		defer req.Body.Close()
		if calls.Add(1) == 1 {
			http.Error(w, "upload failed", http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"userdata_hash":"retry"}`))
	}))
	defer server.Close()
	remote := newStandaloneTestRemoteDeckRecommender(server.URL, server.Client())
	remote.logger = logger.NewLogger("UserdataFailureTest", "ERROR", nil)
	state := testRemoteTargetState(t, remote)
	data := []byte("payload")
	key := remoteUserdataDigest(t.Context(), data)
	if _, err := remote.cachedUserdata(t.Context(), &remoteExecution{state: state}, key, data, false); err == nil {
		t.Fatal("expected upload error")
	}
	entry, err := remote.cachedUserdata(t.Context(), &remoteExecution{state: state}, key, data, false)
	if err != nil || entry.hash != "retry" || calls.Load() != 2 {
		t.Fatalf("retry=%v calls=%d", err, calls.Load())
	}
}

// The memo TTL is idle-based: every use moves the expiry, like deck-service's
// own idle TTL.
func TestRemoteUserdataCacheRefreshesOnUse(t *testing.T) {
	now := time.Now()
	cache := remoteUserdataCache{now: func() time.Time { return now }}
	key := remoteUserdataDigest(t.Context(), []byte("idle"))
	stored := cache.put(key, "idle-hash")
	for range 3 {
		now = now.Add(remoteUserdataCacheTTL - time.Minute)
		if got, expired := cache.get(key); got != stored || expired {
			t.Fatalf("entry used within the idle TTL: got=%v expired=%v", got != nil, expired)
		}
	}
	now = now.Add(remoteUserdataCacheTTL)
	if got, expired := cache.get(key); got != stored || !expired {
		t.Fatalf("idle entry: got=%v expired=%v, want the entry marked expired", got != nil, expired)
	}
	// The expired lookup counted as a use.
	if _, expired := cache.get(key); expired {
		t.Fatal("entry still expired right after a use")
	}
}

type userdataTestService struct {
	uploads, recommends atomic.Int32
	// holds reports whether the service still has the uploaded hash.
	holds atomic.Bool
}

func (s *userdataTestService) handler(w http.ResponseWriter, req *http.Request) {
	_, _ = io.Copy(io.Discard, req.Body)
	defer req.Body.Close()
	switch req.URL.Path {
	case "/cache_userdata":
		s.uploads.Add(1)
		s.holds.Store(true)
		_, _ = w.Write([]byte(`{"userdata_hash":"idle-hash"}`))
	case "/recommend":
		s.recommends.Add(1)
		if !s.holds.Load() {
			http.Error(w, "User data not found for userdata_hash", http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}
}

// An entry past the idle TTL keeps its hash: it is tried first, and only a
// "User data not found" reply costs a re-upload (one, counted as a remote
// miss, not as a new miss).
func TestRemoteUserdataExpiredHashIsTriedBeforeUploading(t *testing.T) {
	service := &userdataTestService{}
	server := httptest.NewServer(http.HandlerFunc(service.handler))
	defer server.Close()
	remote := newStandaloneTestRemoteDeckRecommender(server.URL, server.Client())
	remote.logger = logger.NewLogger("UserdataExpiryTest", "ERROR", nil)
	state := testRemoteTargetState(t, remote)
	now := time.Now()
	state.userdata.now = func() time.Time { return now }
	exec := &remoteExecution{state: state}
	req := testRemoteRecommendRequest()

	run := func() commandtrace.Snapshot {
		t.Helper()
		ctx, trace := commandtrace.WithTrace(t.Context())
		if _, err := remote.doRecommendBatch(ctx, exec, req); err != nil {
			t.Fatal(err)
		}
		return trace.Snapshot()
	}
	count := func(snap commandtrace.Snapshot, name string) int {
		stats, _ := traceOperation(snap, name)
		return stats.Count
	}

	first := run()
	if count(first, "deck.userdata_miss_new") != 1 || count(first, "deck.userdata_cache_hit") != 0 || service.uploads.Load() != 1 {
		t.Fatalf("first use: ops=%+v uploads=%d", first.Operations, service.uploads.Load())
	}
	if hit := run(); count(hit, "deck.userdata_cache_hit") != 1 || count(hit, "deck.userdata_miss_new") != 0 {
		t.Fatalf("warm use: ops=%+v", hit.Operations)
	}

	// Idle past the TTL, but the service still holds the hash (another Cloud
	// process kept it alive): no upload.
	now = now.Add(remoteUserdataCacheTTL)
	kept := run()
	if count(kept, "deck.userdata_miss_expired") != 1 || count(kept, "deck.userdata_remote_miss") != 0 || service.uploads.Load() != 1 {
		t.Fatalf("expired but held: ops=%+v uploads=%d", kept.Operations, service.uploads.Load())
	}

	// Idle past the TTL and gone from the service: one failed recommend, one
	// re-upload, then the recommendation.
	now = now.Add(remoteUserdataCacheTTL)
	service.holds.Store(false)
	before := service.recommends.Load()
	lost := run()
	if count(lost, "deck.userdata_miss_expired") != 1 || count(lost, "deck.userdata_remote_miss") != 1 ||
		count(lost, "deck.userdata_miss_new") != 0 || service.uploads.Load() != 2 || service.recommends.Load()-before != 2 {
		t.Fatalf("expired and lost: ops=%+v uploads=%d recommends=%d", lost.Operations, service.uploads.Load(), service.recommends.Load()-before)
	}
	if hit := run(); count(hit, "deck.userdata_cache_hit") != 1 || service.uploads.Load() != 2 {
		t.Fatalf("after re-upload: ops=%+v uploads=%d", hit.Operations, service.uploads.Load())
	}
}
