package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	harukiConfig "haruki-cloud/config"

	"github.com/gofiber/fiber/v3"
)

// newInternalAuth carries every internal API authorization setting over
// from the loaded config.
func TestNewInternalAuthReadsBackendConfig(t *testing.T) {
	preserveServerConfig(t)
	harukiConfig.Cfg = harukiConfig.Config{}
	harukiConfig.Cfg.Backend.AcceptAuthorization = "Bearer configured"
	harukiConfig.Cfg.HarukiBotDB.InternalAPIToken = "ignored"
	harukiConfig.Cfg.Backend.AcceptUserAgent = "Haruki-Internal"
	auth := newInternalAuth()
	if got := auth.Authorization(); got != "Bearer configured" {
		t.Fatalf("Authorization() = %q", got)
	}
	app := fiber.New()
	app.Get("/internal/x", auth.Middleware(), func(c fiber.Ctx) error { return c.SendStatus(http.StatusNoContent) })
	status := func(authorization, userAgent string) int {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/internal/x", nil)
		req.Header.Set("Authorization", authorization)
		req.Header.Set("User-Agent", userAgent)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if got := status("Bearer configured", "Haruki-Internal/1"); got != http.StatusNoContent {
		t.Fatalf("authorized request = %d", got)
	}
	if got := status("Bearer configured", "curl"); got != http.StatusForbidden {
		t.Fatalf("wrong user agent = %d, want 403", got)
	}

	harukiConfig.Cfg = harukiConfig.Config{}
	harukiConfig.Cfg.Backend.AllowInsecureInternalAPI = true
	insecure := fiber.New()
	insecure.Get("/internal/x", newInternalAuth().Middleware(), func(c fiber.Ctx) error { return c.SendStatus(http.StatusNoContent) })
	resp, err := insecure.Test(httptest.NewRequest(http.MethodGet, "/internal/x", nil))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("allow_insecure_internal_api request = %d", resp.StatusCode)
	}
}
