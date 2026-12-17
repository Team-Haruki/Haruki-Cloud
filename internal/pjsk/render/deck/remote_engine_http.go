package deck

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strings"
	"time"

	"haruki-cloud/internal/core/upstream"
	"haruki-cloud/internal/core/upstreamerr"
	"haruki-cloud/internal/httpcoding"
	json "haruki-cloud/internal/jsonutil"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/observability/upstreamcall"

	"github.com/klauspost/compress/zstd"
)

const circuitBreakerHealthCheckTimeout = 3 * time.Second

const (
	maxDeckResponseBodyBytes = 32 << 20
	maxDeckErrorBodyBytes    = 16 << 10
)

// deckZstdEncoder is reused across all payload builds. zstd.Encoder.EncodeAll
// is safe for concurrent use, so a single shared encoder avoids allocating a
// fresh writer (and its buffers) on every deck request. Constructed with a nil
// destination writer, which never returns an error.
var deckZstdEncoder, _ = zstd.NewWriter(nil)

// deckRetryMaxBackoffFactor caps the exponential retry backoff at this
// multiple of retry_wait_time.
const deckRetryMaxBackoffFactor = 8

// deckRetryKind is what a failed attempt allows: nothing, a retry of a
// connection-level failure (the target never got the request), or a single
// retry of a 502/504 gateway answer.
type deckRetryKind uint8

const (
	deckRetryNone deckRetryKind = iota
	deckRetryConnect
	deckRetryGateway
)

// isRetryableStatus reports the gateway answers retried once: a proxy in
// front of deck-service could not reach it (502) or gave up waiting (504).
// 503 (overloaded or starting) and 500 are not retried: the same request
// would meet the same state.
func isRetryableStatus(statusCode int) bool {
	return statusCode == http.StatusBadGateway || statusCode == http.StatusGatewayTimeout
}

// deckAttemptError is the error postEncoded returns for a failed
// deck-service HTTP attempt. counted reports that the attempt was already
// counted against the target's circuit breaker, so the command does not
// count it again (see recordCommandFailure). unreachable reports a
// connection-level failure (upstream.ConnTrace.NeverProcessed): the target
// never got the request, so the command may move to another target.
// retriesSkipped reports that same-target retries were left out because the
// execution was set to fail over (remoteExecution.failover); a command that
// cannot fail over after all repeats on that target with full retries.
type deckAttemptError struct {
	err            error
	counted        bool
	unreachable    bool
	retriesSkipped bool
}

func (e *deckAttemptError) Error() string { return e.err.Error() }
func (e *deckAttemptError) Unwrap() error { return e.err }

// isDeckTargetUnreachable reports an error whose last attempt never reached
// its target.
func isDeckTargetUnreachable(err error) bool {
	attemptErr, ok := errors.AsType[*deckAttemptError](err)
	return ok && attemptErr.unreachable
}

// deckRetriesSkipped reports an unreachable-target error whose same-target
// retries were skipped for a failover.
func deckRetriesSkipped(err error) bool {
	attemptErr, ok := errors.AsType[*deckAttemptError](err)
	return ok && attemptErr.unreachable && attemptErr.retriesSkipped
}

// deckRetryCeiling is the longest wait before retry n (n >= 1):
// base doubled per retry, capped at deckRetryMaxBackoffFactor * base.
func deckRetryCeiling(base time.Duration, n int) time.Duration {
	if base <= 0 {
		return 0
	}
	limit := base * deckRetryMaxBackoffFactor
	wait := base
	for i := 1; i < n && wait < limit; i++ {
		wait *= 2
	}
	return min(wait, limit)
}

// deckRetryBackoff is the wait before retry n: drawn by jitter (which
// returns a value in [0, k)) from the upper half of deckRetryCeiling, so
// commands that failed together do not retry in lockstep.
func deckRetryBackoff(base time.Duration, n int, jitter func(int64) int64) time.Duration {
	ceiling := deckRetryCeiling(base, n)
	half := ceiling / 2
	if half <= 0 || jitter == nil {
		return ceiling
	}
	return ceiling - half + time.Duration(jitter(int64(half)+1))
}

// retryFitsDeadline reports that ctx stays live through wait: a retry that
// can only start after the caller's deadline is not worth waiting for.
func retryFitsDeadline(ctx context.Context, wait time.Duration) bool {
	deadline, ok := ctx.Deadline()
	return !ok || time.Until(deadline) > wait
}

func (r *RemoteDeckRecommender) postJSON(ctx context.Context, exec *remoteExecution, path string, requestBody any, responseBody any) error {
	ctx = normalizeRecommendContext(ctx)
	finishEncode := commandtrace.MeasureOperation(ctx, "deck.encode")
	body, err := json.Marshal(requestBody)
	finishEncode()
	if err != nil {
		return err
	}
	return r.postEncoded(ctx, exec, path, body, "application/json", "deck request", responseBody)
}

func (r *RemoteDeckRecommender) postBinary(ctx context.Context, exec *remoteExecution, path string, payload []byte, responseBody any) error {
	ctx = normalizeRecommendContext(ctx)
	return r.postEncoded(ctx, exec, path, payload, "application/octet-stream", "deck binary request", responseBody)
}

// deckPostOutcome is one attempt's result. done ends the call with err;
// otherwise retry says which retry the failure allows. breaker reports a
// failure that counts against the target's circuit breaker (a transport
// failure or a 5xx other than a rewarm request).
type deckPostOutcome struct {
	err     error
	done    bool
	retry   deckRetryKind
	breaker bool
}

// postEncoded sends one POST to exec's target. Only failures that never
// reached the target are retried there, up to maxRetries times, plus one
// retry of a 502/504 answer; client timeouts, the caller's deadline, 503 and
// other 5xx end the call. Retries wait an exponential backoff with jitter and
// are not started when the wait would outlast ctx's deadline. With
// exec.failover set, a connection-level failure is returned at once so the
// command can move to another target. Every failed attempt that counts
// against the circuit breaker is recorded on the target as it happens.
func (r *RemoteDeckRecommender) postEncoded(ctx context.Context, exec *remoteExecution, path string, payload []byte, contentType, logLabel string, responseBody any) error {
	baseURL := exec.BaseURL()
	if strings.TrimSpace(baseURL) == "" {
		return deckTagged(upstreamerr.KindNotConfigured, fmt.Errorf("deck-service target base_url is empty"))
	}
	gatewayRetried := false
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		outcome := r.executeDeckPostAttempt(ctx, baseURL, path, payload, contentType, logLabel, attempt, responseBody)
		if outcome.breaker && exec.state != nil {
			r.recordFailure(exec.state)
		}
		if outcome.done || !r.allowDeckRetry(exec, outcome.retry, attempt, &gatewayRetried) {
			skipped := outcome.retry == deckRetryConnect && exec.failover && attempt < r.maxRetries
			return finishDeckPost(outcome, skipped)
		}
		wait := deckRetryBackoff(r.retryWaitTime, attempt+1, rand.Int64N)
		if !retryFitsDeadline(ctx, wait) {
			return finishDeckPost(outcome, false)
		}
		if err := waitForDeckRetry(ctx, wait); err != nil {
			return err
		}
		r.logger.DebugContext(ctx, logLabel+" retrying",
			"upstream", deckServiceName, "upstream_path", path,
			"attempt", attempt+1, "max_retries", r.maxRetries,
			"connection_failure", outcome.retry == deckRetryConnect)
	}
}

// allowDeckRetry decides whether a failed attempt is sent again to the
// same target.
func (r *RemoteDeckRecommender) allowDeckRetry(exec *remoteExecution, kind deckRetryKind, attempt int, gatewayRetried *bool) bool {
	if attempt >= r.maxRetries {
		return false
	}
	switch kind {
	case deckRetryConnect:
		return !exec.failover
	case deckRetryGateway:
		if *gatewayRetried {
			return false
		}
		*gatewayRetried = true
		return true
	default:
		return false
	}
}

// finishDeckPost returns the call's final error, marked as a
// deckAttemptError when the attempt counted against the breaker or never
// reached the target.
func finishDeckPost(outcome deckPostOutcome, retriesSkipped bool) error {
	if outcome.err == nil || (!outcome.breaker && outcome.retry != deckRetryConnect) {
		return outcome.err
	}
	unreachable := outcome.retry == deckRetryConnect
	return &deckAttemptError{err: outcome.err, counted: outcome.breaker, unreachable: unreachable, retriesSkipped: unreachable && retriesSkipped}
}

// executeDeckPostAttempt sends one POST. A JSON body goes out zstd-encoded
// once the target has advertised support; if the target then refuses the
// encoding (415) zstd is withdrawn and the same attempt resends identity.
func (r *RemoteDeckRecommender) executeDeckPostAttempt(ctx context.Context, baseURL, path string, payload []byte, contentType, logLabel string, attempt int, responseBody any) deckPostOutcome {
	body, coding := r.coding.PrepareBody(baseURL, contentType, payload)
	outcome, refused := r.sendDeckPost(ctx, baseURL, path, body, coding, contentType, logLabel, attempt, responseBody)
	if !refused {
		return outcome
	}
	r.coding.Reject(baseURL)
	r.logger.InfoContext(ctx, logLabel+" refused zstd body; resending identity",
		"upstream", deckServiceName, "upstream_path", path)
	outcome, _ = r.sendDeckPost(ctx, baseURL, path, payload, "", contentType, logLabel, attempt, responseBody)
	return outcome
}

func (r *RemoteDeckRecommender) sendDeckPost(ctx context.Context, baseURL, path string, payload []byte, coding, contentType, logLabel string, attempt int, responseBody any) (deckPostOutcome, bool) {
	httpCtx, timing := upstreamcall.Start(ctx)
	httpCtx, trace := upstream.WithConnTrace(httpCtx)
	req, err := http.NewRequestWithContext(httpCtx, http.MethodPost, baseURL+path, bytes.NewReader(payload))
	if err != nil {
		return deckPostOutcome{err: err, done: true}, false
	}
	req.Header.Set("Content-Type", contentType)
	r.setAdminAuthorization(req.Header, path)
	httpcoding.SetRequestHeaders(req.Header, coding)
	start := time.Now()
	finishHTTP := commandtrace.MeasureOperation(ctx, deckHTTPStage)
	call := upstreamcall.Call{Op: deckHTTPStage, Target: r.targetNameFor(baseURL), Path: path, RequestBytes: len(payload)}
	resp, err := r.client.Do(req)
	if err != nil {
		finishHTTP()
		call.Err = err
		upstreamcall.Record(ctx, timing, time.Now(), call)
		return r.deckTransportError(ctx, path, logLabel, attempt, time.Since(start), err, trace.NeverProcessed(err)), false
	}
	r.coding.Observe(baseURL, resp.Header)
	body, truncated, readErr := readDeckResponseBody(resp.Body)
	resp.Body.Close()
	finishHTTP()
	call.StatusCode, call.ResponseBytes, call.Node, call.Err = resp.StatusCode, len(body), resp.Header.Get(upstreamcall.NodeHeader), readErr
	upstreamcall.Record(ctx, timing, time.Now(), call)
	if readErr != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return deckPostOutcome{err: ctxErr, done: true}, false
		}
		// The target answered; repeating the request would repeat its work.
		return deckPostOutcome{err: upstreamerr.Transport(upstreamerr.ServiceDeck, "", readErr), done: true, breaker: true}, false
	}
	if truncated {
		return deckPostOutcome{err: deckTagged(upstreamerr.KindBadResponse, fmt.Errorf("deck-service response exceeded %d bytes", maxDeckResponseBodyBytes)), done: true}, false
	}
	if httpcoding.RefusedEncoding(resp.StatusCode, coding) {
		return deckPostOutcome{}, true
	}
	body, err = httpcoding.DecodeBody(resp.Header.Get("Content-Encoding"), body, maxDeckResponseBodyBytes)
	if err != nil {
		return deckPostOutcome{err: deckTagged(upstreamerr.KindBadResponse, fmt.Errorf("deck-service response: %w", err)), done: true}, false
	}
	return r.handleDeckPostResponse(ctx, path, logLabel, attempt, time.Since(start), resp.StatusCode, body, responseBody), false
}

// targetNameFor names the configured target behind baseURL for call
// attribution; there are only a handful of targets.
func (r *RemoteDeckRecommender) targetNameFor(baseURL string) string {
	for _, state := range r.targetStates {
		if state != nil && state.target.BaseURL == baseURL {
			return state.target.Name
		}
	}
	return ""
}

// deckTransportError is the outcome of an attempt that got no response.
// Only a connection-level failure (unreachable: the target never got the
// request) may be retried; a timeout after the connection was made (the
// client timeout included) is not, since the target may still be computing.
func (r *RemoteDeckRecommender) deckTransportError(ctx context.Context, path, logLabel string, attempt int, elapsed time.Duration, err error, unreachable bool) deckPostOutcome {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return deckPostOutcome{err: ctxErr, done: true}
	}
	r.logger.WarnContext(ctx, logLabel+" failed",
		"upstream", deckServiceName, "upstream_path", path, "attempt", attempt,
		"duration_ms", commandtrace.Milliseconds(elapsed), "error_type", fmt.Sprintf("%T", err),
		"connection_failure", unreachable)
	outcome := deckPostOutcome{err: upstreamerr.Transport(upstreamerr.ServiceDeck, "", err), breaker: true}
	if unreachable {
		outcome.retry = deckRetryConnect
	} else {
		outcome.done = true
	}
	return outcome
}

func (r *RemoteDeckRecommender) handleDeckPostResponse(ctx context.Context, path, logLabel string, attempt int, elapsed time.Duration, statusCode int, body []byte, responseBody any) deckPostOutcome {
	if statusCode >= http.StatusOK && statusCode < http.StatusMultipleChoices {
		r.logger.DebugContext(ctx, logLabel+" completed",
			"upstream", deckServiceName, "upstream_path", path,
			"status_code", statusCode, "duration_ms", commandtrace.Milliseconds(elapsed))
		if responseBody == nil || len(body) == 0 {
			return deckPostOutcome{done: true}
		}
		finishDecode := commandtrace.MeasureOperation(ctx, "deck.decode")
		err := json.Unmarshal(body, responseBody)
		finishDecode()
		return deckPostOutcome{err: err, done: true}
	}
	err := parseRemoteHTTPError(statusCode, body)
	r.logger.WarnContext(ctx, logLabel+" returned non-success status",
		"upstream", deckServiceName,
		"upstream_path", path,
		"attempt", attempt,
		"status_code", statusCode,
		"duration_ms", commandtrace.Milliseconds(elapsed),
		"response_bytes", len(body),
	)
	if isMissingUserdataHashError(err) {
		return deckPostOutcome{err: err, done: true}
	}
	breaker := statusCode >= http.StatusInternalServerError && !shouldRewarmRemoteService(err)
	if isRetryableStatus(statusCode) {
		return deckPostOutcome{err: err, retry: deckRetryGateway, breaker: breaker}
	}
	return deckPostOutcome{err: err, done: true, breaker: breaker}
}

func parseRemoteHTTPError(statusCode int, payload []byte) error {
	if len(payload) > maxDeckErrorBodyBytes {
		payload = payload[:maxDeckErrorBodyBytes]
	}
	var remoteErr remoteErrorResponse
	if json.Unmarshal(payload, &remoteErr) == nil && strings.TrimSpace(remoteErr.Error) != "" {
		return &remoteJSONError{RemoteError{StatusCode: statusCode, Message: remoteErr.Error}}
	}
	return &RemoteError{StatusCode: statusCode, Message: strings.TrimSpace(string(payload))}
}

func readDeckResponseBody(body io.Reader) ([]byte, bool, error) {
	payload, err := io.ReadAll(io.LimitReader(body, maxDeckResponseBodyBytes+1))
	if err != nil {
		return nil, false, err
	}
	if len(payload) > maxDeckResponseBodyBytes {
		return payload[:maxDeckResponseBodyBytes], true, nil
	}
	return payload, false, nil
}

func (r *RemoteDeckRecommender) healthCheck(ctx context.Context, baseURL string) bool {
	if r == nil || r.client == nil || strings.TrimSpace(baseURL) == "" {
		return false
	}

	ctx, cancel := context.WithTimeout(normalizeRecommendContext(ctx), circuitBreakerHealthCheckTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/health", nil)
	if err != nil {
		return false
	}

	finishHTTP := commandtrace.MeasureOperation(ctx, deckHTTPStage)
	resp, err := r.client.Do(req)
	finishHTTP()
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	r.coding.Observe(baseURL, resp.Header)
	return resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices
}

func waitForDeckRetry(ctx context.Context, wait time.Duration) error {
	ctx = normalizeRecommendContext(ctx)
	finishWait := commandtrace.MeasureOperation(ctx, "deck.retry_wait")
	defer finishWait()
	if wait <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func buildMultipartPayload(ctx context.Context, segments ...[]byte) []byte {
	finishCompress := commandtrace.MeasureOperation(ctx, "deck.compress")
	defer finishCompress()
	var raw bytes.Buffer
	for _, segment := range segments {
		if err := binary.Write(&raw, binary.BigEndian, uint32(len(segment))); err != nil {
			return nil
		}
		if _, err := raw.Write(segment); err != nil {
			return nil
		}
	}

	return deckZstdEncoder.EncodeAll(raw.Bytes(), nil)
}

// deckAdminPathPrefix is the route prefix deck-service guards with
// DECK_ADMIN_TOKEN.
const deckAdminPathPrefix = "/update/"

// setAdminAuthorization adds the configured bearer token to deck-service
// admin calls only, so the token never travels with recommend traffic.
func (r *RemoteDeckRecommender) setAdminAuthorization(header http.Header, path string) {
	if r.adminToken == "" || !strings.HasPrefix(path, deckAdminPathPrefix) {
		return
	}
	header.Set("Authorization", "Bearer "+r.adminToken)
}
