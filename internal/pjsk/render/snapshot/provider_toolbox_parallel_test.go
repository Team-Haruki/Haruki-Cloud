package snapshot

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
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
