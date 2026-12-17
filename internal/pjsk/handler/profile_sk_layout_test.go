package handler

import (
	"context"
	"encoding/json"
	"fmt"
	usersenttest "haruki-cloud/database/users/enttest"
	"haruki-cloud/internal/identity"
	"testing"
	"time"

	pjskenttest "haruki-cloud/database/pjsk/enttest"
	"haruki-cloud/ent/pjsk/schema"
	"haruki-cloud/internal/pjsk/accountdata"
	renderregion "haruki-cloud/internal/pjsk/region"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	"haruki-cloud/internal/pjsk/render/sk"
	"haruki-cloud/internal/pjsk/sklayout"
	"haruki-cloud/internal/testutil"
	"haruki-cloud/utils/usererror"
)

func TestProfileSKLayoutHandleParsesArgs(t *testing.T) {
	h := sekaiHandlers{}.ProfileSKLayoutHandle()
	h.Regions = []renderregion.Value{renderregion.JP}

	result, err := h.Handle(&PjskHandlerContext{
		Context:    context.Background(),
		Platform:   "qq",
		UserId:     "42",
		TriggerCmd: "/sk样式",
		ArgText:    "新",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if result == nil {
		t.Fatal("expected command request, got nil")
	}
	if result.Mode != accountdata.ProfileModeSetSKLayout {
		t.Fatalf("result.Mode = %q", result.Mode)
	}

	var params accountdata.ProfileSettingsCommandParams
	if err := json.Unmarshal(result.Params, &params); err != nil {
		t.Fatalf("unmarshal params: %v", err)
	}
	if params.SKLayout != "新" {
		t.Fatalf("unexpected sk layout param: %q", params.SKLayout)
	}
}

func TestProfileSKLayoutHandleRequiresArgs(t *testing.T) {
	h := sekaiHandlers{}.ProfileSKLayoutHandle()
	h.Regions = []renderregion.Value{renderregion.JP}

	_, err := h.Handle(&PjskHandlerContext{
		Context:    context.Background(),
		Platform:   "qq",
		UserId:     "42",
		TriggerCmd: "/sk样式",
	})
	if err == nil {
		t.Fatal("expected missing args error, got nil")
	}
	testutil.RequireUserError(t, err, usererror.CodeUsage, "profile.sk_layout.required")
}

func TestResolveHarukiUserSKLayoutReadsTheSavedPreference(t *testing.T) {
	ctx := context.Background()
	if got := resolveHarukiUserSKLayout(ctx, nil, 1); got != "" {
		t.Fatalf("nil app layout = %q", got)
	}
	if got := resolveRequesterHarukiUserSKLayout(ctx, nil, "qq", "1"); got != "" {
		t.Fatalf("nil app requester layout = %q", got)
	}

	db := pjskenttest.Open(t, "sqlite3", fmt.Sprintf("file:handler_sk_layout_%d?mode=memory&cache=shared&_fk=1", time.Now().UnixNano()))
	t.Cleanup(func() { _ = db.Close() })
	app := &renderapp.App{PJSK: db}
	if got := resolveHarukiUserSKLayout(ctx, app, 1); got != "" {
		t.Fatalf("a user without settings must have no layout, got %q", got)
	}
	if err := accountdata.UpsertUserSettings(ctx, db, 1, &schema.UserSettings{SKLayout: " RICH "}); err != nil {
		t.Fatalf("save settings: %v", err)
	}
	if got := resolveHarukiUserSKLayout(ctx, app, 1); got != "rich" {
		t.Fatalf("stored layout = %q", got)
	}
	if err := accountdata.UpsertUserSettings(ctx, db, 1, &schema.UserSettings{SKLayout: "something-else"}); err != nil {
		t.Fatalf("save settings: %v", err)
	}
	if got := resolveHarukiUserSKLayout(ctx, app, 1); got != "" {
		t.Fatalf("an unknown stored value must read as no preference, got %q", got)
	}
}

func TestApplyRequesterSKLayoutKeepsAnExplicitLayout(t *testing.T) {
	rc := &RequestContext{Ctx: context.Background()}

	explicit := sk.TrackerRankQuery{Layout: "rich"}
	applyRequesterSKLayout(rc, &explicit)
	if explicit.Layout != "rich" {
		t.Fatalf("explicit layout changed to %q", explicit.Layout)
	}

	// A request that names the classic layout keeps it.
	classic := sk.TrackerRankQuery{Layout: "classic"}
	applyRequesterSKLayout(rc, &classic)
	if classic.Layout != "classic" {
		t.Fatalf("explicit classic layout changed to %q", classic.Layout)
	}

	// No app, no saved preference: the request gets the default layout.
	none := sk.TrackerRankQuery{}
	applyRequesterSKLayout(rc, &none)
	if none.Layout != sklayout.Default || sklayout.Default != sklayout.Rich {
		t.Fatalf("expected the rich default, got %q", none.Layout)
	}

	untouched := sk.TrackerRankQuery{}
	applyRequesterSKLayout(nil, &untouched)
	if untouched.Layout != "" {
		t.Fatalf("a nil request context must not set a layout, got %q", untouched.Layout)
	}
	applyRequesterSKLayout(rc, nil)
}

func TestApplyRequesterSKLayoutKeepsASavedClassicChoice(t *testing.T) {
	ctx := context.Background()
	stamp := time.Now().UnixNano()
	pjskClient := pjskenttest.Open(t, "sqlite3", fmt.Sprintf("file:handler_sk_layout_bind_%d?mode=memory&cache=shared&_fk=1", stamp))
	t.Cleanup(func() { _ = pjskClient.Close() })
	usersClient := usersenttest.Open(t, "sqlite3", fmt.Sprintf("file:handler_sk_layout_users_%d?mode=memory&cache=shared&_fk=1", stamp))
	t.Cleanup(func() { _ = usersClient.Close() })
	service := accountdata.NewBindingService(pjskClient, identity.NewResolver(usersClient), handlerTestBindingValidator{})
	if _, err := service.Bind(ctx, "qq", "42", "12345678901234"); err != nil {
		t.Fatalf("bind: %v", err)
	}
	harukiUserID, _, _ := service.ResolveUserBinding(ctx, "qq", "42", accountdata.GlobalDefaultBindingScope)
	if harukiUserID <= 0 {
		t.Fatalf("bound requester has no haruki user id: %d", harukiUserID)
	}
	rc := withAppServices(&RequestContext{
		Ctx:            ctx,
		App:            &renderapp.App{PJSK: pjskClient, Bindings: service},
		Platform:       "qq",
		PlatformUserID: "42",
	})

	// Bound, nothing saved: the default.
	unset := sk.TrackerRankQuery{}
	applyRequesterSKLayout(rc, &unset)
	if unset.Layout != sklayout.Rich {
		t.Fatalf("a bound requester without a preference got %q", unset.Layout)
	}

	// Bound, classic saved: the saved choice, not the default.
	if err := accountdata.UpsertUserSettings(ctx, pjskClient, harukiUserID, &schema.UserSettings{SKLayout: sklayout.Classic}); err != nil {
		t.Fatalf("save settings: %v", err)
	}
	saved := sk.TrackerRankQuery{}
	applyRequesterSKLayout(rc, &saved)
	if saved.Layout != sklayout.Classic {
		t.Fatalf("a saved classic choice was replaced with %q", saved.Layout)
	}
}
