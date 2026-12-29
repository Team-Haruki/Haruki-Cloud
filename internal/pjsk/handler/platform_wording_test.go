package handler

import (
	"errors"
	"strings"
	"testing"

	"haruki-cloud/config"
	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/accountdata"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/internal/testutil"
	"haruki-cloud/utils/usererror"
)

func TestWithPlatformWordingForOfficialBots(t *testing.T) {
	binding := &accountdata.ResolvedBinding{
		Server: "jp", PJSKUserID: "12345678901234",
		Visibility: accountdata.UniformVisibility(false), SuiteVisible: true, MySekaiVisible: true,
	}
	for _, tc := range []struct {
		name string
		err  error
		id   string
	}{
		{"no data", suiteDataNotFoundError(nil), "binding.data.not_found_qqbot"},
		{"no data of an account", suiteDataNotFoundError(binding), "binding.data.not_found_account_qqbot"},
		{"denied", normalizeToolboxDataFetchError(sekaiapi.ErrInvalidPlatformUser, "suite", nil, false), "binding.toolbox.access_denied_qqbot"},
		{"denied for an account", normalizeToolboxDataFetchError(sekaiapi.ErrInvalidPlatformUser, "mysekai", binding, false), "binding.toolbox.access_denied_account_qqbot"},
		{"denied, not normalized yet", sekaiapi.ErrInvalidPlatformUser, "upstream.toolbox.access_denied_qqbot"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			typed := testutil.RequireUserError(t, withPlatformWording("qqbot", false, tc.err), usererror.CodeSetup, tc.id)
			text := typed.Error()
			if strings.Contains(text, "当前 QQ 号") || !strings.Contains(text, "QID") || strings.Contains(text, "<no value>") {
				t.Fatalf("official bot reply = %q", text)
			}
			if before, ok := usererror.As(tc.err); ok && !errors.Is(typed.Cause, before.Cause) {
				t.Fatalf("cause = %v, want %v", typed.Cause, before.Cause)
			}
			if got := withPlatformWording("qq", false, tc.err); !errors.Is(got, tc.err) {
				t.Fatalf("an ordinary QQ request got a changed reply: %v", got)
			}
		})
	}
}

// Discord and Telegram users have neither a QQ number nor a QID.
func TestWithPlatformWordingForShortCodePlatforms(t *testing.T) {
	binding := &accountdata.ResolvedBinding{
		Server: "jp", PJSKUserID: "12345678901234",
		Visibility: accountdata.UniformVisibility(false), SuiteVisible: true, MySekaiVisible: true,
	}
	for platform, label := range map[string]string{"discord": "Discord", "telegram": "Telegram"} {
		for id, err := range map[string]error{
			"binding.data.not_found_code":                suiteDataNotFoundError(nil),
			"binding.data.not_found_account_code":        suiteDataNotFoundError(binding),
			"binding.toolbox.access_denied_code":         normalizeToolboxDataFetchError(sekaiapi.ErrInvalidPlatformUser, "suite", nil, false),
			"binding.toolbox.access_denied_account_code": normalizeToolboxDataFetchError(sekaiapi.ErrInvalidPlatformUser, "mysekai", binding, false),
			"upstream.toolbox.connection_required_code":  sekaiapi.ErrInvalidPlatformUser,
		} {
			text := testutil.RequireUserError(t, withPlatformWording(platform, false, err), usererror.CodeSetup, id).Error()
			if strings.Contains(text, "QQ") || strings.Contains(text, "QID") || !strings.Contains(text, label) || strings.Contains(text, "<no value>") {
				t.Errorf("%s: %s = %q", platform, id, text)
			}
		}
	}
}

func TestWithPlatformWordingLeavesOtherErrors(t *testing.T) {
	plain := errors.New("plain failure")
	banned := usererror.Forbidden(i18n.M("binding.toolbox.owner_banned", i18n.Data{"Data": privateDataLabel("suite")}))
	for _, err := range []error{nil, plain, banned, bindingRequiredError(nil, false)} {
		for _, platform := range []string{"qqbot", "discord", "telegram"} {
			if got := withPlatformWording(platform, false, err); !errors.Is(got, err) {
				t.Fatalf("withPlatformWording(%s, %v) = %v", platform, err, got)
			}
		}
	}
}

func TestExecuteRepliesWithOfficialBotWording(t *testing.T) {
	for platform, id := range map[string]string{
		"qq":      "binding.toolbox.access_denied",
		"qqbot":   "binding.toolbox.access_denied_qqbot",
		"discord": "binding.toolbox.access_denied_code",
	} {
		_, err := NewRuntime(&renderapp.App{}).Execute(t.Context(), &CommandRequest{
			RequesterPlatform: platform,
			executor: func(*ExecutionRuntime) (onebot11.Message, error) {
				return nil, sekaiapi.ErrInvalidPlatformUser
			},
		})
		testutil.RequireUserError(t, err, usererror.CodeSetup, id)
	}
}

func TestCardCatalogTitleUsesOfficialBotWording(t *testing.T) {
	title := cardCatalogSnapshotErrorTitle(sekaiapi.ErrInvalidPlatformUser, nil, false, "qqbot", false)
	if !strings.Contains(title, "QID") || strings.Contains(title, "当前 QQ 号") {
		t.Fatalf("card title = %q", title)
	}
}

// Once connections are open to all, nobody is sent to a page that is gone.
func TestWithPlatformWordingWhenConnectionsAreOpen(t *testing.T) {
	binding := &accountdata.ResolvedBinding{
		Server: "jp", PJSKUserID: "12345678901234",
		Visibility: accountdata.UniformVisibility(false), SuiteVisible: true, MySekaiVisible: true,
	}
	for name, tc := range map[string]struct {
		err                 error
		qq, shortCode, both string
	}{
		"no data":                {suiteDataNotFoundError(nil), "binding.data.not_found_connect", "binding.data.not_found_code", "抓包数据"},
		"no data of an account":  {suiteDataNotFoundError(binding), "binding.data.not_found_account_connect", "binding.data.not_found_account_code", "日服(JP)"},
		"denied":                 {normalizeToolboxDataFetchError(sekaiapi.ErrInvalidPlatformUser, "suite", nil, false), "binding.toolbox.access_denied_connect", "binding.toolbox.access_denied_code", "抓包数据"},
		"denied for an account":  {normalizeToolboxDataFetchError(sekaiapi.ErrInvalidPlatformUser, "mysekai", binding, false), "binding.toolbox.access_denied_account_connect", "binding.toolbox.access_denied_account_code", "日服(JP)"},
		"denied, not normalized": {sekaiapi.ErrInvalidPlatformUser, "upstream.toolbox.connection_required", "upstream.toolbox.connection_required_code", "授权"},
	} {
		t.Run(name, func(t *testing.T) {
			for platform, id := range map[string]string{
				"qq": tc.qq, " QQ": tc.qq, "qqbot": tc.shortCode, "QQBot": tc.shortCode, "discord": tc.shortCode,
			} {
				text := testutil.RequireUserError(t, withPlatformWording(platform, true, tc.err), usererror.CodeSetup, id).Error()
				if !strings.Contains(text, "HarukiBot 数据授权") || !strings.Contains(text, tc.both) || strings.Contains(text, "<no value>") {
					t.Errorf("%s reply = %q", platform, text)
				}
				if strings.Contains(text, "QID") || strings.Contains(text, "短码") == (id == tc.qq) {
					t.Errorf("%s reply names the wrong way to connect: %q", platform, text)
				}
			}
			for _, platform := range []string{"", "other"} {
				if got := withPlatformWording(platform, true, tc.err); !errors.Is(got, tc.err) || got.Error() != tc.err.Error() {
					t.Errorf("platform %q: reply changed to %v", platform, got)
				}
			}
		})
	}
}

func TestConnectionsOpenComesFromTheToolboxSettings(t *testing.T) {
	for name, tc := range map[string]struct {
		enabled, open bool
		want          string
	}{
		"off":               {false, false, "binding.toolbox.access_denied_qqbot"},
		"trial":             {true, false, "binding.toolbox.access_denied_qqbot"},
		"open to all":       {true, true, "binding.toolbox.access_denied_code"},
		"open without base": {false, true, "binding.toolbox.access_denied_qqbot"},
	} {
		t.Run(name, func(t *testing.T) {
			toolbox := sekaiapi.NewToolboxClient(&config.ToolboxConfig{ConnectionsEnabled: tc.enabled, ConnectionsOpenToAll: tc.open})
			_, err := NewRuntime(&renderapp.App{Toolbox: toolbox}).Execute(t.Context(), &CommandRequest{
				RequesterPlatform: "qqbot",
				executor: func(*ExecutionRuntime) (onebot11.Message, error) {
					return nil, sekaiapi.ErrInvalidPlatformUser
				},
			})
			testutil.RequireUserError(t, err, usererror.CodeSetup, tc.want)
		})
	}
}
