package accountdata_test

import (
	"context"
	"haruki-cloud/internal/i18n"
	"strconv"
	"strings"
	"testing"

	"haruki-cloud/internal/pjsk/accountdata"
	"haruki-cloud/internal/pjsk/drawing"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/internal/testutil"
	"haruki-cloud/utils/usererror"
)

type fakeFastVerifier struct {
	bindings []sekaiapi.UserGameBinding
	err      error
}

func (f fakeFastVerifier) GetToolboxUserFastVerificationGameAccountBindings(platform, platformUserID string) ([]sekaiapi.UserGameBinding, error) {
	if f.err != nil {
		return nil, f.err
	}
	return append([]sekaiapi.UserGameBinding(nil), f.bindings...), nil
}

type fakeProfileBGStore struct {
	saved        []string
	savedServers []string
	savedUserIDs []string
	deleted      []string
}

func (s *fakeProfileBGStore) SaveProfileBackground(ctx context.Context, server string, userID string, imageURL string) (*drawing.ProfileBgSettings, error) {
	s.saved = append(s.saved, imageURL)
	s.savedServers = append(s.savedServers, server)
	s.savedUserIDs = append(s.savedUserIDs, userID)
	index := strconv.Itoa(len(s.saved))
	return &drawing.ProfileBgSettings{
		ImgPath:  new(accountdata.DefaultProfileBGRelativeDir + "/" + server + "/uid_" + userID + "_" + index + ".jpg"),
		Blur:     4,
		Alpha:    80,
		Vertical: false,
	}, nil
}

func (s *fakeProfileBGStore) PrepareProfileBackground(_ context.Context, imageURL string) (*accountdata.PreparedProfileBG, error) {
	return &accountdata.PreparedProfileBG{Data: []byte(imageURL)}, nil
}

func (s *fakeProfileBGStore) StoreProfileBackgroundTracked(ctx context.Context, server, userID string, bg *accountdata.PreparedProfileBG, beforePut func(*drawing.ProfileBgSettings) error) (*drawing.ProfileBgSettings, error) {
	settings, err := s.SaveProfileBackground(ctx, server, userID, string(bg.Data))
	if err == nil && beforePut != nil {
		err = beforePut(settings)
	}
	return settings, err
}

func (s *fakeProfileBGStore) DeleteProfileBackground(ctx context.Context, settings *drawing.ProfileBgSettings) error {
	if settings != nil && settings.ImgPath != nil {
		s.deleted = append(s.deleted, *settings.ImgPath)
	}
	return nil
}

func TestBindingServiceProfileSettingsLifecycle(t *testing.T) {
	service := newProfileBindingTestService(t, map[string]map[string]string{
		"jp": {"12345678901234": "JP User"},
	})
	service.SetFastVerificationProvider(fakeFastVerifier{
		bindings: []sekaiapi.UserGameBinding{{Server: "jp", GameUserID: "12345678901234"}},
	})
	bgStore := &fakeProfileBGStore{}
	service.SetProfileBGStorage(bgStore)

	ctx := context.Background()
	if _, err := service.Bind(ctx, "qq", "42", "12345678901234"); err != nil {
		t.Fatalf("bind: %v", err)
	}
	testProfileBindingVisibility(t, ctx, service)
	testProfileBindingVerification(t, ctx, service)
	testProfileBackgroundLifecycle(t, ctx, service, bgStore)
}

func testProfileBindingVisibility(t *testing.T, ctx context.Context, service *accountdata.BindingService) {
	t.Helper()
	item, err := service.SetBindingVisible(ctx, "qq", "42", "jp", false)
	if err != nil {
		t.Fatalf("hide id: %v", err)
	}
	if item.Visibility.UID {
		t.Fatalf("expected visible=false, got %+v", item)
	}

	item, err = service.SetBindingSuiteVisible(ctx, "qq", "42", "jp", false)
	if err != nil {
		t.Fatalf("hide suite: %v", err)
	}
	if item.SuiteVisible {
		t.Fatalf("expected suite_visible=false, got %+v", item)
	}

	item, err = service.SetBindingMySekaiVisible(ctx, "qq", "42", "jp", false)
	if err != nil {
		t.Fatalf("hide mysekai: %v", err)
	}
	if item.MySekaiVisible {
		t.Fatalf("expected mysekai_visible=false, got %+v", item)
	}
}

func testProfileBindingVerification(t *testing.T, ctx context.Context, service *accountdata.BindingService) {
	t.Helper()
	item, alreadyVerified, err := service.VerifyCurrentBinding(ctx, "qq", "42", "jp")
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if alreadyVerified {
		t.Fatalf("expected first verify call to perform verification")
	}
	if !item.Verified {
		t.Fatalf("expected verified=true, got %+v", item)
	}

	_, alreadyVerified, err = service.VerifyCurrentBinding(ctx, "qq", "42", "jp")
	if err != nil {
		t.Fatalf("verify second call: %v", err)
	}
	if !alreadyVerified {
		t.Fatalf("expected second verify call to report already verified")
	}
}

func testProfileBackgroundLifecycle(t *testing.T, ctx context.Context, service *accountdata.BindingService, bgStore *fakeProfileBGStore) {
	t.Helper()
	testProfileBackgroundUploadAdjustReplace(t, ctx, service, bgStore)
	testProfileBackgroundClearAndReupload(t, ctx, service, bgStore)
}

func testProfileBackgroundUploadAdjustReplace(t *testing.T, ctx context.Context, service *accountdata.BindingService, bgStore *fakeProfileBGStore) {
	t.Helper()
	item, err := service.SetCurrentBindingProfileBG(ctx, "qq", "42", "jp", "https://example.com/bg.png")
	if err != nil {
		t.Fatalf("set bg: %v", err)
	}
	if item.Bg == nil || item.Bg.ImgPath == nil || *item.Bg.ImgPath == "" {
		t.Fatalf("expected bg settings to be stored, got %+v", item)
	}
	if len(bgStore.saved) != 1 || bgStore.saved[0] != "https://example.com/bg.png" {
		t.Fatalf("unexpected saved backgrounds: %+v", bgStore.saved)
	}

	item, err = service.AdjustCurrentBindingProfileBG(ctx, "qq", "42", "jp", new(7), new(66), new(true))
	if err != nil {
		t.Fatalf("adjust bg: %v", err)
	}
	if item.Bg == nil || item.Bg.Blur != 7 || item.Bg.Alpha != 66 || !item.Bg.Vertical {
		t.Fatalf("unexpected adjusted bg: %+v", item.Bg)
	}

	item, err = service.SetCurrentBindingProfileBG(ctx, "qq", "42", "jp", "https://example.com/bg2.png")
	if err != nil {
		t.Fatalf("replace bg: %v", err)
	}
	if item.Bg == nil || item.Bg.Blur != 7 || item.Bg.Alpha != 66 || item.Bg.Vertical {
		t.Fatalf("expected blur/alpha to persist and vertical to refresh on image replace, got %+v", item.Bg)
	}
	if len(bgStore.deleted) != 1 {
		t.Fatalf("expected replaced image to delete previous file, got %+v", bgStore.deleted)
	}
}

func testProfileBackgroundClearAndReupload(t *testing.T, ctx context.Context, service *accountdata.BindingService, bgStore *fakeProfileBGStore) {
	t.Helper()
	item, err := service.ClearCurrentBindingProfileBG(ctx, "qq", "42", "jp")
	if err != nil {
		t.Fatalf("clear bg: %v", err)
	}
	if item.Bg != nil {
		t.Fatalf("expected bg to be cleared, got %+v", item.Bg)
	}
	if len(bgStore.deleted) != 2 {
		t.Fatalf("expected clear to delete current background file, got %+v", bgStore.deleted)
	}

	item, err = service.SetCurrentBindingProfileBG(ctx, "qq", "42", "jp", "https://example.com/bg3.png")
	if err != nil {
		t.Fatalf("re-upload bg after clear: %v", err)
	}
	if item.Bg == nil || item.Bg.Blur != 7 || item.Bg.Alpha != 66 || item.Bg.Vertical {
		t.Fatalf("expected blur/alpha to persist and vertical to refresh after clear and re-upload, got %+v", item.Bg)
	}
}

func TestProfileBackgroundRequiresVerifiedBinding(t *testing.T) {
	service := newProfileBindingTestService(t, map[string]map[string]string{
		"jp": {"12345678901234": "JP User"},
	})
	service.SetProfileBGStorage(&fakeProfileBGStore{})

	ctx := context.Background()
	if _, err := service.Bind(ctx, "qq", "42", "12345678901234"); err != nil {
		t.Fatalf("bind: %v", err)
	}

	_, err := service.SetCurrentBindingProfileBG(ctx, "qq", "42", "jp", "https://example.com/bg.png")
	if err == nil {
		t.Fatal("expected unverified binding to reject bg upload")
	}
	typed := testutil.RequireUserError(t, err, usererror.CodeSetup, "profile.bg.unverified")
	if command := typed.Message.Data["Command"]; command != "/jppjsk验证" {
		t.Fatalf("Command = %v, want the documented /jppjsk验证", command)
	}
}

func TestExecuteProfileSettingsCommandVerifyListImplicitRegionUsesGlobalIndex(t *testing.T) {
	service := newProfileBindingTestService(t, map[string]map[string]string{
		"jp": {"12345678901234": "JP User"},
	})
	service.SetFastVerificationProvider(fakeFastVerifier{
		bindings: []sekaiapi.UserGameBinding{{Server: "jp", GameUserID: "12345678901234"}},
	})

	ctx := context.Background()
	if _, err := service.Bind(ctx, "qq", "42", "12345678901234"); err != nil {
		t.Fatalf("bind: %v", err)
	}
	if _, err := service.SetBindingVisible(ctx, "qq", "42", "jp", false); err != nil {
		t.Fatalf("hide id: %v", err)
	}
	if _, _, err := service.VerifyCurrentBinding(ctx, "qq", "42", "jp"); err != nil {
		t.Fatalf("verify: %v", err)
	}

	// RegionExplicit=false (implicit region) → global sequential index, no server filter
	text, err := accountdata.ExecuteProfileSettingsCommand(ctx, service, accountdata.ProfileModeVerifyList, accountdata.ProfileSettingsCommandParams{
		Platform:       "qq",
		PlatformUserID: "42",
		Server:         "jp",
		RegionExplicit: false,
	})
	if err != nil {
		t.Fatalf("verify list: %v", err)
	}

	expected := i18n.T("account.verify_list.header") + "\n" + verifyItem(1, "jp", "123********234", true, true, "jp")
	if string(text) != expected {
		t.Fatalf("unexpected verify list text:\n%s", text)
	}
}

func TestExecuteProfileSettingsCommandVerifyListExplicitRegionFiltersAndUsesServerIndex(t *testing.T) {
	service := newProfileBindingTestService(t, map[string]map[string]string{
		"jp": {"12345678901234": "JP User"},
	})
	service.SetFastVerificationProvider(fakeFastVerifier{
		bindings: []sekaiapi.UserGameBinding{{Server: "jp", GameUserID: "12345678901234"}},
	})

	ctx := context.Background()
	if _, err := service.Bind(ctx, "qq", "42", "12345678901234"); err != nil {
		t.Fatalf("bind: %v", err)
	}
	if _, _, err := service.VerifyCurrentBinding(ctx, "qq", "42", "jp"); err != nil {
		t.Fatalf("verify: %v", err)
	}

	// RegionExplicit=true → filter to JP only, per-server index
	text, err := accountdata.ExecuteProfileSettingsCommand(ctx, service, accountdata.ProfileModeVerifyList, accountdata.ProfileSettingsCommandParams{
		Platform:       "qq",
		PlatformUserID: "42",
		Server:         "jp",
		RegionExplicit: true,
	})
	if err != nil {
		t.Fatalf("verify list explicit region: %v", err)
	}

	expected := i18n.T("account.verify_list.header_region", i18n.Data{"Region": i18n.RegionLabel("jp")}) + "\n" + verifyItem(1, "jp", "123********234", true, true, "jp")
	if string(text) != expected {
		t.Fatalf("unexpected verify list text:\n%s", text)
	}
}

func TestExecuteProfileSettingsCommandVerifyListMultiServerImplicitRegionShowsGlobalIndex(t *testing.T) {
	service := newProfileBindingTestService(t, map[string]map[string]string{
		"jp": {"11111111111111": "JP User"},
		"tw": {"22222222222222": "TW User"},
	})
	service.SetFastVerificationProvider(fakeFastVerifier{
		bindings: []sekaiapi.UserGameBinding{
			{Server: "jp", GameUserID: "11111111111111"},
		},
	})

	ctx := context.Background()
	if _, err := service.Bind(ctx, "qq", "42", "11111111111111"); err != nil {
		t.Fatalf("bind jp: %v", err)
	}
	if _, err := service.Bind(ctx, "qq", "42", "22222222222222"); err != nil {
		t.Fatalf("bind tw: %v", err)
	}
	if _, _, err := service.VerifyCurrentBinding(ctx, "qq", "42", "jp"); err != nil {
		t.Fatalf("verify jp: %v", err)
	}

	// implicit region → both servers shown with global sequential index (jp sorted before tw)
	text, err := accountdata.ExecuteProfileSettingsCommand(ctx, service, accountdata.ProfileModeVerifyList, accountdata.ProfileSettingsCommandParams{
		Platform:       "qq",
		PlatformUserID: "42",
		Server:         "jp",
		RegionExplicit: false,
	})
	if err != nil {
		t.Fatalf("verify list multi-server: %v", err)
	}

	got := string(text)
	// global u1 → JP (first in sort order), global u2 → TW
	if !strings.HasPrefix(got, i18n.T("account.verify_list.header")+"\n") {
		t.Fatalf("expected global-index header, got:\n%s", got)
	}
	if !strings.Contains(got, indexedAccount(1, "jp")) {
		t.Fatalf("expected JP as global u1, got:\n%s", got)
	}
	if !strings.Contains(got, indexedAccount(2, "tw")) {
		t.Fatalf("expected TW as global u2, got:\n%s", got)
	}
	if strings.Contains(got, indexedAccount(1, "tw")) {
		t.Fatalf("TW should not appear as u1 in global index, got:\n%s", got)
	}
}

func TestExecuteProfileSettingsCommandVerifyListExplicitRegionExcludesOtherServers(t *testing.T) {
	service := newProfileBindingTestService(t, map[string]map[string]string{
		"jp": {"11111111111111": "JP User"},
		"tw": {"22222222222222": "TW User"},
	})
	service.SetFastVerificationProvider(fakeFastVerifier{
		bindings: []sekaiapi.UserGameBinding{
			{Server: "jp", GameUserID: "11111111111111"},
		},
	})

	ctx := context.Background()
	if _, err := service.Bind(ctx, "qq", "42", "11111111111111"); err != nil {
		t.Fatalf("bind jp: %v", err)
	}
	if _, err := service.Bind(ctx, "qq", "42", "22222222222222"); err != nil {
		t.Fatalf("bind tw: %v", err)
	}
	if _, _, err := service.VerifyCurrentBinding(ctx, "qq", "42", "jp"); err != nil {
		t.Fatalf("verify jp: %v", err)
	}

	// explicit JP → only JP shown, TW excluded
	text, err := accountdata.ExecuteProfileSettingsCommand(ctx, service, accountdata.ProfileModeVerifyList, accountdata.ProfileSettingsCommandParams{
		Platform:       "qq",
		PlatformUserID: "42",
		Server:         "jp",
		RegionExplicit: true,
	})
	if err != nil {
		t.Fatalf("verify list explicit jp: %v", err)
	}

	got := string(text)
	if strings.Contains(got, "TW") || strings.Contains(got, "22222222222222") {
		t.Fatalf("explicit JP verify list should not contain TW, got:\n%s", got)
	}
	if !strings.Contains(got, indexedAccount(1, "jp")) {
		t.Fatalf("expected JP u1 in explicit-region verify list, got:\n%s", got)
	}
}

func TestExecuteProfileSettingsCommandVerifyReturnsVerificationText(t *testing.T) {
	service := newProfileBindingTestService(t, map[string]map[string]string{
		"jp": {"12345678901234": "JP User"},
	})
	service.SetFastVerificationProvider(fakeFastVerifier{
		bindings: []sekaiapi.UserGameBinding{{Server: "jp", GameUserID: "12345678901234"}},
	})

	ctx := context.Background()
	if _, err := service.Bind(ctx, "qq", "42", "12345678901234"); err != nil {
		t.Fatalf("bind: %v", err)
	}

	text, err := accountdata.ExecuteProfileSettingsCommand(ctx, service, accountdata.ProfileModeVerify, accountdata.ProfileSettingsCommandParams{
		Platform:       "qq",
		PlatformUserID: "42",
		Server:         "jp",
	})
	if err != nil {
		t.Fatalf("verify command: %v", err)
	}
	if got := string(text); got != i18n.T("account.verify.done", i18n.Data{"Account": i18n.AccountLabel("jp", "123********234", true)}) {
		t.Fatalf("unexpected verify text:\n%s", got)
	}
}

func TestExecuteProfileSettingsCommandBGUploadUsesGlobalDefaultBindingWhenRegionImplicit(t *testing.T) {
	service := newProfileBindingTestService(t, map[string]map[string]string{
		"tw": {"11111111111111": "TW User"},
		"jp": {"22222222222222": "JP User"},
	})
	service.SetFastVerificationProvider(fakeFastVerifier{
		bindings: []sekaiapi.UserGameBinding{
			{Server: "tw", GameUserID: "11111111111111"},
			{Server: "jp", GameUserID: "22222222222222"},
		},
	})
	bgStore := &fakeProfileBGStore{}
	service.SetProfileBGStorage(bgStore)

	ctx := context.Background()
	if _, err := service.Bind(ctx, "qq", "42", "11111111111111"); err != nil {
		t.Fatalf("bind tw: %v", err)
	}
	if _, err := service.Bind(ctx, "qq", "42", "22222222222222"); err != nil {
		t.Fatalf("bind jp: %v", err)
	}
	if _, _, err := service.VerifyCurrentBinding(ctx, "qq", "42", "tw"); err != nil {
		t.Fatalf("verify tw: %v", err)
	}
	if _, _, err := service.VerifyCurrentBinding(ctx, "qq", "42", "jp"); err != nil {
		t.Fatalf("verify jp: %v", err)
	}

	text, err := accountdata.ExecuteProfileSettingsCommand(ctx, service, accountdata.ProfileModeBGUpload, accountdata.ProfileSettingsCommandParams{
		Platform:       "qq",
		PlatformUserID: "42",
		Server:         "jp",
		RegionExplicit: false,
		ImageURL:       "https://example.com/bg-tw.png",
	})
	if err != nil {
		t.Fatalf("bg upload command: %v", err)
	}
	if got := string(text); got != i18n.T("account.bg.uploaded", i18n.Data{"Region": i18n.RegionLabel("tw")}) {
		t.Fatalf("unexpected bg upload text:\n%s", got)
	}
	if len(bgStore.saved) != 1 || bgStore.saved[0] != "https://example.com/bg-tw.png" {
		t.Fatalf("unexpected saved backgrounds: %+v", bgStore.saved)
	}
	if len(bgStore.savedServers) != 1 || bgStore.savedServers[0] != "tw" {
		t.Fatalf("unexpected saved servers: %+v", bgStore.savedServers)
	}
	if len(bgStore.savedUserIDs) != 1 || bgStore.savedUserIDs[0] != "11111111111111" {
		t.Fatalf("unexpected saved user ids: %+v", bgStore.savedUserIDs)
	}

	items, err := service.List(ctx, "qq", "42")
	if err != nil {
		t.Fatalf("list bindings: %v", err)
	}
	var twHasBG, jpHasBG bool
	for _, item := range items {
		switch item.Server {
		case "tw":
			twHasBG = item.Bg != nil && item.Bg.ImgPath != nil && *item.Bg.ImgPath != ""
		case "jp":
			jpHasBG = item.Bg != nil && item.Bg.ImgPath != nil && *item.Bg.ImgPath != ""
		}
	}
	if !twHasBG {
		t.Fatalf("expected TW binding to receive custom bg")
	}
	if jpHasBG {
		t.Fatalf("expected JP binding to remain unchanged")
	}
}

func TestExecuteProfileSettingsCommandBGUploadSelectorUsesGlobalIndicesWhenRegionImplicit(t *testing.T) {
	service := newProfileBindingTestService(t, map[string]map[string]string{
		"tw": {"11111111111111": "TW User"},
		"jp": {"22222222222222": "JP User"},
	})
	service.SetFastVerificationProvider(fakeFastVerifier{
		bindings: []sekaiapi.UserGameBinding{
			{Server: "tw", GameUserID: "11111111111111"},
			{Server: "jp", GameUserID: "22222222222222"},
		},
	})
	bgStore := &fakeProfileBGStore{}
	service.SetProfileBGStorage(bgStore)

	ctx := context.Background()
	if _, err := service.Bind(ctx, "qq", "42", "11111111111111"); err != nil {
		t.Fatalf("bind tw: %v", err)
	}
	if _, err := service.Bind(ctx, "qq", "42", "22222222222222"); err != nil {
		t.Fatalf("bind jp: %v", err)
	}
	if _, _, err := service.VerifyCurrentBinding(ctx, "qq", "42", "tw"); err != nil {
		t.Fatalf("verify tw: %v", err)
	}
	if _, _, err := service.VerifyCurrentBinding(ctx, "qq", "42", "jp"); err != nil {
		t.Fatalf("verify jp: %v", err)
	}

	text, err := accountdata.ExecuteProfileSettingsCommand(ctx, service, accountdata.ProfileModeBGUpload, accountdata.ProfileSettingsCommandParams{
		Platform:       "qq",
		PlatformUserID: "42",
		Server:         "jp",
		RegionExplicit: false,
		Selector:       "u1",
		ImageURL:       "https://example.com/bg-global-u1.png",
	})
	if err != nil {
		t.Fatalf("bg upload command with implicit-region selector: %v", err)
	}
	if got := string(text); got != i18n.T("account.bg.uploaded", i18n.Data{"Region": i18n.RegionLabel("tw")}) {
		t.Fatalf("unexpected bg upload text:\n%s", got)
	}
	if len(bgStore.savedServers) != 1 || bgStore.savedServers[0] != "tw" {
		t.Fatalf("unexpected saved servers: %+v", bgStore.savedServers)
	}
	if len(bgStore.savedUserIDs) != 1 || bgStore.savedUserIDs[0] != "11111111111111" {
		t.Fatalf("unexpected saved user ids: %+v", bgStore.savedUserIDs)
	}
}

func TestExecuteProfileSettingsCommandBGUploadSelectorUsesRegionalIndicesWhenRegionExplicit(t *testing.T) {
	service := newProfileBindingTestService(t, map[string]map[string]string{
		"tw": {"11111111111111": "TW User"},
		"jp": {"22222222222222": "JP User"},
	})
	service.SetFastVerificationProvider(fakeFastVerifier{
		bindings: []sekaiapi.UserGameBinding{
			{Server: "tw", GameUserID: "11111111111111"},
			{Server: "jp", GameUserID: "22222222222222"},
		},
	})
	bgStore := &fakeProfileBGStore{}
	service.SetProfileBGStorage(bgStore)

	ctx := context.Background()
	if _, err := service.Bind(ctx, "qq", "42", "11111111111111"); err != nil {
		t.Fatalf("bind tw: %v", err)
	}
	if _, err := service.Bind(ctx, "qq", "42", "22222222222222"); err != nil {
		t.Fatalf("bind jp: %v", err)
	}
	if _, _, err := service.VerifyCurrentBinding(ctx, "qq", "42", "tw"); err != nil {
		t.Fatalf("verify tw: %v", err)
	}
	if _, _, err := service.VerifyCurrentBinding(ctx, "qq", "42", "jp"); err != nil {
		t.Fatalf("verify jp: %v", err)
	}

	text, err := accountdata.ExecuteProfileSettingsCommand(ctx, service, accountdata.ProfileModeBGUpload, accountdata.ProfileSettingsCommandParams{
		Platform:       "qq",
		PlatformUserID: "42",
		Server:         "jp",
		RegionExplicit: true,
		Selector:       "u1",
		ImageURL:       "https://example.com/bg-jp-u1.png",
	})
	if err != nil {
		t.Fatalf("bg upload command with explicit-region selector: %v", err)
	}
	if got := string(text); got != i18n.T("account.bg.uploaded", i18n.Data{"Region": i18n.RegionLabel("jp")}) {
		t.Fatalf("unexpected bg upload text:\n%s", got)
	}
	if len(bgStore.savedServers) != 1 || bgStore.savedServers[0] != "jp" {
		t.Fatalf("unexpected saved servers: %+v", bgStore.savedServers)
	}
	if len(bgStore.savedUserIDs) != 1 || bgStore.savedUserIDs[0] != "22222222222222" {
		t.Fatalf("unexpected saved user ids: %+v", bgStore.savedUserIDs)
	}
}

func TestProfileBackgroundPersistsAcrossUnbindAndRebind(t *testing.T) {
	service := newProfileBindingTestService(t, map[string]map[string]string{
		"jp": {"12345678901234": "JP User"},
	})
	service.SetFastVerificationProvider(fakeFastVerifier{
		bindings: []sekaiapi.UserGameBinding{{Server: "jp", GameUserID: "12345678901234"}},
	})
	bgStore := &fakeProfileBGStore{}
	service.SetProfileBGStorage(bgStore)

	ctx := context.Background()
	if _, err := service.Bind(ctx, "qq", "42", "12345678901234"); err != nil {
		t.Fatalf("bind: %v", err)
	}
	if _, _, err := service.VerifyCurrentBinding(ctx, "qq", "42", "jp"); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if _, err := service.SetCurrentBindingProfileBG(ctx, "qq", "42", "jp", "https://example.com/bg.png"); err != nil {
		t.Fatalf("set bg: %v", err)
	}

	if _, err := service.Unbind(ctx, "qq", "42", "12345678901234", ""); err != nil {
		t.Fatalf("unbind: %v", err)
	}
	if _, err := service.Bind(ctx, "qq", "42", "12345678901234"); err != nil {
		t.Fatalf("rebind: %v", err)
	}

	items, err := service.List(ctx, "qq", "42")
	if err != nil {
		t.Fatalf("list after rebind: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("expected one binding after rebind, got %d", len(items))
	}
	if items[0].Bg == nil || items[0].Bg.ImgPath == nil || *items[0].Bg.ImgPath == "" {
		t.Fatalf("expected background to persist after rebind, got %+v", items[0].Bg)
	}
}

func TestExecuteProfileSettingsCommandSetTimeZone(t *testing.T) {
	service := newProfileBindingTestService(t, map[string]map[string]string{})

	text, err := accountdata.ExecuteProfileSettingsCommand(context.Background(), service, accountdata.ProfileModeSetTimeZone, accountdata.ProfileSettingsCommandParams{
		Platform:       "qq",
		PlatformUserID: "42",
		Server:         "jp",
		TimeZone:       "Asia/Tokyo",
	})
	if err != nil {
		t.Fatalf("set timezone: %v", err)
	}
	if got := string(text); got != i18n.T("account.settings.timezone_set", i18n.Data{"TimeZone": "Asia/Tokyo"}) {
		t.Fatalf("unexpected timezone set text:\n%s", got)
	}
}

func TestExecuteProfileSettingsCommandSetTimeZoneAmbiguousOffsetReturnsCandidates(t *testing.T) {
	service := newProfileBindingTestService(t, map[string]map[string]string{})

	text, err := accountdata.ExecuteProfileSettingsCommand(context.Background(), service, accountdata.ProfileModeSetTimeZone, accountdata.ProfileSettingsCommandParams{
		Platform:       "qq",
		PlatformUserID: "42",
		Server:         "jp",
		TimeZone:       "+28800",
	})
	if err != nil {
		t.Fatalf("set timezone with ambiguous offset: %v", err)
	}

	got := string(text)
	if !strings.HasPrefix(got, i18n.T("account.settings.timezone_candidates", i18n.Data{"Candidates": ""})) {
		t.Fatalf("unexpected ambiguous timezone text:\n%s", got)
	}
	if !strings.Contains(got, "Asia/Shanghai") {
		t.Fatalf("unexpected ambiguous timezone candidates:\n%s", got)
	}
}

func TestExecuteProfileSettingsCommandSetChartStyle(t *testing.T) {
	service := newProfileBindingTestService(t, map[string]map[string]string{})

	text, err := accountdata.ExecuteProfileSettingsCommand(context.Background(), service, accountdata.ProfileModeSetChartStyle, accountdata.ProfileSettingsCommandParams{
		Platform:       "qq",
		PlatformUserID: "42",
		Server:         "jp",
		ChartStyle:     "white",
	})
	if err != nil {
		t.Fatalf("set chart style: %v", err)
	}
	if got := string(text); got != i18n.T("account.settings.chart_style_set", i18n.Data{"Style": "white"}) {
		t.Fatalf("unexpected chart style set text:\n%s", got)
	}
}

func TestExecuteProfileSettingsCommandSetChartStyleRejectsInvalidValue(t *testing.T) {
	service := newProfileBindingTestService(t, map[string]map[string]string{})

	_, err := accountdata.ExecuteProfileSettingsCommand(context.Background(), service, accountdata.ProfileModeSetChartStyle, accountdata.ProfileSettingsCommandParams{
		Platform:       "qq",
		PlatformUserID: "42",
		Server:         "jp",
		ChartStyle:     "blue",
	})
	if err == nil {
		t.Fatal("expected invalid chart style error, got nil")
	}
	testutil.RequireUserError(t, err, usererror.CodeInput, "profile.chart_style.invalid")
}

func TestExecuteProfileSettingsCommandSetSKLayout(t *testing.T) {
	service := newProfileBindingTestService(t, map[string]map[string]string{})

	for input, want := range map[string]string{"新": "新版", "new": "新版", "rich": "新版", "旧": "旧版", "old": "旧版", "经典": "旧版"} {
		text, err := accountdata.ExecuteProfileSettingsCommand(context.Background(), service, accountdata.ProfileModeSetSKLayout, accountdata.ProfileSettingsCommandParams{
			Platform:       "qq",
			PlatformUserID: "42",
			Server:         "jp",
			SKLayout:       input,
		})
		if err != nil {
			t.Fatalf("set sk layout %q: %v", input, err)
		}
		if got := string(text); got != i18n.T("account.settings.sk_layout_set", i18n.Data{"Layout": want}) {
			t.Fatalf("unexpected sk layout set text for %q:\n%s", input, got)
		}
	}
}

func TestExecuteProfileSettingsCommandSetSKLayoutRejectsInvalidValue(t *testing.T) {
	service := newProfileBindingTestService(t, map[string]map[string]string{})

	_, err := accountdata.ExecuteProfileSettingsCommand(context.Background(), service, accountdata.ProfileModeSetSKLayout, accountdata.ProfileSettingsCommandParams{
		Platform:       "qq",
		PlatformUserID: "42",
		Server:         "jp",
		SKLayout:       "card",
	})
	if err == nil {
		t.Fatal("expected invalid sk layout error, got nil")
	}
	testutil.RequireUserError(t, err, usererror.CodeInput, "profile.sk_layout.invalid")
}

func TestExecuteProfileSettingsCommandSetArrestDifficulty(t *testing.T) {
	service := newProfileBindingTestService(t, map[string]map[string]string{})

	text, err := accountdata.ExecuteProfileSettingsCommand(context.Background(), service, accountdata.ProfileModeSetArrestDiff, accountdata.ProfileSettingsCommandParams{
		Platform:       "qq",
		PlatformUserID: "42",
		Server:         "jp",
		DifficultyToggles: []accountdata.ProfileDifficultyToggle{
			{Difficulty: sekaiapi.MusicDifficultyEasy, Enabled: false},
			{Difficulty: sekaiapi.MusicDifficultyNormal, Enabled: false},
			{Difficulty: sekaiapi.MusicDifficultyHard, Enabled: false},
			{Difficulty: sekaiapi.MusicDifficultyExpert, Enabled: false},
			{Difficulty: sekaiapi.MusicDifficultyMaster, Enabled: true},
			{Difficulty: sekaiapi.MusicDifficultyAppend, Enabled: true},
		},
	})
	if err != nil {
		t.Fatalf("set arrest difficulty: %v", err)
	}
	if got := string(text); got != i18n.T("account.settings.arrest_difficulty_set", i18n.Data{"Enabled": "MASTER、APPEND", "Disabled": "EASY、NORMAL、HARD、EXPERT"}) {
		t.Fatalf("unexpected arrest difficulty text:\n%s", got)
	}
}

func TestExecuteProfileSettingsCommandSetArrestDifficultyPreservesUntouchedValues(t *testing.T) {
	service := newProfileBindingTestService(t, map[string]map[string]string{})

	text, err := accountdata.ExecuteProfileSettingsCommand(context.Background(), service, accountdata.ProfileModeSetArrestDiff, accountdata.ProfileSettingsCommandParams{
		Platform:       "qq",
		PlatformUserID: "42",
		Server:         "jp",
		DifficultyToggles: []accountdata.ProfileDifficultyToggle{
			{Difficulty: sekaiapi.MusicDifficultyExpert, Enabled: false},
			{Difficulty: sekaiapi.MusicDifficultyAppend, Enabled: true},
		},
	})
	if err != nil {
		t.Fatalf("set arrest difficulty: %v", err)
	}
	if got := string(text); got != i18n.T("account.settings.arrest_difficulty_set", i18n.Data{"Enabled": "MASTER、APPEND", "Disabled": "EASY、NORMAL、HARD、EXPERT"}) {
		t.Fatalf("unexpected arrest difficulty text:\n%s", got)
	}
}

// indexedAccount is the start of a list line: the u序号 and the region part
// of the account label, e.g. "u1 [日服(JP)] ".
func indexedAccount(index int, region string) string {
	return "u" + strconv.Itoa(index) + " " + strings.TrimSuffix(i18n.AccountLabel(region, "", true).String(), " ") + " "
}
