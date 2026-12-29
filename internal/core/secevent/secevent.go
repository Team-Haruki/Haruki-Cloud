// Package secevent is the single funnel for security-relevant events on the
// bot API (failed logins, replays, rejected builds, credential anomalies).
// Every event is logged with a stable shape; occurrences are counted per bot
// or source inside a window and crossing the threshold raises one alert
// (ERROR log plus an optional webhook POST) so an operator can revoke the
// bot, build or source quickly.
package secevent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// Kind identifies the event class.
type Kind string

const (
	// KindAuthFailed is a login with a bad credential, bot id or payload.
	KindAuthFailed Kind = "auth_failed"
	// KindReplayDetected is a reused nonce on login or a command request.
	KindReplayDetected Kind = "replay_detected"
	// KindRateLimited is a login refused by the per-bot rate limit.
	KindRateLimited Kind = "rate_limited"
	// KindBuildRejected is a login that failed the build policy (reported
	// under log-only, rejected under enforce; see Event.Enforced).
	KindBuildRejected Kind = "build_rejected"
	// KindSessionRevoked is an active session refused by a policy revocation.
	KindSessionRevoked Kind = "session_revoked"
	// KindLoginSourceChanged is a successful login from a different IP than
	// the previous one for the same bot.
	KindLoginSourceChanged Kind = "login_source_changed"
	// KindClientChanged is a successful login with a different client
	// version or build_id than the previous one for the same bot.
	KindClientChanged Kind = "client_changed"
	// KindPolicyUnavailable means the build policy could not be loaded and
	// logins were admitted fail-open.
	KindPolicyUnavailable Kind = "policy_unavailable"
	// KindIPBanned is a source address banned from AuthV3 login after too
	// many failures. It alerts on every occurrence (see Event.Alert).
	KindIPBanned Kind = "ip_banned"
	// The build proof of a login (docs/build-policy.cn.md) is not there, is not
	// one of the build, shows changed client code, comes with run signals, or
	// could not be checked.
	// These alert once a day (see Event.Daily).
	KindProofMissing     Kind = "proof_missing"
	KindProofInvalid     Kind = "proof_invalid"
	KindProofTampered    Kind = "proof_tampered"
	KindProofFlagged     Kind = "proof_flagged"
	KindProofUnavailable Kind = "proof_unavailable"
	// KindDecoyHit is a request that used a decoy of the build policy.
	// KindDecoyIgnored is a decoy that does not work, because a command has its
	// path. Both alert once a day.
	KindDecoyHit     Kind = "decoy_hit"
	KindDecoyIgnored Kind = "decoy_ignored"
)

// Event is one occurrence. BotID is the counting subject when set, else
// SourceIP.
type Event struct {
	Kind          Kind
	BotID         string
	BuildID       string
	ClientVersion string
	SourceIP      string
	Reason        string
	// Enforced tells whether the request was actually rejected.
	Enforced bool
	// Alert, when set, raises an alert for this one event without counting
	// it against the threshold; its numbers replace the monitor's.
	Alert *AlertDetail
	// Daily, when set, alerts on the first event of the day instead of
	// counting against the threshold. It is for what matters even once and
	// happens too seldom to add up: a bot logs in about twice an hour.
	Daily *DailyAlert
}

// DailyAlert limits the alerts of a kind to one per Subject and UTC day.
type DailyAlert struct {
	Subject string
	// Group is what many subjects can fail with at once, such as a build.
	// After GroupLimit alerts of a group one more says so, and the rest of the
	// day is silent. 0 means no limit.
	Group      string
	GroupLimit int
}

// AlertDetail carries the numbers of an event that is already the result of
// its own threshold (an IP ban): the failures that triggered it, the
// threshold and window they were counted against, the ban length and the
// bots seen in the window.
type AlertDetail struct {
	Count       int64
	Threshold   int
	Window      time.Duration
	BanDuration time.Duration
	BotIDs      []string
}

// Reporter receives events. Implementations must be safe for concurrent use.
type Reporter interface {
	Report(ctx context.Context, ev Event)
}

// Report is a nil-safe helper so call sites do not need to guard an unset
// reporter.
func Report(ctx context.Context, r Reporter, ev Event) {
	if r == nil {
		return
	}
	r.Report(ctx, ev)
}

// Counter is the minimal Redis surface the monitor needs.
type Counter interface {
	Incr(ctx context.Context, key string) (int64, error)
	Expire(ctx context.Context, key string, ttl time.Duration) error
}

// Config tunes alerting.
type Config struct {
	WebhookURL string
	// WebhookToken, when set, is sent as "Authorization: Bearer <token>".
	// It is never logged.
	WebhookToken string
	Threshold    int
	Window       time.Duration
	// Node names the Cloud instance in alerts.
	Node string
}

const (
	DefaultThreshold = 5
	DefaultWindow    = 10 * time.Minute
	webhookTimeout   = 5 * time.Second
	keyPrefix        = "haruki:sec:"
)

// Monitor is the production Reporter.
type Monitor struct {
	cfg     Config
	counter Counter
	logger  *slog.Logger
	// post delivers one alert payload; replaced in tests.
	post func(ctx context.Context, payload []byte) error
	// spawn runs the delivery; synchronous in tests.
	spawn func(func())
	now   func() time.Time
}

// New builds a monitor. counter may be nil, in which case events are logged
// but never aggregated into alerts.
func New(cfg Config, counter Counter) *Monitor {
	if cfg.Threshold <= 0 {
		cfg.Threshold = DefaultThreshold
	}
	if cfg.Window <= 0 {
		cfg.Window = DefaultWindow
	}
	m := &Monitor{cfg: cfg, counter: counter, logger: slog.Default(), spawn: func(f func()) { go f() }, now: time.Now}
	client := newWebhookClient()
	m.post = func(ctx context.Context, payload []byte) error {
		return m.postWebhook(ctx, client, payload)
	}
	return m
}

// newWebhookClient never follows redirects: a 3xx is returned as is and
// counts as a failure, so the bearer token only reaches the configured host.
func newWebhookClient() *http.Client {
	return &http.Client{
		Timeout: webhookTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// webhookStatusError is a non-2xx webhook response. Only the status code is
// kept; the response body is never logged.
type webhookStatusError struct{ status int }

func (e webhookStatusError) Error() string { return fmt.Sprintf("webhook status %d", e.status) }

func (m *Monitor) postWebhook(ctx context.Context, client *http.Client, payload []byte) error {
	url := strings.TrimSpace(m.cfg.WebhookURL)
	if url == "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Haruki-Cloud-Security/1")
	if token := strings.TrimSpace(m.cfg.WebhookToken); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return webhookStatusError{status: resp.StatusCode}
	}
	return nil
}

// Report logs the event and, when the subject crosses the threshold inside
// the window, raises one alert.
func (m *Monitor) Report(ctx context.Context, ev Event) {
	if m == nil {
		return
	}
	attrs := eventAttrs(ev)
	m.logger.LogAttrs(ctx, slog.LevelWarn, "security event", attrs...)

	if ev.Alert != nil {
		m.raise(ctx, ev, attrs, ev.Alert.Count, ev.Alert.Threshold, ev.Alert.Window)
		return
	}
	if m.counter == nil {
		return
	}
	if ev.Daily != nil {
		m.reportDaily(ctx, ev, attrs)
		return
	}
	subject := ev.BotID
	if subject == "" {
		subject = ev.SourceIP
	}
	if subject == "" {
		subject = "global"
	}
	count, ok := m.count(ctx, keyPrefix+string(ev.Kind)+":"+subject, m.cfg.Window)
	if !ok || count != int64(m.cfg.Threshold) {
		return
	}
	m.raise(ctx, ev, attrs, count, m.cfg.Threshold, m.cfg.Window)
}

// count adds one to key, which is forgotten window after its first use.
func (m *Monitor) count(ctx context.Context, key string, window time.Duration) (int64, bool) {
	count, err := m.counter.Incr(ctx, key)
	if err != nil {
		m.logger.LogAttrs(ctx, slog.LevelWarn, "security event counter failed", slog.String("error_type", fmt.Sprintf("%T", err)))
		return 0, false
	}
	if count == 1 {
		_ = m.counter.Expire(ctx, key, window)
	}
	return count, true
}

const day = 24 * time.Hour

// reportDaily raises the alert of ev.Daily. The date is part of the keys, so a
// key that failed to get its expiry cannot silence the next day.
func (m *Monitor) reportDaily(ctx context.Context, ev Event, attrs []slog.Attr) {
	key := keyPrefix + "daily:" + m.now().UTC().Format(time.DateOnly) + ":" + string(ev.Kind) + ":"
	if count, ok := m.count(ctx, key+ev.Daily.Subject, 2*day); !ok || count != 1 {
		return
	}
	if ev.Daily.GroupLimit <= 0 {
		m.raise(ctx, ev, attrs, 1, 1, day)
		return
	}
	count, ok := m.count(ctx, key+"group:"+ev.Daily.Group, 2*day)
	limit := int64(ev.Daily.GroupLimit)
	if !ok || count > limit+1 {
		return
	}
	if count == limit+1 {
		ev.Reason = fmt.Sprintf("more than %d alerts of this kind for %s today, the next ones are only logged; this one: %s", limit, ev.Daily.Group, ev.Reason)
		attrs = eventAttrs(ev)
	}
	m.raise(ctx, ev, attrs, count, 1, day)
}

// raise logs one alert and posts it to the webhook.
func (m *Monitor) raise(ctx context.Context, ev Event, attrs []slog.Attr, count int64, threshold int, window time.Duration) {
	alert := alertPayload{
		Kind:          string(ev.Kind),
		BotID:         ev.BotID,
		BuildID:       ev.BuildID,
		ClientVersion: ev.ClientVersion,
		SourceIP:      ev.SourceIP,
		Reason:        ev.Reason,
		Enforced:      ev.Enforced,
		Count:         count,
		Threshold:     threshold,
		WindowSeconds: int64(window / time.Second),
		Node:          m.cfg.Node,
		Time:          time.Now().UTC().Format(time.RFC3339),
	}
	if ev.Alert != nil {
		alert.BanSeconds = int64(ev.Alert.BanDuration / time.Second)
		alert.BotIDs = ev.Alert.BotIDs
	}
	m.logger.LogAttrs(ctx, slog.LevelError, "security alert", append(attrs,
		slog.Int64("count", count),
		slog.Int("threshold", threshold),
		slog.Duration("window", window),
	)...)
	payload, err := json.Marshal(alert)
	if err != nil {
		return
	}
	m.spawn(func() {
		deliverCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), webhookTimeout)
		defer cancel()
		if err := m.post(deliverCtx, payload); err != nil {
			failAttrs := []slog.Attr{slog.String("kind", string(ev.Kind))}
			if se, ok := errors.AsType[webhookStatusError](err); ok {
				failAttrs = append(failAttrs, slog.Int("status", se.status))
			} else {
				failAttrs = append(failAttrs, slog.String("error_type", fmt.Sprintf("%T", err)))
			}
			m.logger.LogAttrs(deliverCtx, slog.LevelWarn, "security alert webhook failed", failAttrs...)
		}
	})
}

type alertPayload struct {
	Kind          string `json:"kind"`
	BotID         string `json:"bot_id,omitempty"`
	BuildID       string `json:"build_id,omitempty"`
	ClientVersion string `json:"client_version,omitempty"`
	SourceIP      string `json:"source_ip,omitempty"`
	Reason        string `json:"reason,omitempty"`
	Enforced      bool   `json:"enforced"`
	Count         int64  `json:"count"`
	Threshold     int    `json:"threshold"`
	WindowSeconds int64  `json:"window_seconds"`
	Node          string `json:"node,omitempty"`
	Time          string `json:"time"`
	// BanSeconds and BotIDs are set only on ip_banned alerts; receivers
	// that do not know them ignore them (Reason repeats both in text).
	BanSeconds int64    `json:"ban_seconds,omitempty"`
	BotIDs     []string `json:"bot_ids,omitempty"`
}

func eventAttrs(ev Event) []slog.Attr {
	attrs := []slog.Attr{
		slog.String("event", "security"),
		slog.String("kind", string(ev.Kind)),
		slog.Bool("enforced", ev.Enforced),
	}
	if ev.BotID != "" {
		attrs = append(attrs, slog.String("bot_id", ev.BotID))
	}
	if ev.BuildID != "" {
		attrs = append(attrs, slog.String("build_id", ev.BuildID))
	}
	if ev.ClientVersion != "" {
		attrs = append(attrs, slog.String("client_version", ev.ClientVersion))
	}
	if ev.SourceIP != "" {
		attrs = append(attrs, slog.String("source_ip", ev.SourceIP))
	}
	if ev.Reason != "" {
		attrs = append(attrs, slog.String("reason", ev.Reason))
	}
	if ev.Alert != nil {
		attrs = append(attrs, slog.Duration("ban_duration", ev.Alert.BanDuration))
		if len(ev.Alert.BotIDs) > 0 {
			attrs = append(attrs, slog.Any("bot_ids", ev.Alert.BotIDs))
		}
	}
	return attrs
}
