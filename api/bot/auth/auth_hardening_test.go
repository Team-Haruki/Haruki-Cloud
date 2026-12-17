package auth

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"haruki-cloud/internal/core/buildpolicy"
	"haruki-cloud/internal/core/crypto"
	"haruki-cloud/internal/core/secevent"
	json "haruki-cloud/internal/jsonutil"
	"haruki-cloud/internal/middleware/secure"

	"github.com/alicebob/miniredis/v2"
	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
	noiseMP "github.com/shamaton/msgpack/v3"
)

// proxiedAuthV3App mounts the AuthV3 route behind a trusted proxy header so a
// test can choose the source address of each login.
func (e *authV3TestEnv) proxiedAuthV3App() *fiber.App {
	app := fiber.New(fiber.Config{
		ProxyHeader:        fiber.HeaderXForwardedFor,
		EnableIPValidation: true,
		TrustProxy:         true,
		TrustProxyConfig:   fiber.TrustProxyConfig{Proxies: []string{"0.0.0.0"}},
	})
	registerAuthV3Routes(app, NewUserHandler(e.svc), secure.Config{KeyRing: e.ring}, nil)
	return app
}

// sendFrom performs one AuthV3 round trip on app from sourceIP for botStr.
func (e *authV3TestEnv) sendFrom(t *testing.T, app *fiber.App, sourceIP, botStr string, payload AuthPayloadV3) (int, []byte) {
	t.Helper()
	initiator, err := crypto.NewInitiator(e.current.Public)
	if err != nil {
		t.Fatalf("NewInitiator: %v", err)
	}
	plain, err := noiseMP.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	ciphertext, err := initiator.EncryptPacket(plain)
	if err != nil {
		t.Fatalf("encrypt payload: %v", err)
	}
	request := httptest.NewRequest(http.MethodPost, AuthV3RouteBase+"/"+botStr+"/auth", bytes.NewReader(ciphertext))
	if sourceIP != "" {
		request.Header.Set(fiber.HeaderXForwardedFor, sourceIP)
	}
	response, err := app.Test(request, fiber.TestConfig{Timeout: 10 * time.Second, FailOnTimeout: true})
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	decrypted, err := initiator.DecryptPacket(body)
	if err != nil {
		t.Fatalf("decrypt response (status %d): %v", response.StatusCode, err)
	}
	return response.StatusCode, decrypted
}

// S3: junk logins from one address must not exhaust the bot's own quota at
// another address.
func TestAuthV3RateLimitIsPerSourceAndBot(t *testing.T) {
	env := newAuthV3TestEnv(t)
	app := env.proxiedAuthV3App()

	for i := 0; i < RateLimitAuth; i++ {
		junk := env.basePayload(t)
		junk.Credential = "not-a-credential"
		if status, body := env.sendFrom(t, app, "203.0.113.7", env.botStr, junk); status != fiber.StatusBadRequest {
			t.Fatalf("junk %d: status %d body %q", i, status, body)
		}
	}
	if status, body := env.sendFrom(t, app, "203.0.113.7", env.botStr, env.basePayload(t)); status != fiber.StatusTooManyRequests || string(body) != ErrRateLimitExceeded {
		t.Fatalf("attacker over limit: status %d body %q", status, body)
	}
	if status, body := env.sendFrom(t, app, "198.51.100.20", env.botStr, env.basePayload(t)); status != fiber.StatusOK {
		t.Fatalf("legitimate source locked out by another address: status %d body %q", status, body)
	}
}

func TestAuthRateLimitIdentifier(t *testing.T) {
	if got := authRateLimitIdentifier("203.0.113.7", "30042042"); got != "203.0.113.7:30042042" {
		t.Fatalf("identifier = %q", got)
	}
	if got := authRateLimitIdentifier("", "30042042"); got != "30042042" {
		t.Fatalf("identifier without source = %q", got)
	}
}

// S3: an unknown bot and every kind of bad credential get one reply, so the
// response does not reveal which bot ids exist. The security event keeps the
// specific cause.
func TestAuthV3CredentialFailuresShareOneReply(t *testing.T) {
	env := newAuthV3TestEnv(t)
	reporter := &recordingReporter{}
	env.svc.WithSecurityReporter(reporter)
	app := env.proxiedAuthV3App()

	const unknownBot = "30049999"
	unknown := env.basePayload(t)
	unknown.BotID = unknownBot
	unknown.Path = AuthV3RouteBase + "/" + unknownBot + "/auth"
	unknown.Credential = signTestCredential(t, unknownBot, "anything")

	forged := env.basePayload(t)
	forged.Credential = "eyJhbGciOiJIUzI1NiJ9.eyJib3RfaWQiOiIxIn0.forged"

	otherBot := env.basePayload(t)
	otherBot.Credential = signTestCredential(t, "30040000", "v3-credential-value")

	wrong := env.basePayload(t)
	wrong.Credential = signTestCredential(t, env.botStr, "not-the-credential")

	cases := []struct {
		name    string
		botStr  string
		payload AuthPayloadV3
		reason  string
	}{
		{"unknown bot", unknownBot, unknown, "unknown bot"},
		{"forged token", env.botStr, forged, "invalid credential token"},
		{"token for another bot", env.botStr, otherBot, "credential issued to another bot"},
		{"wrong credential", env.botStr, wrong, "credential mismatch"},
	}
	for i, tc := range cases {
		// Distinct sources keep the per-source rate limit out of the way.
		status, body := env.sendFrom(t, app, fmt.Sprintf("192.0.2.%d", i+1), tc.botStr, tc.payload)
		if status != fiber.StatusBadRequest || string(body) != ErrAuthFailed {
			t.Fatalf("%s: status %d body %q, want 400 %q", tc.name, status, body, ErrAuthFailed)
		}
		reporter.mu.Lock()
		last := reporter.events[len(reporter.events)-1]
		reporter.mu.Unlock()
		if last.Kind != secevent.KindAuthFailed || last.Reason != tc.reason {
			t.Fatalf("%s: event = %+v, want reason %q", tc.name, last, tc.reason)
		}
	}
}

// A database failure is the server's fault: 500, not a credential rejection
// that would count toward the login IP ban.
func TestAuthenticateBotDatabaseErrorIsServerError(t *testing.T) {
	env := newAuthV3TestEnv(t)
	_ = env.client.Close()
	_, authErr := NewUserHandler(env.svc).authenticateBot(context.Background(), env.botID, env.botStr, env.credJWT)
	if authErr == nil || authErr.status != fiber.StatusInternalServerError {
		t.Fatalf("authErr = %+v, want 500", authErr)
	}
}

type ttlRecordingStore struct {
	*memoryRedisStore
	ttl map[string]time.Duration
}

func (s *ttlRecordingStore) Expire(_ context.Context, key string, ttl time.Duration) error {
	s.ttl[key] = ttl
	return nil
}

// S11: a timestamp is fresh within now±window, so a future-dated login is
// still fresh up to 2×window after its first use; the nonce must last that
// long.
func TestConsumeNonceV3OutlivesTimestampWindow(t *testing.T) {
	store := &ttlRecordingStore{memoryRedisStore: newMemoryRedisStore(), ttl: map[string]time.Duration{}}
	svc := NewUserServiceWithDependencies(nil, store)
	fresh, err := svc.consumeNonceV3(context.Background(), "30042042", "00112233445566778899aabbccddeeff")
	if err != nil || !fresh {
		t.Fatalf("consumeNonceV3 = %v, %v", fresh, err)
	}
	key := fmt.Sprintf(RedisKeyNonceV3, "30042042", "00112233445566778899aabbccddeeff")
	// Freshness is judged on whole seconds with the bound accepted, so the
	// nonce must outlive 2×window by more than the one-second truncation slack.
	if got, want := store.ttl[key], 2*MaxAuthTimestampAge*time.Second+time.Second; got <= want {
		t.Fatalf("nonce TTL = %v, want more than %v", got, want)
	}
}

// S11 boundary: a login stamped exactly now+window is accepted, and at
// now+2×window (whole seconds) its timestamp sits exactly on the lower bound
// and is still fresh. Its nonce must still be remembered then.
func TestConsumeNonceV3RejectsReplayAtWindowBoundary(t *testing.T) {
	mini := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	svc := NewUserServiceWithDependencies(nil, newRedisKVStore(client))
	ctx := context.Background()
	const nonce = "00112233445566778899aabbccddeeff"

	if fresh, err := svc.consumeNonceV3(ctx, "30042042", nonce); err != nil || !fresh {
		t.Fatalf("first consumeNonceV3 = %v, %v", fresh, err)
	}
	mini.FastForward(2 * MaxAuthTimestampAge * time.Second)
	if fresh, err := svc.consumeNonceV3(ctx, "30042042", nonce); err != nil || fresh {
		t.Fatalf("replay at the window boundary: consumeNonceV3 = %v, %v, want replay", fresh, err)
	}
}

// S12: verify-session applies the same in-session revocation as the command
// and manifest routes.
func TestVerifySessionAppliesBuildPolicyRevocation(t *testing.T) {
	env := newAuthV3TestEnv(t)
	status, body := env.send(t, env.current, "", env.basePayload(t))
	if status != fiber.StatusOK {
		t.Fatalf("login: status %d body %q", status, body)
	}
	var login AuthResponseV3
	if err := noiseMP.Unmarshal(body, &login); err != nil {
		t.Fatalf("decode login: %v", err)
	}
	verify := func() InternalVerifyResponse {
		t.Helper()
		resp := sendJSONRequest(t, env.app, http.MethodPost, "/internal/bot/verify-session",
			fmt.Sprintf(`{"bot_id":"%s","session_token":"%s"}`, env.botStr, login.SessionToken),
			map[string]string{"Authorization": "Bearer internal-test"})
		var out InternalVerifyResponse
		if err := json.Unmarshal(resp.Data, &out); err != nil {
			t.Fatalf("decode verify: %v", err)
		}
		return out
	}

	reporter := &recordingReporter{}
	env.internal.WithSessionPolicy(policyStore(t, buildpolicy.ModeEnforce, releasedPolicy()), reporter)
	if got := verify(); !got.Valid {
		t.Fatalf("released build refused: %+v", got)
	}

	doc := releasedPolicy()
	doc.RevokedBots = []string{env.botStr}
	env.internal.WithSessionPolicy(policyStore(t, buildpolicy.ModeEnforce, doc), reporter)
	if got := verify(); got.Valid {
		t.Fatalf("revoked bot still valid: %+v", got)
	}
	if ev := reporter.find(secevent.KindSessionRevoked); ev == nil || !ev.Enforced || ev.BotID != env.botStr || ev.BuildID != "build-abc123" {
		t.Fatalf("session_revoked event = %+v", ev)
	}

	// Log-only reports but keeps the session valid.
	env.internal.WithSessionPolicy(policyStore(t, buildpolicy.ModeLogOnly, doc), reporter)
	if got := verify(); !got.Valid {
		t.Fatalf("log-only must keep the session: %+v", got)
	}
}
