package sekai

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"haruki-cloud/config"

	"github.com/go-resty/resty/v2"
)

var fastConnectRetry = config.UpstreamRetryConfig{Wait: time.Millisecond, MaxWait: time.Millisecond, Mode: config.UpstreamRetryModeConnect}

// In connect mode an HTTP answer is retried only for a 502/504 to the first
// attempt: 503 (maintenance) and other 5xx end the call at once.
func TestRetryPolicyConnectModeStatuses(t *testing.T) {
	cases := []struct {
		name     string
		statuses []int
		wantHits int32
		wantCode int
	}{
		{"503 is not retried", []int{503}, 1, 503},
		{"500 is not retried", []int{500}, 1, 500},
		{"502 is retried once", []int{502}, 2, 200},
		{"504 is retried once", []int{504}, 2, 200},
		{"502 twice is not retried again", []int{502, 502}, 2, 502},
		{"4xx is not retried", []int{404}, 1, 404},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server, hits := retryServer(t, tc.statuses...)
			resp, err := newRestyClient(fastConnectRetry).R().Get(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			if hits.Load() != tc.wantHits || resp.StatusCode() != tc.wantCode {
				t.Fatalf("hits=%d status=%d, want %d/%d", hits.Load(), resp.StatusCode(), tc.wantHits, tc.wantCode)
			}
		})
	}
}

func TestRetryPolicyConnectModeRetriesRefusedConnection(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	_ = listener.Close()
	var attempts atomic.Int32
	client := newRestyClient(fastConnectRetry).OnBeforeRequest(func(*resty.Client, *resty.Request) error {
		attempts.Add(1)
		return nil
	})
	if _, err := client.R().Get("http://" + addr); err == nil {
		t.Fatal("expected a refused connection")
	}
	if attempts.Load() != 5 {
		t.Fatalf("connect mode retries a refused connection up to max_retries, attempts = %d", attempts.Load())
	}
}

func TestRetryPolicyConnectModeDoesNotRetryClientTimeout(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		select {
		case <-time.After(500 * time.Millisecond):
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	client := newRestyClient(fastConnectRetry).SetTimeout(50 * time.Millisecond)
	if _, err := client.R().Get(server.URL); err == nil {
		t.Fatal("expected a client timeout")
	}
	if hits.Load() != 1 {
		t.Fatalf("connect mode must not retry a timeout after the connection was made, hits = %d", hits.Load())
	}
}

// A retry whose shortest backoff would outlast the caller's deadline is not
// started: the caller gets the upstream's answer instead of a context error.
func TestRetryPolicySkipsRetryPastDeadline(t *testing.T) {
	server, hits := retryServer(t, 503, 503, 503)
	cfg := config.UpstreamRetryConfig{Wait: time.Second, MaxWait: 2 * time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	started := time.Now()
	resp, err := newRestyClient(cfg).R().SetContext(ctx).Get(server.URL)
	if err != nil {
		t.Fatalf("err = %v, want the 503 answer", err)
	}
	if resp.StatusCode() != http.StatusServiceUnavailable || hits.Load() != 1 {
		t.Fatalf("status=%d hits=%d, want 503 after one attempt", resp.StatusCode(), hits.Load())
	}
	if elapsed := time.Since(started); elapsed > 250*time.Millisecond {
		t.Fatalf("returned after %s; the backoff must not run into the deadline", elapsed)
	}
}

// The Sekai client then maps that 503 to the maintenance error at once.
func TestSekaiMaintenanceIsReportedBeforeDeadline(t *testing.T) {
	srv, calls := flakyServer(t, 10, http.StatusServiceUnavailable, 0, profileBody)
	client := NewSekaiAPIClient(&config.SekaiAPIConfig{BaseURL: srv.URL, Retry: config.UpstreamRetryConfig{Wait: time.Second, MaxWait: 2 * time.Second}})
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	_, err := client.GetUserProfileContext(ctx, "cn", "1")
	if !errors.Is(err, ErrServerMaintenance) {
		t.Fatalf("err = %T %v, want ErrServerMaintenance", err, err)
	}
	if calls.Load() != 1 {
		t.Fatalf("upstream calls = %d, want 1", calls.Load())
	}
}

func TestSekaiConnectModeDoesNotRetryMaintenance(t *testing.T) {
	srv, calls := flakyServer(t, 10, http.StatusServiceUnavailable, 0, profileBody)
	client := NewSekaiAPIClient(&config.SekaiAPIConfig{BaseURL: srv.URL, Retry: fastConnectRetry})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := client.GetUserProfileContext(ctx, "cn", "1"); !errors.Is(err, ErrServerMaintenance) {
		t.Fatalf("err = %T %v, want ErrServerMaintenance", err, err)
	}
	if calls.Load() != 1 {
		t.Fatalf("connect mode retried a 503: %d upstream calls", calls.Load())
	}
}

func TestToolboxTimeoutIsConfigurable(t *testing.T) {
	if got := toolboxTimeout(nil); got != config.DefaultToolboxTimeout {
		t.Fatalf("default toolbox timeout = %s", got)
	}
	if got := NewToolboxClient(&config.ToolboxConfig{}).http.GetClient().Timeout; got != config.DefaultToolboxTimeout {
		t.Fatalf("unset toolbox.timeout = %s, want %s", got, config.DefaultToolboxTimeout)
	}
	if got := NewToolboxClient(&config.ToolboxConfig{Timeout: 12 * time.Second}).http.GetClient().Timeout; got != 12*time.Second {
		t.Fatalf("toolbox.timeout = %s, want 12s", got)
	}

	srv, calls := flakyServer(t, 10, 0, 2*time.Second, `{"upload_time":1}`)
	client := NewToolboxClient(&config.ToolboxConfig{BaseURL: srv.URL, APIToken: "t", Timeout: 50 * time.Millisecond, Retry: config.UpstreamRetryConfig{MaxRetries: -1}})
	started := time.Now()
	if _, err := client.GetPrivateDataContext(context.Background(), "cn", ToolboxDataTypeSuite, 1, "qq", "1"); err == nil {
		t.Fatal("expected a timeout")
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("toolbox.timeout was not applied: returned after %s", elapsed)
	}
	if calls.Load() != 1 {
		t.Fatalf("upstream calls = %d, want 1", calls.Load())
	}
}

// resty's backoff grows with the attempt number up to max_wait, so the
// deadline check uses the longest wait the next retry may draw, not the
// first backoff.
func TestRetryPolicyBackoffCeiling(t *testing.T) {
	p := retryPolicy{wait: 10 * time.Millisecond, maxWait: 2 * time.Second}
	want := map[int]time.Duration{0: 10, 1: 10, 2: 20, 3: 40, 4: 80, 9: 2000, 40: 2000}
	for attempt, ms := range want {
		if got := p.backoffCeiling(attempt); got != ms*time.Millisecond {
			t.Fatalf("backoffCeiling(%d) = %s, want %s", attempt, got, ms*time.Millisecond)
		}
	}
	if got := (retryPolicy{wait: time.Second}).backoffCeiling(5); got != time.Second {
		t.Fatalf("max_wait below wait caps at wait, got %s", got)
	}

	// wait < remaining deadline < the third retry's ceiling: no retry.
	client := resty.New()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	req := client.R().SetContext(ctx)
	req.Attempt = 3
	resp := &resty.Response{Request: req, RawResponse: &http.Response{StatusCode: http.StatusServiceUnavailable}}
	if p.shouldRetry(resp, nil) {
		t.Fatal("retry 3 may sleep 40ms past a 30ms deadline")
	}
	req.Attempt = 1
	if !p.shouldRetry(resp, nil) {
		t.Fatal("retry 1 (10ms backoff) fits a 30ms deadline")
	}
}

// With a small first backoff and a large max_wait the later, longer
// backoffs must not sleep into the deadline: the caller still gets the
// upstream's last answer.
func TestRetryPolicyGrowingBackoffStopsBeforeDeadline(t *testing.T) {
	server, _ := retryServer(t, 503, 503, 503, 503, 503, 503, 503, 503, 503, 503, 503, 503)
	cfg := config.UpstreamRetryConfig{MaxRetries: 10, Wait: 10 * time.Millisecond, MaxWait: 10 * time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	resp, err := newRestyClient(cfg).R().SetContext(ctx).Get(server.URL)
	if err != nil {
		t.Fatalf("err = %v, want the 503 answer", err)
	}
	if resp.StatusCode() != http.StatusServiceUnavailable {
		t.Fatalf("status = %d", resp.StatusCode())
	}
}
