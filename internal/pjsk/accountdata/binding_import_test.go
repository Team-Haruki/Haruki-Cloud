package accountdata_test

import (
	"fmt"
	"testing"

	pjskenttest "haruki-cloud/database/pjsk/enttest"
	usersenttest "haruki-cloud/database/users/enttest"
	"haruki-cloud/internal/identity"
	"haruki-cloud/internal/pjsk/accountdata"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/internal/testutil"
	"haruki-cloud/utils/usererror"
)

type fixedToolboxBindings struct {
	records []sekaiapi.UserGameBinding
	err     error
}

func (f *fixedToolboxBindings) GetToolboxUserFastVerificationGameAccountBindings(string, string) ([]sekaiapi.UserGameBinding, error) {
	return f.records, f.err
}

func newImportService(t *testing.T, records ...sekaiapi.UserGameBinding) (*accountdata.BindingService, *fixedToolboxBindings) {
	t.Helper()
	pjskClient := pjskenttest.Open(t, "sqlite3", fmt.Sprintf("file:import_%s?mode=memory&cache=shared&_fk=1", t.Name()))
	usersClient := usersenttest.Open(t, "sqlite3", fmt.Sprintf("file:import_users_%s?mode=memory&cache=shared&_fk=1", t.Name()))
	t.Cleanup(func() { _ = pjskClient.Close(); _ = usersClient.Close() })
	if err := pjskClient.GameAccount.Create().SetServer("jp").SetUserID("666").SetIsBanned(true).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	service := accountdata.NewBindingService(pjskClient, identity.NewResolver(usersClient), &fakeProfileValidator{
		profiles: map[string]map[string]string{"jp": {"100": "Old"}},
	})
	toolbox := &fixedToolboxBindings{records: records}
	service.SetFastVerificationProvider(toolbox)
	return service, toolbox
}

func importList(t *testing.T, service *accountdata.BindingService) map[string]accountdata.BindingListItem {
	t.Helper()
	items, err := service.List(t.Context(), "qqbot", "u")
	if err != nil {
		t.Fatal(err)
	}
	byUID := make(map[string]accountdata.BindingListItem, len(items))
	for _, item := range items {
		byUID[item.Server+"/"+item.UserID] = item
	}
	return byUID
}

func TestImportConfirmedBindsOnlyWhatTheIdentityConfirmed(t *testing.T) {
	service, _ := newImportService(t,
		sekaiapi.UserGameBinding{Server: "jp", GameUserID: "200", Source: "link_code"},
		sekaiapi.UserGameBinding{Server: "jp", GameUserID: "201", Source: "qq_mail", IsDefault: true},
		sekaiapi.UserGameBinding{Server: "cn", GameUserID: "202", Source: "link_code"},
		sekaiapi.UserGameBinding{Server: "jp", GameUserID: "200", Source: "qq_mail"},
		sekaiapi.UserGameBinding{Server: "jp", GameUserID: "666", Source: "link_code"},
		// Written by one side only, or not understood.
		sekaiapi.UserGameBinding{Server: "jp", GameUserID: "300", Source: "qq_input"},
		sekaiapi.UserGameBinding{Server: "jp", GameUserID: "301", Source: "migrated"},
		sekaiapi.UserGameBinding{Server: "jp", GameUserID: "302", Source: "legacy", IsDefault: true},
		sekaiapi.UserGameBinding{Server: "jp", GameUserID: "303"},
		sekaiapi.UserGameBinding{Server: "xx", GameUserID: "304", Source: "link_code"},
		sekaiapi.UserGameBinding{Server: "jp", GameUserID: "not-a-uid", Source: "link_code"},
	)
	result, err := service.ImportConfirmed(t.Context(), "qqbot", "u")
	if err != nil {
		t.Fatal(err)
	}
	if want := (accountdata.ImportResult{Eligible: 4, Added: 3, Banned: 1}); result != want {
		t.Fatalf("result = %+v, want %+v", result, want)
	}
	items := importList(t, service)
	if len(items) != 3 {
		t.Fatalf("bindings = %+v", items)
	}
	for uid, defaults := range map[string][2]bool{"jp/201": {true, true}, "jp/200": {false, false}, "cn/202": {false, true}} {
		item, ok := items[uid]
		if !ok || !item.Verified || item.IsGlobalDefault != defaults[0] || item.IsServerDefault != defaults[1] {
			t.Errorf("%s = %+v (found %t)", uid, item, ok)
		}
		if item.Visibility != accountdata.NewBindingVisibility {
			t.Errorf("%s visibility = %+v, want that of a new binding", uid, item.Visibility)
		}
	}

	again, err := service.ImportConfirmed(t.Context(), "qqbot", "u")
	if err != nil || again.Added != 0 || again.Eligible != 4 || len(importList(t, service)) != 3 {
		t.Fatalf("second import = %+v, %v", again, err)
	}
}

func TestImportConfirmedKeepsExistingBindings(t *testing.T) {
	service, toolbox := newImportService(t)
	if _, err := service.Bind(t.Context(), "qqbot", "u", "100"); err != nil {
		t.Fatal(err)
	}
	toolbox.records = []sekaiapi.UserGameBinding{
		{Server: "jp", GameUserID: "200", Source: "link_code", IsDefault: true},
		{Server: "jp", GameUserID: "100", Source: "link_code"},
	}
	result, err := service.ImportConfirmed(t.Context(), "qqbot", "u")
	if err != nil || result.Added != 1 {
		t.Fatalf("result = %+v, %v", result, err)
	}
	items := importList(t, service)
	if old := items["jp/100"]; !old.Verified || !old.IsGlobalDefault || !old.IsServerDefault {
		t.Fatalf("existing binding = %+v", old)
	}
	if added := items["jp/200"]; added.IsGlobalDefault || added.IsServerDefault {
		t.Fatalf("the import took over a default: %+v", added)
	}
}

func TestImportConfirmedIsBounded(t *testing.T) {
	var records []sekaiapi.UserGameBinding
	for i := range 25 {
		records = append(records, sekaiapi.UserGameBinding{Server: "jp", GameUserID: fmt.Sprint(1000 + i), Source: "link_code"})
	}
	service, _ := newImportService(t, records...)
	for _, want := range []accountdata.ImportResult{
		{Eligible: 25, Added: 20, Truncated: true},
		{Eligible: 25, Added: 5},
	} {
		if got, err := service.ImportConfirmed(t.Context(), "qqbot", "u"); err != nil || got != want {
			t.Fatalf("result = %+v, %v, want %+v", got, err, want)
		}
	}
}

func TestImportConfirmedWritesNothingOnAReadOnlyNode(t *testing.T) {
	service, _ := newImportService(t, sekaiapi.UserGameBinding{Server: "jp", GameUserID: "200", Source: "link_code"})
	service.SetReadOnly(true)
	_, err := service.ImportConfirmed(t.Context(), "qqbot", "u")
	testutil.RequireUserError(t, err, usererror.CodeReadOnly, "common.read_only")
}
