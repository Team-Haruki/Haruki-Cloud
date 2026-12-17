package pjsk

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"haruki-cloud/api"
	botelection "haruki-cloud/internal/bot/election"
	renderapp "haruki-cloud/internal/pjsk/render/app"

	"github.com/alicebob/miniredis/v2"
	"github.com/gofiber/fiber/v3"
	"github.com/golang-jwt/jwt/v5"
	"github.com/redis/go-redis/v9"
)

func routeOptionsTestRedis(t *testing.T) *redis.Client {
	t.Helper()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	return client
}

// The replay settings come from BotRouteOptions.
func TestBotReplayGuardUsesRouteOptions(t *testing.T) {
	client := routeOptionsTestRedis(t)

	guard := newBotReplayGuard(client, BotRouteOptions{})
	if guard == nil || !guard.requireNonce || guard.window != defaultReplayWindow {
		t.Fatalf("zero options guard = %+v, want nonce required and the default window", guard)
	}
	guard = newBotReplayGuard(client, BotRouteOptions{RequestNonceWindow: 90 * time.Second, AllowRequestsWithoutNonce: true})
	if guard == nil || guard.requireNonce || guard.window != 90*time.Second {
		t.Fatalf("configured guard = %+v, want nonce optional and a 90s window", guard)
	}
	if newBotReplayGuard(nil, BotRouteOptions{}) != nil {
		t.Fatal("no redis must build no replay guard")
	}
}

func TestBotCommandElectionUsesRouteOptions(t *testing.T) {
	client := routeOptionsTestRedis(t)
	guard := botelection.NewGuard(client)
	t.Cleanup(guard.Close)

	coordinator, command := newBotCommandElection(context.Background(), client, guard, 250*time.Millisecond, true, true)
	if coordinator == nil || command == nil {
		t.Fatal("a positive window must enable the election")
	}
	t.Cleanup(coordinator.Close)
	if coordinator.Window() != 250*time.Millisecond || !coordinator.RosterEnabled() {
		t.Fatalf("election window=%s roster=%v, want 250ms with a roster", coordinator.Window(), coordinator.RosterEnabled())
	}
	if opts := coordinator.Options(); !opts.LogPanicStack || opts.PanicResult == nil {
		t.Fatal("the election must carry the route's panic stack setting and the panic envelope")
	}

	coordinator, command = newBotCommandElection(context.Background(), client, guard, -1, false, true)
	if coordinator != nil {
		t.Fatal("a negative window must disable the election")
	}
	fallback, ok := command.(*botelection.GuardElection)
	if !ok {
		t.Fatalf("disabled election fallback = %T, want the request guard", command)
	}
	if opts := fallback.Options(); !opts.LogPanicStack || opts.PanicResult == nil {
		t.Fatal("the request guard fallback must carry the route's panic stack setting and the panic envelope")
	}

	coordinator, command = newBotCommandElection(context.Background(), nil, nil, 0, true, true)
	if coordinator != nil || command != nil {
		t.Fatalf("no Redis must build no election, got %v / %T", coordinator, command)
	}
}

// The session JWT key and the internal API authorization come from
// BotRouteOptions: the manifest route checks session tokens with
// SessionSignToken and the internal birthday routes sit behind InternalAuth.
func TestBotRoutesUseInjectedSessionKeyAndInternalAuth(t *testing.T) {
	client := routeOptionsTestRedis(t)
	token := signPayloadSessionToken(t, "42")
	if err := client.Set(t.Context(), fmt.Sprintf(api.RedisKeyBotSession, "42"), token, time.Hour).Err(); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	app := fiber.New()
	dispatchers := RegisterPJSKBotRoutesWithOptions(t.Context(), app, newTestBotRouteDeps(t, &renderapp.App{}), client, nil, BotRouteOptions{
		SessionSignToken: payloadSessionSignToken,
		InternalAuth:     api.NewInternalAuth(api.InternalAuthConfig{InternalAPIToken: "route-internal"}),
	})
	if dispatchers == nil {
		t.Fatal("routes not registered")
	}
	t.Cleanup(dispatchers.Close)

	get := func(path string, headers map[string]string) int {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		for name, value := range headers {
			req.Header.Set(name, value)
		}
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	// Without a bot database the manifest handler answers 501 once the
	// session check has passed.
	manifest := botRouteBase + "/42/command/manifests"
	if status := get(manifest, map[string]string{api.HeaderBotID: "42", api.HeaderBotSessionToken: token}); status != fiber.StatusNotImplemented {
		t.Fatalf("manifest with a session signed by the injected key = %d, want the 501 placeholder", status)
	}
	forged, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"bot_id": "42", "exp": time.Now().Add(time.Hour).Unix(),
	}).SignedString([]byte("another-key"))
	if err != nil {
		t.Fatalf("sign forged token: %v", err)
	}
	if status := get(manifest, map[string]string{api.HeaderBotID: "42", api.HeaderBotSessionToken: forged}); status != fiber.StatusUnauthorized {
		t.Fatalf("manifest with a token signed by another key = %d, want 401", status)
	}

	active := "/internal/subscriptions/mysekai-birthday/active"
	if status := get(active, nil); status != fiber.StatusUnauthorized {
		t.Fatalf("internal route without authorization = %d, want 401", status)
	}
	if status := get(active, map[string]string{"Authorization": "Bearer route-internal"}); status == fiber.StatusUnauthorized || status == fiber.StatusServiceUnavailable {
		t.Fatalf("internal route with the injected authorization = %d, want it admitted", status)
	}
}
