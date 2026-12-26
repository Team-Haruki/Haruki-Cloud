package apps

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	botenttest "haruki-cloud/database/bot/enttest"
	"haruki-cloud/internal/core/qqbot"
	"haruki-cloud/utils/logger"

	_ "github.com/mattn/go-sqlite3"
)

const botID = "11111111"

var hash = strings.Repeat("0a", 32)

func fixedSource(apps map[string]App) Source {
	return func(context.Context) (map[string]App, error) { return apps, nil }
}

func validRequest() Request {
	return Request{BotID: botID, Platform: "qqbot", SelfID: "100", UserID: hash + "_100", GroupID: hash + "_100"}
}

func TestParseMode(t *testing.T) {
	for raw, want := range map[string]Mode{"": ModeLogOnly, " Log-Only ": ModeLogOnly, "off": ModeOff, "ENFORCE": ModeEnforce} {
		if got, err := ParseMode(raw); err != nil || got != want {
			t.Errorf("ParseMode(%q) = %q, %v", raw, got, err)
		}
	}
	if _, err := ParseMode("enforced"); err == nil {
		t.Error("an unknown mode was accepted")
	}
}

func TestCheckRules(t *testing.T) {
	source := fixedSource(map[string]App{
		"100": {BotID: 11111111, Name: "Bot", Enabled: true},
		"200": {BotID: 22222222, Enabled: true},
		"300": {BotID: 11111111},
	})
	with := func(change func(*Request)) Request {
		req := validRequest()
		change(&req)
		return req
	}
	app := func(id string) Request {
		return with(func(r *Request) { r.SelfID, r.UserID, r.GroupID = id, hash+"_"+id, "" })
	}
	for _, tc := range []struct {
		name string
		req  Request
		want string
	}{
		{"registered, group", validRequest(), ""},
		{"registered, direct message", with(func(r *Request) { r.GroupID = "" }), ""},
		{"user of another app", with(func(r *Request) { r.UserID = hash + "_200" }), reasonUserApp},
		{"self_id of another app", with(func(r *Request) { r.SelfID = "200" }), reasonUserApp},
		{"self_id missing", with(func(r *Request) { r.SelfID = "" }), reasonUserApp},
		{"user is not a QID", with(func(r *Request) { r.UserID = "12345" }), reasonUser},
		{"group of another app", with(func(r *Request) { r.GroupID = hash + "_200" }), reasonGroup},
		{"group is not a QID", with(func(r *Request) { r.GroupID = "12345" }), reasonGroup},
		{"platform spelled differently", with(func(r *Request) { r.Platform = "QQBot" }), reasonPlatform},
		{"unregistered app", app("999"), reasonUnregistered},
		{"app of another bot", app("200"), reasonOtherBot},
		{"disabled app", app("300"), reasonDisabled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := captureLog(t)
			enforce := NewChecker(source, ModeEnforce, nil)
			got := enforce.Check(t.Context(), tc.req)
			if got.Refused != (tc.want != "") || got.Unavailable {
				t.Fatalf("enforce: %+v", got)
			}
			if tc.want == "" && (got.Scope == nil || got.Scope.AppID != "100" || !got.Scope.Enforce) {
				t.Fatalf("enforce scope = %+v", got.Scope)
			}
			if tc.want == "" && (got.Scope.App == nil || *got.Scope.App != qqbot.App{ID: "100", BotID: botID, Name: "Bot"}) {
				t.Fatalf("verified app = %+v", got.Scope.App)
			}
			requireOnlyReason(t, out, tc.want)

			logOnly := NewChecker(source, ModeLogOnly, nil)
			got = logOnly.Check(t.Context(), tc.req)
			if got.Refused || got.Scope != nil && got.Scope.Enforce {
				t.Fatalf("log-only: %+v", got)
			}
			// A request that only runs because failures are just logged proves
			// no app.
			if verified := got.Scope != nil && got.Scope.App != nil; verified != (tc.want == "") {
				t.Fatalf("log-only: verified app = %t", verified)
			}
			requireOnlyReason(t, out, tc.want)
		})
	}
}

// captureLog returns the lines the package logs during the test.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var out bytes.Buffer
	previous := logger.DefaultLogger
	logger.SetDefaultLogger(logger.NewLogger("test", "INFO", &out))
	t.Cleanup(func() { logger.SetDefaultLogger(previous) })
	return &out
}

// requireOnlyReason checks that out holds one failure with reason and nothing
// else, and empties it. A blank reason means nothing was logged.
func requireOnlyReason(t *testing.T, out *bytes.Buffer, reason string) {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	out.Reset()
	if reason == "" {
		if lines[0] != "" {
			t.Fatalf("logged %q", lines)
		}
		return
	}
	if len(lines) != 1 || !strings.Contains(lines[0], "reason="+reason+" ") {
		t.Fatalf("logged %q, want one line with reason %s", lines, reason)
	}
}

func TestCheckSkipsOtherPlatformsAndOffMode(t *testing.T) {
	failing := Source(func(context.Context) (map[string]App, error) { return nil, errors.New("must not be read") })
	if got := NewChecker(failing, ModeEnforce, nil).Check(t.Context(), Request{BotID: botID, Platform: "qq", UserID: "12345"}); got != (Result{}) {
		t.Fatalf("qq request: %+v", got)
	}
	if NewChecker(failing, ModeOff, nil) != nil || NewChecker(nil, ModeEnforce, nil) != nil {
		t.Fatal("nothing to check must give a nil checker")
	}
	if got := (*Checker)(nil).Check(t.Context(), validRequest()); got != (Result{}) {
		t.Fatalf("nil checker: %+v", got)
	}
}

func TestLogOnlyBotIsExemptFromEnforce(t *testing.T) {
	c := NewChecker(fixedSource(nil), ModeEnforce, []string{" " + botID})
	if got := c.Check(t.Context(), validRequest()); got.Refused || got.Scope == nil || got.Scope.Enforce {
		t.Fatalf("exempt bot: %+v", got)
	}
	other := validRequest()
	other.BotID = "22222222"
	if got := c.Check(t.Context(), other); !got.Refused {
		t.Fatalf("other bot: %+v", got)
	}
}

func TestRegistryKeepsThePreviousAppsWhenALoadFails(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	var loads int
	var fail bool
	apps := map[string]App{}
	c := NewChecker(func(context.Context) (map[string]App, error) {
		loads++
		if fail {
			return nil, errors.New("database is down")
		}
		return apps, nil
	}, ModeEnforce, nil)
	c.registry.now = func() time.Time { return now }
	check := func() Result { return c.Check(context.Background(), validRequest()) }

	fail = true
	if got := check(); !got.Refused || !got.Unavailable {
		t.Fatalf("never loaded: %+v", got)
	}
	if check(); loads != 1 {
		t.Fatalf("a failed load was repeated at once (%d loads)", loads)
	}
	now, fail = now.Add(registryRetry), false
	if got := check(); !got.Refused || got.Unavailable {
		t.Fatalf("empty registry: %+v", got)
	}
	apps = map[string]App{"100": {BotID: 11111111, Enabled: true}}
	if got := check(); !got.Refused {
		t.Fatalf("the registry was reloaded before its TTL: %+v", got)
	}
	now = now.Add(registryTTL)
	if got := check(); got.Refused {
		t.Fatalf("a new row is not in effect after the TTL: %+v", got)
	}
	now, fail = now.Add(registryTTL), true
	if got := check(); got.Refused {
		t.Fatalf("a failed reload dropped the previous apps: %+v", got)
	}
}

func TestRegistryLoadIsSharedAndSurvivesItsCaller(t *testing.T) {
	var loads atomic.Int32
	release := make(chan struct{})
	r := newRegistry(func(ctx context.Context) (map[string]App, error) {
		loads.Add(1)
		<-release
		return map[string]App{"100": {BotID: 1, Enabled: true}}, ctx.Err()
	})
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, found, err := r.lookup(ctx, "100"); err != nil || !found {
				t.Errorf("lookup = %v, %v", found, err)
			}
		})
	}
	cancel()
	close(release)
	wg.Wait()
	if n := loads.Load(); n != 1 {
		t.Fatalf("%d loads, want 1", n)
	}
}

func TestDatabaseSourceReadsRowsAddedWithPlainSQL(t *testing.T) {
	client := botenttest.Open(t, "sqlite3", "file:bot_apps?mode=memory&cache=shared&_fk=1")
	t.Cleanup(func() { _ = client.Close() })
	client.BotApp.Create().SetBotID(11111111).SetPlatform("qqbot").SetAppID("100").SetDisplayName("Bot").ExecX(t.Context())
	client.BotApp.Create().SetBotID(11111111).SetPlatform("qqbot").SetAppID("300").SetEnabled(false).ExecX(t.Context())
	client.BotApp.Create().SetBotID(11111111).SetPlatform("other").SetAppID("400").ExecX(t.Context())
	if err := client.BotApp.Create().SetBotID(22222222).SetPlatform("qqbot").SetAppID("100").Exec(t.Context()); err == nil {
		t.Fatal("one app was registered for two bots")
	}
	apps, err := DatabaseSource(client)(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(apps) != 2 || apps["100"] != (App{BotID: 11111111, Name: "Bot", Enabled: true}) || apps["300"] != (App{BotID: 11111111}) {
		t.Fatalf("apps = %+v", apps)
	}
}

func TestFailureLogNamesTheAppAndNeverTheUser(t *testing.T) {
	out := captureLog(t)
	c := NewChecker(fixedSource(nil), ModeLogOnly, nil)
	for range 3 {
		c.Check(t.Context(), validRequest())
	}
	text := out.String()
	for _, want := range []string{"bot_id=" + botID, "self_id=100", "user_app_id=100"} {
		if !strings.Contains(text, want) {
			t.Errorf("the log lacks %s: %s", want, text)
		}
	}
	if strings.Contains(text, hash) {
		t.Fatalf("the log names a user: %s", text)
	}
	requireOnlyReason(t, out, reasonUnregistered)
	for raw, want := range map[string]string{"": "", " 100 ": "100", "10a": "invalid", strings.Repeat("1", 21): "invalid"} {
		if got := loggableAppID(raw); got != want {
			t.Errorf("loggableAppID(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestFailingRegistryIsLoggedRarely(t *testing.T) {
	out := captureLog(t)
	now := time.Unix(1_700_000_000, 0)
	c := NewChecker(func(context.Context) (map[string]App, error) { return nil, errors.New("down") }, ModeLogOnly, nil)
	c.registry.now = func() time.Time { return now }
	for range 5 {
		c.Check(t.Context(), validRequest())
		now = now.Add(registryRetry)
	}
	if n := strings.Count(out.String(), "registry could not be read"); n != 1 {
		t.Fatalf("logged %d times, want 1:\n%s", n, out)
	}
}
