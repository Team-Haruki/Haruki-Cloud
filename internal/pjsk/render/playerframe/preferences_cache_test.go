package playerframe

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"haruki-cloud/internal/observability/commandtrace"
	renderregion "haruki-cloud/internal/pjsk/region"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
)

// blockingFrameClient holds every lookup until release is closed.
type blockingFrameClient struct {
	calls    atomic.Int32
	started  chan struct{}
	release  chan struct{}
	deadline atomic.Value
	frame    *sekaiapi.SponsorFrame
}

func (c *blockingFrameClient) GetSponsorFrameContext(ctx context.Context, _, _ string) (*sekaiapi.SponsorFrame, error) {
	c.calls.Add(1)
	if deadline, ok := ctx.Deadline(); ok {
		c.deadline.Store(deadline)
	}
	c.started <- struct{}{}
	select {
	case <-c.release:
		return c.frame, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func frameOps(trace *commandtrace.Trace) map[string]int {
	counts := map[string]int{}
	for _, op := range trace.Snapshot().Operations {
		counts[op.Name] += op.Count
	}
	return counts
}

func TestPreferencesShareConcurrentLookupsAndTraceThem(t *testing.T) {
	client := &blockingFrameClient{started: make(chan struct{}, 8), release: make(chan struct{}), frame: validSponsorFrame()}
	p := NewToolboxPreferences(client)
	const waiters = 5
	var wg sync.WaitGroup
	traces := make([]*commandtrace.Trace, waiters)
	results := make([]bool, waiters)
	for i := range waiters {
		ctx, trace := commandtrace.WithTrace(t.Context())
		traces[i] = trace
		wg.Go(func() { results[i] = p.Lookup(ctx, renderregion.CN, "1234") != nil })
	}
	<-client.started
	// Let the other waiters join the flight before it completes.
	time.Sleep(50 * time.Millisecond)
	close(client.release)
	wg.Wait()
	if got := client.calls.Load(); got != 1 {
		t.Fatalf("Toolbox calls = %d, want one shared lookup", got)
	}
	shared := 0
	for i, trace := range traces {
		ops := frameOps(trace)
		if !results[i] || ops["toolbox.frame"] != 1 {
			t.Fatalf("waiter %d: frame=%t ops=%v", i, results[i], ops)
		}
		shared += ops["toolbox.frame_shared"]
	}
	if shared != waiters-1 && shared != waiters {
		t.Fatalf("shared waits = %d", shared)
	}
	deadline, _ := client.deadline.Load().(time.Time)
	if remaining := time.Until(deadline); deadline.IsZero() || remaining > preferenceLookupTimeout {
		t.Fatalf("lookup deadline %v, want within %v", deadline, preferenceLookupTimeout)
	}
	ctx, trace := commandtrace.WithTrace(t.Context())
	if p.Lookup(ctx, renderregion.CN, "1234") == nil || client.calls.Load() != 1 {
		t.Fatal("answer was not cached")
	}
	if ops := frameOps(trace); ops["toolbox.frame_cache_hit"] != 1 || ops["toolbox.frame"] != 0 {
		t.Fatalf("cached ops = %v", ops)
	}
}

func TestPreferencesCanceledWaiterDoesNotCancelSharedLookup(t *testing.T) {
	client := &blockingFrameClient{started: make(chan struct{}, 2), release: make(chan struct{}), frame: validSponsorFrame()}
	p := NewToolboxPreferences(client)
	canceledCtx, cancel := context.WithCancel(t.Context())
	done := make(chan bool)
	go func() { done <- p.Lookup(canceledCtx, renderregion.JP, "1") != nil }()
	<-client.started
	other := make(chan bool)
	go func() { other <- p.Lookup(t.Context(), renderregion.JP, "1") != nil }()
	cancel()
	if <-done {
		t.Fatal("a canceled waiter must not get a frame")
	}
	close(client.release)
	if !<-other {
		t.Fatal("the shared lookup must survive one waiter's cancellation")
	}
	if client.calls.Load() != 1 {
		t.Fatalf("calls = %d", client.calls.Load())
	}
}

func TestPreferencesCacheLifetimes(t *testing.T) {
	for _, tc := range []struct {
		name  string
		frame *sekaiapi.SponsorFrame
		err   error
		ttl   time.Duration
	}{
		{"frame", validSponsorFrame(), nil, time.Minute},
		{"no frame", nil, nil, 30 * time.Second},
		{"failure", nil, errors.New("connection refused"), preferenceErrorTTL},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := &frameClientStub{frame: tc.frame, err: tc.err}
			p := NewToolboxPreferences(stub)
			now := time.Unix(1_700_000_000, 0)
			p.now = func() time.Time { return now }
			p.Lookup(t.Context(), renderregion.TW, "9")
			now = now.Add(tc.ttl - time.Second)
			p.Lookup(t.Context(), renderregion.TW, "9")
			if stub.calls != 1 {
				t.Fatalf("calls within %v = %d, want 1", tc.ttl, stub.calls)
			}
			now = now.Add(2 * time.Second)
			p.Lookup(t.Context(), renderregion.TW, "9")
			if stub.calls != 2 {
				t.Fatalf("calls after %v = %d, want 2", tc.ttl, stub.calls)
			}
		})
	}
	p := NewToolboxPreferencesWithConfig(&frameClientStub{}, PreferencesConfig{CacheTTL: time.Hour, NotFoundTTL: 5 * time.Second})
	if p.ttl != time.Hour || p.notFoundTTL != 5*time.Second || p.errorTTL != 5*time.Second {
		t.Fatalf("configured lifetimes = %v %v %v; failures must never outlive not-found answers", p.ttl, p.notFoundTTL, p.errorTTL)
	}
}

func TestPreferencesCacheStaysBounded(t *testing.T) {
	p := NewToolboxPreferences(&frameClientStub{})
	for i := range preferenceCacheMaxEntries + 10 {
		p.Lookup(t.Context(), renderregion.JP, string(rune('a'+i%26))+time.Duration(i).String())
	}
	if len(p.cache) > preferenceCacheMaxEntries {
		t.Fatalf("cache size = %d", len(p.cache))
	}
}
