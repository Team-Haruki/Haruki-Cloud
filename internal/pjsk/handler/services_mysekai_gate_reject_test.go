package handler

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	usersenttest "haruki-cloud/database/users/enttest"
	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/accountdata"
	"haruki-cloud/internal/pjsk/parser"
	renderregion "haruki-cloud/internal/pjsk/region"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	renderinventory "haruki-cloud/internal/pjsk/render/inventory"
	rendermysekai "haruki-cloud/internal/pjsk/render/mysekai"
	harukiLogger "haruki-cloud/utils/logger"
)

func rejectionText(t *testing.T, message onebot11.Message) string {
	t.Helper()
	if len(message) != 1 {
		t.Fatalf("expected one warning: %+v", message)
	}
	data, ok := message[0].Data.(onebot11.TextData)
	if !ok {
		t.Fatalf("unexpected warning: %+v", message)
	}
	return data.Text
}

func TestRejectCNMySekaiWithoutTrackingStillNotifies(t *testing.T) {
	gate := NewRuntime(&renderapp.App{}).services.mysekaiGate
	for _, rc := range []*RequestContext{nil, newTestRequestContext(context.Background(), &CommandRequest{RequesterPlatform: "qq", RequesterUserID: "1"})} {
		msg, err := gate.reject(rc)
		if err != nil || rejectionText(t, msg) != cnMySekaiNotice() {
			t.Fatalf("message = %+v, %v", msg, err)
		}
	}
}

func TestCNMySekaiWarningsAreSharedAcrossCommandsAndGroups(t *testing.T) {
	client := usersenttest.Open(t, "sqlite3", "file:cn_mysekai_reject?mode=memory&cache=shared&_fk=1")
	t.Cleanup(func() { _ = client.Close() })
	app := &renderapp.App{
		BanChecker: accountdata.NewBanService(client),
		MySekai:    rendermysekai.NewController(nil, nil, renderregion.JP, nil, rendermysekai.MasterdataOptions{}),
		Inventory:  renderinventory.NewController(nil, nil, nil, renderregion.JP, renderinventory.MasterdataOptions{}),
	}
	requests := []struct {
		module       parser.TargetModule
		mode, params string
		executor     commandExecutor
	}{
		{parser.ModuleMysekai, "mysekai-resource", "{}", sekaiHandlers{}.MysekaiResourceHandle().executor},
		{parser.ModuleCheckData, "mysekai", `{"mode":"self","platform":"qq","platform_user_id":"20001"}`, sekaiHandlers{}.MsdHandle().executor},
		{parser.ModuleMisc, "inventory-list", `{"filter":"mysekai"}`, sekaiHandlers{}.InventoryListHandle().executor},
		{parser.ModuleMysekai, "mysekai-map", "{}", sekaiHandlers{}.MysekaiMapHandle().executor},
		{parser.ModuleMysekai, "mysekai-photo", "{}", sekaiHandlers{}.MysekaiPhotoHandle().executor},
	}
	for i := range 10 {
		request := requests[i%len(requests)]
		cmd := &CommandRequest{Module: request.module, Mode: request.mode, Region: "cn", RegionExplicit: true, RequesterPlatform: "qq", RequesterUserID: "20001", RequesterGroupID: fmt.Sprint(i), Params: []byte(request.params), executor: request.executor}
		msg, err := NewRuntime(app).Execute(context.Background(), cmd)
		if err != nil {
			t.Fatalf("request %d: %v", i+1, err)
		}
		if i < 3 {
			text := rejectionText(t, msg)
			id := "mysekai.cn_gate.notice_counted"
			if i == 2 {
				id = "mysekai.cn_gate.notice_last"
			}
			want := i18n.T(id, i18n.Data{"Region": i18n.RegionLabel("cn"), "Attempts": i + 1, "Threshold": 3})
			if text != want {
				t.Fatalf("warning %d: %q, want %q", i+1, text, want)
			}
		} else {
			assertEmptyMySekaiMessage(t, msg)
		}
	}
}

// RequesterBanReply is the ban check shared with the birthday monitor routes.
func TestRequesterBanReplyRefusesBannedRequesterOnly(t *testing.T) {
	ctx := context.Background()
	usersClient := usersenttest.Open(t, "sqlite3", fmt.Sprintf("file:requester_ban_reply_%s?mode=memory&cache=shared&_fk=1", t.Name()))
	t.Cleanup(func() { _ = usersClient.Close() })
	if _, err := usersClient.User.Create().
		SetPlatform("qq").
		SetUserID("banned").
		SetPjskMysekaiBanState(true).
		SetPjskMysekaiBanReason("shared ban reason").
		Save(ctx); err != nil {
		t.Fatalf("create banned user: %v", err)
	}
	app := &renderapp.App{BanChecker: accountdata.NewBanService(usersClient)}

	reply, banned := NewRuntime(app).RequesterBanReply(ctx, "qq", " banned ", parser.ModuleMysekai)
	if !banned || !strings.Contains(rejectionText(t, reply), "shared ban reason") {
		t.Fatalf("banned requester reply = %+v, banned=%t", reply, banned)
	}
	for _, tt := range []struct {
		app            *renderapp.App
		platform, user string
		module         parser.TargetModule
	}{
		{app, "qq", "other", parser.ModuleMysekai},
		{app, "qq", "banned", parser.ModuleMusic},
		{app, "", "banned", parser.ModuleMysekai},
		{app, "qq", "", parser.ModuleMysekai},
		{nil, "qq", "banned", parser.ModuleMysekai},
		{&renderapp.App{}, "qq", "banned", parser.ModuleMysekai},
	} {
		if reply, banned := NewRuntime(tt.app).RequesterBanReply(ctx, tt.platform, tt.user, tt.module); banned || reply != nil {
			t.Errorf("RequesterBanReply(%q, %q, %v) = %+v, %t; want not banned", tt.platform, tt.user, tt.module, reply, banned)
		}
	}
}

// S22: a tracking failure is logged with error_type only, never the
// requester's platform user id or the raw driver error.
func TestRejectCNMySekaiTrackingFailureLogsErrorTypeOnly(t *testing.T) {
	client := usersenttest.Open(t, "sqlite3", "file:cn_mysekai_reject_log?mode=memory&cache=shared&_fk=1")
	_ = client.Close() // every query now fails
	var buf bytes.Buffer
	prevLevel := harukiLogger.GetGlobalLogLevel()
	harukiLogger.SetGlobalLogLevel("INFO")
	harukiLogger.SetGlobalFileWriter(&buf)
	t.Cleanup(func() {
		harukiLogger.SetGlobalFileWriter(nil)
		harukiLogger.SetGlobalLogLevel(prevLevel)
	})

	const qq = "1234567890123"
	msg := NewRuntime(&renderapp.App{BanChecker: accountdata.NewBanService(client)}).RejectCNMySekaiReply(context.Background(), "qq", qq)
	if rejectionText(t, msg) != cnMySekaiNotice() {
		t.Fatalf("message = %+v", msg)
	}
	out := buf.String()
	if !strings.Contains(out, "cn mysekai attempt tracking failed") || !strings.Contains(out, "error_type=") {
		t.Fatalf("tracking failure not logged with error_type: %q", out)
	}
	if strings.Contains(out, qq) || strings.Contains(out, "user_id") || strings.Contains(out, "closed") {
		t.Fatalf("log leaks the user id or error text: %q", out)
	}
}
