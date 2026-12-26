package qqbot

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
	enforced := WithScope(context.Background(), Scope{AppID: "1", Enforce: true})
	logged := WithScope(context.Background(), Scope{AppID: "1"})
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

// The Toolbox client accepts a nil context.
func TestCheckIdentityWithoutContext(t *testing.T) {
	var ctx context.Context
	if err := CheckIdentity(ctx, Platform, hash+"_1"); err != nil {
		t.Fatalf("CheckIdentity() = %v", err)
	}
}

func TestLogOnlyMismatchIsLoggedOnceAndWithoutTheUser(t *testing.T) {
	var out bytes.Buffer
	previous := logger.DefaultLogger
	logger.SetDefaultLogger(logger.NewLogger("test", "INFO", &out))
	t.Cleanup(func() { logger.SetDefaultLogger(previous) })
	ctx := WithScope(context.Background(), Scope{AppID: "71"})
	for range 3 {
		if err := CheckIdentity(ctx, Platform, hash+"_72"); err != nil {
			t.Fatal(err)
		}
	}
	if text := out.String(); strings.Count(text, "identity_app_id=72") != 1 || strings.Contains(text, hash) {
		t.Fatalf("log = %q", text)
	}
}
