package deck

import (
	"context"
	"errors"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"haruki-cloud/internal/core/upstream"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/utils/logger"
)

// refusedDeckURL is a loopback address nothing listens on.
func refusedDeckURL(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	_ = listener.Close()
	return "http://" + addr
}

// countingTransport counts round trips, connection failures included.
type countingTransport struct {
	calls atomic.Int32
	next  http.RoundTripper
}

func (c *countingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	c.calls.Add(1)
	return c.next.RoundTrip(req)
}

func statusDeckServer(t *testing.T, status int) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		http.Error(w, "failed", status)
	}))
	t.Cleanup(server.Close)
	return server, &calls
}

func newRetryTestRecommender(t *testing.T, baseURL string, client *http.Client) (*RemoteDeckRecommender, *remoteExecution) {
	t.Helper()
	r := newStandaloneTestRemoteDeckRecommender(baseURL, client)
	r.maxRetries = 3
	r.retryWaitTime = time.Millisecond
	r.logger = logger.NewLogger("DeckRetryTest", "ERROR", nil)
	exec := testRemoteExecution(t, r)
	t.Cleanup(exec.Release)
	return r, exec
}

// 503 and other 5xx answers are not retried; a 502/504 gateway answer is
// retried once however many retries are configured.
func TestDeckPostRetriesOnlyGatewayAnswersOnce(t *testing.T) {
	cases := []struct {
		status    int
		wantCalls int32
	}{
		{http.StatusServiceUnavailable, 1},
		{http.StatusInternalServerError, 1},
		{http.StatusBadGateway, 2},
		{http.StatusGatewayTimeout, 2},
		{http.StatusBadRequest, 1},
	}
	for _, tc := range cases {
		server, calls := statusDeckServer(t, tc.status)
		r, exec := newRetryTestRecommender(t, server.URL, server.Client())
		err := r.postJSON(context.Background(), exec, "/recommend", map[string]any{}, nil)
		var remoteErr *RemoteError
		if !errors.As(err, &remoteErr) || remoteErr.StatusCode != tc.status {
			t.Fatalf("status %d: err = %T %v", tc.status, err, err)
		}
		if calls.Load() != tc.wantCalls {
			t.Fatalf("status %d: calls = %d, want %d", tc.status, calls.Load(), tc.wantCalls)
		}
	}
}

// A client timeout after the connection was made is not retried: the
// target may still be computing the first request.
func TestDeckPostDoesNotRetryClientTimeout(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	defer close(release)
	client := server.Client()
	client.Timeout = 50 * time.Millisecond
	r, exec := newRetryTestRecommender(t, server.URL, client)
	if err := r.postJSON(context.Background(), exec, "/recommend", map[string]any{}, nil); err == nil {
		t.Fatal("expected a client timeout")
	}
	if calls.Load() != 1 {
		t.Fatalf("a client timeout was retried: %d calls", calls.Load())
	}
}

// A refused connection never reached the target: with no other target it
// is retried there up to max_retries, and every attempt counts against the
// target's circuit breaker.
func TestDeckPostRetriesConnectionFailuresAndCountsEachAttempt(t *testing.T) {
	transport := &countingTransport{next: http.DefaultTransport}
	r, exec := newRetryTestRecommender(t, refusedDeckURL(t), &http.Client{Transport: transport})
	err := r.postJSON(context.Background(), exec, "/recommend", map[string]any{}, nil)
	if !isDeckTargetUnreachable(err) {
		t.Fatalf("err = %T %v, want an unreachable-target error", err, err)
	}
	if got := transport.calls.Load(); got != 4 {
		t.Fatalf("attempts = %d, want 1 + max_retries(3)", got)
	}
	if got := exec.state.consecutiveFailures.Load(); got != 4 {
		t.Fatalf("breaker failures = %d, want one per attempt (4)", got)
	}
	// The command does not count the already counted attempt again.
	r.recordCommandFailure(exec.state, err)
	if got := exec.state.consecutiveFailures.Load(); got != 4 {
		t.Fatalf("command failure was double counted: %d", got)
	}
	r.recordCommandFailure(exec.state, errors.New("logical"))
	if got := exec.state.consecutiveFailures.Load(); got != 5 {
		t.Fatalf("uncounted command failure was not recorded: %d", got)
	}
}

// With failover set a connection failure is returned at once, so the
// command can move to another target.
func TestDeckPostWithFailoverSkipsSameTargetRetries(t *testing.T) {
	transport := &countingTransport{next: http.DefaultTransport}
	r, exec := newRetryTestRecommender(t, refusedDeckURL(t), &http.Client{Transport: transport})
	exec.failover = true
	if err := r.postJSON(context.Background(), exec, "/recommend", map[string]any{}, nil); !isDeckTargetUnreachable(err) {
		t.Fatalf("err = %T %v", err, err)
	}
	if got := transport.calls.Load(); got != 1 {
		t.Fatalf("attempts = %d, want 1", got)
	}
}

// A retry whose backoff would outlast the caller's deadline is not started;
// the caller gets the upstream answer, not a context error.
func TestDeckPostSkipsRetryPastDeadline(t *testing.T) {
	server, calls := statusDeckServer(t, http.StatusBadGateway)
	r, exec := newRetryTestRecommender(t, server.URL, server.Client())
	r.retryWaitTime = 5 * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	started := time.Now()
	err := r.postJSON(ctx, exec, "/recommend", map[string]any{}, nil)
	var remoteErr *RemoteError
	if !errors.As(err, &remoteErr) || remoteErr.StatusCode != http.StatusBadGateway {
		t.Fatalf("err = %T %v, want the 502 answer", err, err)
	}
	if calls.Load() != 1 || time.Since(started) > 250*time.Millisecond {
		t.Fatalf("calls=%d elapsed=%s", calls.Load(), time.Since(started))
	}
}

func TestDeckRetryBackoffBoundsAndJitter(t *testing.T) {
	base := 100 * time.Millisecond
	wantCeilings := []time.Duration{100, 200, 400, 800, 800, 800}
	for i, want := range wantCeilings {
		n := i + 1
		ceiling := deckRetryCeiling(base, n)
		if ceiling != want*time.Millisecond {
			t.Fatalf("ceiling(%d) = %s, want %s", n, ceiling, want*time.Millisecond)
		}
		low := deckRetryBackoff(base, n, func(int64) int64 { return 0 })
		high := deckRetryBackoff(base, n, func(k int64) int64 { return k - 1 })
		if low != ceiling-ceiling/2 || high != ceiling {
			t.Fatalf("retry %d: low=%s high=%s ceiling=%s", n, low, high, ceiling)
		}
		seen := map[time.Duration]bool{}
		for range 200 {
			wait := deckRetryBackoff(base, n, rand.Int64N)
			if wait < ceiling/2 || wait > ceiling {
				t.Fatalf("retry %d: wait %s outside [%s, %s]", n, wait, ceiling/2, ceiling)
			}
			seen[wait] = true
		}
		if len(seen) < 2 {
			t.Fatalf("retry %d: no jitter across 200 draws", n)
		}
	}
	if deckRetryBackoff(0, 1, rand.Int64N) != 0 || deckRetryCeiling(-time.Second, 2) != 0 {
		t.Fatal("a zero retry_wait_time waits nothing")
	}
}

// A command whose target refuses connections moves to another target and
// succeeds there; the dead target is charged one failure per attempt and is
// not retried within the command.
func TestDeckRecommendFailsOverToAnotherTarget(t *testing.T) {
	var liveCalls atomic.Int32
	live := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		liveCalls.Add(1)
		switch req.URL.Path {
		case "/cache_userdata":
			_, _ = w.Write([]byte(`{"userdata_hash":"hash"}`))
		case "/recommend":
			_, _ = w.Write([]byte(`[]`))
		default:
			http.NotFound(w, req)
		}
	}))
	defer live.Close()
	dead := upstream.TargetConfig{Name: "dead", BaseURL: refusedDeckURL(t)}
	alive := upstream.TargetConfig{Name: "alive", BaseURL: live.URL}
	transport := &countingTransport{next: http.DefaultTransport}
	request := testRemoteRecommendRequest()

	// Run until the pool picks the dead target first at least once.
	for round := 0; round < 4; round++ {
		remote := newTestRemoteDeckRecommenderWithTargets([]upstream.TargetConfig{dead, alive}, &http.Client{Transport: transport})
		remote.maxRetries = 3
		remote.retryWaitTime = time.Millisecond
		remote.logger = logger.NewLogger("DeckRetryTest", "ERROR", nil)
		for _, state := range remote.targetStates {
			state.musicMetaHash = hashPayload(request.MusicMeta)
		}
		transport.calls.Store(0)
		liveCalls.Store(0)
		ctx, trace := commandtrace.WithTrace(context.Background())
		if _, err := remote.RecommendBatchContext(ctx, request); err != nil {
			t.Fatalf("RecommendBatchContext: %v", err)
		}
		deadState := remote.targetStates[remoteTargetKey(dead)]
		if deadState.consecutiveFailures.Load() == 0 {
			continue
		}
		if got := deadState.consecutiveFailures.Load(); got != 1 {
			t.Fatalf("dead target failures = %d, want 1 (no same-target retry while another target is left)", got)
		}
		if failover, ok := traceOperation(trace.Snapshot(), "deck.failover"); !ok || failover.Count != 1 {
			t.Fatalf("deck.failover = %+v found=%v", failover, ok)
		}
		if got := transport.calls.Load() - liveCalls.Load(); got != 1 {
			t.Fatalf("attempts on the dead target = %d, want 1", got)
		}
		return
	}
	t.Fatal("the dead target was never picked first")
}

// With every target unreachable the command fails with the connection
// error after trying each target once.
func TestDeckRecommendFailoverExhaustsTargets(t *testing.T) {
	first := upstream.TargetConfig{Name: "a", BaseURL: refusedDeckURL(t)}
	second := upstream.TargetConfig{Name: "b", BaseURL: refusedDeckURL(t)}
	transport := &countingTransport{next: http.DefaultTransport}
	remote := newTestRemoteDeckRecommenderWithTargets([]upstream.TargetConfig{first, second}, &http.Client{Transport: transport})
	remote.maxRetries = 2
	remote.retryWaitTime = time.Millisecond
	remote.logger = logger.NewLogger("DeckRetryTest", "ERROR", nil)
	request := testRemoteRecommendRequest()
	for _, state := range remote.targetStates {
		state.musicMetaHash = hashPayload(request.MusicMeta)
	}
	_, err := remote.RecommendBatchContext(context.Background(), request)
	if !isDeckTargetUnreachable(err) {
		t.Fatalf("err = %T %v, want the connection failure", err, err)
	}
	// First target: one attempt (failover). Last target: full retries.
	if got := transport.calls.Load(); got != 1+3 {
		t.Fatalf("attempts = %d, want 4", got)
	}
}

func TestRemoteEngineProviderMaxRetriesConfig(t *testing.T) {
	cases := map[int]int{0: defaultMaxRetries, 1: 1, -1: 0}
	for configured, want := range cases {
		provider := newRemoteEngineProvider(RecommendConfig{
			ServiceBaseURL: "http://example.com",
			MasterdataDir:  "/masterdata",
			MaxRetries:     configured,
		})
		recommender, err := provider.Get("jp")
		if err != nil {
			t.Fatalf("provider.Get() error = %v", err)
		}
		if got := recommender.(*RemoteDeckRecommender).maxRetries; got != want {
			t.Fatalf("max_retries %d -> %d, want %d", configured, got, want)
		}
	}
}

func newFailoverTestRecommender(t *testing.T, targets []upstream.TargetConfig, transport http.RoundTripper, request RecommendRequest) *RemoteDeckRecommender {
	t.Helper()
	remote := newTestRemoteDeckRecommenderWithTargets(targets, &http.Client{Transport: transport})
	remote.maxRetries = 3
	remote.retryWaitTime = time.Millisecond
	remote.logger = logger.NewLogger("DeckRetryTest", "ERROR", nil)
	for _, state := range remote.targetStates {
		state.musicMetaHash = hashPayload(request.MusicMeta)
	}
	return remote
}

// A target that refuses connections keeps its full same-target retries when
// the only other target is skipped for a recent failure: the command could
// not fail over there anyway.
func TestDeckRecommendKeepsRetriesWhenNoOtherTargetAccepts(t *testing.T) {
	refusing := upstream.TargetConfig{Name: "a", BaseURL: refusedDeckURL(t)}
	skipped := upstream.TargetConfig{Name: "b", BaseURL: refusedDeckURL(t)}
	transport := &countingTransport{next: http.DefaultTransport}
	request := testRemoteRecommendRequest()
	remote := newFailoverTestRecommender(t, []upstream.TargetConfig{refusing, skipped}, transport, request)
	now := time.Now().UnixNano()
	skippedState := remote.targetStates[remoteTargetKey(skipped)]
	skippedState.consecutiveFailures.Store(1)
	skippedState.lastFailureAtNanos.Store(now)
	skippedState.lastHealthProbeAtNanos.Store(now)

	ctx, trace := commandtrace.WithTrace(context.Background())
	_, err := remote.RecommendBatchContext(ctx, request)
	if !isDeckTargetUnreachable(err) {
		t.Fatalf("err = %T %v, want the connection failure", err, err)
	}
	if got := transport.calls.Load(); got != 1+3 {
		t.Fatalf("attempts = %d, want 1 + max_retries(3)", got)
	}
	if _, ok := traceOperation(trace.Snapshot(), "deck.failover"); ok {
		t.Fatal("no failover is possible, none must be recorded")
	}
}

// hookTransport runs before for every request, then forwards it.
type hookTransport struct {
	calls  atomic.Int32
	before func(*http.Request)
	next   http.RoundTripper
}

func (h *hookTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	h.calls.Add(1)
	h.before(req)
	return h.next.RoundTrip(req)
}

// When the failover finds no other target after all (here the other one
// failed in the meantime), the command repeats on the first target with
// its full retries instead of failing with the single skipped-retry error.
func TestDeckRecommendRerunsWithFullRetriesWhenFailoverFindsNoTarget(t *testing.T) {
	first := upstream.TargetConfig{Name: "a", BaseURL: refusedDeckURL(t)}
	second := upstream.TargetConfig{Name: "b", BaseURL: refusedDeckURL(t)}
	request := testRemoteRecommendRequest()
	var remote *RemoteDeckRecommender
	var firstState, secondState *remoteTargetState
	transport := &hookTransport{next: http.DefaultTransport}
	transport.before = func(req *http.Request) {
		// Whichever target is tried first, the other one fails meanwhile.
		other := secondState
		if "http://"+req.URL.Host == second.BaseURL {
			other = firstState
		}
		if other.consecutiveFailures.Load() == 0 {
			now := time.Now().UnixNano()
			other.consecutiveFailures.Store(1)
			other.lastFailureAtNanos.Store(now)
			other.lastHealthProbeAtNanos.Store(now)
		}
	}
	remote = newFailoverTestRecommender(t, []upstream.TargetConfig{first, second}, transport, request)
	firstState = remote.targetStates[remoteTargetKey(first)]
	secondState = remote.targetStates[remoteTargetKey(second)]

	ctx, trace := commandtrace.WithTrace(context.Background())
	_, err := remote.RecommendBatchContext(ctx, request)
	if !isDeckTargetUnreachable(err) {
		t.Fatalf("err = %T %v, want the connection failure", err, err)
	}
	// One attempt with failover, then 1 + max_retries on the same target.
	if got := transport.calls.Load(); got != 1+1+3 {
		t.Fatalf("attempts = %d, want 5", got)
	}
	if failover, ok := traceOperation(trace.Snapshot(), "deck.failover"); !ok || failover.Count != 1 {
		t.Fatalf("deck.failover = %+v found=%v", failover, ok)
	}
}

// A command that cannot fail over but joins a ready flight led by one that
// could gets that leader's error without same-target retries; it then runs
// the work itself with its full retries.
func TestDeckRecommendFollowerOfFailoverFlightGetsFullRetries(t *testing.T) {
	transport := &countingTransport{next: http.DefaultTransport}
	request := testRemoteRecommendRequest()
	target := upstream.TargetConfig{Name: "a", BaseURL: refusedDeckURL(t)}
	remote := newFailoverTestRecommender(t, []upstream.TargetConfig{target}, transport, request)
	state := remote.targetStates[remoteTargetKey(target)]
	state.musicMetaHash = ""

	release := make(chan struct{})
	leaderDone := state.readyGroup.DoChan("ready", func() (any, error) {
		<-release
		return remoteReadyFlightResult{
			err:    &deckAttemptError{err: errors.New("connection refused"), counted: true, unreachable: true, retriesSkipped: true},
			leader: new(remoteReadyFlightToken),
		}, nil
	})
	go func() {
		time.Sleep(100 * time.Millisecond)
		close(release)
	}()

	ctx, trace := commandtrace.WithTrace(context.Background())
	_, err := remote.RecommendBatchContext(ctx, request)
	<-leaderDone
	if !isDeckTargetUnreachable(err) {
		t.Fatalf("err = %T %v, want the connection failure", err, err)
	}
	if _, ok := traceOperation(trace.Snapshot(), "deck.ready_shared"); !ok {
		t.Fatal("the command did not join the leader's ready flight")
	}
	if got := transport.calls.Load(); got < 1+3 {
		t.Fatalf("attempts = %d, want the follower's own 1 + max_retries(3)", got)
	}
	if deckRetriesSkipped(err) {
		t.Fatal("the final error must come from a run with full retries")
	}
}
