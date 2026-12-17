package snapshot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/utils/logger"
)

// overlapClient makes the Suite read wait until the MySekai read started,
// so a Resolve that still read them one after the other would time out.
type overlapClient struct {
	*fakePrivateDataClient
	mysekaiStarted chan struct{}
	once           sync.Once
}

func (c *overlapClient) GetSuiteDataBodyConditionalContext(ctx context.Context, server string, uid int64, platform, requester string, known int64) (sekaiapi.PrivateDataBody, bool, error) {
	select {
	case <-c.mysekaiStarted:
	case <-time.After(2 * time.Second):
		return sekaiapi.PrivateDataBody{}, false, errors.New("suite read did not overlap the mysekai read")
	}
	return c.fakePrivateDataClient.GetSuiteDataBodyConditionalContext(ctx, server, uid, platform, requester, known)
}

func (c *overlapClient) GetMySekaiDataBodyConditionalContext(ctx context.Context, server string, uid int64, platform, requester string, known int64) (sekaiapi.PrivateDataBody, bool, error) {
	c.once.Do(func() { close(c.mysekaiStarted) })
	return c.fakePrivateDataClient.GetMySekaiDataBodyConditionalContext(ctx, server, uid, platform, requester, known)
}

func TestToolboxProviderReadsSuiteAndMySekaiConcurrently(t *testing.T) {
	fake := &fakePrivateDataClient{suiteJSON: []byte(minimalSuiteJSON), mysekaiJSON: []byte(revalidationMySekaiJSON), uploadTime: "1710000000"}
	provider := newRevalidationProvider(fake)
	provider.client = &overlapClient{fakePrivateDataClient: fake, mysekaiStarted: make(chan struct{})}
	snap, err := provider.Resolve(WithRequestCache(context.Background()), validToolboxSelector(), ResolveOptions{NeedMySekai: true})
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if snap == nil || len(fake.suiteCalls) != 1 || len(fake.mysekaiCalls) != 1 {
		t.Fatalf("snapshot %v, suite reads %d, mysekai reads %d", snap, len(fake.suiteCalls), len(fake.mysekaiCalls))
	}
}

// A Suite failure is the error Resolve reports, and the concurrent MySekai
// failure is not logged as a second warning.
func TestToolboxProviderReportsSuiteFailureFirstAndQuietsMySekai(t *testing.T) {
	wantSuiteErr := errors.New("suite unavailable")
	fake := &fakePrivateDataClient{suiteErr: wantSuiteErr, mysekaiErr: errors.New("mysekai unavailable")}
	provider := newValidToolboxProvider(fake)
	var logs bytes.Buffer
	provider.logger = logger.NewLogger("ToolboxSnapshot", "DEBUG", &logs)

	_, err := provider.Resolve(WithRequestCache(context.Background()), validToolboxSelector(), ResolveOptions{NeedMySekai: true})
	if !errors.Is(err, wantSuiteErr) {
		t.Fatalf("Resolve() error = %v, want the suite error", err)
	}
	warnings := 0
	for _, line := range strings.Split(logs.String(), "\n") {
		if !strings.Contains(line, "toolbox private data fetch failed") {
			continue
		}
		if strings.Contains(line, "WARN") {
			warnings++
			if !strings.Contains(line, "data_type=suite") {
				t.Fatalf("unexpected warning: %s", line)
			}
		}
	}
	if warnings != 1 {
		t.Fatalf("warnings = %d, want 1 (suite only):\n%s", warnings, logs.String())
	}

	// With the Suite fine, the MySekai failure is reported and warned once.
	fake.suiteErr = nil
	fake.suiteJSON = []byte(minimalSuiteJSON)
	logs.Reset()
	if _, err := provider.Resolve(WithRequestCache(context.Background()), validToolboxSelector(), ResolveOptions{NeedMySekai: true}); err == nil || err.Error() != "mysekai unavailable" {
		t.Fatalf("Resolve() error = %v, want the mysekai error", err)
	}
	if got := strings.Count(logs.String(), "data_type=mysekai"); got != 1 || !strings.Contains(logs.String(), "WARN") {
		t.Fatalf("mysekai failure logs:\n%s", logs.String())
	}
}

// When the MySekai read depends on the Suite (revalidating a built snapshot
// whose raw MySekai entry is gone), it waits for the Suite and is skipped
// when the Suite fails, as in the sequential order.
func TestToolboxProviderSkipsDependentMySekaiReadAfterSuiteFailure(t *testing.T) {
	client := &fakePrivateDataClient{suiteJSON: []byte(minimalSuiteJSON), mysekaiJSON: []byte(revalidationMySekaiJSON), uploadTime: "1710000000"}
	provider := newRevalidationProvider(client)
	opts := ResolveOptions{NeedMySekai: true}
	warmBuiltOnly(t, provider, opts)
	reads := len(client.mysekaiKnownTimes)

	wantSuiteErr := errors.New("suite unavailable")
	client.suiteErr = wantSuiteErr
	if _, err := provider.Resolve(WithRequestCache(context.Background()), validToolboxSelector(), opts); !errors.Is(err, wantSuiteErr) {
		t.Fatalf("Resolve() error = %v, want the suite error", err)
	}
	if got := len(client.mysekaiKnownTimes); got != reads {
		t.Fatalf("mysekai reads = %d, want %d (no read after the suite failed)", got, reads)
	}
}

// panickingSuiteClient panics in the Suite read. When the MySekai read runs
// at once, the Suite read panics only after it started, and the MySekai read
// lingers before it returns, so a Resolve that unwound without waiting for it
// would see it still running.
type panickingSuiteClient struct {
	*fakePrivateDataClient
	mysekaiStarted  chan struct{}
	waitForMySekai  bool
	mysekaiReturned atomic.Bool
	once            sync.Once
}

func (c *panickingSuiteClient) GetSuiteDataBodyConditionalContext(context.Context, string, int64, string, string, int64) (sekaiapi.PrivateDataBody, bool, error) {
	if c.waitForMySekai {
		<-c.mysekaiStarted
	}
	panic("suite read panicked")
}

func (c *panickingSuiteClient) GetMySekaiDataBodyConditionalContext(ctx context.Context, server string, uid int64, platform, requester string, known int64) (sekaiapi.PrivateDataBody, bool, error) {
	c.once.Do(func() { close(c.mysekaiStarted) })
	time.Sleep(50 * time.Millisecond)
	defer c.mysekaiReturned.Store(true)
	return c.fakePrivateDataClient.GetMySekaiDataBodyConditionalContext(ctx, server, uid, platform, requester, known)
}

// A panicking Suite read propagates out of Resolve and settles the MySekai
// read first: one waiting on the Suite is released instead of leaked, and one
// in flight finishes before Resolve unwinds.
func TestToolboxProviderReleasesMySekaiReadWhenSuiteReadPanics(t *testing.T) {
	for _, dependent := range []bool{false, true} {
		name := "independent"
		if dependent {
			name = "dependent"
		}
		t.Run(name, func(t *testing.T) {
			fake := &fakePrivateDataClient{suiteJSON: []byte(minimalSuiteJSON), mysekaiJSON: []byte(revalidationMySekaiJSON), uploadTime: "1710000000"}
			provider := newRevalidationProvider(fake)
			opts := ResolveOptions{NeedMySekai: true}
			reads := 0
			if dependent {
				// A built snapshot without its raw MySekai entry makes the
				// MySekai read wait for the Suite outcome.
				warmBuiltOnly(t, provider, opts)
				reads = len(fake.mysekaiKnownTimes)
			}
			client := &panickingSuiteClient{fakePrivateDataClient: fake, mysekaiStarted: make(chan struct{}), waitForMySekai: !dependent}
			provider.client = client

			recovered := func() (recovered any) {
				defer func() { recovered = recover() }()
				_, _ = provider.Resolve(WithRequestCache(context.Background()), validToolboxSelector(), opts)
				return nil
			}()
			if recovered == nil {
				t.Fatal("Resolve() did not propagate the suite panic")
			}
			if !strings.Contains(fmt.Sprint(recovered), "suite read panicked") {
				t.Fatalf("Resolve() panic = %v, want the suite panic", recovered)
			}
			if !dependent && !client.mysekaiReturned.Load() {
				t.Fatal("mysekai read still running after Resolve unwound")
			}
			if dependent && len(fake.mysekaiKnownTimes) != reads {
				t.Fatalf("mysekai reads = %d, want %d (skipped after the suite panic)", len(fake.mysekaiKnownTimes), reads)
			}
			waitNoMySekaiFetchGoroutine(t)
		})
	}
}

// waitNoMySekaiFetchGoroutine fails when a startMySekaiFetch goroutine
// outlives its Resolve. A released goroutine has closed done and is only
// returning, so a short grace period covers its exit.
func waitNoMySekaiFetchGoroutine(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	buf := make([]byte, 1<<20)
	for {
		stacks := string(buf[:runtime.Stack(buf, true)])
		if !strings.Contains(stacks, "startMySekaiFetch.func") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("mysekai fetch goroutine leaked:\n%s", stacks)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
