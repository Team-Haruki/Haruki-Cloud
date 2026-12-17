package groupguard

import (
	"fmt"
	"haruki-cloud/internal/i18n"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"haruki-cloud/api"
	"haruki-cloud/config"
	json "haruki-cloud/internal/jsonutil"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"

	"github.com/gofiber/fiber/v3"
)

type testEnvelope struct {
	Status  int             `json:"status"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func TestCheckBindingReturnsBoundResult(t *testing.T) {
	app := newTestApp(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Path; got != "/api/private/game-binding" {
			t.Fatalf("unexpected path: %s", got)
		}
		if got := r.URL.Query().Get("platform"); got != "qq" {
			t.Fatalf("unexpected platform: %q", got)
		}
		if got := r.URL.Query().Get("platform_user_id"); got != "123" {
			t.Fatalf("unexpected platform_user_id: %q", got)
		}
		_ = json.NewEncoder(w).Encode([]map[string]string{
			{"server": "jp", "gameUserId": "111"},
		})
	}))

	resp := sendGroupGuardRequest(t, app, "/api/internal/group-guard/binding/check", `{"platform":"qq","platform_user_id":"123"}`)
	if resp.Status != fiber.StatusOK || resp.Message != "ok" {
		t.Fatalf("unexpected response: %+v", resp)
	}
	var data BindingCheckResult
	if err := json.Unmarshal(resp.Data, &data); err != nil {
		t.Fatalf("unmarshal data: %v", err)
	}
	if !data.Bound || data.Banned || len(data.Bindings) != 1 || data.Bindings[0].Server != "jp" || data.Bindings[0].GameUserID != "111" {
		t.Fatalf("unexpected data: %+v", data)
	}
}

func TestCheckBindingTreatsInvalidPlatformAsUnbound(t *testing.T) {
	app := newTestApp(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"forbidden: invalid platform or platform_user_id for this user"}`))
	}))

	resp := sendGroupGuardRequest(t, app, "/api/internal/group-guard/binding/check", `{"platform":"qq","platform_user_id":"123"}`)
	if resp.Status != fiber.StatusOK {
		t.Fatalf("unexpected response: %+v", resp)
	}
	var data BindingCheckResult
	if err := json.Unmarshal(resp.Data, &data); err != nil {
		t.Fatalf("unmarshal data: %v", err)
	}
	if data.Bound || data.Banned || len(data.Bindings) != 0 {
		t.Fatalf("unexpected data: %+v", data)
	}
}

func TestCheckBindingTreatsBannedAsNonBound(t *testing.T) {
	app := newTestApp(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"forbidden: account owner is banned"}`))
	}))

	resp := sendGroupGuardRequest(t, app, "/api/internal/group-guard/binding/check", `{"platform":"qq","platform_user_id":"123"}`)
	if resp.Status != fiber.StatusOK {
		t.Fatalf("unexpected response: %+v", resp)
	}
	var data BindingCheckResult
	if err := json.Unmarshal(resp.Data, &data); err != nil {
		t.Fatalf("unmarshal data: %v", err)
	}
	if data.Bound || !data.Banned || len(data.Bindings) != 0 {
		t.Fatalf("unexpected data: %+v", data)
	}
}

func TestCheckBindingBatchReturnsResults(t *testing.T) {
	app := newTestApp(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		platformUserID := r.URL.Query().Get("platform_user_id")
		switch platformUserID {
		case "123":
			_ = json.NewEncoder(w).Encode([]map[string]string{
				{"server": "jp", "gameUserId": "111"},
			})
		case "456":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"message":"forbidden: invalid platform or platform_user_id for this user"}`))
		default:
			t.Fatalf("unexpected platform_user_id: %q", platformUserID)
		}
	}))

	resp := sendGroupGuardRequest(t, app, "/api/internal/group-guard/binding/check-batch", `{"platform":"qq","platform_user_ids":["123","456","123"]}`)
	if resp.Status != fiber.StatusOK {
		t.Fatalf("unexpected response: %+v", resp)
	}
	var data BindingCheckBatchResponse
	if err := json.Unmarshal(resp.Data, &data); err != nil {
		t.Fatalf("unmarshal data: %v", err)
	}
	if len(data.Results) != 2 {
		t.Fatalf("unexpected result count: %+v", data.Results)
	}
	if item := data.Results["123"]; !item.Bound || len(item.Bindings) != 1 {
		t.Fatalf("unexpected bound result: %+v", item)
	}
	if item := data.Results["456"]; item.Bound || item.Banned || len(item.Bindings) != 0 {
		t.Fatalf("unexpected unbound result: %+v", item)
	}
}

func TestCheckBindingBatchAcceptsConfiguredLimit(t *testing.T) {
	var calls atomic.Int32
	app := newTestApp(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_ = json.NewEncoder(w).Encode([]map[string]string{})
	}))

	ids := make([]string, maxBindingCheckBatchPlatformUserIDs)
	for i := range ids {
		ids[i] = strconv.Itoa(i + 1)
	}
	payload, err := json.Marshal(bindingCheckBatchRequest{Platform: "qq", PlatformUserIDs: ids})
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	resp := sendGroupGuardRequest(t, app, "/api/internal/group-guard/binding/check-batch", string(payload))
	if resp.Status != fiber.StatusOK {
		t.Fatalf("unexpected response at limit: %+v", resp)
	}
	if got := calls.Load(); got != maxBindingCheckBatchPlatformUserIDs {
		t.Fatalf("toolbox calls = %d, want %d", got, maxBindingCheckBatchPlatformUserIDs)
	}
}

func TestCheckBindingBatchRejectsRequestsOverConfiguredLimit(t *testing.T) {
	var calls atomic.Int32
	app := newTestApp(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_ = json.NewEncoder(w).Encode([]map[string]string{})
	}))

	ids := make([]string, maxBindingCheckBatchPlatformUserIDs+1)
	for i := range ids {
		ids[i] = strconv.Itoa(i + 1)
	}
	payload, err := json.Marshal(bindingCheckBatchRequest{Platform: "qq", PlatformUserIDs: ids})
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	resp := sendGroupGuardRequest(t, app, "/api/internal/group-guard/binding/check-batch", string(payload))
	if resp.Status != fiber.StatusBadRequest {
		t.Fatalf("unexpected response over limit: %+v", resp)
	}
	wantMessage := fmt.Sprintf("platform_user_ids must contain at most %d items", maxBindingCheckBatchPlatformUserIDs)
	if resp.Message != wantMessage {
		t.Fatalf("message = %q, want %q", resp.Message, wantMessage)
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("toolbox was called %d times for an oversized request", got)
	}
}

func TestCheckBindingReturnsServiceUnavailableWhenToolboxMissing(t *testing.T) {
	app := fiber.New()
	RegisterGroupGuardRoutes(app, nil, insecureInternalAuth())

	resp := sendGroupGuardRequest(t, app, "/api/internal/group-guard/binding/check", `{"platform":"qq","platform_user_id":"123"}`)
	if resp.Status != fiber.StatusServiceUnavailable {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if resp.Message != i18n.T("account.api.binding_lookup_unavailable") {
		t.Fatalf("unexpected message: %s", resp.Message)
	}
}

func TestGroupGuardRoutesUseInjectedInternalAuth(t *testing.T) {
	app := fiber.New()
	RegisterGroupGuardRoutes(app, nil, api.InternalAuth{})

	resp := sendGroupGuardRequest(t, app, "/api/internal/group-guard/binding/check", `{"platform":"qq","platform_user_id":"123"}`)
	if resp.Status != fiber.StatusServiceUnavailable || resp.Message != "Internal API authorization is not configured" {
		t.Fatalf("unconfigured internal auth must reject: %+v", resp)
	}
}

func TestCheckBindingDoesNotExposeToolboxErrorDetails(t *testing.T) {
	app := newTestApp(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"message":"upstream failed: https://production-game-api.sekai.colorfulpalette.org/api/jp/user/123/profile?token=secret"}`))
	}))

	resp := sendGroupGuardRequest(t, app, "/api/internal/group-guard/binding/check", `{"platform":"qq","platform_user_id":"123"}`)
	if resp.Status != fiber.StatusBadGateway {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if resp.Message != i18n.T("account.api.binding_lookup_failed") {
		t.Fatalf("unexpected message: %s", resp.Message)
	}
	if strings.Contains(resp.Message, "http://") || strings.Contains(resp.Message, "https://") || strings.Contains(resp.Message, "token") {
		t.Fatalf("message leaked upstream detail: %s", resp.Message)
	}
}

func newTestApp(t *testing.T, handler http.Handler) *fiber.App {
	t.Helper()

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	app := fiber.New()
	RegisterGroupGuardRoutes(app, sekaiapi.NewToolboxClient(&config.ToolboxConfig{
		BaseURL: server.URL,
	}), insecureInternalAuth())
	return app
}

// insecureInternalAuth admits every internal request
// (backend.allow_insecure_internal_api), so the tests exercise the handlers.
func insecureInternalAuth() api.InternalAuth {
	return api.NewInternalAuth(api.InternalAuthConfig{AllowInsecure: true})
}

func sendGroupGuardRequest(t *testing.T, app *fiber.App, path string, body string) testEnvelope {
	t.Helper()

	req, err := http.NewRequest(http.MethodPost, path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("create request: %v", err)
	}
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer resp.Body.Close()

	var envelope testEnvelope
	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return envelope
}
