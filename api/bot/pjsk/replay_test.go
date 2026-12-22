package pjsk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"
	"time"

	"haruki-cloud/internal/onebot11"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func noncesKeyHashForTest(nonce string) string {
	sum := sha256.Sum256([]byte(nonce))
	return hex.EncodeToString(sum[:])
}

type fakeNonceStore struct {
	seen map[string]bool
	err  error
}

func (s *fakeNonceStore) storeNonce(_ context.Context, key string, _ time.Duration) (bool, error) {
	if s.err != nil {
		return false, s.err
	}
	if s.seen == nil {
		s.seen = make(map[string]bool)
	}
	if s.seen[key] {
		return false, nil
	}
	s.seen[key] = true
	return true, nil
}

func replayTestRequest(nonce string, timestamp int64) BotCommandRequest {
	request := BotCommandRequest{
		Platform:        "qq",
		PlatformUserID:  "user-1",
		PlatformGroupID: "group-1",
		SelfID:          "bot-self",
		Server:          "jp",
		NotifyEmpty:     true,
		MatchedCommand:  "/查卡",
		Message:         onebot11.Message{onebot11.Text("/test replay-guard")},
	}
	request.Nonce = nonce
	request.Timestamp = timestamp
	return request
}

func newTestReplayGuard(store nonceStore, requireNonce bool, now time.Time) *replayGuard {
	return &replayGuard{
		nonces:       store,
		window:       defaultReplayWindow,
		requireNonce: requireNonce,
		now:          func() time.Time { return now },
	}
}

func TestReplayGuardNilAndMissingFieldsAreLenient(t *testing.T) {
	var nilGuard *replayGuard
	if !nilGuard.allow(context.Background(), "", replayTestRequest("", 0)) {
		t.Fatal("nil guard must allow everything")
	}

	guard := newTestReplayGuard(&fakeNonceStore{}, false, time.Now())
	if !guard.allow(context.Background(), "", replayTestRequest("", 0)) {
		t.Fatal("lenient guard must allow a request without nonce fields")
	}
	if !guard.allow(context.Background(), "", replayTestRequest("nonce-without-timestamp", 0)) {
		t.Fatal("lenient guard must allow a nonce without timestamp (incomplete fields)")
	}
}

func TestReplayGuardStrictRejectsMissingNonce(t *testing.T) {
	guard := newTestReplayGuard(&fakeNonceStore{}, true, time.Now())
	if guard.allow(context.Background(), "", replayTestRequest("", 0)) {
		t.Fatal("strict guard must reject a request without nonce fields")
	}
	now := time.Now()
	if !guard.allow(context.Background(), "", replayTestRequest("fresh-nonce-0123456789abcdef", now.Unix())) {
		t.Fatal("strict guard must allow a valid nonce")
	}
}

func TestReplayGuardRejectsTimestampOutsideWindow(t *testing.T) {
	now := time.Date(2026, time.August, 26, 12, 0, 0, 0, time.UTC)
	guard := newTestReplayGuard(&fakeNonceStore{}, false, now)

	stale := now.Add(-defaultReplayWindow - time.Minute).Unix()
	if guard.allow(context.Background(), "", replayTestRequest("stale-nonce-0123456789abcdef", stale)) {
		t.Fatal("timestamp older than the window must be rejected")
	}
	future := now.Add(defaultReplayWindow + time.Minute).Unix()
	if guard.allow(context.Background(), "", replayTestRequest("future-nonce-0123456789abcdef", future)) {
		t.Fatal("timestamp beyond the window in the future must be rejected")
	}
	edge := now.Add(-defaultReplayWindow + time.Second).Unix()
	if !guard.allow(context.Background(), "", replayTestRequest("edge-nonce-0123456789abcdef", edge)) {
		t.Fatal("timestamp inside the window must be accepted")
	}
}

func TestReplayGuardNonceIsSingleUse(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })

	guard := newReplayGuard(client, 0, false, nil)
	request := replayTestRequest("single-use-nonce-0123456789abcdef", time.Now().Unix())
	if !guard.allow(context.Background(), "", request) {
		t.Fatal("first use of a nonce must be accepted")
	}
	if guard.allow(context.Background(), "", request) {
		t.Fatal("second use of the same nonce must be rejected as a replay")
	}
	// The stored nonce lives for twice the window plus a small margin, so by
	// the time it expires the timestamp check rejects the request instead,
	// even for a request stamped up to one window in the future.
	if ttl, want := server.TTL("haruki:bot:nonce:"+noncesKeyHashForTest(request.Nonce)), 2*defaultReplayWindow+nonceTTLMargin; ttl != want {
		t.Fatalf("nonce TTL = %v, want %v", ttl, want)
	}
}

func TestReplayGuardFailsOpenOnStoreError(t *testing.T) {
	guard := newTestReplayGuard(&fakeNonceStore{err: errors.New("redis down")}, true, time.Now())
	if !guard.allow(context.Background(), "", replayTestRequest("any-nonce-0123456789abcdef", time.Now().Unix())) {
		t.Fatal("store errors must fail open")
	}
}

func TestReplayGuardAllowIfPresentChecksOnlySuppliedFields(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	guard := newTestReplayGuard(&fakeNonceStore{}, true, now)
	ctx := context.Background()
	if !guard.allowIfPresent(ctx, "bot", 0, "") {
		t.Fatal("a request without replay fields must pass even when the guard requires them")
	}
	if !guard.allowIfPresent(ctx, "bot", now.Unix(), "push-nonce") {
		t.Fatal("fresh nonce rejected")
	}
	if guard.allowIfPresent(ctx, "bot", now.Unix(), "push-nonce") {
		t.Fatal("reused nonce accepted")
	}
	if guard.allowIfPresent(ctx, "bot", now.Add(-time.Hour).Unix(), "other-nonce") {
		t.Fatal("stale timestamp accepted")
	}
	var nilGuard *replayGuard
	if !nilGuard.allowIfPresent(ctx, "bot", now.Unix(), "push-nonce") {
		t.Fatal("nil guard must allow everything")
	}
}

// A future-dated request stays fresh until timestamp+window, which can be up
// to 2×window after its first use. The nonce must be remembered that long.
func TestReplayGuardRemembersFutureDatedNonceForWholeFreshness(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })

	start := time.Unix(1_700_000_000, 0)
	current := start
	guard := newReplayGuard(client, defaultReplayWindow, true, nil)
	guard.now = func() time.Time { return current }
	ctx := context.Background()

	// Client clock runs ahead by almost the full window.
	request := replayTestRequest("future-dated-nonce-0123456789", start.Add(defaultReplayWindow-time.Second).Unix())
	if !guard.allow(ctx, "bot", request) {
		t.Fatal("fresh future-dated request rejected")
	}
	key := "haruki:bot:nonce:" + noncesKeyHashForTest(request.Nonce)
	if ttl := server.TTL(key); ttl < 2*defaultReplayWindow {
		t.Fatalf("nonce TTL = %v, want at least %v", ttl, 2*defaultReplayWindow)
	}

	// Just past the old nonce lifetime the timestamp is still inside the window.
	elapsed := defaultReplayWindow + time.Second
	server.FastForward(elapsed)
	current = start.Add(elapsed)
	if guard.allow(ctx, "bot", request) {
		t.Fatal("future-dated request replayed after the nonce would have expired")
	}
}

// Freshness is judged on whole seconds and the bound itself is accepted: a
// request stamped exactly now+window is still fresh at now+2×window. The nonce
// must survive past that point, so a replay there is still rejected.
func TestReplayGuardRejectsReplayAtExactWindowBoundary(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })

	start := time.Unix(1_700_000_000, 0)
	current := start
	guard := newReplayGuard(client, defaultReplayWindow, true, nil)
	guard.now = func() time.Time { return current }
	ctx := context.Background()

	request := replayTestRequest("boundary-nonce-0123456789", start.Add(defaultReplayWindow).Unix())
	if !guard.allow(ctx, "bot", request) {
		t.Fatal("request on the upper freshness bound rejected")
	}

	elapsed := 2 * defaultReplayWindow
	server.FastForward(elapsed)
	current = start.Add(elapsed)
	if guard.allow(ctx, "bot", request) {
		t.Fatal("request replayed at the lower freshness bound after its nonce expired")
	}
}
