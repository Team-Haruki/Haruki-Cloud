package pjsk

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"haruki-cloud/config"
	usersenttest "haruki-cloud/database/users/enttest"
	botapps "haruki-cloud/internal/bot/apps"
	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/identity"
	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/accountdata"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"

	"github.com/gofiber/fiber/v3"
)

// fakeToolbox answers the connection endpoints as the Toolbox contract
// describes them.
type fakeToolbox struct {
	mu sync.Mutex
	// refuse is the error code of the next claims, "" to accept them.
	refuse string
	// replaced makes the next disconnect find its old grant confirmed.
	replaced    bool
	status      int
	legacy      int
	confirmed   int
	bindings    []map[string]any
	connections []map[string]any
	// requests are the received paths; bodies the last JSON body per path.
	requests []string
	bodies   map[string]map[string]any
}

func (f *fakeToolbox) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, r.URL.Path)
	body := map[string]any{}
	if r.Method == http.MethodPost {
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.bodies[r.URL.Path] = body
	}
	answer := func(status int, data any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"status": status, "message": "m", "updatedData": data})
	}
	switch r.URL.Path {
	case "/api/private/connection-links/claim":
		if f.refuse != "" {
			answer(f.status, map[string]any{"code": f.refuse})
			return
		}
		answer(http.StatusOK, map[string]any{"confirm_number": "0427", "expires_in": 600})
	case "/api/private/connections/confirm-legacy":
		confirmed := f.legacy
		f.legacy, f.confirmed = 0, f.confirmed+confirmed
		answer(http.StatusOK, map[string]any{"confirmed": confirmed, "total": f.confirmed})
	case "/api/private/connections":
		answer(http.StatusOK, map[string]any{"items": f.connections})
	case "/api/private/connections/disconnect":
		if f.replaced {
			answer(http.StatusNotFound, map[string]any{"code": "connection_not_found"})
			return
		}
		kept := f.connections[:0:0]
		for _, connection := range f.connections {
			if connection["id"] != body["id"] {
				kept = append(kept, connection)
			}
		}
		removed := len(f.connections) - len(kept)
		f.connections = kept
		answer(http.StatusOK, map[string]any{"disconnected": removed})
	case "/api/private/game-binding":
		_ = json.NewEncoder(w).Encode(f.bindings)
	default:
		answer(http.StatusNotFound, nil)
	}
}

func (f *fakeToolbox) count(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, request := range f.requests {
		if request == path {
			n++
		}
	}
	return n
}

// connectionApp serves the connection commands and /绑定列表 behind the app
// check, against toolbox.
func connectionApp(t *testing.T, mode botapps.Mode, source botapps.Source, toolbox *fakeToolbox) *fiber.App {
	t.Helper()
	toolbox.bodies = map[string]map[string]any{}
	server := httptest.NewServer(toolbox)
	t.Cleanup(server.Close)
	client := sekaiapi.NewToolboxClient(&config.ToolboxConfig{BaseURL: server.URL, ConnectionsEnabled: true})
	pjskClient := newAPIBirthdayDB(t)
	usersClient := usersenttest.Open(t, "sqlite3", fmt.Sprintf("file:connections_users_%d?mode=memory&cache=shared&_fk=1", time.Now().UnixNano()))
	t.Cleanup(func() { _ = usersClient.Close() })
	bindings := accountdata.NewBindingService(pjskClient, identity.NewResolver(usersClient), apiBirthdayProfileValidator{})
	bindings.SetFastVerificationProvider(client)
	deps := newTestBotRouteDeps(t, &renderapp.App{PJSK: pjskClient, Bindings: bindings, Toolbox: client})

	app := fiber.New()
	routes := app.Group(botRouteBase + "/:botId/pjsk")
	routes.Use(verifyRegisteredApp(botapps.NewChecker(source, mode, nil)))
	for path, command := range map[string]string{"profile/link": "/关联", "profile/unlink": "/取消关联", "profile/bind/list": "/绑定列表"} {
		routes.Post("/"+path, makeBotHandler(deps.Commands, nil, nil, nil, path, []string{command}))
	}
	return app
}

func connectionRequest(text string, inGroup bool) BotCommandRequest {
	req := BotCommandRequest{
		Platform: "qqbot", PlatformUserID: testQID("0a", ownAppID), SelfID: ownAppID,
		MatchedCommand: strings.Fields(text)[0], Message: onebot11.Message{onebot11.Text(text)},
	}
	if inGroup {
		req.PlatformGroupID = testQID("0b", ownAppID)
	}
	return req
}

func namedApp(botID int) botapps.Source {
	return func(context.Context) (map[botapps.AppKey]botapps.App, error) {
		return map[botapps.AppKey]botapps.App{{Platform: "qqbot", ID: ownAppID}: {BotID: botID, Name: "测试机器人", Enabled: true}}, nil
	}
}

func requireReply(t *testing.T, got onebot11.Message, want string) {
	t.Helper()
	if text := replyText(got); text != want {
		t.Fatalf("reply = %q, want %q", text, want)
	}
}

func TestLinkClaimsAShortCode(t *testing.T) {
	toolbox := &fakeToolbox{}
	app := connectionApp(t, botapps.ModeLogOnly, namedApp(testBotNumber(t)), toolbox)

	reply := appCheckPost(t, app, "profile/link", connectionRequest("/关联 bcdf-ghjk", true))
	requireReply(t, reply, i18n.T("connection.link.confirm_number", i18n.Data{"Number": "0427", "Minutes": 10}))
	if strings.Contains(strings.ToLower(replyText(reply)), "bcdf") {
		t.Fatal("the reply repeats the short code")
	}
	want := map[string]any{
		"code": "bcdf-ghjk", "platform": "qqbot", "platform_user_id": testQID("0a", ownAppID),
		"bot_id": testBotID, "display_name": "测试机器人", "identity_group": "qqbot:" + ownAppID, "in_group": true,
	}
	if got := toolbox.bodies["/api/private/connection-links/claim"]; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("claim = %v, want %v", got, want)
	}

	for code, tc := range map[string]struct {
		status int
		id     string
	}{
		"link_code_invalid":    {http.StatusNotFound, i18n.T("connection.link.code_invalid")},
		"link_code_used":       {http.StatusConflict, i18n.T("connection.link.code_used")},
		"too_many_connections": {http.StatusConflict, i18n.T("connection.link.too_many")},
	} {
		toolbox.refuse, toolbox.status = code, tc.status
		requireReply(t, appCheckPost(t, app, "profile/link", connectionRequest("/关联 BCDFGHJK", false)), tc.id)
	}
}

// The website asks the user about the bot by this name.
func TestLinkNamesAnAppWithoutANameByItsID(t *testing.T) {
	toolbox := &fakeToolbox{}
	app := connectionApp(t, botapps.ModeEnforce, registeredApps(testBotNumber(t)), toolbox)
	appCheckPost(t, app, "profile/link", connectionRequest("/关联 BCDFGHJK", false))
	if got := toolbox.bodies["/api/private/connection-links/claim"]["display_name"]; got != "AppID "+ownAppID {
		t.Fatalf("display_name = %v", got)
	}
}

func TestLinkWithOtherTextChangesNothing(t *testing.T) {
	toolbox := &fakeToolbox{legacy: 2}
	app := connectionApp(t, botapps.ModeEnforce, namedApp(testBotNumber(t)), toolbox)
	for _, text := range []string{"/关联一下", "/关联 abc", "/关联 我的账号"} {
		req := connectionRequest(text, false)
		req.MatchedCommand = "/关联"
		requireReply(t, appCheckPost(t, app, "profile/link", req), i18n.T("connection.link.code_invalid"))
	}
	if len(toolbox.requests) != 0 {
		t.Fatalf("the Toolbox was asked: %v", toolbox.requests)
	}
}

// The commands need a registered app even while the check only logs: the QID is
// a claim of the client.
func TestConnectionCommandsNeedAVerifiedApp(t *testing.T) {
	for name, tc := range map[string]struct {
		mode   botapps.Mode
		source botapps.Source
	}{
		"log-only, app of another bot": {botapps.ModeLogOnly, namedApp(testBotNumber(t) + 1)},
		"check off":                    {botapps.ModeOff, namedApp(testBotNumber(t))},
	} {
		t.Run(name, func(t *testing.T) {
			toolbox := &fakeToolbox{legacy: 1, connections: []map[string]any{{"id": "a"}}}
			app := connectionApp(t, tc.mode, tc.source, toolbox)
			for path, text := range map[string]string{"profile/link": "/关联 BCDFGHJK", "profile/unlink": "/取消关联"} {
				requireReply(t, appCheckPost(t, app, path, connectionRequest(text, false)), i18n.T("account.api.bot_app_unregistered"))
			}
			if len(toolbox.requests) != 0 {
				t.Fatalf("the Toolbox was asked: %v", toolbox.requests)
			}
		})
	}
}

func TestLinkConfirmsOldGrantsAndBindsConfirmedAccounts(t *testing.T) {
	toolbox := &fakeToolbox{legacy: 2, bindings: []map[string]any{
		{"server": "jp", "gameUserId": "10001", "isDefault": true, "source": "link_code"},
		{"server": "jp", "gameUserId": "10002", "isDefault": true, "source": "legacy"},
	}}
	app := connectionApp(t, botapps.ModeEnforce, namedApp(testBotNumber(t)), toolbox)
	link := func(want ...i18n.Message) {
		t.Helper()
		requireReply(t, appCheckPost(t, app, "profile/link", connectionRequest("/关联", true)), i18n.LinesText(want))
	}
	link(i18n.M("connection.link.legacy_confirmed", i18n.Data{"Count": 2}), i18n.M("connection.link.imported", i18n.Data{"Count": 1}))
	if got := toolbox.bodies["/api/private/connections/confirm-legacy"]; got["identity_group"] != "qqbot:"+ownAppID || got["bot_id"] != testBotID {
		t.Fatalf("confirmation = %v", got)
	}
	link(i18n.M("connection.link.legacy_already_confirmed"))
	toolbox.confirmed = 0
	link(i18n.M("connection.link.nothing_new"))
	toolbox.bindings = nil
	link(i18n.M("connection.link.how_to", i18n.Data{"Platform": i18n.PlatformLabel("qqbot")}))
}

func TestUnlinkListsConnectionsOnlyInPrivate(t *testing.T) {
	toolbox := &fakeToolbox{connections: []map[string]any{
		{"id": "a", "owner_name": "星***", "account_count": 2, "source": "link_code"},
		{"id": "b", "owner_name": "希***", "account_count": 1, "source": "legacy", "needs_confirm": true},
	}}
	app := connectionApp(t, botapps.ModeEnforce, namedApp(testBotNumber(t)), toolbox)
	unlink := func(text string, inGroup bool) string {
		t.Helper()
		return replyText(appCheckPost(t, app, "profile/unlink", connectionRequest(text, inGroup)))
	}
	if got := unlink("/取消关联 1", false); got != i18n.T("connection.unlink.list_expired", i18n.Data{"Minutes": 10}) || len(toolbox.connections) != 2 {
		t.Fatalf("a number without a list: %q", got)
	}
	if got := unlink("/取消关联", true); got != i18n.T("connection.unlink.choose_in_private") || strings.Contains(got, "星") {
		t.Fatalf("group reply = %q", got)
	}
	if got := unlink("/取消关联", false); !strings.Contains(got, "1. 星***") || !strings.Contains(got, "2. 希***") {
		t.Fatalf("private list = %q", got)
	}
	for _, text := range []string{"/取消关联 3", "/取消关联 0", "/取消关联 全部"} {
		unlink(text, false)
	}
	if len(toolbox.connections) != 2 {
		t.Fatalf("a wrong number disconnected something: %v", toolbox.connections)
	}
	// The Toolbox lists the newest first: the number still means what was shown.
	toolbox.connections[0], toolbox.connections[1] = toolbox.connections[1], toolbox.connections[0]
	if got := unlink("/取消关联 2", false); got != i18n.T("connection.unlink.done_owner", i18n.Data{"Owner": "希***"}) || toolbox.connections[0]["id"] != "a" {
		t.Fatalf("reply = %q, left %v", got, toolbox.connections)
	}
	toolbox.replaced = true
	if got := unlink("/取消关联", true); got != i18n.T("connection.unlink.changed") || len(toolbox.connections) != 1 {
		t.Fatalf("grant confirmed meanwhile: %q", got)
	}
	toolbox.replaced = false
	if got := unlink("/取消关联", true); got != i18n.T("connection.unlink.done") || len(toolbox.connections) != 0 {
		t.Fatalf("reply = %q, left %v", got, toolbox.connections)
	}
	if got := unlink("/取消关联", true); got != i18n.T("connection.unlink.none") {
		t.Fatalf("reply = %q", got)
	}
}

func TestConnectionCommandsOnOrdinaryQQPointAtTheWebsite(t *testing.T) {
	toolbox := &fakeToolbox{legacy: 1}
	app := connectionApp(t, botapps.ModeEnforce, namedApp(testBotNumber(t)), toolbox)
	for text, want := range map[string]string{
		"/关联 BCDFGHJK": i18n.T("connection.link.qq_use_web"),
		"/关联":          i18n.T("connection.link.qq_use_web"),
		"/取消关联":        i18n.T("connection.unlink.qq_use_web"),
	} {
		path := "profile/link"
		if strings.HasPrefix(text, "/取消") {
			path = "profile/unlink"
		}
		req := connectionRequest(text, false)
		req.Platform, req.PlatformUserID, req.SelfID = "qq", "12345", "999"
		requireReply(t, appCheckPost(t, app, path, req), want)
	}
	if len(toolbox.requests) != 0 {
		t.Fatalf("the Toolbox was asked: %v", toolbox.requests)
	}
}

// Discord and Telegram users connect like users of an official bot. Both are
// tried with the same user number: they are different people.
func TestClosedPlatformsConnectWithAShortCode(t *testing.T) {
	toolbox := &fakeToolbox{legacy: 1}
	app := connectionApp(t, botapps.ModeOff, closedApps(testBotNumber(t)), toolbox)
	send := func(platform, path, text string) string {
		t.Helper()
		req := connectionRequest(text, false)
		req.Platform, req.PlatformUserID = platform, "12345"
		return replyText(appCheckPost(t, app, path, req))
	}
	howTo := func(platform string) string {
		return i18n.T("connection.link.how_to", i18n.Data{"Platform": i18n.PlatformLabel(platform)})
	}
	if got := send("discord", "profile/link", "/关联"); got != howTo("discord") {
		t.Fatalf("reply = %q", got)
	}
	if toolbox.count("/api/private/connections/confirm-legacy") != 0 {
		t.Fatal("asked for old grants, which these platforms never had")
	}
	if got, want := send("discord", "profile/link", "/关联 bcdf-ghjk"), i18n.T("connection.link.confirm_number", i18n.Data{"Number": "0427", "Minutes": 10}); got != want {
		t.Fatalf("reply = %q, want %q", got, want)
	}
	want := map[string]any{
		"code": "bcdf-ghjk", "platform": "discord", "platform_user_id": "12345",
		"bot_id": testBotID, "display_name": "测试机器人", "identity_group": "discord:" + ownAppID, "in_group": false,
	}
	if got := toolbox.bodies["/api/private/connection-links/claim"]; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("claim = %v, want %v", got, want)
	}

	toolbox.bindings = []map[string]any{{"server": "jp", "gameUserId": "10001", "source": "link_code"}}
	asked := toolbox.count("/api/private/game-binding")
	none := i18n.T("binding.none")
	if got := send("telegram", "profile/bind/list", "/绑定列表"); got != none || toolbox.count("/api/private/game-binding") != asked {
		t.Fatalf("the Telegram user with the same number got %q", got)
	}
	if got := send("discord", "profile/bind/list", "/绑定列表"); got == none {
		t.Fatalf("list = %q", got)
	}

	toolbox.connections = []map[string]any{{"id": "a", "owner_name": "星***"}, {"id": "b", "owner_name": "希***"}}
	send("discord", "profile/unlink", "/取消关联")
	if got := send("telegram", "profile/unlink", "/取消关联 1"); got != i18n.T("connection.unlink.list_expired", i18n.Data{"Minutes": 10}) || len(toolbox.connections) != 2 {
		t.Fatalf("a Telegram user chose from the list of a Discord user: %q", got)
	}
	if got := send("discord", "profile/unlink", "/取消关联 1"); got != i18n.T("connection.unlink.done_owner", i18n.Data{"Owner": "星***"}) {
		t.Fatalf("reply = %q", got)
	}
}

// The first command after connecting finds the accounts without /关联.
func TestFirstCommandBindsConfirmedAccounts(t *testing.T) {
	toolbox := &fakeToolbox{}
	app := connectionApp(t, botapps.ModeEnforce, namedApp(testBotNumber(t)), toolbox)
	list := func() string {
		t.Helper()
		return replyText(appCheckPost(t, app, "profile/bind/list", connectionRequest("/绑定列表", false)))
	}
	none := i18n.T("binding.none")
	toolbox.bindings = []map[string]any{{"server": "jp", "gameUserId": "10001", "source": "link_code"}}
	// Someone who did not just connect is left alone: they may have removed the
	// binding on purpose.
	if got := list(); got != none || toolbox.count("/api/private/game-binding") != 0 {
		t.Fatalf("list = %q, want %q", got, none)
	}
	appCheckPost(t, app, "profile/link", connectionRequest("/关联 BCDFGHJK", false))
	if got := list(); got == none || toolbox.count("/api/private/game-binding") != 1 {
		t.Fatalf("list = %q", got)
	}
	list()
	if toolbox.count("/api/private/game-binding") != 1 {
		t.Fatal("a user with bindings was looked up again")
	}
}
