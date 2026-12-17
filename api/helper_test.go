package api

import (
	"io"
	"net/http"
	"strings"
	"testing"

	json "haruki-cloud/internal/jsonutil"

	"github.com/gofiber/fiber/v3"
)

type helperTestEnvelope struct {
	Status  int             `json:"status"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func TestInternalAuthRejectsWhenUnconfigured(t *testing.T) {
	app := fiber.New()
	app.Post("/internal/test", NewInternalAuth(InternalAuthConfig{}).Middleware(), func(c fiber.Ctx) error {
		return JSONResponse(c, fiber.StatusOK, "ok")
	})

	resp := sendHelperTestRequest(t, app, nil)
	if resp.Status != fiber.StatusServiceUnavailable {
		t.Fatalf("expected status=%d, got=%d message=%s", fiber.StatusServiceUnavailable, resp.Status, resp.Message)
	}
	if resp.Message != "Internal API authorization is not configured" {
		t.Fatalf("unexpected message: %s", resp.Message)
	}
}

func TestInternalAuthAllowsExplicitInsecureMode(t *testing.T) {
	app := fiber.New()
	app.Post("/internal/test", NewInternalAuth(InternalAuthConfig{AllowInsecure: true}).Middleware(), func(c fiber.Ctx) error {
		return JSONResponse(c, fiber.StatusOK, "ok")
	})

	resp := sendHelperTestRequest(t, app, nil)
	if resp.Status != fiber.StatusOK {
		t.Fatalf("expected status=200, got=%d message=%s", resp.Status, resp.Message)
	}
}

func TestInternalAuthUsesInternalAPITokenFallback(t *testing.T) {
	auth := NewInternalAuth(InternalAuthConfig{InternalAPIToken: "fallback-token"})
	if got := auth.Authorization(); got != "Bearer fallback-token" {
		t.Fatalf("Authorization() = %q, want the Bearer-prefixed token", got)
	}
	if got := NewInternalAuth(InternalAuthConfig{InternalAPIToken: " bearer already-prefixed "}).Authorization(); got != "bearer already-prefixed" {
		t.Fatalf("Authorization() = %q, want an already prefixed token kept as is", got)
	}
	app := fiber.New()
	app.Post("/internal/test", auth.Middleware(), func(c fiber.Ctx) error {
		return JSONResponse(c, fiber.StatusOK, "ok")
	})

	unauthorized := sendHelperTestRequest(t, app, map[string]string{
		"Authorization": "fallback-token",
	})
	if unauthorized.Status != fiber.StatusUnauthorized {
		t.Fatalf("expected unauthorized status, got=%d message=%s", unauthorized.Status, unauthorized.Message)
	}

	authorized := sendHelperTestRequest(t, app, map[string]string{
		"Authorization": "Bearer fallback-token",
	})
	if authorized.Status != fiber.StatusOK {
		t.Fatalf("expected status=200, got=%d message=%s", authorized.Status, authorized.Message)
	}
}

func TestInternalAuthStillChecksUserAgent(t *testing.T) {
	auth := NewInternalAuth(InternalAuthConfig{
		AcceptAuthorization: "Bearer helper-test",
		InternalAPIToken:    "ignored-token",
		AcceptUserAgent:     " Haruki-Internal ",
	})
	if got := auth.Authorization(); got != "Bearer helper-test" {
		t.Fatalf("Authorization() = %q, want accept_authorization to win over the token", got)
	}
	app := fiber.New()
	app.Post("/internal/test", auth.Middleware(), func(c fiber.Ctx) error {
		return JSONResponse(c, fiber.StatusOK, "ok")
	})

	forbidden := sendHelperTestRequest(t, app, map[string]string{
		"Authorization": "Bearer helper-test",
		"User-Agent":    "Other-Client",
	})
	if forbidden.Status != fiber.StatusForbidden {
		t.Fatalf("expected forbidden status, got=%d message=%s", forbidden.Status, forbidden.Message)
	}

	okResp := sendHelperTestRequest(t, app, map[string]string{
		"Authorization": "Bearer helper-test",
		"User-Agent":    "Haruki-Internal/1.0",
	})
	if okResp.Status != fiber.StatusOK {
		t.Fatalf("expected status=200, got=%d message=%s", okResp.Status, okResp.Message)
	}
}

func sendHelperTestRequest(t *testing.T, app *fiber.App, headers map[string]string) helperTestEnvelope {
	t.Helper()

	req, err := http.NewRequest(http.MethodPost, "/internal/test", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("create request: %v", err)
	}
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("execute request: %v", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}

	var envelope helperTestEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatalf("decode response body: %v raw=%s", err, string(body))
	}
	return envelope
}
