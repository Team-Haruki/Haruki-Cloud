package sekai

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"haruki-cloud/config"
	"haruki-cloud/internal/core/chatapp"
	"haruki-cloud/internal/core/upstreamerr"
	"haruki-cloud/internal/testutil"
	"haruki-cloud/utils/usererror"
)

func connectionsClient(t *testing.T, enabled bool, handler http.HandlerFunc) *HarukiToolboxClient {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return NewToolboxClient(&config.ToolboxConfig{BaseURL: server.URL, ConnectionsEnabled: enabled})
}

func TestRefusalCodesOfPrivateReads(t *testing.T) {
	kinds := map[string]upstreamerr.Kind{
		"connection_required":    upstreamerr.KindConnectionRequired,
		"grant_needs_confirm":    upstreamerr.KindGrantNeedsConfirm,
		"account_not_selected":   upstreamerr.KindAccountNotSelected,
		"data_type_not_selected": upstreamerr.KindDataTypeNotSelected,
		"owner_banned":           upstreamerr.KindOwnerBanned,
		"":                       upstreamerr.KindAccessDenied,
		"something_new":          upstreamerr.KindAccessDenied,
	}
	for code, want := range kinds {
		message := "forbidden: invalid platform or platform_user_id for this user"
		if code == "owner_banned" {
			message = "forbidden: account owner is banned"
		}
		body := `{"status":403,"message":"` + message + `","updatedData":{"code":"` + code + `"}}`
		for _, enabled := range []bool{true, false} {
			client := connectionsClient(t, enabled, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(body))
			})
			_, readErr := client.GetPrivateDataContext(t.Context(), "jp", ToolboxDataTypeSuite, 1, "qqbot", "u")
			_, listErr := client.GetToolboxUserFastVerificationGameAccountBindingsContext(t.Context(), "qqbot", "u")
			expected := want
			if !enabled && want != upstreamerr.KindOwnerBanned {
				// Without connections the reply is the one from before the codes.
				expected = upstreamerr.KindAccessDenied
			}
			for _, err := range []error{readErr, listErr} {
				if !upstreamerr.Is(err, expected) {
					t.Errorf("code %q, enabled %t: %v, want kind %s", code, enabled, err, expected)
				}
				if refused := errors.Is(err, ErrInvalidPlatformUser); refused != (expected != upstreamerr.KindOwnerBanned) {
					t.Errorf("code %q, enabled %t: matches ErrInvalidPlatformUser = %t", code, enabled, refused)
				}
			}
		}
	}
}

func TestLegacyGrantWatchSeesOnlyTheRequestersReads(t *testing.T) {
	until := time.Date(2027, 2, 28, 0, 0, 0, 0, time.UTC)
	headers := map[string]string{}
	status := http.StatusOK
	client := connectionsClient(t, true, func(w http.ResponseWriter, _ *http.Request) {
		for name, value := range headers {
			w.Header().Set(name, value)
		}
		w.WriteHeader(status)
		if status == http.StatusOK {
			_, _ = w.Write([]byte(`{}`))
		}
	})
	read := func(userID string, known int64) (time.Time, bool) {
		t.Helper()
		ctx, watch := WithLegacyGrantWatch(t.Context(), "qqbot", "me")
		if _, _, err := client.getPrivateData(ctx, "jp", ToolboxDataTypeSuite, 1, "qqbot", userID, known); err != nil {
			t.Fatal(err)
		}
		return watch.Used()
	}
	if _, used := read("me", 0); used {
		t.Fatal("a read without the header counts as an old grant")
	}
	headers["X-Haruki-Grant"] = "legacy"
	if got, used := read("me", 0); !used || !got.IsZero() {
		t.Fatalf("old grant without an end = %v, %t", got, used)
	}
	if _, used := read("someone-else", 0); used {
		t.Fatal("the grant of a mentioned user was recorded")
	}
	ctx, watch := WithLegacyGrantWatch(t.Context(), "qqbot", "me")
	if _, err := client.GetPrivateDataValueContext(ctx, "jp", ToolboxDataTypeSuite, 1, "qqbot", "me", "upload_time"); err != nil {
		t.Fatal(err)
	}
	if _, used := watch.Used(); !used {
		t.Fatal("a read of single fields did not record the old grant")
	}
	headers["X-Haruki-Grant-Until"] = until.Format(time.RFC3339)
	status = http.StatusNotModified
	if got, used := read("me", 5); !used || !got.Equal(until) {
		t.Fatalf("old grant on a 304 = %v, %t", got, used)
	}
}

func TestConnectionCallsKeepToTheirApp(t *testing.T) {
	client := connectionsClient(t, true, func(http.ResponseWriter, *http.Request) {
		t.Error("an identity of another app was sent to the Toolbox")
	})
	ctx := chatapp.WithScope(context.Background(), chatapp.Scope{Platform: chatapp.QQBot, AppID: "100", Enforce: true})
	other := strings.Repeat("0a", 32) + "_200"
	for name, call := range map[string]func() error{
		"claim": func() error {
			_, err := client.ClaimConnectionLink(ctx, ConnectionLinkClaim{Platform: "qqbot", PlatformUserID: other})
			return err
		},
		"confirm": func() error {
			_, err := client.ConfirmLegacyGrants(ctx, "qqbot", other, ConnectionApp{})
			return err
		},
		"list":       func() error { _, err := client.ListConnections(ctx, "qqbot", other); return err },
		"disconnect": func() error { return client.Disconnect(ctx, "qqbot", other, "a") },
	} {
		t.Run(name, func(t *testing.T) {
			testutil.RequireUserError(t, call(), usererror.CodeForbidden, "binding.target_other_bot")
		})
	}
}

// A Toolbox without the endpoints is an operator's problem, not a wrong code.
func TestMissingConnectionEndpointIsIncompatible(t *testing.T) {
	client := connectionsClient(t, true, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) })
	if _, err := client.ListConnections(t.Context(), "qqbot", "u"); !upstreamerr.Is(err, upstreamerr.KindIncompatible) {
		t.Fatalf("error = %v", err)
	}
}
