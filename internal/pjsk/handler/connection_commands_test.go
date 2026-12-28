package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"haruki-cloud/config"
	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/accountdata"
	"haruki-cloud/internal/pjsk/connection"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/internal/testutil"
	"haruki-cloud/utils/usererror"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestLegacyGrantReminderIsAddedToOneMessageReplies(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Haruki-Grant", "legacy")
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(server.Close)
	image := onebot11.Image("https://img.test/a.png", "https://img.test/a.png")
	note := "\n" + i18n.T("connection.legacy.reminder")

	for name, tc := range map[string]struct {
		platform, reader string
		enabled          bool
		reply            onebot11.Message
		want             bool
	}{
		"text":            {"qqbot", "me", true, onebot11.Message{onebot11.Text("ok")}, true},
		"image":           {"qqbot", "me", true, onebot11.Message{image}, true},
		"image and text":  {"qqbot", "me", true, onebot11.Message{image, onebot11.Text("ok")}, true},
		"two images":      {"qqbot", "me", true, onebot11.Message{image, image}, false},
		"mention":         {"qqbot", "me", true, onebot11.Message{onebot11.At("1"), onebot11.Text("ok")}, false},
		"empty":           {"qqbot", "me", true, onebot11.Message{}, false},
		"mentioned user":  {"qqbot", "someone-else", true, onebot11.Message{onebot11.Text("ok")}, false},
		"ordinary QQ":     {"qq", "me", true, onebot11.Message{onebot11.Text("ok")}, false},
		"connections off": {"qqbot", "me", false, onebot11.Message{onebot11.Text("ok")}, false},
	} {
		t.Run(name, func(t *testing.T) {
			redisClient := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
			t.Cleanup(func() { _ = redisClient.Close() })
			toolbox := sekaiapi.NewToolboxClient(&config.ToolboxConfig{BaseURL: server.URL, ConnectionsEnabled: tc.enabled})
			rt := NewRuntime(&renderapp.App{
				Toolbox: toolbox, Bindings: &accountdata.BindingService{},
				Config: renderapp.Config{LegacyGrantReminders: connection.NewRedisReminderLimiter(redisClient)},
			})
			got, err := rt.Execute(t.Context(), &CommandRequest{
				RequesterPlatform: tc.platform, RequesterUserID: "me",
				executor: func(runtime *ExecutionRuntime) (onebot11.Message, error) {
					_, err := toolbox.GetPrivateDataContext(runtime.Context, "jp", sekaiapi.ToolboxDataTypeSuite, 1, tc.platform, tc.reader)
					return append(onebot11.Message(nil), tc.reply...), err
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			added := len(got) == len(tc.reply)+1
			if added != tc.want {
				t.Fatalf("reply = %+v, reminder wanted: %t", got, tc.want)
			}
			if !added {
				return
			}
			if data, ok := got[len(got)-1].Data.(onebot11.TextData); !ok || data.Text != note {
				t.Fatalf("reminder = %+v", got[len(got)-1])
			}
		})
	}
}

func TestRefusedReadsNameTheNextStep(t *testing.T) {
	body := ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	client := sekaiapi.NewToolboxClient(&config.ToolboxConfig{BaseURL: server.URL, ConnectionsEnabled: true})
	for code, ids := range map[string][3]string{
		"connection_required":    {"upstream.toolbox.connection_required", "upstream.toolbox.connection_required_code", "upstream.toolbox.connection_required_code"},
		"grant_needs_confirm":    {"upstream.toolbox.grant_needs_confirm", "upstream.toolbox.grant_needs_confirm", "upstream.toolbox.grant_needs_confirm"},
		"account_not_selected":   {"upstream.toolbox.account_not_selected", "upstream.toolbox.account_not_selected", "upstream.toolbox.account_not_selected"},
		"data_type_not_selected": {"upstream.toolbox.data_type_not_selected", "upstream.toolbox.data_type_not_selected", "upstream.toolbox.data_type_not_selected"},
		// Not released for this owner: today's reply.
		"": {"binding.toolbox.access_denied", "binding.toolbox.access_denied_qqbot", "binding.toolbox.access_denied_code"},
	} {
		body = `{"message":"forbidden: invalid platform or platform_user_id for this user","updatedData":{"code":"` + code + `"}}`
		_, err := client.GetPrivateDataContext(t.Context(), "jp", sekaiapi.ToolboxDataTypeSuite, 1, "qqbot", "u")
		reply := normalizeToolboxDataFetchError(err, privateDataSuite, nil, false)
		for i, platform := range []string{"qq", "qqbot", "discord"} {
			typed := testutil.RequireUserError(t, withPlatformWording(platform, false, reply), usererror.CodeSetup, ids[i])
			if platform == "qq" && strings.Contains(typed.Error(), "短码") {
				t.Errorf("code %q: an ordinary QQ user is told about short codes: %s", code, typed.Error())
			}
		}
	}
}
