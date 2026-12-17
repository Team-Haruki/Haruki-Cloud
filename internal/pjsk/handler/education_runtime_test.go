package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"haruki-cloud/config"
	json "haruki-cloud/internal/jsonutil"
	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/accountdata"
	"haruki-cloud/internal/pjsk/drawing"
	"haruki-cloud/internal/pjsk/parser"
	renderregion "haruki-cloud/internal/pjsk/region"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	"haruki-cloud/internal/pjsk/render/cachefill"
	"haruki-cloud/internal/pjsk/render/education"
	"haruki-cloud/internal/pjsk/render/masterdata"
	renderprofile "haruki-cloud/internal/pjsk/render/profile"
	rendersnapshot "haruki-cloud/internal/pjsk/render/snapshot"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/internal/testutil"
	"haruki-cloud/utils/imagecache"
	"haruki-cloud/utils/usererror"
)

type handlerEducationRegionValidator struct{}

func (handlerEducationRegionValidator) GetUserProfile(server, userID string) (*sekaiapi.GetAnotherProfileResponse, error) {
	if server == string(renderregion.CN) {
		return &sekaiapi.GetAnotherProfileResponse{
			User: sekaiapi.AnotherUser{
				UserID: 12345678901234,
				Name:   "CN User",
			},
		}, nil
	}
	return nil, sekaiapi.ErrUserNotFound
}

type handlerTestEducationSource struct {
	region            renderregion.Value
	maxLevel          int
	assetName         string
	boxes             map[int]*education.ResourceBox
	shopItems         map[int]*education.ShopItem
	characterMissions map[int][]*education.CharacterMission
	missionGroups     map[int][]*education.CharacterMissionParameterGroup
	missionErr        error
}

func newHandlerTestEducationSource(region renderregion.Value, maxLevel int, assetName string) *handlerTestEducationSource {
	source := &handlerTestEducationSource{
		region:            region,
		maxLevel:          maxLevel,
		assetName:         assetName,
		boxes:             make(map[int]*education.ResourceBox),
		shopItems:         make(map[int]*education.ShopItem),
		characterMissions: make(map[int][]*education.CharacterMission),
		missionGroups:     make(map[int][]*education.CharacterMissionParameterGroup),
	}
	for level := 2; level <= maxLevel; level++ {
		boxID := 1000 + level
		source.boxes[boxID] = &education.ResourceBox{
			ID: boxID,
			Details: []education.ResourceBoxDetail{{
				ResourceType:  "area_item",
				ResourceID:    1,
				ResourceLevel: level,
			}},
		}
		source.shopItems[boxID] = &education.ShopItem{
			ID:            2000 + level,
			ResourceBoxID: boxID,
			StartAt:       1,
			Costs: []education.ShopItemCost{{
				ResourceType: "material",
				ResourceID:   1,
				Quantity:     1,
			}},
		}
	}
	return source
}

func (s *handlerTestEducationSource) DefaultRegion() renderregion.Value { return s.region }
func (s *handlerTestEducationSource) GetChallengeRewardsByCharacter(int) []*education.ChallengeReward {
	return nil
}
func (s *handlerTestEducationSource) GetResourceBoxByPurpose(purpose string, id int) *education.ResourceBox {
	if purpose != "shop_item" {
		return nil
	}
	return s.boxes[id]
}
func (s *handlerTestEducationSource) GetResourceBoxesByPurpose(purpose string) []*education.ResourceBox {
	if purpose != "shop_item" {
		return nil
	}
	out := make([]*education.ResourceBox, 0, len(s.boxes))
	for _, box := range s.boxes {
		out = append(out, box)
	}
	return out
}
func (s *handlerTestEducationSource) GetAreaItems() []*education.AreaItem {
	return []*education.AreaItem{{
		ID:              1,
		AreaID:          5,
		Name:            "item",
		AssetbundleName: s.assetName,
	}}
}
func (s *handlerTestEducationSource) GetAreaItem(id int) *education.AreaItem {
	if id != 1 {
		return nil
	}
	return &education.AreaItem{
		ID:              1,
		AreaID:          5,
		Name:            "item",
		AssetbundleName: s.assetName,
	}
}
func (s *handlerTestEducationSource) GetAreaItemLevels(areaItemID int) []*education.AreaItemLevel {
	if areaItemID != 1 {
		return nil
	}
	out := make([]*education.AreaItemLevel, 0, s.maxLevel)
	for level := 1; level <= s.maxLevel; level++ {
		out = append(out, &education.AreaItemLevel{
			AreaItemID:      1,
			Level:           level,
			TargetUnit:      "light_sound",
			Power1BonusRate: float64(level),
		})
	}
	return out
}
func (s *handlerTestEducationSource) GetAreaItemLevelRows(areaItemID, level int) []*education.AreaItemLevel {
	if areaItemID != 1 || level <= 0 || level > s.maxLevel {
		return nil
	}
	return []*education.AreaItemLevel{{
		AreaItemID:      1,
		Level:           level,
		TargetUnit:      "light_sound",
		Power1BonusRate: float64(level),
	}}
}
func (s *handlerTestEducationSource) GetCharacterLevels() []*education.CharacterLevel {
	return nil
}
func (s *handlerTestEducationSource) GetCharacterRank(characterID, rank int) *education.CharacterRank {
	return nil
}
func (s *handlerTestEducationSource) GetBonds() []*education.Bond { return nil }
func (s *handlerTestEducationSource) GetBondLevels() []*education.BondLevel {
	return nil
}
func (s *handlerTestEducationSource) GetGameCharacterStyle(gameID int) *education.GameCharacterStyle {
	return nil
}
func (s *handlerTestEducationSource) GetCharacterMissions(characterID int) ([]*education.CharacterMission, error) {
	if s.missionErr != nil {
		return nil, s.missionErr
	}
	return s.characterMissions[characterID], nil
}
func (s *handlerTestEducationSource) GetCharacterMissionParameterGroups(parameterGroupID int) ([]*education.CharacterMissionParameterGroup, error) {
	if s.missionErr != nil {
		return nil, s.missionErr
	}
	return s.missionGroups[parameterGroupID], nil
}
func (s *handlerTestEducationSource) GetLeaderMissionRequirements() ([]education.LeaderMissionRequirement, int, error) {
	if s.missionErr != nil {
		return nil, 0, s.missionErr
	}
	return nil, 0, nil
}
func (s *handlerTestEducationSource) GetMysekaiGateLevel(gateID, level int) *education.MysekaiGateLevel {
	return nil
}
func (s *handlerTestEducationSource) GetShopItemByResourceBoxID(resourceBoxID int) *education.ShopItem {
	return s.shopItems[resourceBoxID]
}
func (s *handlerTestEducationSource) GetShopItems() []*education.ShopItem {
	out := make([]*education.ShopItem, 0, len(s.shopItems))
	for _, item := range s.shopItems {
		out = append(out, item)
	}
	return out
}

func TestExecuteEducationAreaUsesResolvedRequestContextRegion(t *testing.T) {
	ctx := context.Background()
	service := newHandlerTestBindingServiceWithValidator(t, handlerEducationRegionValidator{})
	if _, err := service.Bind(ctx, "qq", "42", "12345678901234"); err != nil {
		t.Fatalf("bind: %v", err)
	}
	params, err := json.Marshal(education.AreaItemQuery{Unit: "light_sound"})
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	if strings.Contains(string(params), "\"region\"") {
		t.Fatalf("expected area item params to omit empty region, got %s", params)
	}

	snapshot := mustBridgeEducationSnapshot(t)

	var captured drawing.AreaItemUpgradeMaterialsRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/pjsk/education/area-item" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		defer r.Body.Close()
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte{0x89, 'P', 'N', 'G'})
	}))
	defer server.Close()

	cacheDir := t.TempDir()
	controller := education.NewController(drawing.NewHarukiDrawingClient(server.URL), nil, nil, renderregion.JP)
	controller.RegisterSource(newHandlerTestEducationSource(renderregion.JP, 20, "jp_item"))
	controller.RegisterSource(newHandlerTestEducationSource(renderregion.CN, 15, "cn_item"))

	app := &renderapp.App{
		Config: renderapp.Config{
			UserSnapshot: renderapp.UserSnapshotConfig{AllowFallback: true},
		},
		Edu:        controller,
		Bindings:   service,
		Snapshots:  rendersnapshot.NewStaticSnapshotProvider(snapshot),
		ImageCache: imagecache.New("https://example.com", cacheDir),
	}

	rc := withAppServices(app, &RequestContext{
		Ctx: ctx,
		Cmd: &CommandRequest{
			Module:            parser.ModuleEducation,
			Mode:              "education-area",
			Region:            "",
			Params:            params,
			RequesterPlatform: "qq",
			RequesterUserID:   "42",
		},
		Region:         renderregion.CN,
		RegionStr:      "cn",
		Platform:       "qq",
		PlatformUserID: "42",
	})

	message, err := executeEducationOnApp(app, rc)
	if err != nil {
		t.Fatalf("executeEducationOnApp() error = %v", err)
	}
	if len(message) != 1 || message[0].Type != onebot11.TypeImage {
		t.Fatalf("unexpected message: %+v", message)
	}
	if len(captured.AreaItems) != 1 {
		t.Fatalf("expected 1 area item, got %d", len(captured.AreaItems))
	}
	item := captured.AreaItems[0]
	if item.CurrentLevel != 15 {
		t.Fatalf("expected current level 15, got %d", item.CurrentLevel)
	}
	if len(item.Levels) != 0 {
		t.Fatalf("expected no future levels for cn source, got %+v", item.Levels)
	}
	if item.ItemIconPath != "asset/cn-assets/startapp/areaitem/cn_item/cn_item.png" {
		t.Fatalf("unexpected item icon path: %s", item.ItemIconPath)
	}
}

func TestExecuteEducationAreaRequiresSuiteSnapshotWhenBindingVisible(t *testing.T) {
	ctx := context.Background()
	service := newHandlerTestBindingServiceWithValidator(t, handlerEducationRegionValidator{})
	if _, err := service.Bind(ctx, "qq", "42", "12345678901234"); err != nil {
		t.Fatalf("bind: %v", err)
	}

	params, err := json.Marshal(education.AreaItemQuery{Unit: "light_sound"})
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}

	app := &renderapp.App{
		Edu:      education.NewController(nil, nil, nil, renderregion.JP),
		Bindings: service,
	}
	_, err = executeEducationOnApp(app, withAppServices(app, &RequestContext{
		Ctx: ctx,
		Cmd: &CommandRequest{
			Module:            parser.ModuleEducation,
			Mode:              "education-area",
			Region:            "jp",
			Params:            params,
			RequesterPlatform: "qq",
			RequesterUserID:   "42",
		},
		Region:         renderregion.JP,
		RegionStr:      "jp",
		Platform:       "qq",
		PlatformUserID: "42",
	}))
	if err == nil {
		t.Fatal("expected missing suite snapshot to fail")
	}
	if err.Error() != privateDataNotFoundMessage("suite", &accountdata.ResolvedBinding{
		Server:     "cn",
		PJSKUserID: "12345678901234",
		Visibility: accountdata.UniformVisibility(false),
	}).String() {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestExecuteEducationAreaFullSkipsBindingAndSnapshot(t *testing.T) {
	ctx := context.Background()
	params, err := json.Marshal(education.AreaItemQuery{ShowFull: true, Unit: "light_sound"})
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}

	var captured drawing.AreaItemUpgradeMaterialsRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/pjsk/education/area-item" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		defer r.Body.Close()
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte{0x89, 'P', 'N', 'G'})
	}))
	defer server.Close()

	cacheDir := t.TempDir()
	controller := education.NewController(drawing.NewHarukiDrawingClient(server.URL), nil, nil, renderregion.JP)
	controller.RegisterSource(newHandlerTestEducationSource(renderregion.JP, 3, "jp_item"))

	app := &renderapp.App{
		Edu:        controller,
		ImageCache: imagecache.New("https://example.com", cacheDir),
	}

	message, err := executeEducationOnApp(app, withAppServices(app, &RequestContext{
		Ctx: ctx,
		Cmd: &CommandRequest{
			Module:            parser.ModuleEducation,
			Mode:              "education-area",
			Region:            "jp",
			Params:            params,
			RequesterPlatform: "qq",
			RequesterUserID:   "42",
		},
		Region:         renderregion.JP,
		RegionStr:      "jp",
		Platform:       "qq",
		PlatformUserID: "42",
	}))
	if err != nil {
		t.Fatalf("executeEducationOnApp() error = %v", err)
	}
	if len(message) != 1 || message[0].Type != onebot11.TypeImage {
		t.Fatalf("unexpected message: %+v", message)
	}
	if captured.HasProfile || captured.Profile != nil {
		t.Fatalf("expected /区域道具 full to skip profile, got %+v", captured.Profile)
	}
	if len(captured.AreaItems) != 1 {
		t.Fatalf("expected 1 area item, got %d", len(captured.AreaItems))
	}
	item := captured.AreaItems[0]
	if item.CurrentLevel != 0 || len(item.Levels) != 3 {
		t.Fatalf("expected all levels without current state, got %+v", item)
	}
	if item.ItemIconPath != "asset/jp-assets/startapp/areaitem/jp_item/jp_item.png" {
		t.Fatalf("unexpected item icon path: %s", item.ItemIconPath)
	}
}

type handlerEducationSnapshotProviderStub struct {
	basicSnapshot rendersnapshot.Snapshot
	fullErr       error
}

func (p *handlerEducationSnapshotProviderStub) Resolve(_ context.Context, _ rendersnapshot.Selector, opts rendersnapshot.ResolveOptions) (rendersnapshot.Snapshot, error) {
	if opts.NeedMySekai {
		return nil, p.fullErr
	}
	return p.basicSnapshot, nil
}

func TestExecuteEducationPowerFallsBackToSuiteSnapshotWhenMySekaiSnapshotUnavailable(t *testing.T) {
	ctx := context.Background()
	service := newHandlerTestBindingServiceWithValidator(t, handlerEducationRegionValidator{})
	if _, err := service.Bind(ctx, "qq", "42", "12345678901234"); err != nil {
		t.Fatalf("bind: %v", err)
	}

	snapshot := mustBridgeEducationSnapshot(t)
	provider := &handlerEducationSnapshotProviderStub{
		basicSnapshot: snapshot,
		fullErr:       rendersnapshot.ErrSnapshotUnavailable,
	}

	var captured drawing.PowerBonusDetailRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/pjsk/education/power-bonus" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		defer r.Body.Close()
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte{0x89, 'P', 'N', 'G'})
	}))
	defer server.Close()

	cacheDir := t.TempDir()
	controller := education.NewController(drawing.NewHarukiDrawingClient(server.URL), nil, nil, renderregion.CN)
	controller.RegisterSource(newHandlerTestEducationSource(renderregion.CN, 15, "cn_item"))

	app := &renderapp.App{
		Config: renderapp.Config{
			UserSnapshot: renderapp.UserSnapshotConfig{Provider: "toolbox"},
		},
		Edu:        controller,
		Bindings:   service,
		ImageCache: imagecache.New("https://example.com", cacheDir),
	}

	rc := withAppServices(app, &RequestContext{
		Ctx: ctx,
		Cmd: &CommandRequest{
			Module:            parser.ModuleEducation,
			Mode:              "education-power",
			Region:            "cn",
			RequesterPlatform: "qq",
			RequesterUserID:   "42",
		},
		Region:         renderregion.CN,
		RegionStr:      "cn",
		Platform:       "qq",
		PlatformUserID: "42",
	})

	rc.svc().snapshots.providers = fixedSnapshotProviders(provider)

	message, err := executeEducationOnApp(app, rc)
	if err != nil {
		t.Fatalf("executeEducationOnApp() error = %v", err)
	}
	if len(message) != 1 || message[0].Type != onebot11.TypeImage {
		t.Fatalf("unexpected message: %+v", message)
	}
	if len(captured.CharaBonuses) == 0 || len(captured.UnitBonuses) == 0 || len(captured.AttrBonuses) == 0 {
		t.Fatalf("expected power bonus request to fall back to suite snapshot, got %+v", captured)
	}
}

func TestExecuteEducationAreaPrefersAPIProfileOverSuiteSnapshotProfile(t *testing.T) {
	ctx := context.Background()
	service := newHandlerTestBindingServiceWithValidator(t, handlerEducationRegionValidator{})
	if _, err := service.Bind(ctx, "qq", "42", "12345678901234"); err != nil {
		t.Fatalf("bind: %v", err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/cn/12345678901234/profile" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(sekaiapi.GetAnotherProfileResponse{
			User: sekaiapi.AnotherUser{
				UserID: 12345678901234,
				Name:   "CN API User",
			},
			UserDeck: sekaiapi.UserDeck{
				DeckID: 1,
				Leader: 1001,
			},
			UserCards: []sekaiapi.AnotherUserCard{
				{
					CardID:       1001,
					DefaultImage: "special_training",
				},
			},
		})
	}))
	defer server.Close()

	oldBaseURL := config.Cfg.SekaiAPI.BaseURL
	oldToken := config.Cfg.SekaiAPI.Token
	config.Cfg.SekaiAPI.BaseURL = server.URL
	config.Cfg.SekaiAPI.Token = "test-token"
	defer func() {
		config.Cfg.SekaiAPI.BaseURL = oldBaseURL
		config.Cfg.SekaiAPI.Token = oldToken
	}()

	snapshot := mustBridgeEducationSnapshot(t)

	var captured drawing.AreaItemUpgradeMaterialsRequest
	drawingServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/pjsk/education/area-item" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		defer r.Body.Close()
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte{0x89, 'P', 'N', 'G'})
	}))
	defer drawingServer.Close()

	cacheDir := t.TempDir()
	controller := education.NewController(drawing.NewHarukiDrawingClient(drawingServer.URL), nil, nil, renderregion.CN)
	controller.RegisterSource(newHandlerTestEducationSource(renderregion.CN, 15, "cn_item"))
	profileController := renderprofile.NewController(runtimeProfileDataSourceStub{
		region: renderregion.CN,
		cards: map[int]*masterdata.Card{
			1001: {
				ID:              1001,
				AssetBundleName: "card_test",
			},
		},
	}, nil, nil, nil)

	app := &renderapp.App{
		Config: renderapp.Config{
			UserSnapshot: renderapp.UserSnapshotConfig{AllowFallback: true},
		},
		Edu:        controller,
		Profiles:   profileController,
		Bindings:   service,
		SekaiAPI:   sekaiapi.NewSekaiAPIClient(&config.Cfg.SekaiAPI),
		Snapshots:  rendersnapshot.NewStaticSnapshotProvider(snapshot),
		ImageCache: imagecache.New("https://example.com", cacheDir),
	}

	params, err := json.Marshal(education.AreaItemQuery{Unit: "light_sound"})
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}

	rc := withAppServices(app, &RequestContext{
		Ctx: ctx,
		Cmd: &CommandRequest{
			Module:            parser.ModuleEducation,
			Mode:              "education-area",
			Region:            "cn",
			Params:            params,
			RequesterPlatform: "qq",
			RequesterUserID:   "42",
		},
		Region:         renderregion.CN,
		RegionStr:      "cn",
		Platform:       "qq",
		PlatformUserID: "42",
	})

	message, err := executeEducationOnApp(app, rc)
	if err != nil {
		t.Fatalf("executeEducationOnApp() error = %v", err)
	}
	if len(message) != 1 || message[0].Type != onebot11.TypeImage {
		t.Fatalf("unexpected message: %+v", message)
	}
	if captured.Profile == nil {
		t.Fatal("expected profile in area-item request")
	}
	if got := captured.Profile.Nickname; got != "CN API User" {
		t.Fatalf("expected API profile nickname, got %q", got)
	}
	if got := captured.Profile.LeaderImagePath; got == "" || strings.Contains(got, "unknown") {
		t.Fatalf("expected resolved API leader image path, got %q", got)
	}
	if got := filepath.ToSlash(captured.Profile.LeaderImagePath); got == "asset/user/snapshot.png" {
		t.Fatalf("expected API leader image path, got snapshot fallback %q", got)
	}
}

func mustBridgeEducationSnapshot(t *testing.T) rendersnapshot.Snapshot {
	t.Helper()

	payload := map[string]any{
		"now": 1713000000000,
		"userGamedata": map[string]any{
			"userId": 1001,
			"name":   "tester",
			"deck":   1,
			"coin":   1000,
		},
		"userProfile": map[string]any{
			"profileImageType": "normal",
		},
		"userDecks": []map[string]any{
			{"deckId": 1, "leader": 1},
		},
		"userCards": []map[string]any{
			{"cardId": 1, "level": 1},
		},
		"userAreas": []map[string]any{
			{"areaItems": []map[string]any{
				{"areaItemId": 1, "level": 15},
			}},
		},
		"userMaterials": []map[string]any{
			{"materialId": 1, "quantity": 999},
		},
	}

	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	snapshot, err := rendersnapshot.NewFromBytes(nil, nil, renderregion.CN, data, nil, nil)
	if err != nil {
		t.Fatalf("NewFromBytes() error = %v", err)
	}
	return snapshot
}

func newMissionTestRequestContext(t *testing.T, mode string, params any, source *handlerTestEducationSource) (*renderapp.App, *RequestContext) {
	t.Helper()
	ctx := context.Background()
	service := newHandlerTestBindingServiceWithValidator(t, handlerEducationRegionValidator{})
	if _, err := service.Bind(ctx, "qq", "42", "12345678901234"); err != nil {
		t.Fatalf("bind: %v", err)
	}
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte{0x89, 'P', 'N', 'G'})
	}))
	t.Cleanup(server.Close)

	controller := education.NewController(drawing.NewHarukiDrawingClient(server.URL), nil, nil, renderregion.CN)
	controller.RegisterSource(source)
	app := &renderapp.App{
		Config:     renderapp.Config{UserSnapshot: renderapp.UserSnapshotConfig{AllowFallback: true}},
		Edu:        controller,
		Bindings:   service,
		Snapshots:  rendersnapshot.NewStaticSnapshotProvider(mustBridgeEducationSnapshot(t)),
		ImageCache: imagecache.New("https://example.com", t.TempDir()),
	}
	return app, withAppServices(app, &RequestContext{
		Ctx: ctx,
		Cmd: &CommandRequest{
			Module:            parser.ModuleEducation,
			Mode:              mode,
			Params:            raw,
			RequesterPlatform: "qq",
			RequesterUserID:   "42",
		},
		Region:         renderregion.CN,
		RegionStr:      "cn",
		Platform:       "qq",
		PlatformUserID: "42",
	})
}

func TestExecuteEducationMissionsFailWhenMasterdataIsUnavailable(t *testing.T) {
	for _, test := range []struct {
		mode   string
		params any
	}{
		{mode: "education-character-mission", params: education.CharacterMissionQuery{Cid: 5}},
		{mode: "education-character-mission", params: education.CharacterMissionQuery{Cid: 5, ShowAll: true, MissionType: "play_live"}},
		{mode: "education-leader", params: map[string]any{}},
	} {
		source := newHandlerTestEducationSource(renderregion.CN, 15, "cn_item")
		source.missionErr = cachefill.Unavailable(errors.New("sql: database is closed"))
		app, rc := newMissionTestRequestContext(t, test.mode, test.params, source)

		message, err := executeEducationOnApp(app, rc)
		if message != nil || !errors.Is(err, cachefill.ErrUnavailable) {
			t.Fatalf("%s %+v = %+v, %v; want ErrUnavailable", test.mode, test.params, message, err)
		}
		testutil.RequireUserError(t, WrapDomainError(err, false), usererror.CodeUnavailable, "common.unavailable")
	}
}

func TestExecuteEducationCharacterMissionWithoutMissionsIsNotAnOutage(t *testing.T) {
	source := newHandlerTestEducationSource(renderregion.CN, 15, "cn_item")
	app, rc := newMissionTestRequestContext(t, "education-character-mission", education.CharacterMissionQuery{Cid: 5}, source)

	_, err := executeEducationOnApp(app, rc)
	if err == nil || errors.Is(err, cachefill.ErrUnavailable) || !strings.Contains(testutil.ErrorDetail(err), "character mission data not found") {
		t.Fatalf("empty mission table error = %v; want the no-missions error", err)
	}
}

// executeEducationOnApp runs the education family NewRuntime wires from app
// on rc, a RequestContext literal built with withAppServices(app, ...).
func executeEducationOnApp(app *renderapp.App, rc *RequestContext) (onebot11.Message, error) {
	return appFamilies(app).education.executeEducation(rc)
}
