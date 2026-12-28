package pjsk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	usersdb "haruki-cloud/database/users"
	usersenttest "haruki-cloud/database/users/enttest"
	botapps "haruki-cloud/internal/bot/apps"
	botelection "haruki-cloud/internal/bot/election"
	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/identity"
	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/accountdata"
	renderapp "haruki-cloud/internal/pjsk/render/app"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/alicebob/miniredis/v2"
	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
)

const (
	ownAppID   = "100"
	otherAppID = "200"
)

func testQID(person, appID string) string {
	return strings.Repeat(person, 32) + "_" + appID
}

// appCheckApp serves /逮捕 and the birthday monitor push routes behind the
// app check, with real account data and a response election, whose execution
// runs on a detached context.
func appCheckApp(t *testing.T, mode botapps.Mode, source botapps.Source) (*fiber.App, *usersdb.Client) {
	t.Helper()
	return appCheckAppWith(t, botapps.NewChecker(source, mode, nil), 10*time.Millisecond)
}

func appCheckAppWith(t *testing.T, checker *botapps.Checker, electionWindow time.Duration) (*fiber.App, *usersdb.Client) {
	t.Helper()
	pjskClient := newAPIBirthdayDB(t)
	driver, err := entsql.Open(dialect.SQLite, fmt.Sprintf("file:app_check_users_%d?mode=memory&cache=shared&_fk=1", time.Now().UnixNano()))
	if err != nil {
		t.Fatal(err)
	}
	// Two requests at once would get "database table is locked" from SQLite.
	driver.DB().SetMaxOpenConns(1)
	usersClient := usersenttest.NewClient(t, usersenttest.WithOptions(usersdb.Driver(driver)))
	t.Cleanup(func() { _ = usersClient.Close() })
	deps := newTestBotRouteDeps(t, &renderapp.App{
		PJSK:     pjskClient,
		Bindings: accountdata.NewBindingService(pjskClient, identity.NewResolver(usersClient), apiBirthdayProfileValidator{}),
	})

	redisClient := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	coordinator := botelection.NewCoordinator(context.Background(), redisClient, electionWindow, botelection.Options{})
	t.Cleanup(func() {
		coordinator.Close()
		_ = redisClient.Close()
	})

	app := fiber.New()
	routes := app.Group(botRouteBase + "/:botId/pjsk")
	routes.Use(verifyRegisteredApp(checker))
	routes.Post("/arrest", makeBotHandler(deps.Commands, coordinator, nil, nil, "arrest", []string{"/逮捕"}))
	routes.Post("/"+birthdayMonitorCommandPath+"/render", makeBirthdayMonitorRenderHandler(deps, nil))
	routes.Post("/"+birthdayMonitorCommandPath+"/ack", makeBirthdayMonitorAckHandler(deps, nil))
	return app, usersClient
}

func registeredApps(botID int) botapps.Source {
	return func(context.Context) (map[botapps.AppKey]botapps.App, error) {
		return map[botapps.AppKey]botapps.App{{Platform: "qqbot", ID: ownAppID}: {BotID: botID, Enabled: true}}, nil
	}
}

func testBotNumber(t *testing.T) int {
	t.Helper()
	id, err := strconv.Atoi(testBotID)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func arrestRequest(target string) BotCommandRequest {
	return BotCommandRequest{
		Platform: "qqbot", PlatformUserID: testQID("0a", ownAppID), PlatformGroupID: testQID("0b", ownAppID), SelfID: ownAppID,
		MatchedCommand: "/逮捕", Message: onebot11.Message{onebot11.Text("/逮捕 "), onebot11.At(target)},
	}
}

func appCheckPost(t *testing.T, app *fiber.App, path string, req BotCommandRequest) onebot11.Message {
	t.Helper()
	resp, err := app.Test(newBotPOSTRequest(botPJSKPath(path), req), fiber.TestConfig{Timeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("status = %d body = %s", resp.StatusCode, body)
	}
	return decodeSuccessMessage(t, body)
}

func replyText(message onebot11.Message) string {
	var text strings.Builder
	for _, segment := range onebot11.ParseMessage(message) {
		if data, ok := segment.Data.(onebot11.TextData); ok {
			text.WriteString(data.Text)
		}
	}
	return text.String()
}

func TestOfficialBotMentionOfAnotherAppIsRefused(t *testing.T) {
	app, users := appCheckApp(t, botapps.ModeEnforce, registeredApps(testBotNumber(t)))

	got := replyText(appCheckPost(t, app, "arrest", arrestRequest(testQID("0c", otherAppID))))
	if want := i18n.T("binding.target_other_bot"); got != want {
		t.Fatalf("mention of another app: %q, want %q", got, want)
	}
	for _, u := range users.User.Query().AllX(t.Context()) {
		if strings.HasSuffix(u.UserID, "_"+otherAppID) {
			t.Fatal("the refused identity was created")
		}
	}

	// Another sender: the election drops a repeated command of the same one.
	same := arrestRequest(testQID("0c", ownAppID))
	same.PlatformUserID = testQID("0d", ownAppID)
	got = replyText(appCheckPost(t, app, "arrest", same))
	if want := i18n.T("binding.target_not_bound"); got != want {
		t.Fatalf("mention in the same app: %q, want %q", got, want)
	}
}

func TestOfficialBotAppCheckModes(t *testing.T) {
	botID := testBotNumber(t)
	unavailable := botapps.Source(func(context.Context) (map[botapps.AppKey]botapps.App, error) { return nil, errors.New("down") })
	target := testQID("0c", otherAppID)
	for _, tc := range []struct {
		name   string
		mode   botapps.Mode
		source botapps.Source
		want   string
	}{
		{"enforce, app of another bot", botapps.ModeEnforce, registeredApps(botID + 1), i18n.T("account.api.bot_app_unregistered")},
		{"enforce, registry unavailable", botapps.ModeEnforce, unavailable, i18n.RequestFailed().String()},
		{"log-only", botapps.ModeLogOnly, registeredApps(botID + 1), i18n.T("binding.target_not_bound")},
		{"off", botapps.ModeOff, registeredApps(botID + 1), i18n.T("binding.target_not_bound")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, _ := appCheckApp(t, tc.mode, tc.source)
			if got := replyText(appCheckPost(t, app, "arrest", arrestRequest(target))); got != tc.want {
				t.Fatalf("reply = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestOfficialBotAppCheckLeavesOrdinaryQQAlone(t *testing.T) {
	app, _ := appCheckApp(t, botapps.ModeEnforce, registeredApps(1))
	req := arrestRequest("67890")
	req.Platform, req.PlatformUserID, req.PlatformGroupID, req.SelfID = "qq", "12345", "555", "999"
	if got, want := replyText(appCheckPost(t, app, "arrest", req)), i18n.T("binding.target_not_bound"); got != want {
		t.Fatalf("reply = %q, want %q", got, want)
	}
}

// closedApps registers one app of each closed platform for botID.
func closedApps(botID int) botapps.Source {
	return func(context.Context) (map[botapps.AppKey]botapps.App, error) {
		app := botapps.App{BotID: botID, Name: "测试机器人", Enabled: true}
		return map[botapps.AppKey]botapps.App{{Platform: "discord", ID: ownAppID}: app, {Platform: "telegram", ID: ownAppID}: app}, nil
	}
}

func TestClosedPlatformsNeedARegisteredAppInEveryMode(t *testing.T) {
	request := func(platform, selfID string) BotCommandRequest {
		req := arrestRequest("67890")
		req.Platform, req.PlatformUserID, req.PlatformGroupID, req.SelfID = platform, "12345", "555", selfID
		return req
	}
	unregistered := i18n.T("account.api.bot_app_unregistered")
	for _, mode := range []botapps.Mode{botapps.ModeOff, botapps.ModeLogOnly, botapps.ModeEnforce} {
		t.Run(string(mode), func(t *testing.T) {
			app, users := appCheckApp(t, mode, closedApps(testBotNumber(t)))
			for name, req := range map[string]BotCommandRequest{
				"unregistered app":           request("discord", otherAppID),
				"no app":                     request("telegram", ""),
				"platform spelled otherwise": request("Discord", ownAppID),
			} {
				if got := replyText(appCheckPost(t, app, "arrest", req)); got != unregistered {
					t.Fatalf("%s: reply = %q", name, got)
				}
			}
			if n := users.User.Query().CountX(t.Context()); n != 0 {
				t.Fatalf("refused requests created %d users", n)
			}
			// The command runs on the election's detached context: the target can
			// only be looked up when the checked app reached it.
			for _, platform := range []string{"discord", "telegram"} {
				if got, want := replyText(appCheckPost(t, app, "arrest", request(platform, ownAppID))), i18n.T("binding.target_not_bound"); got != want {
					t.Fatalf("%s: reply = %q, want %q", platform, got, want)
				}
			}
		})
	}
	// Without a registry nobody can be registered.
	app, _ := appCheckAppWith(t, nil, 10*time.Millisecond)
	if got := replyText(appCheckPost(t, app, "arrest", request("discord", ownAppID))); got != unregistered {
		t.Fatalf("nil checker: reply = %q", got)
	}
}

func TestRefusedPushRenderIsSilentAndAckIsNotChecked(t *testing.T) {
	app, _ := appCheckApp(t, botapps.ModeEnforce, registeredApps(1))
	if message := appCheckPost(t, app, birthdayMonitorCommandPath+"/render", arrestRequest("")); len(message) != 0 {
		t.Fatalf("refused render replied %+v", message)
	}
	// The ack handler itself answers, here with an error for an unknown event.
	// The router takes any letter case and a trailing slash.
	for _, path := range []string{"/ack", "/ACK", "/ack/"} {
		message := appCheckPost(t, app, birthdayMonitorCommandPath+path, arrestRequest(""))
		if text := replyText(message); text == "" || text == i18n.T("account.api.bot_app_unregistered") {
			t.Fatalf("%s: reply = %q", path, text)
		}
	}
	if message := appCheckPost(t, app, birthdayMonitorCommandPath+"/Render/", arrestRequest("")); len(message) != 0 {
		t.Fatalf("refused render replied %+v", message)
	}
}

// Two bots receive the same command and join the response election together.
// What the exempt one may read must not reach the other one through it.
func TestLogOnlyBotDoesNotShareItsResultWithAnEnforcedBot(t *testing.T) {
	const exemptBotID = "87654321"
	checker := botapps.NewChecker(registeredApps(testBotNumber(t)), botapps.ModeEnforce, []string{exemptBotID})
	app, _ := appCheckAppWith(t, checker, 300*time.Millisecond)
	want := map[string]string{
		botRouteBase + "/" + exemptBotID + "/pjsk/arrest": i18n.T("binding.target_not_bound"),
		botPJSKPath("arrest"):                             i18n.T("binding.target_other_bot"),
	}
	var wg sync.WaitGroup
	for path, reply := range want {
		wg.Go(func() {
			resp, err := app.Test(newBotPOSTRequest(path, arrestRequest(testQID("0c", otherAppID))), fiber.TestConfig{Timeout: 10 * time.Second})
			if err != nil {
				t.Error(err)
				return
			}
			defer resp.Body.Close()
			// JSON may escape the text, so it is compared decoded.
			var envelope renderEnvelope
			if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
				t.Error(err)
				return
			}
			var message onebot11.Message
			if err := json.Unmarshal(envelope.Data, &message); err != nil {
				t.Error(err)
				return
			}
			if got := replyText(message); got != reply {
				t.Errorf("%s: reply = %q, want %q", path, got, reply)
			}
		})
	}
	wg.Wait()
}
