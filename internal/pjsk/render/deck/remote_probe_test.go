package deck

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"haruki-cloud/internal/core/upstream"
	"haruki-cloud/internal/observability/commandtrace"
)

// benchTarget marks the target as failed just now with its health probe due.
func benchTarget(state *remoteTargetState) {
	state.consecutiveFailures.Store(targetAssignmentSkipFailures)
	state.lastFailureAtNanos.Store(time.Now().UnixNano())
	state.lastHealthProbeAtNanos.Store(0)
}

func TestHealthyTargetAssignmentDoesNotWaitForBenchedTargetProbe(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var probes atomic.Int32
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if probes.Add(1) == 1 {
			close(started)
		}
		<-release
		w.WriteHeader(http.StatusOK)
	}))
	defer bad.Close()
	targets := []upstream.TargetConfig{{Name: "bad", BaseURL: bad.URL}, {Name: "good", BaseURL: "http://healthy.invalid"}}
	recommender := newTestRemoteDeckRecommenderWithTargets(targets, http.DefaultClient)
	badState := recommender.targetStates[remoteTargetKey(targets[0])]
	benchTarget(badState)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	ctx, trace := commandtrace.WithTrace(ctx)
	execution, err := recommender.acquireExecution(ctx)
	if err != nil {
		t.Fatal(err)
	}
	execution.Release()
	if execution.state.target.Name != "good" {
		t.Fatalf("leased %q, want the healthy target", execution.state.target.Name)
	}
	if _, ok := traceOperation(trace.Snapshot(), "deck.target_probe_background"); !ok {
		t.Fatal("background probe not traced")
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("background probe not started")
	}

	// A second command while the probe is in flight starts no other probe,
	// even with the probe interval elapsed.
	badState.lastHealthProbeAtNanos.Store(0)
	execution, err = recommender.acquireExecution(ctx)
	if err != nil {
		t.Fatal(err)
	}
	execution.Release()
	if execution.state.target.Name != "good" {
		t.Fatalf("leased %q, want the healthy target", execution.state.target.Name)
	}

	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for badState.consecutiveFailures.Load() != 0 || badState.probeInFlight.Load() {
		if time.Now().After(deadline) {
			t.Fatal("successful background probe did not readmit the target")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := probes.Load(); got != 1 {
		t.Fatalf("probes = %d, want 1", got)
	}
}

func TestBenchedTargetIsProbedInlineWhenNoHealthyTargetRemains(t *testing.T) {
	var probes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probes.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	targets := []upstream.TargetConfig{{Name: "a", BaseURL: server.URL}, {Name: "b", BaseURL: server.URL + "/b"}}
	recommender := newTestRemoteDeckRecommenderWithTargets(targets, http.DefaultClient)
	for _, state := range recommender.targetStates {
		benchTarget(state)
	}
	execution, err := recommender.acquireExecution(context.Background())
	if err != nil {
		t.Fatalf("acquireExecution() error = %v", err)
	}
	execution.Release()
	if execution.state.consecutiveFailures.Load() != 0 {
		t.Fatal("inline probe did not readmit the leased target")
	}
	if probes.Load() == 0 {
		t.Fatal("no inline probe ran")
	}
}

func TestBackgroundProbeSkippedAfterLifecycleEnds(t *testing.T) {
	targets := []upstream.TargetConfig{{Name: "bad", BaseURL: "http://bad.invalid"}, {Name: "good", BaseURL: "http://good.invalid"}}
	recommender := newTestRemoteDeckRecommenderWithTargets(targets, http.DefaultClient)
	lifecycle, cancel := context.WithCancel(context.Background())
	cancel()
	recommender.lifecycle = lifecycle
	badState := recommender.targetStates[remoteTargetKey(targets[0])]
	benchTarget(badState)
	if recommender.targetAcceptsAssignment(context.Background(), targets[0], nil) {
		t.Fatal("benched target admitted")
	}
	if badState.probeInFlight.Load() {
		t.Fatal("probe started after the lifecycle ended")
	}
}
