package sekai

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"haruki-cloud/config"
	"haruki-cloud/internal/core/chatapp"
	"haruki-cloud/internal/testutil"
	"haruki-cloud/utils/usererror"
)

// Every Toolbox read that sends a platform identity refuses an identity of
// another official bot before the request leaves.
func TestToolboxReadsRefuseUsersOfAnotherOfficialBot(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte("[]"))
	}))
	defer server.Close()
	client := NewToolboxClient(&config.ToolboxConfig{BaseURL: server.URL})
	ctx := chatapp.WithScope(context.Background(), chatapp.Scope{Platform: chatapp.QQBot, AppID: "100", Enforce: true})
	person := strings.Repeat("0a", 32)

	for name, read := range map[string]func(userID string) error{
		"private data": func(userID string) error {
			_, err := client.GetPrivateDataContext(ctx, "jp", ToolboxDataTypeSuite, 1, "qqbot", userID)
			return err
		},
		"private value": func(userID string) error {
			_, err := client.GetUploadTimeContext(ctx, "jp", ToolboxDataTypeMySekai, 1, "qqbot", userID)
			return err
		},
		"game bindings": func(userID string) error {
			_, err := client.GetToolboxUserFastVerificationGameAccountBindingsContext(ctx, "qqbot", userID)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			before := requests.Load()
			testutil.RequireUserError(t, read(person+"_200"), usererror.CodeForbidden, "binding.target_other_bot")
			if requests.Load() != before {
				t.Fatal("the refused identity was sent to the Toolbox")
			}
			_ = read(person + "_100")
			if requests.Load() == before {
				t.Fatal("an identity of the request's app was not sent")
			}
		})
	}
}
