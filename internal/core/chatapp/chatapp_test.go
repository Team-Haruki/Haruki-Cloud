package chatapp

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"haruki-cloud/internal/testutil"
	"haruki-cloud/utils/logger"
	"haruki-cloud/utils/usererror"
)

var hash = strings.Repeat("0a", 32)

func TestAppIDOf(t *testing.T) {
	for id, want := range map[string]string{
		hash + "_102070411":                  "102070411",
		hash + "_":                           "",
		hash:                                 "",
		hash + "_12a":                        "",
		" " + hash + "_1":                    "",
		hash + "_1 ":                         "",
		hash + "_1\n":                        "",
		strings.ToUpper(hash) + "_1":         "",
		hash[1:] + "_1":                      "",
		hash + "_" + strings.Repeat("1", 21): "",
		"12345":                              "",
		"":                                   "",
	} {
		got, ok := AppIDOf(id)
		if got != want || ok != (want != "") {
			t.Errorf("AppIDOf(%q) = %q, %v, want %q", id, got, ok, want)
		}
	}
}

func TestCheckIdentity(t *testing.T) {
	enforced := WithScope(context.Background(), Scope{Platform: QQBot, AppID: "1", Enforce: true})
	logged := WithScope(context.Background(), Scope{Platform: QQBot, AppID: "1"})
	for _, tc := range []struct {
		name, platform, id string
		refused            bool
	}{
		{"own app", "qqbot", hash + "_1", false},
		{"other app", "qqbot", hash + "_2", true},
		{"not a QID", "qqbot", "12345", true},
		{"platform spelled differently", " QQBot", hash + "_1", true},
		{"other platform", "qq", "12345", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckIdentity(enforced, tc.platform, tc.id)
			if tc.refused {
				testutil.RequireUserError(t, err, usererror.CodeForbidden, "binding.target_other_bot")
			} else if err != nil {
				t.Fatalf("CheckIdentity() = %v", err)
			}
			for name, ctx := range map[string]context.Context{"log-only": logged, "no scope": context.Background()} {
				if err := CheckIdentity(ctx, tc.platform, tc.id); err != nil {
					t.Fatalf("%s: CheckIdentity() = %v", name, err)
				}
			}
		})
	}
}

// A user of a closed platform has a public ID, so only a checked request of that
// platform may name one: not a request of another platform, one that failed the
// check, or work without a request.
func TestCheckIdentityOfClosedPlatforms(t *testing.T) {
	scoped := func(platform string, app *App) context.Context {
		return WithScope(t.Context(), Scope{Platform: platform, AppID: "1", Enforce: true, App: app})
	}
	for _, platform := range []string{Discord, Telegram} {
		app := &App{Platform: platform, ID: "1", BotID: "7"}
		if err := CheckIdentity(scoped(platform, app), platform, "12345"); err != nil {
			t.Fatalf("%s: a checked request was refused: %v", platform, err)
		}
		other := Discord
		if platform == Discord {
			other = Telegram
		}
		for name, tc := range map[string]struct {
			ctx          context.Context
			platform, id string
		}{
			"no scope":                     {t.Context(), platform, "12345"},
			"no context":                   {nil, platform, "12345"},
			"no verified app":              {scoped(platform, nil), platform, "12345"},
			"other closed platform":        {scoped(other, app), platform, "12345"},
			"official bot":                 {scoped(QQBot, app), platform, "12345"},
			"platform spelled otherwise":   {scoped(platform, app), strings.ToUpper(platform), "12345"},
			"platform with a space":        {scoped(platform, app), platform + " ", "12345"},
			"not a number":                 {scoped(platform, app), platform, hash + "_1"},
			"no user":                      {scoped(platform, app), platform, ""},
			"another spelling of a number": {scoped(platform, app), platform, "012345"},
		} {
			t.Run(platform+"/"+name, func(t *testing.T) {
				testutil.RequireUserError(t, CheckIdentity(tc.ctx, tc.platform, tc.id), usererror.CodeForbidden, "binding.target_other_bot")
			})
		}
		// Nor may its own requests name users of an official bot.
		testutil.RequireUserError(t, CheckIdentity(scoped(platform, app), QQBot, hash+"_1"), usererror.CodeForbidden, "binding.target_other_bot")
	}
}

func TestIDsOfClosedPlatforms(t *testing.T) {
	for id, want := range map[string][2]bool{
		"1": {true, true}, "123456789012345678": {true, true}, "-1001234567890": {false, true},
		"": {}, "0": {}, "-0": {}, "01": {}, "+1": {}, " 1": {}, "1\n": {}, "１": {}, strings.Repeat("1", 21): {},
	} {
		if got := [2]bool{ValidUserID(id), ValidGroupID(id)}; got != want {
			t.Errorf("%q: user, group = %v, want %v", id, got, want)
		}
	}
}

// The Toolbox client accepts a nil context.
func TestCheckIdentityWithoutContext(t *testing.T) {
	var ctx context.Context
	if err := CheckIdentity(ctx, QQBot, hash+"_1"); err != nil {
		t.Fatalf("CheckIdentity() = %v", err)
	}
}

func TestLogOnlyMismatchIsLoggedOnceAndWithoutTheUser(t *testing.T) {
	var out bytes.Buffer
	previous := logger.DefaultLogger
	logger.SetDefaultLogger(logger.NewLogger("test", "INFO", &out))
	t.Cleanup(func() { logger.SetDefaultLogger(previous) })
	ctx := WithScope(context.Background(), Scope{Platform: QQBot, AppID: "71"})
	for range 3 {
		if err := CheckIdentity(ctx, QQBot, hash+"_72"); err != nil {
			t.Fatal(err)
		}
	}
	if text := out.String(); strings.Count(text, "identity_app_id=72") != 1 || strings.Contains(text, hash) {
		t.Fatalf("log = %q", text)
	}
}
