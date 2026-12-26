package snapshot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"haruki-cloud/internal/core/upstreamerr"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/pjsk/accountdata"
	renderregion "haruki-cloud/internal/pjsk/region"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/utils/logger"
)

// denyingClient denies every read by one requester and serves the rest.
type denyingClient struct {
	*fakePrivateDataClient
	denied string
	err    error
	reads  map[string]int
}

func (c *denyingClient) GetSuiteDataBodyConditionalContext(ctx context.Context, server string, uid int64, platform, requester string, known int64) (sekaiapi.PrivateDataBody, bool, error) {
	c.reads[requester]++
	if requester == c.denied {
		return sekaiapi.PrivateDataBody{}, false, c.err
	}
	return c.fakePrivateDataClient.GetSuiteDataBodyConditionalContext(ctx, server, uid, platform, requester, known)
}

func (c *denyingClient) GetSuiteDataFieldsBodyConditionalContext(ctx context.Context, server string, uid int64, platform, requester string, known int64, fields []string) (sekaiapi.PrivateDataBody, bool, error) {
	c.reads[requester]++
	if requester == c.denied {
		return sekaiapi.PrivateDataBody{}, false, c.err
	}
	return c.fakePrivateDataClient.GetSuiteDataFieldsBodyConditionalContext(ctx, server, uid, platform, requester, known, fields)
}

func newDenialProvider(err error) (*ToolboxSnapshotProvider, *denyingClient) {
	client := &denyingClient{fakePrivateDataClient: &fakePrivateDataClient{suiteJSON: []byte(minimalSuiteJSON), uploadTime: "1710000000"}, denied: "10001", err: err, reads: map[string]int{}}
	provider := newValidToolboxProvider(client.fakePrivateDataClient).WithPrivateDataCache(NewPrivateDataCache()).WithDenialCache(NewPrivateDataDenialCache(0))
	provider.client = client
	return provider, client
}

func TestToolboxProviderCachesDenialsPerRequestIdentity(t *testing.T) {
	for _, denial := range []error{sekaiapi.ErrAccountBindingNotFound, sekaiapi.ErrInvalidPlatformUser, sekaiapi.ErrAccountOwnerBanned} {
		t.Run(denial.Error(), func(t *testing.T) {
			provider, client := newDenialProvider(denial)
			resolve := func(requester string) (map[string]int, error) {
				ctx, trace := commandtrace.WithTrace(WithRequestCache(context.Background()))
				selector := validToolboxSelector()
				selector.IMUserID = requester
				_, err := provider.Resolve(ctx, selector, ResolveOptions{})
				return operationCounts(trace), err
			}
			if _, err := resolve("10001"); !errors.Is(err, denial) {
				t.Fatalf("first read error = %v", err)
			}
			ops, err := resolve("10001")
			if !errors.Is(err, denial) || client.reads["10001"] != 1 || ops["toolbox.negative_cache_hit"] != 1 {
				t.Fatalf("repeat: err=%v reads=%v ops=%v", err, client.reads, ops)
			}
			// Another requester of the same account is asked upstream and
			// gets its own answer.
			if _, err := resolve("10002"); err != nil || client.reads["10002"] != 1 {
				t.Fatalf("other requester: err=%v reads=%v", err, client.reads)
			}
			// The same requester reading another body shape is asked too.
			ctx, trace := commandtrace.WithTrace(WithRequestCache(context.Background()))
			if _, err := provider.Resolve(ctx, validToolboxSelector(), ResolveOptions{SuiteFields: []string{"userGamedata"}}); !errors.Is(err, denial) || client.reads["10001"] != 2 || operationCounts(trace)["toolbox.negative_cache_hit"] != 0 {
				t.Fatalf("projection read: err=%v reads=%v", err, client.reads)
			}
		})
	}
}

func TestPrivateDataDenialCacheExpiresAndSkipsFailures(t *testing.T) {
	cache := NewPrivateDataDenialCache(0)
	now := time.Unix(1_700_000_000, 0)
	cache.now = func() time.Time { return now }
	key := privateDataCacheKey{Server: "jp", DataType: "suite", UserID: 1, Platform: "qq", PlatformUserID: "10001"}
	cache.remember(key, sekaiapi.ErrAccountBindingNotFound)
	now = now.Add(DefaultPrivateDataDenialTTL - time.Second)
	if !errors.Is(cache.lookup(key), sekaiapi.ErrAccountBindingNotFound) {
		t.Fatal("denial must be served within its TTL")
	}
	now = now.Add(2 * time.Second)
	if cache.lookup(key) != nil {
		t.Fatal("denial must expire")
	}

	for _, failure := range []error{
		errors.New("local failure"),
		context.Canceled,
		context.DeadlineExceeded,
		fmt.Errorf("wrapped: %w", &sekaiapi.ToolboxAPIError{StatusCode: 503, Message: "service unavailable"}),
		&sekaiapi.ToolboxAPIError{StatusCode: 404, Message: "route not found"},
		upstreamerr.Tag(upstreamerr.ServiceToolbox, upstreamerr.KindUnavailable, "", errors.New("connection refused")),
		// The user can lift these at once, by connecting or selecting more.
		upstreamerr.Tag(upstreamerr.ServiceToolbox, upstreamerr.KindConnectionRequired, "", sekaiapi.ErrInvalidPlatformUser),
		upstreamerr.Tag(upstreamerr.ServiceToolbox, upstreamerr.KindGrantNeedsConfirm, "", sekaiapi.ErrInvalidPlatformUser),
		upstreamerr.Tag(upstreamerr.ServiceToolbox, upstreamerr.KindAccountNotSelected, "", sekaiapi.ErrInvalidPlatformUser),
		upstreamerr.Tag(upstreamerr.ServiceToolbox, upstreamerr.KindDataTypeNotSelected, "", sekaiapi.ErrInvalidPlatformUser),
	} {
		cache.remember(key, failure)
		if got := cache.lookup(key); got != nil {
			t.Fatalf("%v must not be cached, got %v", failure, got)
		}
	}
	// A wrapped denial is still a denial.
	cache.remember(key, fmt.Errorf("toolbox: %w", sekaiapi.ErrAccountOwnerBanned))
	if !errors.Is(cache.lookup(key), sekaiapi.ErrAccountOwnerBanned) {
		t.Fatal("wrapped denial must be cached")
	}
	if NewPrivateDataDenialCache(-time.Second) != nil {
		t.Fatal("a negative TTL disables the cache")
	}
	var disabled *PrivateDataDenialCache
	disabled.remember(key, sekaiapi.ErrAccountBindingNotFound)
	if disabled.lookup(key) != nil {
		t.Fatal("a nil cache never serves")
	}
}

func TestToolboxProviderDoesNotCacheDataNotUploaded(t *testing.T) {
	provider, client := newDenialProvider(sekaiapi.ErrGameDataNotFound)
	for attempt := 1; attempt <= 2; attempt++ {
		ctx, trace := commandtrace.WithTrace(WithRequestCache(context.Background()))
		_, err := provider.Resolve(ctx, validToolboxSelector(), ResolveOptions{})
		if !errors.Is(err, sekaiapi.ErrGameDataNotFound) || client.reads["10001"] != attempt || operationCounts(trace)["toolbox.negative_cache_hit"] != 0 {
			t.Fatalf("attempt %d: err=%v reads=%v", attempt, err, client.reads)
		}
	}
	// The user uploads and retries at once: the next read succeeds.
	client.denied = ""
	if _, err := provider.Resolve(WithRequestCache(context.Background()), validToolboxSelector(), ResolveOptions{}); err != nil {
		t.Fatalf("after upload: %v", err)
	}
	cache := NewPrivateDataDenialCache(0)
	key := privateDataCacheKey{Server: "jp", DataType: "suite", UserID: 1, Platform: "qq", PlatformUserID: "10001"}
	cache.remember(key, fmt.Errorf("toolbox: %w", sekaiapi.ErrGameDataNotFound))
	if cache.lookup(key) != nil {
		t.Fatal("not-uploaded must not be cached")
	}
}

func TestPrivateDataDenialCacheStaysBounded(t *testing.T) {
	cache := NewPrivateDataDenialCache(0)
	for uid := range int64(privateDataDenialMaxEntries + 10) {
		cache.remember(privateDataCacheKey{Server: "jp", DataType: "suite", UserID: uid}, sekaiapi.ErrAccountBindingNotFound)
	}
	if len(cache.items) > privateDataDenialMaxEntries {
		t.Fatalf("entries = %d", len(cache.items))
	}
}

func TestToolboxProviderWarnsOncePerActualFetch(t *testing.T) {
	provider, client := newDenialProvider(sekaiapi.ErrInvalidPlatformUser)
	var logs bytes.Buffer
	provider.logger = logger.NewLogger("ToolboxSnapshot", "DEBUG", &logs)
	ctx := WithRequestCache(context.Background())
	for range 3 {
		if _, err := provider.Resolve(ctx, validToolboxSelector(), ResolveOptions{}); !errors.Is(err, sekaiapi.ErrInvalidPlatformUser) {
			t.Fatalf("Resolve() error = %v", err)
		}
	}
	// A later command is served by the denial cache.
	if _, err := provider.Resolve(WithRequestCache(context.Background()), validToolboxSelector(), ResolveOptions{}); err == nil {
		t.Fatal("expected the cached denial")
	}
	if client.reads["10001"] != 1 {
		t.Fatalf("reads = %v", client.reads)
	}
	var warns, debugs int
	for line := range strings.Lines(logs.String()) {
		if !strings.Contains(line, `msg="toolbox private data fetch failed"`) {
			continue
		}
		switch {
		case strings.Contains(line, "level=WARN"):
			warns++
			if !strings.Contains(line, "error_kind=access_denied") {
				t.Fatalf("WARN without error_kind: %s", line)
			}
		case strings.Contains(line, "level=DEBUG"):
			debugs++
		}
	}
	if warns != 1 || debugs != 3 {
		t.Fatalf("WARN %d / DEBUG %d, want 1 / 3:\n%s", warns, debugs, logs.String())
	}
}

func TestPrivateDataErrorKind(t *testing.T) {
	for err, want := range map[error]string{
		sekaiapi.ErrGameDataNotFound:           "data_not_uploaded",
		sekaiapi.ErrAccountOwnerBanned:         "owner_banned",
		context.Canceled:                       "canceled",
		context.DeadlineExceeded:               "deadline",
		errors.New("snapshot: suite is empty"): "local",
	} {
		if got := privateDataErrorKind(err); got != want {
			t.Fatalf("kind(%v) = %q, want %q", err, got, want)
		}
	}
}

func TestMySekaiPayloadProviderSharesDenialCache(t *testing.T) {
	client := &fakePrivateDataClient{suiteJSON: []byte(minimalSuiteJSON), mysekaiErr: sekaiapi.ErrAccountBindingNotFound, uploadTime: "1710000000"}
	denials := NewPrivateDataDenialCache(0)
	bindings := &fakeBindingLookup{bindings: map[string]*accountdata.ResolvedBinding{
		"jp": {PJSKUserID: "123456789", Server: "jp", SuiteVisible: true, MySekaiVisible: true},
	}}
	payloads := NewToolboxMySekaiPayloadProvider(bindings, client).WithPrivateDataCache(NewPrivateDataCache()).WithDenialCache(denials)
	snapshots := newValidToolboxProvider(client).WithDenialCache(denials)
	selector := Selector{IMPlatform: "qq", IMUserID: "10001", Region: renderregion.JP}
	if _, err := payloads.Resolve(t.Context(), selector, false); !errors.Is(err, sekaiapi.ErrAccountBindingNotFound) {
		t.Fatalf("payload Resolve() error = %v", err)
	}
	if _, err := payloads.Resolve(t.Context(), selector, false); !errors.Is(err, sekaiapi.ErrAccountBindingNotFound) {
		t.Fatalf("payload Resolve() error = %v", err)
	}
	if _, err := snapshots.Resolve(WithRequestCache(t.Context()), selector, ResolveOptions{NeedMySekai: true}); !errors.Is(err, sekaiapi.ErrAccountBindingNotFound) {
		t.Fatalf("snapshot Resolve() error = %v", err)
	}
	if got := len(client.mysekaiKnownTimes); got != 1 {
		t.Fatalf("mysekai reads = %d, want 1 shared denial", got)
	}
	selector.IMUserID = "10002"
	if _, err := payloads.Resolve(t.Context(), selector, false); !errors.Is(err, sekaiapi.ErrAccountBindingNotFound) || len(client.mysekaiKnownTimes) != 2 {
		t.Fatalf("another requester must be asked: %v, reads %d", err, len(client.mysekaiKnownTimes))
	}
}
