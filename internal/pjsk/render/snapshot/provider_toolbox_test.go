package snapshot

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	sekaienttest "haruki-cloud/database/sekai/enttest"
	json "haruki-cloud/internal/jsonutil"
	"haruki-cloud/internal/pjsk/accountdata"
	renderregion "haruki-cloud/internal/pjsk/region"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/internal/testutil"

	_ "github.com/mattn/go-sqlite3"
)

type fakeMusicMetaSource struct {
	payloads map[string][]byte
	calls    int
}

func (f *fakeMusicMetaSource) Get(region string) []byte {
	if f == nil {
		return nil
	}
	f.calls++
	return append([]byte(nil), f.payloads[region]...)
}

type fakeBindingLookup struct {
	resolveCalls []string
	bindings     map[string]*accountdata.ResolvedBinding
	listItems    []accountdata.BindingListItem
	resolveErr   error
	listErr      error
}

func (f *fakeBindingLookup) ResolveUserBinding(_ context.Context, _, _, server string) (int, *accountdata.ResolvedBinding, error) {
	f.resolveCalls = append(f.resolveCalls, server)
	if f.resolveErr != nil {
		return 0, nil, f.resolveErr
	}
	item, ok := f.bindings[server]
	if !ok {
		return 0, nil, errors.New("binding not found")
	}
	return 1, item, nil
}

func (f *fakeBindingLookup) List(_ context.Context, _, _ string) ([]accountdata.BindingListItem, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return append([]accountdata.BindingListItem(nil), f.listItems...), nil
}

// fakePrivateDataClient emulates the conditional read contract: a positive
// knownUploadTime matching the configured upstream uploadTime is answered
// notModified without a payload; anything else serves the full JSON.
type fakePrivateDataClient struct {
	suiteCalls         []string
	mysekaiCalls       []string
	suiteCtx           context.Context
	mysekaiCtx         context.Context
	suiteJSON          []byte
	mysekaiJSON        []byte
	uploadTime         string
	suiteKnownTimes    []int64
	mysekaiKnownTimes  []int64
	suiteNotModified   int
	mysekaiNotModified int
	uploadTimeErr      error
	suiteErr           error
	mysekaiErr         error
	// suiteProfile is what SuiteProfile reports; suiteProfiles records the
	// profile in effect for each whole-Suite read.
	suiteProfile  string
	suiteProfiles []string
	// packBodies makes the Body reads hand over zstd-encoded bodies too.
	packBodies bool
}

func (f *fakePrivateDataClient) SuiteProfile() string { return f.suiteProfile }

func (f *fakePrivateDataClient) parseUploadTime() (int64, error) {
	if f.uploadTimeErr != nil {
		return 0, f.uploadTimeErr
	}
	trimmed := strings.TrimSpace(f.uploadTime)
	if trimmed == "" {
		return 0, nil
	}
	return strconv.ParseInt(trimmed, 10, 64)
}

// checkNotModified reports whether a positive knownUploadTime still matches
// the upstream upload_time, propagating validation errors first.
func (f *fakePrivateDataClient) checkNotModified(knownUploadTime int64) (bool, error) {
	if knownUploadTime <= 0 {
		return false, nil
	}
	current, err := f.parseUploadTime()
	if err != nil {
		return false, err
	}
	return current == knownUploadTime, nil
}

func (f *fakePrivateDataClient) GetSuiteDataConditionalContext(ctx context.Context, server string, uid int64, platform, platformUserID string, knownUploadTime int64) ([]byte, bool, error) {
	f.suiteProfiles = append(f.suiteProfiles, f.suiteProfile)
	return f.readSuite(ctx, server, uid, platform, platformUserID, knownUploadTime)
}

func (f *fakePrivateDataClient) readSuite(ctx context.Context, server string, _ int64, platform, platformUserID string, knownUploadTime int64) ([]byte, bool, error) {
	f.suiteCtx = ctx
	f.suiteKnownTimes = append(f.suiteKnownTimes, knownUploadTime)
	if f.suiteErr != nil {
		return nil, false, f.suiteErr
	}
	notModified, err := f.checkNotModified(knownUploadTime)
	if err != nil {
		return nil, false, err
	}
	if notModified {
		f.suiteNotModified++
		return nil, true, nil
	}
	f.suiteCalls = append(f.suiteCalls, server+":"+platform+":"+platformUserID)
	return append([]byte(nil), f.suiteJSON...), false, nil
}

func (f *fakePrivateDataClient) GetSuiteDataFieldsConditionalContext(ctx context.Context, server string, uid int64, platform, requester string, known int64, fields []string) ([]byte, bool, error) {
	data, unchanged, err := f.readSuite(ctx, server, uid, platform, requester, known)
	if err != nil || unchanged {
		return data, unchanged, err
	}
	var document map[string]json.RawMessage
	if err := json.Unmarshal(data, &document); err != nil {
		return nil, false, err
	}
	projected := make(map[string]json.RawMessage, len(fields))
	for _, field := range fields {
		projected[field] = document[field]
	}
	data, err = json.Marshal(projected)
	return data, false, err
}

func (f *fakePrivateDataClient) GetMySekaiDataConditionalContext(ctx context.Context, server string, _ int64, platform, platformUserID string, knownUploadTime int64) ([]byte, bool, error) {
	f.mysekaiCtx = ctx
	f.mysekaiKnownTimes = append(f.mysekaiKnownTimes, knownUploadTime)
	if f.mysekaiErr != nil {
		return nil, false, f.mysekaiErr
	}
	notModified, err := f.checkNotModified(knownUploadTime)
	if err != nil {
		return nil, false, err
	}
	if notModified {
		f.mysekaiNotModified++
		return nil, true, nil
	}
	f.mysekaiCalls = append(f.mysekaiCalls, server+":"+platform+":"+platformUserID)
	return append([]byte(nil), f.mysekaiJSON...), false, nil
}

// Body variants serve the provider; with packBodies set they also hand over
// each body zstd-encoded, as the Toolbox client does for zstd responses.
func (f *fakePrivateDataClient) GetSuiteDataBodyConditionalContext(ctx context.Context, server string, uid int64, platform, platformUserID string, knownUploadTime int64) (sekaiapi.PrivateDataBody, bool, error) {
	return f.body(f.GetSuiteDataConditionalContext(ctx, server, uid, platform, platformUserID, knownUploadTime))
}

func (f *fakePrivateDataClient) GetSuiteDataFieldsBodyConditionalContext(ctx context.Context, server string, uid int64, platform, requester string, known int64, fields []string) (sekaiapi.PrivateDataBody, bool, error) {
	return f.body(f.GetSuiteDataFieldsConditionalContext(ctx, server, uid, platform, requester, known, fields))
}

func (f *fakePrivateDataClient) GetMySekaiDataBodyConditionalContext(ctx context.Context, server string, uid int64, platform, platformUserID string, knownUploadTime int64) (sekaiapi.PrivateDataBody, bool, error) {
	return f.body(f.GetMySekaiDataConditionalContext(ctx, server, uid, platform, platformUserID, knownUploadTime))
}

func (f *fakePrivateDataClient) body(data []byte, notModified bool, err error) (sekaiapi.PrivateDataBody, bool, error) {
	body := sekaiapi.PrivateDataBody{Data: data}
	if f.packBodies && len(data) > 0 {
		body.Packed = zstdEncode(data)
	}
	return body, notModified, err
}

type snapshotFactoryFunc func(context.Context, BuildInput) (Snapshot, error)

func (f snapshotFactoryFunc) Build(ctx context.Context, input BuildInput) (Snapshot, error) {
	return f(ctx, input)
}

func newValidToolboxProvider(client *fakePrivateDataClient) *ToolboxSnapshotProvider {
	return NewToolboxSnapshotProvider(
		&fakeBindingLookup{bindings: map[string]*accountdata.ResolvedBinding{
			"jp": {
				PJSKUserID:     "123456789",
				Server:         "jp",
				SuiteVisible:   true,
				MySekaiVisible: true,
			},
		}},
		client,
		nil,
		nil,
	)
}

func validToolboxSelector() Selector {
	return Selector{IMPlatform: "qq", IMUserID: "10001", Region: renderregion.JP}
}

func TestToolboxSnapshotProviderRejectsUnavailableAndIncompleteRequests(t *testing.T) {
	var nilProvider *ToolboxSnapshotProvider
	if nilProvider.WithMusicMetaSource(nil) != nil || nilProvider.WithPrivateDataCache(nil) != nil || nilProvider.WithBuiltSnapshotCache(nil) != nil {
		t.Fatal("nil provider fluent methods returned a provider")
	}
	if _, err := nilProvider.Resolve(context.Background(), Selector{}, ResolveOptions{}); !errors.Is(err, ErrProviderUnavailable) {
		t.Fatalf("nil provider error = %v", err)
	}

	provider := newValidToolboxProvider(&fakePrivateDataClient{suiteJSON: []byte(minimalSuiteJSON)})
	if _, err := provider.Resolve(context.Background(), Selector{}, ResolveOptions{}); err == nil || !strings.Contains(testutil.ErrorDetail(err), "selector is incomplete") {
		t.Fatalf("incomplete selector error = %v", err)
	}
}

func TestToolboxSnapshotProviderPropagatesBindingAndUserIDErrors(t *testing.T) {
	wantBindingErr := errors.New("binding lookup failed")
	provider := NewToolboxSnapshotProvider(&fakeBindingLookup{resolveErr: wantBindingErr}, &fakePrivateDataClient{}, nil, nil)
	if _, err := provider.Resolve(context.Background(), validToolboxSelector(), ResolveOptions{}); !errors.Is(err, wantBindingErr) {
		t.Fatalf("binding error = %v", err)
	}

	provider = NewToolboxSnapshotProvider(
		&fakeBindingLookup{bindings: map[string]*accountdata.ResolvedBinding{
			"jp": {PJSKUserID: "not-a-number", Server: "jp", SuiteVisible: true},
		}},
		&fakePrivateDataClient{},
		nil,
		nil,
	)
	if _, err := provider.Resolve(context.Background(), validToolboxSelector(), ResolveOptions{}); err == nil || !strings.Contains(testutil.ErrorDetail(err), "invalid bound pjsk user id") {
		t.Fatalf("invalid user ID error = %v", err)
	}
}

func TestToolboxSnapshotProviderPropagatesPrivateDataErrors(t *testing.T) {
	wantSuiteErr := errors.New("suite unavailable")
	provider := newValidToolboxProvider(&fakePrivateDataClient{suiteErr: wantSuiteErr})
	if _, err := provider.Resolve(context.Background(), validToolboxSelector(), ResolveOptions{}); !errors.Is(err, wantSuiteErr) {
		t.Fatalf("suite error = %v", err)
	}

	provider = newValidToolboxProvider(&fakePrivateDataClient{})
	if _, err := provider.Resolve(context.Background(), validToolboxSelector(), ResolveOptions{}); err == nil || !strings.Contains(testutil.ErrorDetail(err), "suite snapshot is empty") {
		t.Fatalf("empty suite error = %v", err)
	}

	wantMySekaiErr := errors.New("mysekai unavailable")
	provider = newValidToolboxProvider(&fakePrivateDataClient{suiteJSON: []byte(minimalSuiteJSON), mysekaiErr: wantMySekaiErr})
	if _, err := provider.Resolve(context.Background(), validToolboxSelector(), ResolveOptions{NeedMySekai: true}); !errors.Is(err, wantMySekaiErr) {
		t.Fatalf("mysekai error = %v", err)
	}
}

func TestToolboxSnapshotProviderPropagatesBuildError(t *testing.T) {
	wantErr := errors.New("build failed")
	provider := newValidToolboxProvider(&fakePrivateDataClient{suiteJSON: []byte(minimalSuiteJSON)})
	provider.factory = snapshotFactoryFunc(func(context.Context, BuildInput) (Snapshot, error) {
		return nil, wantErr
	})
	if _, err := provider.Resolve(context.Background(), validToolboxSelector(), ResolveOptions{}); !errors.Is(err, wantErr) {
		t.Fatalf("build error = %v", err)
	}
}

func TestToolboxSnapshotProviderFallsBackToRegionBinding(t *testing.T) {
	provider := NewToolboxSnapshotProvider(
		&fakeBindingLookup{
			bindings: map[string]*accountdata.ResolvedBinding{
				"jp": {
					PJSKUserID:     "123456789",
					Server:         "jp",
					SuiteVisible:   true,
					MySekaiVisible: true,
				},
			},
		},
		&fakePrivateDataClient{
			suiteJSON:   []byte(minimalSuiteJSON),
			mysekaiJSON: []byte(`{"updatedResources":{}}`),
			uploadTime:  "1710000000",
		},
		nil,
		nil,
	)

	snapshot, err := provider.Resolve(context.Background(), Selector{
		IMPlatform: "qq",
		IMUserID:   "10001",
		Region:     renderregion.JP,
	}, ResolveOptions{
		PreferGlobalDefault: true,
		NeedMySekai:         true,
	})
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if err := snapshot.Require(); err != nil {
		t.Fatalf("snapshot.Require() error = %v", err)
	}
	raw := snapshot.RawData()
	if raw == nil || raw.UserGamedata.UserID != 123456789 {
		t.Fatalf("unexpected raw snapshot: %+v", raw)
	}
}

func TestToolboxSnapshotProviderReusesRequestCachedSuiteData(t *testing.T) {
	client := &fakePrivateDataClient{
		suiteJSON:   []byte(minimalSuiteJSON),
		mysekaiJSON: []byte(`{"updatedResources":{}}`),
	}
	provider := NewToolboxSnapshotProvider(
		&fakeBindingLookup{
			bindings: map[string]*accountdata.ResolvedBinding{
				"jp": {
					PJSKUserID:     "123456789",
					Server:         "jp",
					SuiteVisible:   true,
					MySekaiVisible: true,
				},
			},
		},
		client,
		nil,
		nil,
	)

	ctx := WithRequestCache(context.Background())
	selector := Selector{
		IMPlatform: "qq",
		IMUserID:   "10001",
		Region:     renderregion.JP,
	}
	if _, err := provider.Resolve(ctx, selector, ResolveOptions{NeedMySekai: false}); err != nil {
		t.Fatalf("Resolve(suite) error = %v", err)
	}
	if _, err := provider.Resolve(ctx, selector, ResolveOptions{NeedMySekai: true}); err != nil {
		t.Fatalf("Resolve(mysekai) error = %v", err)
	}

	if got := len(client.suiteCalls); got != 1 {
		t.Fatalf("expected one suite fetch with request cache, got %d", got)
	}
	if got := len(client.mysekaiCalls); got != 1 {
		t.Fatalf("expected one mysekai fetch, got %d", got)
	}
}

func TestToolboxSnapshotProviderPassesRequestContextToPrivateDataClient(t *testing.T) {
	client := &fakePrivateDataClient{
		suiteJSON:   []byte(minimalSuiteJSON),
		mysekaiJSON: []byte(`{"updatedResources":{}}`),
	}
	provider := NewToolboxSnapshotProvider(
		&fakeBindingLookup{
			bindings: map[string]*accountdata.ResolvedBinding{
				"jp": {
					PJSKUserID:     "123456789",
					Server:         "jp",
					SuiteVisible:   true,
					MySekaiVisible: true,
				},
			},
		},
		client,
		nil,
		nil,
	)

	type contextKey struct{}
	ctx := context.WithValue(context.Background(), contextKey{}, "request")
	if _, err := provider.Resolve(ctx, Selector{
		IMPlatform: "qq",
		IMUserID:   "10001",
		Region:     renderregion.JP,
	}, ResolveOptions{NeedMySekai: true}); err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if client.suiteCtx != ctx {
		t.Fatal("suite request did not receive the caller context")
	}
	if client.mysekaiCtx != ctx {
		t.Fatal("mysekai request did not receive the caller context")
	}
}

func TestToolboxSnapshotProviderSupportsExplicitBoundAccount(t *testing.T) {
	client := &fakePrivateDataClient{
		suiteJSON: []byte(minimalSuiteJSON),
	}
	provider := NewToolboxSnapshotProvider(
		&fakeBindingLookup{
			listItems: []accountdata.BindingListItem{
				{
					BindingID:      1,
					Server:         "jp",
					UserID:         "123456789",
					SuiteVisible:   true,
					MySekaiVisible: true,
				},
			},
		},
		client,
		nil,
		nil,
	)

	snapshot, err := provider.Resolve(context.Background(), Selector{
		IMPlatform: "qq",
		IMUserID:   "10001",
		Region:     renderregion.JP,
		PJSKUserID: "123456789",
	}, ResolveOptions{})
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if err := snapshot.Require(); err != nil {
		t.Fatalf("snapshot.Require() error = %v", err)
	}
	if len(client.suiteCalls) != 1 {
		t.Fatalf("expected exactly one suite call, got %d", len(client.suiteCalls))
	}
}

func TestToolboxSnapshotProviderInjectsMusicMetaPayload(t *testing.T) {
	provider := NewToolboxSnapshotProvider(
		&fakeBindingLookup{
			bindings: map[string]*accountdata.ResolvedBinding{
				"jp": {
					PJSKUserID:     "123456789",
					Server:         "jp",
					SuiteVisible:   true,
					MySekaiVisible: true,
				},
			},
		},
		&fakePrivateDataClient{
			suiteJSON: []byte(minimalSuiteJSON),
		},
		nil,
		nil,
	).WithMusicMetaSource(&fakeMusicMetaSource{
		payloads: map[string][]byte{
			"jp": []byte(`[{"music_id":10000,"difficulty":"master"}]`),
		},
	})

	snapshot, err := provider.Resolve(context.Background(), Selector{
		IMPlatform: "qq",
		IMUserID:   "10001",
		Region:     renderregion.JP,
	}, ResolveOptions{NeedMusicMeta: true})
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if len(snapshot.MusicMetaBytes()) == 0 {
		t.Fatalf("expected music meta bytes on toolbox snapshot")
	}
}

func TestToolboxSnapshotProviderSkipsMusicMetaUnlessRequested(t *testing.T) {
	metas := &fakeMusicMetaSource{payloads: map[string][]byte{"jp": []byte(`[]`)}}
	provider := NewToolboxSnapshotProvider(
		&fakeBindingLookup{bindings: map[string]*accountdata.ResolvedBinding{
			"jp": {
				PJSKUserID:   "123456789",
				Server:       "jp",
				SuiteVisible: true,
			},
		}},
		&fakePrivateDataClient{suiteJSON: []byte(minimalSuiteJSON)},
		nil,
		nil,
	).WithMusicMetaSource(metas)

	_, err := provider.Resolve(context.Background(), Selector{
		IMPlatform: "qq",
		IMUserID:   "10001",
		Region:     renderregion.JP,
	}, ResolveOptions{})
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if metas.calls != 0 {
		t.Fatalf("metadata Get calls = %d, want 0", metas.calls)
	}
}

func TestToolboxSnapshotProviderBuildsSnapshotUsingBindingServerRegion(t *testing.T) {
	sekaiClient := sekaienttest.Open(t, "sqlite3", fmt.Sprintf("file:toolbox_snapshot_region_%d?mode=memory&cache=shared&_fk=1", time.Now().UnixNano()))
	t.Cleanup(func() { _ = sekaiClient.Close() })

	if _, err := sekaiClient.Card.Create().
		SetServerRegion("en").
		SetGameID(1001).
		SetCharacterID(1).
		SetAssetbundleName("res001_no001").
		Save(context.Background()); err != nil {
		t.Fatalf("create card: %v", err)
	}

	provider := NewToolboxSnapshotProvider(
		&fakeBindingLookup{
			bindings: map[string]*accountdata.ResolvedBinding{
				"jp": {
					PJSKUserID:     "123456789",
					Server:         "en",
					SuiteVisible:   true,
					MySekaiVisible: true,
				},
			},
		},
		&fakePrivateDataClient{
			suiteJSON: []byte(minimalSuiteJSON),
		},
		sekaiClient,
		nil,
	)

	snapshot, err := provider.Resolve(context.Background(), Selector{
		IMPlatform: "qq",
		IMUserID:   "10001",
		Region:     renderregion.JP,
	}, ResolveOptions{})
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}

	profile := snapshot.DetailedProfile(renderregion.JP)
	if profile == nil {
		t.Fatal("expected detailed profile")
	}
	if profile.LeaderImagePath == "" {
		t.Fatal("expected leader image path")
	}
	if profile.LeaderImagePath == "static_images/unknown.jpg" {
		t.Fatalf("expected real leader image path, got placeholder %q", profile.LeaderImagePath)
	}
	if wantPrefix := "asset/en-assets/startapp/thumbnail/chara/res001_no001_after_training.png"; profile.LeaderImagePath != wantPrefix {
		t.Fatalf("unexpected leader image path: %q", profile.LeaderImagePath)
	}
}

const minimalSuiteJSON = `{
  "now": 1710000000,
  "upload_time": 1710000000,
  "userGamedata": {"userId": 123456789, "name": "SnapshotUser", "deck": 1, "rank": 100, "coin": 0},
  "userProfile": {"profileImageType": "default", "profileImageId": 0, "word": "", "twitterId": ""},
  "userDecks": [{"deckId": 1, "leader": 1001, "subLeader": 0, "member1": 1001, "member2": 0, "member3": 0, "member4": 0, "member5": 0}],
  "userCards": [{"cardId": 1001, "level": 60, "masterRank": 0, "specialTrainingStatus": "done", "defaultImage": "special_training", "episodes": []}],
  "userMusicResults": [],
  "userChallengeLiveSoloResults": [],
  "userChallengeLiveSoloStages": [],
  "userChallengeLiveSoloHighScoreRewards": []
}`
