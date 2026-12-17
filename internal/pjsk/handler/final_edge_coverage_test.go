package handler

import (
	"context"
	"errors"
	"strings"
	"testing"

	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/accountdata"
	"haruki-cloud/internal/pjsk/drawing"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	renderprofile "haruki-cloud/internal/pjsk/render/profile"
	rendersnapshot "haruki-cloud/internal/pjsk/render/snapshot"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/internal/testutil"
)

func TestFinalCustomProfileCardEdges(t *testing.T) {
	testFinalCustomProfileParams(t)
	testFinalCustomProfileResolution(t)
	testFinalCustomProfileExecutionGuards(t)
}

func testFinalCustomProfileParams(t *testing.T) {
	target := mysekaiEdgeContext("1")
	target.uidArg = "@target"
	if _, err := buildProfileCustomProfileCardParams(target); err == nil {
		t.Fatal("custom profile self-only query accepted target")
	}
	for _, args := range []string{"", "1 2", "bad", "0", "-1"} {
		if _, err := buildProfileCustomProfileCardParams(mysekaiEdgeContext(args)); err == nil {
			t.Fatalf("custom profile page %q accepted", args)
		}
	}
	params, err := buildProfileCustomProfileCardParams(mysekaiEdgeContext(" 2 "))
	if err != nil || params.Seq != 2 || params.userQueryParams().Mode != "self" {
		t.Fatalf("custom profile params = %+v, %v", params, err)
	}
	explicit := profileCustomProfileCardParams{UserQueryParams: UserQueryParams{Mode: "uid", PJSKUserID: "123"}}
	if got := explicit.userQueryParams(); got.Mode != "uid" || got.PJSKUserID != "123" {
		t.Fatalf("explicit custom profile target = %+v", got)
	}

}

func testFinalCustomProfileResolution(t *testing.T) {
	cards := []sekaiapi.UserCustomProfileCard{
		{CustomProfileID: 2, CustomProfileCardID: 3, Seq: 2},
		{CustomProfileID: 1, CustomProfileCardID: 1, Seq: 1},
	}
	if _, err := resolveCustomProfileCard(nil, profileCustomProfileCardParams{}); err == nil {
		t.Fatal("empty custom profiles accepted")
	}
	card, err := resolveCustomProfileCard(cards, profileCustomProfileCardParams{CustomProfileID: 2, CustomProfileCardID: 3})
	if err != nil || card.CustomProfileID != 2 {
		t.Fatalf("explicit custom profile card = %+v, %v", card, err)
	}
	if _, err := resolveCustomProfileCard(cards, profileCustomProfileCardParams{CustomProfileID: 9, CustomProfileCardID: 9}); err == nil {
		t.Fatal("missing explicit custom profile accepted")
	}
	card, err = resolveCustomProfileCard(cards, profileCustomProfileCardParams{Seq: 0})
	if err != nil || card.Seq != 1 {
		t.Fatalf("default custom profile page = %+v, %v", card, err)
	}
	if value, ok := parsePositiveIntArg(" 12 "); !ok || value != 12 {
		t.Fatalf("positive integer = %d, %v", value, ok)
	}

}

func testFinalCustomProfileExecutionGuards(t *testing.T) {
	family := newProfileFamily(profileDeps{configured: true})
	if _, err := family.executeProfileCustomProfileCard(nil); err == nil {
		t.Fatal("nil custom profile request accepted")
	}
	if _, err := newProfileFamily(profileDeps{}).executeProfileCustomProfileCard(newTestRequestContext(context.Background(), &CommandRequest{})); err == nil || !strings.Contains(testutil.ErrorDetail(err), "profile service unavailable") {
		t.Fatalf("unconfigured custom profile error = %v", err)
	}
	rc := newTestRequestContext(context.Background(), &CommandRequest{})
	if _, err := family.executeProfileCustomProfileCard(rc); err == nil || !strings.Contains(testutil.ErrorDetail(err), "sekai api") {
		t.Fatalf("missing Sekai API error = %v", err)
	}
	family.hasSekaiAPI = true
	if _, err := family.executeProfileCustomProfileCard(rc); err == nil || !strings.Contains(testutil.ErrorDetail(err), "drawing") {
		t.Fatalf("missing drawing error = %v", err)
	}
	family.drawing = drawing.NewHarukiDrawingClient("")
	if _, err := family.executeProfileCustomProfileCard(rc); err == nil || !strings.Contains(testutil.ErrorDetail(err), "profile controller") {
		t.Fatalf("missing profile controller error = %v", err)
	}
	family.profiles = renderprofile.NewController(nil, family.drawing, nil, nil)
	if _, err := family.executeProfileCustomProfileCard(rc); !errors.Is(err, accountdata.ErrBindingServiceUnavailable) {
		t.Fatalf("missing binding error = %v", err)
	}
}

func TestFinalContextDataMapEdges(t *testing.T) {
	if got := stripInlineCQTags(" \t "); got != " \t " {
		t.Fatalf("blank CQ text = %q", got)
	}
	if value, ok := extractSegmentDataField(map[string]any{"text": 123}, "text"); !ok || value != "123" {
		t.Fatalf("map[string]any field = %q, %v", value, ok)
	}
	if value, ok := extractSegmentDataField(map[any]any{"qq": 456}, "qq"); !ok || value != "456" {
		t.Fatalf("map[any]any direct field = %q, %v", value, ok)
	}
	if value, ok := extractSegmentDataField(map[any]any{any("text"): "value"}, "text"); !ok || value != "value" {
		t.Fatalf("map[any]any scanned field = %q, %v", value, ok)
	}
	if value, ok := extractSegmentDataField(123, "text"); ok || value != "" {
		t.Fatalf("unsupported segment data = %q, %v", value, ok)
	}
	message := onebot11.Message{
		{Type: onebot11.TypeAt, Data: map[string]any{"qq": 42}},
		{Type: onebot11.TypeText, Data: map[any]any{"text": "hello[CQ:at,qq=1]world"}},
	}
	ctx, err := BuildContext(context.Background(), Event{Message: message})
	if err != nil || len(ctx.AtIds) != 1 || ctx.AtIds[0] != "42" || !strings.Contains(ctx.ArgText, "hello world") {
		t.Fatalf("built context = %+v, %v", ctx, err)
	}
}

func TestFinalProfileCloneAndGuardEdges(t *testing.T) {
	testFinalProfileGuardEdges(t)
	testFinalProfileCloneEdges(t)
	testFinalPublicProfileBuilderEdges(t)
}

func testFinalProfileGuardEdges(t *testing.T) {
	if resolveCardBoxDetailedProfile(nil) != nil || resolveCardBoxDetailedProfile(&RequestContext{}) != nil {
		t.Fatal("nil card-box profile should stay nil")
	}
	if resolveCardCatalogTitle(nil) != nil || resolveCardCatalogTitle(withAppServices(&renderapp.App{}, &RequestContext{})) != nil {
		t.Fatal("unscoped card catalog title should stay nil")
	}
	if detail, card := buildPublicMusicProfiles(nil); detail != nil || card != nil {
		t.Fatal("nil public music profiles should stay nil")
	}
	if detail, card := buildPublicMusicProfiles(withAppServices(&renderapp.App{}, &RequestContext{})); detail != nil || card != nil {
		t.Fatal("unconfigured public music profiles should stay nil")
	}
	if detail, card := resolveCurrentTargetPublicProfiles(nil); detail != nil || card != nil {
		t.Fatal("nil current-target profiles should stay nil")
	}
	if detail, card := resolveCurrentTargetPublicProfiles(&RequestContext{}); detail != nil || card != nil {
		t.Fatal("unresolved current-target profiles should stay nil")
	}
}

func testFinalProfileCloneEdges(t *testing.T) {
	if cloneDetailedProfileForTarget(nil, ResolvedGameTarget{}, "jp") != nil {
		t.Fatal("nil detailed profile clone should stay nil")
	}
	detail := &drawing.DetailedProfileCardRequest{}
	if cloneDetailedProfileForCurrentTarget(nil, detail) != detail || cloneDetailedProfileForCurrentTarget(&RequestContext{}, detail) != detail {
		t.Fatal("unresolved detailed profile should not be cloned")
	}
	card := &drawing.ProfileCardRequest{}
	if cloneProfileCardForCurrentTarget(nil, card) != card || cloneProfileCardForCurrentTarget(&RequestContext{}, card) != card {
		t.Fatal("unresolved profile card should not be cloned")
	}
	if cloneProfileCardForTarget(nil, ResolvedGameTarget{}, "jp") != nil {
		t.Fatal("nil profile card clone should stay nil")
	}
	level := 7
	cloned := cloneProfileCardForTarget(&drawing.ProfileCardRequest{MysekaiLevel: &level}, ResolvedGameTarget{UIDVisible: true}, "jp")
	if cloned.MysekaiLevel == &level || *cloned.MysekaiLevel != level {
		t.Fatal("MySekai level was not deeply cloned")
	}
}

func testFinalPublicProfileBuilderEdges(t *testing.T) {
	if detail, compact := appServices(nil).publicProfiles.fromResolvedTarget(context.Background(), nil, ResolvedGameTarget{}, "jp", "", "", nil); detail != nil || compact != nil {
		t.Fatal("nil public profile dependencies should stay nil")
	}
	if detail, compact := (*publicProfiles)(nil).fromResolvedTarget(context.Background(), nil, ResolvedGameTarget{}, "jp", "", "", &sekaiapi.GetAnotherProfileResponse{}); detail != nil || compact != nil {
		t.Fatal("nil public profiles should stay nil")
	}
	if card, err := appServices(nil).publicProfiles.profileCardForTarget(context.Background(), ResolvedGameTarget{}, "jp", nil); err != nil || card != nil {
		t.Fatalf("nil profile controller = %+v, %v", card, err)
	}
}

func TestFinalTargetSnapshotAndPlannerEdges(t *testing.T) {
	testFinalTargetAndRegionResolution(t)
	testFinalSnapshotProviderResolution(t)
}

func testFinalTargetAndRegionResolution(t *testing.T) {
	ctx := context.Background()
	if _, err := appServices(nil).targets.gameTarget(ctx, userQueryParams{Mode: "uid", PJSKUserID: "1"}, "jp", true, accountdata.ExposureProfile); !errors.Is(err, accountdata.ErrBindingServiceUnavailable) {
		t.Fatalf("nil binding service error = %v", err)
	}
	service := newHandlerTestBindingService(t)
	targets := appServices(&renderapp.App{Bindings: service}).targets
	uidTarget, err := targets.gameTarget(ctx, userQueryParams{Mode: "uid", PJSKUserID: "123"}, "jp", true, accountdata.ExposureProfile)
	if err != nil || uidTarget.PJSKUserID != "123" || !uidTarget.UIDVisible {
		t.Fatalf("UID target = %+v, %v", uidTarget, err)
	}
	if _, err := targets.gameTarget(ctx, userQueryParams{Mode: "unknown"}, "jp", true, accountdata.ExposureProfile); err == nil {
		t.Fatal("unknown target mode accepted")
	}
	if _, err := targets.gameTarget(ctx, userQueryParams{Mode: "at_user", Platform: "qq", AtUserID: "missing"}, "jp", true, accountdata.ExposureProfile); err == nil {
		t.Fatal("missing at-user binding resolved")
	}
	if got := appServices(nil).targets.regionFromDefaultBinding(ctx, &CommandRequest{Region: "tw", RegionExplicit: true}); got != "tw" {
		t.Fatalf("explicit target region = %q", got)
	}
	if got := targets.regionFromDefaultBinding(ctx, &CommandRequest{Region: "en"}); got != "en" {
		t.Fatalf("unscoped target region = %q", got)
	}

}

func testFinalSnapshotProviderResolution(t *testing.T) {
	providersFor := func(app *renderapp.App) rendersnapshot.HarukiSnapshotProvider {
		return appServices(app).snapshots.providers.For(nil)
	}
	if providersFor(nil) != nil || providersFor(&renderapp.App{}) != nil {
		t.Fatal("empty snapshot app unexpectedly produced provider")
	}
	static := rendersnapshot.NewStaticSnapshotProvider(&runtimeSnapshotStub{})
	if providersFor(&renderapp.App{Config: renderapp.Config{UserSnapshot: renderapp.UserSnapshotConfig{AllowFallback: true}}, Snapshots: static}) != static {
		t.Fatal("static fallback snapshot provider missing")
	}
	liveApp := &renderapp.App{
		Bindings:  newHandlerTestBindingService(t),
		Toolbox:   sekaiapi.NewToolboxClient(nil),
		Snapshots: static,
		Config: renderapp.Config{UserSnapshot: renderapp.UserSnapshotConfig{
			Provider:      "toolbox",
			AllowFallback: true,
		}},
	}
	if _, ok := providersFor(liveApp).(*rendersnapshot.FallbackSnapshotProvider); !ok {
		t.Fatal("live/fallback snapshot providers missing")
	}
	if platform, userID := platformCredentials(userQueryParams{Mode: "at_user", Platform: "qq", AtUserID: "42"}); platform != "qq" || userID != "42" {
		t.Fatalf("at-user credentials = %q, %q", platform, userID)
	}
	if platform, userID := platformCredentials(userQueryParams{Mode: "uid"}); platform != "" || userID != "" {
		t.Fatalf("UID credentials = %q, %q", platform, userID)
	}

}
