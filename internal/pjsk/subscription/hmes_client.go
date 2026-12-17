package subscription

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"haruki-cloud/internal/core/upstream"
	"haruki-cloud/internal/observability/commandtrace"
)

const defaultHMESCloseTimeout = 5 * time.Second

// HMESConfig locates the legacy HMES internal close endpoint
// (hmes.internal_base_url / internal_token / user_agent).
type HMESConfig struct {
	// PublicBaseURL is hmes.public_base_url: the SSE base the birthday
	// monitor routes return to bot clients. The close client ignores it.
	PublicBaseURL   string
	InternalBaseURL string
	InternalToken   string
	UserAgent       string
	// Timeout bounds one close call; <= 0 selects 5s.
	Timeout time.Duration
	// Transport is the HTTP transport; nil builds a tuned upstream transport.
	Transport http.RoundTripper
}

// HMESClient closes legacy HMES birthday monitor streams. The composition
// root builds one per process; it is nil-receiver safe, and a nil client (no
// internal base URL configured) closes nothing.
type HMESClient struct {
	baseURL   string
	token     string
	userAgent string
	http      *http.Client
}

// NewHMESClient returns the HMES close client, or nil when no internal base
// URL is configured.
func NewHMESClient(cfg HMESConfig) *HMESClient {
	base := strings.TrimRight(strings.TrimSpace(cfg.InternalBaseURL), "/")
	if base == "" {
		return nil
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultHMESCloseTimeout
	}
	transport := cfg.Transport
	if transport == nil {
		transport = upstream.NewTunedTransport(upstream.TunedTransportConfig{MaxIdleConnsPerHost: 4})
	}
	userAgent := strings.TrimSpace(cfg.UserAgent)
	if userAgent == "" {
		userAgent = "Haruki-Cloud"
	}
	return &HMESClient{
		baseURL:   base,
		token:     strings.TrimSpace(cfg.InternalToken),
		userAgent: userAgent,
		http:      &http.Client{Timeout: timeout, Transport: transport},
	}
}

// CloseSubscription asks HMES to close the stream of one subscription
// version. A nil client, a non-positive id or an empty version is a no-op.
func (c *HMESClient) CloseSubscription(ctx context.Context, subscriptionID int, version string) error {
	version = strings.TrimSpace(version)
	if c == nil || subscriptionID <= 0 || version == "" {
		return nil
	}
	u, err := url.Parse(fmt.Sprintf("%s/internal/subscriptions/%d/close", c.baseURL, subscriptionID))
	if err != nil {
		return err
	}
	query := u.Query()
	query.Set("subscription_version", version)
	u.RawQuery = query.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), nil)
	if err != nil {
		return err
	}
	if c.token != "" {
		req.Header.Set("Authorization", c.token)
	}
	req.Header.Set("User-Agent", c.userAgent)
	finishHTTP := commandtrace.MeasureOperation(ctx, "hmes.http")
	resp, err := c.http.Do(req)
	finishHTTP()
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("hmes close returned status %d", resp.StatusCode)
	}
	return nil
}
