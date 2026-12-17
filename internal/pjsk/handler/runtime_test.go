package handler

import (
	"context"
	"errors"
	json "haruki-cloud/internal/jsonutil"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"haruki-cloud/config"
	"haruki-cloud/internal/pjsk/accountdata"
	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	"haruki-cloud/internal/pjsk/render/masterdata"
	renderprofile "haruki-cloud/internal/pjsk/render/profile"
	rendersnapshot "haruki-cloud/internal/pjsk/render/snapshot"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
)

type runtimeSnapshotStub struct {
	detail       *drawing.DetailedProfileCardRequest
	card         *drawing.ProfileCardRequest
	musicResults map[string]map[int]string
	raw          *rendersnapshot.RawUserData
	rawBytes     []byte
}

func (s *runtimeSnapshotStub) Require() error { return nil }

func (s *runtimeSnapshotStub) DetailedProfile(renderregion.Value) *drawing.DetailedProfileCardRequest {
	return s.detail
}

func (s *runtimeSnapshotStub) ProfileCard(renderregion.Value) *drawing.ProfileCardRequest {
	return s.card
}

func (s *runtimeSnapshotStub) MusicResults(diff string) map[int]string {
	if s == nil || s.musicResults == nil {
		return nil
	}
	src := s.musicResults[diff]
	if len(src) == 0 {
		return nil
	}
	out := make(map[int]string, len(src))
	for musicID, result := range src {
		out[musicID] = result
	}
	return out
}

func (s *runtimeSnapshotStub) GetMusicResult(musicID int, diff string) string {
	if s == nil || s.musicResults == nil {
		return ""
	}
	return s.musicResults[diff][musicID]
}

func (s *runtimeSnapshotStub) ChallengeLive() *rendersnapshot.ChallengeLiveData { return nil }

func (s *runtimeSnapshotStub) RawBytes() ([]byte, error) {
	return append([]byte(nil), s.rawBytes...), nil
}

func (s *runtimeSnapshotStub) RawValue(string) ([]byte, error) { return nil, nil }

func (s *runtimeSnapshotStub) RawFilePath() string { return "" }

func (s *runtimeSnapshotStub) RawData() *rendersnapshot.RawUserData { return s.raw }

func (s *runtimeSnapshotStub) MusicMetaBytes() []byte { return nil }

func (s *runtimeSnapshotStub) MusicMetaPath() string { return "" }

type runtimeSnapshotProviderStub struct {
	snapshot         rendersnapshot.Snapshot
	err              error
	resolveCount     int
	resolveNeedFlags []bool
	selectors        []rendersnapshot.Selector
}

type runtimeProfileDataSourceStub struct {
	region renderregion.Value
	cards  map[int]*masterdata.Card
}

func (s runtimeProfileDataSourceStub) DefaultRegion() renderregion.Value { return s.region }

func (runtimeProfileDataSourceStub) GetHonorByID(int) (*masterdata.Honor, error) {
	return nil, errors.New("not found")
}

func (runtimeProfileDataSourceStub) GetHonorGroupByID(int) (*masterdata.HonorGroup, error) {
	return nil, errors.New("not found")
}

func (runtimeProfileDataSourceStub) GetBondsHonorByID(int) (*masterdata.BondsHonor, error) {
	return nil, errors.New("not found")
}

func (runtimeProfileDataSourceStub) GetBondsHonorWordByID(int) (*masterdata.BondsHonorWord, error) {
	return nil, errors.New("not found")
}

func (runtimeProfileDataSourceStub) GetGameCharacterUnitByID(int) (*masterdata.GameCharacterUnit, bool) {
	return nil, false
}

func (runtimeProfileDataSourceStub) GetPlayerFrameByID(int) (*masterdata.PlayerFrame, error) {
	return nil, errors.New("not found")
}

func (runtimeProfileDataSourceStub) GetPlayerFrameGroupByID(int) (*masterdata.PlayerFrameGroup, error) {
	return nil, errors.New("not found")
}

func (s runtimeProfileDataSourceStub) GetCardByID(id int) (*masterdata.Card, error) {
	if s.cards == nil {
		return nil, errors.New("not found")
	}
	card := s.cards[id]
	if card == nil {
		return nil, errors.New("not found")
	}
	clone := *card
	return &clone, nil
}

func (runtimeProfileDataSourceStub) GetEventIDByHonorID(int) int { return 0 }

func (p *runtimeSnapshotProviderStub) Resolve(_ context.Context, selector rendersnapshot.Selector, opts rendersnapshot.ResolveOptions) (rendersnapshot.Snapshot, error) {
	p.resolveCount++
	p.resolveNeedFlags = append(p.resolveNeedFlags, opts.NeedMySekai)
	p.selectors = append(p.selectors, selector)
	return p.snapshot, p.err
}

func TestRequestContextCachesBasicSnapshotAndUsesSnapshotProfiles(t *testing.T) {
	provider := &runtimeSnapshotProviderStub{
		snapshot: &runtimeSnapshotStub{
			detail: &drawing.DetailedProfileCardRequest{Nickname: "snapshot-detail"},
			card: &drawing.ProfileCardRequest{
				Profile: &drawing.BasicProfile{Nickname: "snapshot-card"},
			},
		},
	}

	rc := NewRuntime(&renderapp.App{
		Config: renderapp.Config{
			UserSnapshot: renderapp.UserSnapshotConfig{AllowFallback: true},
		},
		Snapshots: provider,
	}).NewRequestContext(context.Background(), &CommandRequest{
		Region:            "jp",
		RequesterPlatform: "qq",
		RequesterUserID:   "42",
	})

	first := rc.ResolveSnapshot(false)
	second := rc.ResolveSnapshot(false)
	if first == nil || second == nil {
		t.Fatalf("expected cached snapshot")
	}
	if provider.resolveCount != 1 {
		t.Fatalf("expected one basic snapshot resolve, got %d", provider.resolveCount)
	}
	if len(provider.resolveNeedFlags) != 1 || provider.resolveNeedFlags[0] {
		t.Fatalf("unexpected resolve flags: %+v", provider.resolveNeedFlags)
	}

	detail := rc.GetDetailedProfile()
	if detail == nil || detail.Nickname != "snapshot-detail" {
		t.Fatalf("unexpected detailed profile: %+v", detail)
	}
	card := rc.GetProfileCard()
	if card == nil || card.Profile == nil || card.Profile.Nickname != "snapshot-card" {
		t.Fatalf("unexpected profile card: %+v", card)
	}
	if provider.resolveCount != 1 {
		t.Fatalf("profile resolution should reuse cached basic snapshot, got %d resolves", provider.resolveCount)
	}
}

func TestRequestContextSnapshotProfileFallbackRespectsVisibleIDSetting(t *testing.T) {
	ctx := context.Background()
	service := newHandlerTestBindingService(t)
	if _, err := service.Bind(ctx, "qq", "42", "12345678901234"); err != nil {
		t.Fatalf("bind: %v", err)
	}
	if _, err := service.SetBindingVisible(ctx, "qq", "42", "jp", true); err != nil {
		t.Fatalf("show id: %v", err)
	}

	provider := &runtimeSnapshotProviderStub{
		snapshot: &runtimeSnapshotStub{
			detail: &drawing.DetailedProfileCardRequest{
				Nickname:   "snapshot-detail",
				IsHideUID:  true,
				UserCards:  []any{map[string]any{"card_id": 1001}},
				Region:     "JP",
				FramePath:  stringPtr("frame.png"),
				UpdateTime: 123,
			},
			card: &drawing.ProfileCardRequest{
				Profile: &drawing.BasicProfile{
					Nickname:  "snapshot-card",
					IsHideUID: true,
					Region:    "JP",
				},
			},
		},
	}

	rc := NewRuntime(&renderapp.App{
		Config: renderapp.Config{
			UserSnapshot: renderapp.UserSnapshotConfig{AllowFallback: true},
		},
		Bindings:  service,
		Snapshots: provider,
	}).NewRequestContext(ctx, &CommandRequest{
		Region:            "jp",
		RequesterPlatform: "qq",
		RequesterUserID:   "42",
	})

	detail := rc.GetDetailedProfile()
	if detail == nil || detail.IsHideUID {
		t.Fatalf("expected visible detailed profile, got %+v", detail)
	}
	card := rc.GetProfileCard()
	if card == nil || card.Profile == nil || card.Profile.IsHideUID {
		t.Fatalf("expected visible profile card, got %+v", card)
	}
}

func TestRequestContextCachesMySekaiSnapshotSeparately(t *testing.T) {
	provider := &runtimeSnapshotProviderStub{
		snapshot: &runtimeSnapshotStub{},
	}

	rc := NewRuntime(&renderapp.App{
		Config: renderapp.Config{
			UserSnapshot: renderapp.UserSnapshotConfig{AllowFallback: true},
		},
		Snapshots: provider,
	}).NewRequestContext(context.Background(), &CommandRequest{
		Region:            "jp",
		RequesterPlatform: "qq",
		RequesterUserID:   "42",
	})

	_ = rc.ResolveSnapshot(true)
	_ = rc.ResolveSnapshot(true)
	if provider.resolveCount != 1 {
		t.Fatalf("expected one mysekai snapshot resolve, got %d", provider.resolveCount)
	}
	if len(provider.resolveNeedFlags) != 1 || !provider.resolveNeedFlags[0] {
		t.Fatalf("unexpected resolve flags: %+v", provider.resolveNeedFlags)
	}
}

func TestRequestContextUsesConfiguredSnapshotProviderFactory(t *testing.T) {
	liveProvider := &runtimeSnapshotProviderStub{
		snapshot: &runtimeSnapshotStub{},
	}
	fallbackProvider := &runtimeSnapshotProviderStub{
		snapshot: &runtimeSnapshotStub{},
	}

	rt := NewRuntime(&renderapp.App{
		Config: renderapp.Config{
			UserSnapshot: renderapp.UserSnapshotConfig{Provider: "internal_cloud"},
		},
		Snapshots: fallbackProvider,
	})
	// The configured chain has no live provider here (no bindings or
	// Toolbox); stand one in so the request must pick it over the fallback.
	if rt.services.snapshots.providers.For(nil) != nil {
		t.Fatal("chain without bindings must have no provider")
	}
	rt.services.snapshots.providers = fixedSnapshotProviders(liveProvider)
	rc := rt.NewRequestContext(context.Background(), &CommandRequest{
		Region:            "jp",
		RequesterPlatform: "qq",
		RequesterUserID:   "42",
	})

	if snapshot := rc.ResolveSnapshot(false); snapshot == nil {
		t.Fatal("expected snapshot from configured provider")
	}
	if liveProvider.resolveCount != 1 {
		t.Fatalf("expected live provider to resolve once, got %d", liveProvider.resolveCount)
	}
	if fallbackProvider.resolveCount != 0 {
		t.Fatalf("expected fallback provider to stay unused, got %d resolves", fallbackProvider.resolveCount)
	}
}

func TestRequestContextResolveSnapshotUsesSelectedBindingFromParams(t *testing.T) {
	ctx := context.Background()
	service := newHandlerTestBindingServiceWithValidator(t, handlerMultiRegionBindingValidator{
		profiles: map[string]map[string]string{
			"cn": {"11111111111111": "CN User"},
			"jp": {"33333333333333": "JP User"},
		},
	})

	if _, err := service.Bind(ctx, "qq", "42", "11111111111111"); err != nil {
		t.Fatalf("bind cn: %v", err)
	}
	if _, err := service.Bind(ctx, "qq", "42", "33333333333333"); err != nil {
		t.Fatalf("bind jp: %v", err)
	}

	_, expectedBinding, err := service.ResolveUserBindingBySelector(ctx, "qq", "42", "", "u1")
	if err != nil {
		t.Fatalf("resolve selector binding: %v", err)
	}

	params, err := json.Marshal(userQueryParams{
		Mode:           "self",
		Platform:       "qq",
		PlatformUserID: "42",
		Selector:       "u1",
	})
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}

	provider := &runtimeSnapshotProviderStub{
		snapshot: &runtimeSnapshotStub{},
	}

	rc := NewRuntime(&renderapp.App{
		Config: renderapp.Config{
			UserSnapshot: renderapp.UserSnapshotConfig{AllowFallback: true},
		},
		Bindings:  service,
		Snapshots: provider,
	}).NewRequestContext(ctx, &CommandRequest{
		Region:            "jp",
		Params:            params,
		RequesterPlatform: "qq",
		RequesterUserID:   "42",
	})

	binding, _ := rc.GetBinding()
	if binding == nil || binding.PJSKUserID != expectedBinding.PJSKUserID {
		t.Fatalf("unexpected selected binding: %+v", binding)
	}

	if snapshot := rc.ResolveSnapshot(false); snapshot == nil {
		t.Fatal("expected selected snapshot")
	}
	if len(provider.selectors) != 1 {
		t.Fatalf("expected one snapshot resolve, got %d", len(provider.selectors))
	}
	selector := provider.selectors[0]
	if selector.PJSKUserID != expectedBinding.PJSKUserID {
		t.Fatalf("expected selected binding uid %q, got %q", expectedBinding.PJSKUserID, selector.PJSKUserID)
	}
	if selector.Region != renderregion.CN {
		t.Fatalf("expected selected binding region cn, got %+v", selector.Region)
	}
}

func TestResolveCardBoxDetailedProfileDoesNotFallbackToProfileControllerSnapshot(t *testing.T) {
	profileController := renderprofile.NewController(nil, nil, nil, &runtimeSnapshotStub{
		detail: &drawing.DetailedProfileCardRequest{
			Nickname:  "controller-snapshot",
			UserCards: []any{map[string]any{"card_id": 1001}},
		},
	})

	rc := NewRuntime(&renderapp.App{
		Profiles: profileController,
	}).NewRequestContext(context.Background(), &CommandRequest{
		Region:            "jp",
		RequesterPlatform: "qq",
		RequesterUserID:   "42",
	})

	if detail := resolveCardBoxDetailedProfile(rc); detail != nil {
		t.Fatalf("expected nil detail without snapshot provider, got %+v", detail)
	}
}

func TestResolveCardBoxDetailedProfileRespectsVisibleIDSetting(t *testing.T) {
	ctx := context.Background()
	service := newHandlerTestBindingService(t)
	if _, err := service.Bind(ctx, "qq", "42", "12345678901234"); err != nil {
		t.Fatalf("bind: %v", err)
	}
	if _, err := service.SetBindingVisible(ctx, "qq", "42", "jp", true); err != nil {
		t.Fatalf("show id: %v", err)
	}

	rc := NewRuntime(&renderapp.App{
		Config: renderapp.Config{
			UserSnapshot: renderapp.UserSnapshotConfig{AllowFallback: true},
		},
		Bindings: service,
		Snapshots: &runtimeSnapshotProviderStub{
			snapshot: &runtimeSnapshotStub{
				detail: &drawing.DetailedProfileCardRequest{
					Nickname:  "snapshot-detail",
					IsHideUID: true,
					UserCards: []any{map[string]any{"card_id": 1001}},
				},
			},
		},
	}).NewRequestContext(ctx, &CommandRequest{
		Region:            "jp",
		RequesterPlatform: "qq",
		RequesterUserID:   "42",
	})

	detail := resolveCardBoxDetailedProfile(rc)
	if detail == nil || detail.IsHideUID {
		t.Fatalf("expected card-box detail to show id, got %+v", detail)
	}
}

func TestRequireVisibleSuiteSnapshotReturnsNoBindingSentinel(t *testing.T) {
	service := newHandlerTestBindingServiceWithValidator(t, handlerTestBindingValidator{})

	rc := NewRuntime(&renderapp.App{
		Bindings: service,
	}).NewRequestContext(context.Background(), &CommandRequest{
		Region:            "jp",
		RequesterPlatform: "qq",
		RequesterUserID:   "42",
	})

	binding, snapshot, err := rc.requireVisibleSuiteSnapshot()
	if binding != nil || snapshot != nil {
		t.Fatalf("expected nil binding/snapshot, got binding=%+v snapshot=%+v", binding, snapshot)
	}
	if !errors.Is(err, accountdata.ErrNoBinding) {
		t.Fatalf("expected ErrNoBinding, got %v", err)
	}
}

func TestBuildPublicMusicProfilesUsesSelectorFromRequestParams(t *testing.T) {
	ctx := context.Background()
	service := newHandlerTestBindingServiceWithValidator(t, handlerMultiRegionBindingValidator{
		profiles: map[string]map[string]string{
			"jp": {"11111111111111": "JP User"},
			"cn": {"22222222222222": "CN User"},
		},
	})

	if _, err := service.Bind(ctx, "qq", "42", "11111111111111"); err != nil {
		t.Fatalf("bind jp: %v", err)
	}
	if _, err := service.Bind(ctx, "qq", "42", "22222222222222"); err != nil {
		t.Fatalf("bind cn: %v", err)
	}

	params, err := json.Marshal(userQueryParams{
		Mode:           "self",
		Platform:       "qq",
		PlatformUserID: "42",
		Selector:       "u2",
	})
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}

	var requestedPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestedPath = r.URL.Path
		switch r.URL.Path {
		case "/api/cn/22222222222222/profile":
			_ = json.NewEncoder(w).Encode(sekaiapi.GetAnotherProfileResponse{
				User: sekaiapi.AnotherUser{
					UserID: 22222222222222,
					Name:   "CN User",
				},
			})
		case "/api/jp/11111111111111/profile":
			_ = json.NewEncoder(w).Encode(sekaiapi.GetAnotherProfileResponse{
				User: sekaiapi.AnotherUser{
					UserID: 11111111111111,
					Name:   "JP User",
				},
			})
		default:
			http.NotFound(w, r)
		}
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

	profileController := renderprofile.NewController(runtimeProfileDataSourceStub{region: renderregion.JP}, nil, nil, nil)
	profileController.RegisterSource(runtimeProfileDataSourceStub{region: renderregion.CN})

	rc := NewRuntime(&renderapp.App{
		Bindings: service,
		Profiles: profileController,
		SekaiAPI: sekaiapi.NewSekaiAPIClient(&config.Cfg.SekaiAPI),
	}).NewRequestContext(ctx, &CommandRequest{
		Region:            "jp",
		Params:            params,
		RequesterPlatform: "qq",
		RequesterUserID:   "42",
	})

	detail, card := buildPublicMusicProfiles(rc)
	if requestedPath != "/api/cn/22222222222222/profile" {
		t.Fatalf("expected selected profile request path, got %q", requestedPath)
	}
	if detail == nil || detail.Nickname != "CN User" {
		t.Fatalf("unexpected detailed profile: %+v", detail)
	}
	if card == nil || card.Profile == nil || card.Profile.Nickname != "CN User" {
		t.Fatalf("unexpected profile card: %+v", card)
	}
}

func TestRequestContextPrefersAPIPublicProfilesOverSnapshotProfiles(t *testing.T) {
	for _, tc := range []struct {
		name         string
		defaultImage string
		wantSuffix   string
	}{
		{
			name:         "after training leader keeps flowered art",
			defaultImage: "special_training",
			wantSuffix:   "card_test_after_training.png",
		},
		{
			name:         "normal leader keeps untrained art",
			defaultImage: "normal",
			wantSuffix:   "card_test_normal.png",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testRequestContextPrefersAPIPublicProfile(t, tc.defaultImage, tc.wantSuffix)
		})
	}
}

func testRequestContextPrefersAPIPublicProfile(t *testing.T, defaultImage string, wantSuffix string) {
	t.Helper()

	ctx := context.Background()
	service := newHandlerTestBindingService(t)
	if _, err := service.Bind(ctx, "qq", "42", "12345678901234"); err != nil {
		t.Fatalf("bind: %v", err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/jp/12345678901234/profile" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(sekaiapi.GetAnotherProfileResponse{
			User: sekaiapi.AnotherUser{
				UserID: 12345678901234,
				Name:   "API User",
			},
			UserDeck: sekaiapi.UserDeck{
				DeckID: 1,
				Leader: 1001,
			},
			UserCards: []sekaiapi.AnotherUserCard{
				{
					CardID:       1001,
					DefaultImage: defaultImage,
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

	profileController := renderprofile.NewController(runtimeProfileDataSourceStub{
		region: renderregion.JP,
		cards: map[int]*masterdata.Card{
			1001: {
				ID:              1001,
				AssetBundleName: "card_test",
			},
		},
	}, nil, nil, nil)

	rc := NewRuntime(&renderapp.App{
		Config: renderapp.Config{
			UserSnapshot: renderapp.UserSnapshotConfig{AllowFallback: true},
		},
		Bindings: service,
		Profiles: profileController,
		SekaiAPI: sekaiapi.NewSekaiAPIClient(&config.Cfg.SekaiAPI),
		Snapshots: &runtimeSnapshotProviderStub{
			snapshot: &runtimeSnapshotStub{
				detail: &drawing.DetailedProfileCardRequest{
					Nickname:        "snapshot-detail",
					LeaderImagePath: "asset/user/snapshot.png",
				},
				card: &drawing.ProfileCardRequest{
					Profile: &drawing.BasicProfile{
						Nickname:        "snapshot-card",
						LeaderImagePath: "asset/user/snapshot.png",
					},
				},
			},
		},
	}).NewRequestContext(ctx, &CommandRequest{
		Region:            "jp",
		RequesterPlatform: "qq",
		RequesterUserID:   "42",
	})

	detail := rc.GetDetailedProfile()
	if detail == nil {
		t.Fatal("expected detailed profile")
	}
	if detail.Nickname != "API User" {
		t.Fatalf("expected API detailed profile, got %+v", detail)
	}
	if detail.LeaderImagePath == "asset/user/snapshot.png" {
		t.Fatalf("expected API leader image path, got snapshot fallback: %+v", detail)
	}
	if !strings.Contains(detail.LeaderImagePath, wantSuffix) {
		t.Fatalf("expected detailed profile leader art suffix %q, got %q", wantSuffix, detail.LeaderImagePath)
	}

	card := rc.GetProfileCard()
	if card == nil || card.Profile == nil {
		t.Fatalf("expected profile card, got %+v", card)
	}
	if card.Profile.Nickname != "API User" {
		t.Fatalf("expected API profile card, got %+v", card)
	}
	if card.Profile.LeaderImagePath == "asset/user/snapshot.png" {
		t.Fatalf("expected API profile card leader image path, got snapshot fallback: %+v", card)
	}
	if !strings.Contains(card.Profile.LeaderImagePath, wantSuffix) {
		t.Fatalf("expected profile card leader art suffix %q, got %q", wantSuffix, card.Profile.LeaderImagePath)
	}
}

func (runtimeProfileDataSourceStub) GetPlayerFramePartsByGroupID(int) (map[int]int, error) {
	return nil, nil
}
