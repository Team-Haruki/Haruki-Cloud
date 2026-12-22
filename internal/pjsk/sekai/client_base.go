package sekai

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"

	"haruki-cloud/config"
	"haruki-cloud/internal/core/upstream"
	"haruki-cloud/internal/core/upstreamerr"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/utils/logger"
	"haruki-cloud/utils/usererror"

	json "haruki-cloud/internal/jsonutil"

	"github.com/go-resty/resty/v2"
)

var restyLogger = logger.NewLoggerFromGlobal("SekaiRESTY")

// restyLogAdapter is the resty.Logger of every upstream client. Resty's own
// request failure lines ("Get \"http://.../api/tw/<user id>/profile\": ...")
// carry the request URL, game user IDs included, and no structure; the
// OnError and retry hooks already log those events with structured fields,
// so any line naming a URL is dropped. Other warnings and errors (client
// misconfiguration) are kept; debug output is dropped.
type restyLogAdapter struct {
	sink *logger.Logger
}

func (a restyLogAdapter) Errorf(format string, v ...any) { a.forward(true, format, v...) }
func (a restyLogAdapter) Warnf(format string, v ...any)  { a.forward(false, format, v...) }
func (restyLogAdapter) Debugf(string, ...any)            {}

func (a restyLogAdapter) forward(isError bool, format string, v ...any) {
	if a.sink == nil {
		return
	}
	message := fmt.Sprintf(format, v...)
	if strings.Contains(message, "://") {
		return
	}
	if isError {
		a.sink.Error("resty client error", "resty_message", message)
		return
	}
	a.sink.Warn("resty client warning", "resty_message", message)
}

const (
	maxUpstreamResponseBytes = 64 << 20
	slowHTTPLogThreshold     = 2 * time.Second
)

// sanitizeNetworkError wraps a transport failure of service as an
// upstreamerr.TransportError whose text is "<prefix>: <cause>" with the
// cause's URLs (internal hostnames) removed. The original error stays
// reachable through Unwrap for errors.Is checks, and its kind (timeout or
// unavailable) is judged from its type.
func sanitizeNetworkError(service upstreamerr.Service, prefix string, err error) error {
	if err == nil {
		return nil
	}
	text := err.Error()
	if usererror.MessageContainsSensitiveURL(text) {
		text = "network request failed"
	}
	return upstreamerr.Transport(service, prefix+": "+text, err)
}

// requestContextError marks the error of a request's own context (deadline
// or cancellation) as a transport failure of service, so a request deadline
// is classified as a timeout of that service. The text and the unwrap chain
// stay those of ctxErr.
func requestContextError(service upstreamerr.Service, ctxErr error) error {
	return upstreamerr.Transport(service, "", ctxErr)
}

// newRestyClient returns a resty.Client with the shared logging and the
// retry policy. Each client may further configure timeout, headers, etc. on
// the returned instance.
func newRestyClient(retry config.UpstreamRetryConfig) *resty.Client {
	return newRestyClientWithTransport(retry, upstream.TunedTransportConfig{})
}

func newRestyClientWithTransport(retry config.UpstreamRetryConfig, transport upstream.TunedTransportConfig) *resty.Client {
	retry = retry.WithDefaults()
	client := resty.New().
		SetTransport(upstream.NewTunedTransport(transport)).
		SetLogger(restyLogAdapter{sink: restyLogger}).
		SetResponseBodyLimit(maxUpstreamResponseBytes).
		OnAfterResponse(logRestyResponse).
		OnError(logRestyError)
	if retry.MaxRetries <= 0 {
		return client
	}
	policy := retryPolicy{budget: retry.Budget, wait: retry.Wait, maxWait: retry.MaxWait, connectOnly: retry.ConnectOnly()}
	return client.
		SetRetryCount(retry.MaxRetries).
		SetRetryWaitTime(retry.Wait).
		SetRetryMaxWaitTime(retry.MaxWait).
		OnBeforeRequest(markFirstAttempt).
		AddRetryHook(logRestyRetry).
		AddRetryCondition(policy.shouldRetry)
}

// retryPolicy decides whether a failed attempt is retried: any 5xx answer
// or transport failure, client timeouts included, as through 3.7.18, except
// SekaiAPI's game-maintenance answer (isMaintenanceAnswer). In
// connectOnly mode (retry.mode "connect") only a failure to reach the
// upstream at all (isNoRouteFailure) and a 502/504 answer to the first
// attempt are retried; 503 (maintenance), other 5xx and timeouts after the
// connection was made are not. A cancelled or expired caller context is
// never retried (resty also stops on it), nor is one whose deadline could
// pass before the backoff ends (backoffCeiling, the longest wait resty may
// draw for this retry): resty would only sleep into the deadline and replace
// the upstream's answer with a context error. With a positive budget no
// retry starts once the next attempt could begin more than budget after the
// first one.
type retryPolicy struct {
	budget      time.Duration
	wait        time.Duration
	maxWait     time.Duration
	connectOnly bool
}

// backoffCeiling is the longest backoff resty can draw after the given
// failed attempt (1-based, resty.Request.Attempt). resty's jitterBackoff
// picks from [c/2, c) with c = min(max_wait, wait * 2^(attempt-1)), and
// never less than wait.
func (p retryPolicy) backoffCeiling(attempt int) time.Duration {
	ceiling := p.wait
	limit := max(p.maxWait, p.wait)
	for i := 1; i < attempt && ceiling < limit; i++ {
		ceiling *= 2
	}
	return min(ceiling, limit)
}

type firstAttemptKey struct{}

// markFirstAttempt stamps the request context with the first attempt's
// start; later attempts keep it.
func markFirstAttempt(_ *resty.Client, req *resty.Request) error {
	if req != nil && req.Attempt <= 1 {
		req.SetContext(context.WithValue(req.Context(), firstAttemptKey{}, time.Now()))
	}
	return nil
}

func (p retryPolicy) shouldRetry(r *resty.Response, err error) bool {
	if r == nil || r.Request == nil {
		return false
	}
	ctx := r.Request.Context()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return false
	}
	backoff := p.backoffCeiling(r.Request.Attempt)
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= backoff {
		return false
	}
	if p.budget > 0 {
		started, ok := r.Request.Context().Value(firstAttemptKey{}).(time.Time)
		if !ok {
			started = r.Request.Time
		}
		if time.Since(started)+backoff > p.budget {
			return false
		}
	}
	if err != nil {
		if skip, _ := r.Request.Context().Value(skipTransportRetryKey{}).(bool); skip && isNoRouteFailure(r, err) {
			return false
		}
		if p.connectOnly {
			return isNoRouteFailure(r, err)
		}
		return isRetryableTransportError(err)
	}
	if p.connectOnly {
		status := r.StatusCode()
		return (status == http.StatusBadGateway || status == http.StatusGatewayTimeout) && r.Request.Attempt <= 1
	}
	return r.StatusCode() >= http.StatusInternalServerError && !isMaintenanceAnswer(r)
}

// isMaintenanceAnswer reports SekaiAPI's 503 for a game region under
// maintenance. It lasts for hours, so retrying only delays the reply: a bind
// probe asks every region and waited out all retries of the closed one. Any
// other 503 (no session or account available, a proxy's page) is transient
// and stays retried, so only the exact "message" field counts.
func isMaintenanceAnswer(r *resty.Response) bool {
	if r.StatusCode() != http.StatusServiceUnavailable {
		return false
	}
	var body errorBody
	return json.Unmarshal(r.Body(), &body) == nil &&
		strings.EqualFold(strings.TrimSpace(body.Message), upstreamerr.GameDataMessageMaintenance)
}

// skipTransportRetryKey marks a request whose no-route failures are not
// retried on the same URL because the caller moves on to another target.
// Timeouts after a connection was made keep the same-URL retries.
type skipTransportRetryKey struct{}

// isNoRouteFailure reports that an attempt clearly could not reach its
// target: no HTTP response arrived and the error is a dial failure (connect
// timeout, refused connection, unknown host) or a connection that was reset
// or closed before any response. A timeout after the connection was made
// (waiting for the response, the per-attempt timeout, the caller's
// deadline) is not one: a slow game region must not mark a healthy entry
// down, and the standby, which forwards to it, would be just as slow.
//
// Accepted edge: a request written to an already pooled connection of a host
// that died silently only times out, so that attempt does not mark the host
// down; the retry dials a new connection, hits the connect timeout and is
// then classified as no-route.
func isNoRouteFailure(resp *resty.Response, err error) bool {
	if err == nil || (resp != nil && resp.RawResponse != nil) {
		return false
	}
	if opErr, ok := errors.AsType[*net.OpError](err); ok && opErr.Op == "dial" {
		return true
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return true
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if netErr, ok := errors.AsType[net.Error](err); ok && netErr.Timeout() {
		return false
	}
	if errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "broken pipe") ||
		strings.Contains(msg, "no such host") ||
		strings.HasSuffix(msg, "EOF")
}

func logRestyRetry(resp *resty.Response, err error) {
	if resp == nil || resp.Request == nil {
		// No request to take a context from: log without request attrs.
		restyLogger.WarnContext(context.Background(), "resty request retry",
			restyErrorAttrs(resp, err)...,
		)
		return
	}
	ctx := resp.Request.Context()
	method, attempt := restyRequestDebug(resp.Request)
	if err != nil {
		restyLogger.WarnContext(ctx, "resty request retry", append([]any{
			"http_method", method,
			"upstream", "pjsk_external",
			"attempt", attempt,
		}, restyErrorAttrs(resp, err)...)...)
		return
	}
	restyLogger.WarnContext(ctx, "resty response retry",
		"http_method", method,
		"upstream", "pjsk_external",
		"status_code", resp.StatusCode(),
		"duration_ms", commandtrace.Milliseconds(resp.Time()),
		"attempt", attempt,
		"response_bytes", resp.Size(),
	)
}

func logRestyResponse(_ *resty.Client, resp *resty.Response) error {
	if resp == nil || resp.Request == nil {
		return nil
	}
	elapsed := resp.Time()
	status := resp.StatusCode()
	if status < 500 && elapsed < slowHTTPLogThreshold {
		return nil
	}
	method, attempt := restyRequestDebug(resp.Request)
	if status >= 500 {
		restyLogger.WarnContext(resp.Request.Context(), "resty upstream response failed",
			"http_method", method,
			"upstream", "pjsk_external",
			"status_code", status,
			"duration_ms", commandtrace.Milliseconds(elapsed),
			"attempt", attempt,
			"response_bytes", resp.Size(),
		)
		return nil
	}
	restyLogger.InfoContext(resp.Request.Context(), "resty upstream response slow",
		"http_method", method,
		"upstream", "pjsk_external",
		"status_code", status,
		"duration_ms", commandtrace.Milliseconds(elapsed),
		"attempt", attempt,
		"response_bytes", resp.Size(),
	)
	return nil
}

func logRestyError(req *resty.Request, err error) {
	method, attempt := restyRequestDebug(req)
	var ctx context.Context
	if req != nil {
		ctx = req.Context()
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var resp *resty.Response
	if responseErr, ok := errors.AsType[*resty.ResponseError](err); ok {
		resp = responseErr.Response
	}
	restyLogger.ErrorContext(ctx, "resty request failed", append([]any{
		"http_method", method,
		"upstream", "pjsk_external",
		"attempt", attempt,
	}, restyErrorAttrs(resp, err)...)...)
}

// restyErrorAttrs describes a failed attempt without its text (which names
// the URL): error_type is the type of the failure under resty's and
// net/url's wrappers (*resty.ResponseError, *url.Error), timeout whether it
// was a timeout, and no_route whether the upstream was not reached at all
// (isNoRouteFailure).
func restyErrorAttrs(resp *resty.Response, err error) []any {
	return []any{
		"error_type", fmt.Sprintf("%T", innerRestyError(err)),
		"timeout", isTimeoutError(err),
		"no_route", isNoRouteFailure(resp, err),
	}
}

// innerRestyError strips the *resty.ResponseError and *url.Error wrappers
// whose type says nothing about the failure.
func innerRestyError(err error) error {
	for err != nil {
		switch wrapped := err.(type) {
		case *resty.ResponseError:
			if wrapped.Err == nil {
				return err
			}
			err = wrapped.Err
		case *url.Error:
			if wrapped.Err == nil {
				return err
			}
			err = wrapped.Err
		default:
			return err
		}
	}
	return err
}

// isTimeoutError reports a deadline or network timeout anywhere in err.
func isTimeoutError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	netErr, ok := errors.AsType[net.Error](err)
	return ok && netErr.Timeout()
}

func restyRequestDebug(req *resty.Request) (string, int) {
	if req == nil {
		return "", 0
	}
	method := strings.TrimSpace(req.Method)
	if req.RawRequest != nil {
		if method == "" {
			method = req.RawRequest.Method
		}
	}
	return method, req.Attempt
}

// isRetryableTransportError reports a transport failure worth another
// attempt: any network error (timeouts included), a refused, reset or
// dropped connection, or an unknown host. Cancellation of the caller's own
// context is not retried.
func isRetryableTransportError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	if _, ok := errors.AsType[net.Error](err); ok {
		return true
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.EPIPE) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "broken pipe") ||
		strings.Contains(msg, "no such host") ||
		strings.Contains(msg, "i/o timeout") ||
		strings.HasSuffix(msg, "EOF")
}

func retryConfig(cfg *config.SekaiAPIConfig) config.UpstreamRetryConfig {
	if cfg == nil {
		return config.UpstreamRetryConfig{}
	}
	return cfg.Retry
}

func toolboxRetryConfig(cfg *config.ToolboxConfig) config.UpstreamRetryConfig {
	if cfg == nil {
		return config.UpstreamRetryConfig{}
	}
	return cfg.Retry
}

func trackerRetryConfig(cfg *config.TrackerConfig) config.UpstreamRetryConfig {
	if cfg == nil {
		return config.UpstreamRetryConfig{}
	}
	return cfg.Retry
}
