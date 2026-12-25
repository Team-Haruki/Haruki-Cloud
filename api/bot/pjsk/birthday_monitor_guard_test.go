package pjsk

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	harukiConfig "haruki-cloud/config"
	pjskdb "haruki-cloud/database/pjsk"
	usersdb "haruki-cloud/database/users"
	usersenttest "haruki-cloud/database/users/enttest"
	"haruki-cloud/database/users/user"
	botelection "haruki-cloud/internal/bot/election"
	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/identity"
	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/accountdata"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/internal/pjsk/subscription"
	"haruki-cloud/internal/testutil"
	"haruki-cloud/utils/logger"

	"github.com/gofiber/fiber/v3"
)

// birthdayGuardFixture is a birthday monitor wired to real binding, ban and
// subscription stores, with a Toolbox stub that accepts monitor upserts.
type birthdayGuardFixture struct {
	pjsk    *pjskdb.Client
	users   *usersdb.Client
	app     *renderapp.App
	request BotCommandRequest
}

// birthdayRegionValidator finds every probed UID only in region.
type birthdayRegionValidator struct{ region string }

func (v birthdayRegionValidator) GetUserProfile(server string, userID string) (*sekaiapi.GetAnotherProfileResponse, error) {
	if !strings.EqualFold(server, v.region) {
		return nil, sekaiapi.ErrUserNotFound
	}
	return &sekaiapi.GetAnotherProfileResponse{User: sekaiapi.AnotherUser{UserID: 1234567890, Name: userID}}, nil
}

func newBirthdayGuardFixture(t *testing.T, region string) *birthdayGuardFixture {
	t.Helper()
	ctx := context.Background()
	pjskClient := newAPIBirthdayDB(t)
	usersClient := usersenttest.Open(t, "sqlite3", fmt.Sprintf("file:api_birthday_guard_users_%d?mode=memory&cache=shared&_fk=1", time.Now().UnixNano()))
	t.Cleanup(func() { _ = usersClient.Close() })
	bindings := accountdata.NewBindingService(pjskClient, identity.NewResolver(usersClient), birthdayRegionValidator{region: region})
	_, err := bindings.Bind(ctx, "qq", "user-1", "123456789012345678")
	testutil.Require(t, err == nil, "bind birthday account: %v", err)
	err = pjskClient.UserBinding.Update().SetVerified(true).Exec(ctx)
	testutil.Require(t, err == nil, "verify birthday binding: %v", err)

	toolbox := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut && r.Method != http.MethodDelete {
			http.Error(w, "unexpected method", http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(toolbox.Close)

	return &birthdayGuardFixture{
		pjsk:  pjskClient,
		users: usersClient,
		app: &renderapp.App{
			PJSK: pjskClient, Bindings: bindings,
			BanChecker: accountdata.NewBanService(usersClient),
			Toolbox:    sekaiapi.NewToolboxClient(&harukiConfig.ToolboxConfig{BaseURL: toolbox.URL, APIToken: "test"}),
			// No CN allowlist and no HMES close client (App.HMES nil);
			// the public base URL only shapes the client action.
			Config: renderapp.Config{HMES: subscription.HMESConfig{PublicBaseURL: "https://hmes.example"}},
		},
		request: BotCommandRequest{
			Platform: "qq", PlatformUserID: "user-1", PlatformGroupID: "group-1", SelfID: "self-1",
			MatchedCommand: "/烤森生日监听", Message: onebot11.Message{onebot11.Text("/烤森生日监听 钻石 10")},
		},
	}
}

func (f *birthdayGuardFixture) monitor(t *testing.T, replay *replayGuard, req BotCommandRequest) []byte {
	t.Helper()
	app := fiber.New()
	app.Post("/bots/:botId/monitor", makeBirthdayMonitorHandler(newTestBotRouteDeps(t, f.app), &birthdayMonitorTestGuard{allow: true}, replay))
	resp, body := birthdayHandlerRequest(t, app, http.MethodPost, "/bots/bot-1/monitor", req, fiber.MIMEApplicationJSON)
	testutil.Require(t, resp.StatusCode == fiber.StatusOK, "monitor status=%d body=%s", resp.StatusCode, body)
	return body
}

func (f *birthdayGuardFixture) subscriptionCount(t *testing.T) int {
	t.Helper()
	count, err := f.pjsk.MysekaiBirthdaySubscription.Query().Count(context.Background())
	testutil.Require(t, err == nil, "count subscriptions: %v", err)
	return count
}

func (f *birthdayGuardFixture) requester(t *testing.T) *usersdb.User {
	t.Helper()
	u, err := f.users.User.Query().Where(user.Platform("qq"), user.UserID("user-1")).Only(context.Background())
	testutil.Require(t, err == nil, "load requester: %v", err)
	return u
}

func TestBirthdayMonitorHandlerDropsReplayedRequest(t *testing.T) {
	now := time.Now()
	replay := newTestReplayGuard(&fakeNonceStore{}, true, now)
	guard := &birthdayMonitorTestGuard{allow: true}
	app := birthdayMonitorTestAppWithReplay(t, guard, replay)
	request := BotCommandRequest{
		Platform: "qq", PlatformUserID: "12345", PlatformGroupID: "67890", SelfID: "self",
		MatchedCommand: "/烤森生日监听", Message: onebot11.Message{onebot11.Text("/烤森生日监听 钻石")},
		Timestamp: now.Unix(), Nonce: "birthday-nonce-1",
	}
	post := func(req BotCommandRequest) onebot11.Message {
		resp, err := app.Test(newBotPOSTRequest(botPJSKPath(birthdayMonitorCommandPath), req))
		testutil.Require(t, err == nil, "request: %v", err)
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		testutil.Require(t, err == nil, "read response: %v", err)
		testutil.Require(t, resp.StatusCode == fiber.StatusOK, "status=%d body=%s", resp.StatusCode, body)
		return decodeSuccessMessage(t, body)
	}

	if message := post(request); len(message) == 0 {
		t.Fatal("first request with a fresh nonce was dropped")
	}
	testutil.Require(t, guard.acquired == 1, "guard acquired = %d after the fresh request, want 1", guard.acquired)

	if message := post(request); len(message) != 0 {
		t.Fatalf("replayed nonce answered %+v, want the silent drop", message)
	}
	missing := request
	missing.Nonce = ""
	missing.Timestamp = 0
	if message := post(missing); len(message) != 0 {
		t.Fatalf("request without a nonce answered %+v, want the silent drop", message)
	}
	stale := request
	stale.Nonce = "birthday-nonce-2"
	stale.Timestamp = now.Add(-time.Hour).Unix()
	if message := post(stale); len(message) != 0 {
		t.Fatalf("stale request answered %+v, want the silent drop", message)
	}
	testutil.Require(t, guard.acquired == 1, "dropped requests reached the dedup guard: acquired = %d", guard.acquired)
}

func birthdayMonitorTestAppWithReplay(t *testing.T, guard botelection.RequestGuard, replay *replayGuard) *fiber.App {
	t.Helper()
	app := fiber.New()
	pjsk := app.Group(botRouteBase + "/:botId").Group("/pjsk")
	renderApp := &renderapp.App{}
	pjsk.Post("/"+birthdayMonitorCommandPath, makeBirthdayMonitorHandler(newTestBotRouteDeps(t, renderApp), guard, replay))
	return app
}

// Render and ack requests carry no replay fields from the current client, so
// a strict guard must not drop them; fields that are present are checked.
func TestBirthdayMonitorRenderAndAckApplyReplayGuardWhenFieldsArePresent(t *testing.T) {
	client := newAPIBirthdayDB(t)
	sub := createAPIBirthdaySubscription(t, client)
	empty := storeAPIBirthdayEvent(t, client, sub, true, nil)

	now := time.Now()
	replay := newTestReplayGuard(&fakeNonceStore{}, true, now)
	renderApp := &renderapp.App{PJSK: client}
	app := fiber.New()
	deps := newTestBotRouteDeps(t, renderApp)
	app.Post("/bots/:botId/render", makeBirthdayMonitorRenderHandler(deps, replay))
	app.Post("/bots/:botId/ack", makeBirthdayMonitorAckHandler(deps, replay))
	request := birthdayRenderRequest{
		Platform: "qq", PlatformUserID: sub.PlatformUserID, PlatformGroupID: sub.PlatformGroupID,
		SelfID: sub.SelfID, SubscriptionID: fmt.Sprint(sub.ID), Token: sub.Token, EventID: empty.EventID,
	}

	_, body := birthdayHandlerRequest(t, app, http.MethodPost, "/bots/bot-1/render", request, fiber.MIMEApplicationJSON)
	testutil.Require(t, strings.Contains(string(body), subscription.EmptyBirthdayMonitorMessage), "render without replay fields body=%s", body)

	request.Timestamp = now.Unix()
	request.Nonce = "render-nonce"
	_, body = birthdayHandlerRequest(t, app, http.MethodPost, "/bots/bot-1/render", request, fiber.MIMEApplicationJSON)
	testutil.Require(t, strings.Contains(string(body), subscription.EmptyBirthdayMonitorMessage), "render with a fresh nonce body=%s", body)
	_, body = birthdayHandlerRequest(t, app, http.MethodPost, "/bots/bot-1/render", request, fiber.MIMEApplicationJSON)
	testutil.Require(t, len(decodeSuccessMessage(t, body)) == 0, "replayed render body=%s, want the silent drop", body)

	// A bad token makes a processed ack visible (error text), so the silent
	// drop of a replayed ack can be told apart.
	badAck := request
	badAck.Token = "wrong"
	badAck.Nonce = "ack-nonce"
	_, body = birthdayHandlerRequest(t, app, http.MethodPost, "/bots/bot-1/ack", badAck, fiber.MIMEApplicationJSON)
	testutil.Require(t, strings.Contains(string(body), "请求处理失败"), "ack with a fresh nonce body=%s", body)
	_, body = birthdayHandlerRequest(t, app, http.MethodPost, "/bots/bot-1/ack", badAck, fiber.MIMEApplicationJSON)
	testutil.Require(t, len(decodeSuccessMessage(t, body)) == 0, "replayed ack body=%s, want the silent drop", body)
}

func TestBirthdayMonitorHandlerRejectsBannedRequester(t *testing.T) {
	f := newBirthdayGuardFixture(t, "jp")
	_, err := f.users.User.UpdateOne(f.requester(t)).
		SetPjskMysekaiBanState(true).
		SetPjskMysekaiBanReason("birthday ban reason").
		Save(context.Background())
	testutil.Require(t, err == nil, "ban requester: %v", err)

	body := f.monitor(t, nil, f.request)
	assertSingleTextMessageContains(t, body, "birthday ban reason")
	testutil.Require(t, !strings.Contains(string(body), "client_actions"), "banned subscribe returned client actions: %s", body)
	testutil.Require(t, f.subscriptionCount(t) == 0, "banned requester created a subscription")

	cancel := f.request
	cancel.MatchedCommand = "/烤森生日取消监听"
	cancel.Message = onebot11.Message{onebot11.Text("/烤森生日取消监听")}
	assertSingleTextMessageContains(t, f.monitor(t, nil, cancel), "birthday ban reason")

	// Help stays open, as it does for registry commands.
	help := f.request
	help.Message = onebot11.Message{onebot11.Text("/烤森生日监听 -help")}
	assertSingleTextMessageContains(t, f.monitor(t, nil, help), "/烤森生日取消监听")
}

func TestBirthdayMonitorRenderDropsBannedRequester(t *testing.T) {
	client := newAPIBirthdayDB(t)
	sub := createAPIBirthdaySubscription(t, client)
	empty := storeAPIBirthdayEvent(t, client, sub, true, nil)
	usersClient := usersenttest.Open(t, "sqlite3", fmt.Sprintf("file:api_birthday_render_ban_%d?mode=memory&cache=shared&_fk=1", time.Now().UnixNano()))
	t.Cleanup(func() { _ = usersClient.Close() })

	renderApp := &renderapp.App{PJSK: client, BanChecker: accountdata.NewBanService(usersClient)}
	app := fiber.New()
	app.Post("/bots/:botId/render", makeBirthdayMonitorRenderHandler(newTestBotRouteDeps(t, renderApp), nil))
	request := birthdayRenderRequest{
		Platform: "qq", PlatformUserID: sub.PlatformUserID, PlatformGroupID: sub.PlatformGroupID,
		SelfID: sub.SelfID, SubscriptionID: fmt.Sprint(sub.ID), Token: sub.Token, EventID: empty.EventID,
	}
	_, body := birthdayHandlerRequest(t, app, http.MethodPost, "/bots/bot-1/render", request, fiber.MIMEApplicationJSON)
	testutil.Require(t, strings.Contains(string(body), subscription.EmptyBirthdayMonitorMessage), "render for an unbanned requester body=%s", body)

	_, err := usersClient.User.Create().
		SetPlatform("qq").
		SetUserID(sub.PlatformUserID).
		SetPjskMysekaiBanState(true).
		Save(context.Background())
	testutil.Require(t, err == nil, "ban requester: %v", err)
	_, body = birthdayHandlerRequest(t, app, http.MethodPost, "/bots/bot-1/render", request, fiber.MIMEApplicationJSON)
	testutil.Require(t, len(decodeSuccessMessage(t, body)) == 0, "render for a banned requester body=%s, want no push", body)
}

func TestBirthdayMonitorHandlerAppliesCNMySekaiPolicy(t *testing.T) {
	f := newBirthdayGuardFixture(t, "cn")

	body := f.monitor(t, nil, f.request)
	want := i18n.T("mysekai.cn_gate.notice_counted", i18n.Data{"Region": i18n.RegionLabel("cn"), "Attempts": 1, "Threshold": accountdata.CNMySekaiAttemptThreshold})
	assertSingleTextMessageContains(t, body, want)
	testutil.Require(t, !strings.Contains(string(body), "client_actions"), "blocked CN subscribe returned client actions: %s", body)
	testutil.Require(t, f.subscriptionCount(t) == 0, "blocked CN requester created a subscription")
	testutil.Require(t, f.requester(t).PjskCnMysekaiAttempts == 1, "CN attempts = %d, want 1", f.requester(t).PjskCnMysekaiAttempts)

	f.app.Config.AllowCNMySekai = []harukiConfig.MySekaiCNWhitelistEntry{{Platform: "qq", GroupID: "group-1"}}
	body = f.monitor(t, nil, f.request)
	assertSingleTextMessageContains(t, body, i18n.T("subscription.birthday.updated", i18n.Data{"Minutes": 10}))
	testutil.Require(t, strings.Contains(string(body), "hmes_sse"), "allowlisted CN subscribe body=%s", body)
	testutil.Require(t, f.subscriptionCount(t) == 1, "allowlisted CN requester has no subscription")
}

func TestBirthdayMonitorRenderAppliesCNMySekaiPolicy(t *testing.T) {
	client := newAPIBirthdayDB(t)
	sub := createAPIBirthdaySubscription(t, client)
	sub, err := client.MysekaiBirthdaySubscription.UpdateOne(sub).SetRegion("cn").Save(context.Background())
	testutil.Require(t, err == nil, "move subscription to cn: %v", err)
	empty := storeAPIBirthdayEvent(t, client, sub, true, nil)

	// The runtime reads the App once, when the route is registered.
	register := func(renderApp *renderapp.App) *fiber.App {
		app := fiber.New()
		app.Post("/bots/:botId/render", makeBirthdayMonitorRenderHandler(newTestBotRouteDeps(t, renderApp), nil))
		return app
	}
	renderApp := &renderapp.App{PJSK: client}
	request := birthdayRenderRequest{
		Platform: "qq", PlatformUserID: sub.PlatformUserID, PlatformGroupID: sub.PlatformGroupID,
		SelfID: sub.SelfID, SubscriptionID: fmt.Sprint(sub.ID), Token: sub.Token, EventID: empty.EventID,
	}
	_, body := birthdayHandlerRequest(t, register(renderApp), http.MethodPost, "/bots/bot-1/render", request, fiber.MIMEApplicationJSON)
	testutil.Require(t, len(decodeSuccessMessage(t, body)) == 0, "blocked CN render body=%s, want no push", body)

	renderApp.Config.AllowCNMySekai = []harukiConfig.MySekaiCNWhitelistEntry{{Platform: "qq", GroupID: sub.PlatformGroupID, BotID: "bot-1"}}
	_, body = birthdayHandlerRequest(t, register(renderApp), http.MethodPost, "/bots/bot-1/render", request, fiber.MIMEApplicationJSON)
	testutil.Require(t, strings.Contains(string(body), subscription.EmptyBirthdayMonitorMessage), "allowlisted CN render body=%s", body)
}

// tracedMonitor sends req through the command trace and returns the reply and
// the log it left.
func (f *birthdayGuardFixture) tracedMonitor(t *testing.T, req BotCommandRequest) (string, string) {
	t.Helper()
	var output bytes.Buffer
	logger.SetGlobalFileWriter(&output)
	defer logger.SetGlobalFileWriter(os.Stdout)
	app := fiber.New()
	app.Post("/api/v2/bot/:botId/pjsk/mysekai/birthday-monitor", newCommandTraceMiddleware(false),
		makeBirthdayMonitorHandler(newTestBotRouteDeps(t, f.app), &birthdayMonitorTestGuard{allow: true}, nil))
	resp, body := birthdayHandlerRequest(t, app, http.MethodPost, "/api/v2/bot/66666666/pjsk/mysekai/birthday-monitor", req, fiber.MIMEApplicationJSON)
	testutil.Require(t, resp.StatusCode == fiber.StatusOK, "monitor status=%d body=%s", resp.StatusCode, body)
	return string(body), output.String()
}

// A refusal the requester can act on is "rejected" with its reason, as for
// registry commands; only real failures count as errors.
func TestBirthdayMonitorSeparatesRefusalsFromFailures(t *testing.T) {
	ctx := context.Background()
	f := newBirthdayGuardFixture(t, "jp")

	cancel := f.request
	cancel.MatchedCommand = "/烤森生日取消监听"
	cancel.Message = onebot11.Message{onebot11.Text("/烤森生日取消监听")}
	body, logged := f.tracedMonitor(t, cancel)
	testutil.Require(t, strings.Contains(body, i18n.T("subscription.birthday.none_active")), "cancel reply = %s", body)
	requireBirthdayMonitorLog(t, logged, "birthday monitor cancel rejected", "rejected", "not_found subscription.birthday.none_active")

	err := f.pjsk.UserBinding.Update().SetVerified(false).Exec(ctx)
	testutil.Require(t, err == nil, "unverify birthday binding: %v", err)
	body, logged = f.tracedMonitor(t, f.request)
	testutil.Require(t, strings.Contains(body, i18n.T("subscription.birthday.unverified")), "unverified reply = %s", body)
	requireBirthdayMonitorLog(t, logged, "birthday monitor upsert rejected", "rejected", "setup subscription.birthday.unverified")

	err = f.pjsk.UserBinding.Update().SetVerified(true).Exec(ctx)
	testutil.Require(t, err == nil, "verify birthday binding: %v", err)
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "refused", http.StatusBadRequest)
	}))
	t.Cleanup(broken.Close)
	f.app.Toolbox = sekaiapi.NewToolboxClient(&harukiConfig.ToolboxConfig{BaseURL: broken.URL, APIToken: "test"})
	body, logged = f.tracedMonitor(t, f.request)
	testutil.Require(t, strings.Contains(body, i18n.T("subscription.birthday.sync_failed")), "failure reply = %s", body)
	requireBirthdayMonitorLog(t, logged, "birthday monitor upsert failed", "error", "unavailable subscription.birthday.sync_failed")

	_, logged = newBirthdayGuardFixture(t, "cn").tracedMonitor(t, f.request)
	requireBirthdayMonitorLog(t, logged, "birthday monitor upsert rejected", "rejected", subscription.ErrRegionNotAllowed.Error())
}

func requireBirthdayMonitorLog(t *testing.T, logged, msg, outcome, reason string) {
	t.Helper()
	testutil.Require(t, strings.Contains(logged, `msg="`+msg+`"`), "log misses %q: %s", msg, logged)
	testutil.Require(t, strings.Contains(logged, `error_message="`+reason), "log misses reason %q: %s", reason, logged)
	testutil.Require(t, strings.Contains(logged, "outcome="+outcome), "trace outcome is not %q: %s", outcome, logged)
}
