package pjsk

import (
	"io"
	"net/http"
	"testing"

	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/drawing"
	pjskhandler "haruki-cloud/internal/pjsk/handler"

	"github.com/gofiber/fiber/v3"
)

// invalidRequestServers are server fields that are not a game region; they
// would otherwise become a path segment of upstream URLs.
var invalidRequestServers = []string{"jp/../x", "jp?x=1", "jp#", "xx", "jp/", "../jp"}

func TestValidateBotRequestServer(t *testing.T) {
	for _, valid := range []string{"", "  ", "jp", "EN", " tw ", "kr", "cn"} {
		if err := validateBotRequestServer(valid); err != nil {
			t.Errorf("validateBotRequestServer(%q) = %v, want nil", valid, err)
		}
	}
	for _, invalid := range invalidRequestServers {
		if err := validateBotRequestServer(invalid); err == nil {
			t.Errorf("validateBotRequestServer(%q) = nil, want an error", invalid)
		}
	}
}

func TestBotEndpointRejectsServerThatIsNotARegion(t *testing.T) {
	app := fiber.New()
	runtime := testRenderApp(t, drawing.NewHarukiDrawingClient("http://drawing.invalid"))
	RegisterPJSKBotRoutes(t.Context(), app, newTestBotRouteDeps(t, runtime), nil, nil, nil)
	for _, server := range invalidRequestServers {
		req := newBotPOSTRequest(botPJSKPath("sk/query"), BotCommandRequest{
			Platform: "qq", PlatformUserID: "12345", Server: server, MatchedCommand: "/sk",
			Message: onebot11.Message{{Type: "text", Data: onebot11.TextData{Text: "/sk event101 100"}}},
		})
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("request: %v", err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("server %q: status %d body=%s, want 400", server, resp.StatusCode, body)
		}
	}
}

func TestBirthdayMonitorRejectsServerThatIsNotARegion(t *testing.T) {
	for _, server := range invalidRequestServers {
		guard := &birthdayMonitorTestGuard{allow: true}
		app := birthdayMonitorTestApp(t, guard)
		resp, err := app.Test(newBotPOSTRequest(botPJSKPath(birthdayMonitorCommandPath), BotCommandRequest{
			Platform:        "qq",
			PlatformUserID:  "12345",
			PlatformGroupID: "67890",
			SelfID:          "self",
			Server:          server,
			MatchedCommand:  "/烤森生日监听",
			Message:         onebot11.Message{onebot11.Text("/烤森生日监听")},
		}))
		if err != nil {
			t.Fatalf("request: %v", err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("server %q: status %d body=%s, want 400", server, resp.StatusCode, body)
		}
		if guard.acquired != 0 {
			t.Errorf("server %q: guard acquired %d times, want 0", server, guard.acquired)
		}
	}
}

func TestApplyBotRequestRegionIgnoresServerThatIsNotARegion(t *testing.T) {
	resolved := &pjskhandler.CommandRequest{Region: "jp"}
	applyBotRequestRegion(resolved, BotCommandRequest{Server: "jp/../x"})
	if resolved.Region != "jp" || resolved.RegionExplicit {
		t.Fatalf("resolved region = %q explicit=%v, want jp unchanged", resolved.Region, resolved.RegionExplicit)
	}
	applyBotRequestRegion(resolved, BotCommandRequest{Server: " EN "})
	if resolved.Region != "en" || !resolved.RegionExplicit {
		t.Fatalf("resolved region = %q explicit=%v, want explicit en", resolved.Region, resolved.RegionExplicit)
	}
}
