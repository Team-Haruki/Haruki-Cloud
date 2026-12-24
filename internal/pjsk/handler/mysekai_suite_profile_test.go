package handler

import (
	"cmp"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"haruki-cloud/config"
	"haruki-cloud/internal/i18n"
	json "haruki-cloud/internal/jsonutil"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	rendermysekai "haruki-cloud/internal/pjsk/render/mysekai"
	renderprofile "haruki-cloud/internal/pjsk/render/profile"
	rendersnapshot "haruki-cloud/internal/pjsk/render/snapshot"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/internal/testutil"
	"haruki-cloud/utils/usererror"
)

// TestMySekaiProfileFallsBackToSuite covers what a MySekai image shows when
// the public profile is slow or fails after the MySekai payload was loaded.
func TestMySekaiProfileFallsBackToSuite(t *testing.T) {
	const uid = "20000000000201"
	payloadOnly := mySekaiRenderContextOptions{NeedProfile: true, PreferMySekaiPayload: true, MySekaiPayloadOnly: true}
	status := func(code int, message string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(code)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": message})
		}
	}
	live := func(delay time.Duration) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-time.After(delay):
			case <-r.Context().Done():
				return
			}
			_ = json.NewEncoder(w).Encode(sekaiapi.GetAnotherProfileResponse{User: sekaiapi.AnotherUser{UserID: 20000000000201, Name: "Live User"}})
		}
	}

	for _, tc := range []struct {
		name          string
		upstream      http.HandlerFunc
		opts          mySekaiRenderContextOptions
		noSuite       bool
		hideSuite     bool
		wantNickname  string
		wantNotice    string
		wantErrorCode usererror.Code
		wantErrorID   string
		wantSnapshots int32
		wantFast      bool
		// softDeadline is long unless the case is about a slow profile, so a
		// busy machine cannot turn a prompt answer into a slow one.
		softDeadline time.Duration
	}{
		{name: "slow profile", upstream: live(time.Minute), opts: payloadOnly, wantNickname: "Suite User", wantNotice: i18n.T("profile.image.suite_after_timeout"), wantSnapshots: 1, wantFast: true, softDeadline: 100 * time.Millisecond},
		{name: "slow profile next to a loaded snapshot", upstream: live(time.Minute), opts: mySekaiRenderContextOptions{NeedProfile: true}, wantNickname: "Suite User", wantNotice: i18n.T("profile.image.suite_after_timeout"), wantSnapshots: 1, wantFast: true, softDeadline: 100 * time.Millisecond},
		{name: "unreachable", upstream: status(http.StatusBadGateway, "upstream unavailable"), opts: payloadOnly, wantNickname: "Suite User", wantNotice: i18n.T("profile.image.suite_after_unavailable"), wantSnapshots: 1},
		{name: "live profile", upstream: live(0), opts: payloadOnly, wantNickname: "Live User"},
		{name: "slow profile without suite data", upstream: live(300 * time.Millisecond), opts: payloadOnly, noSuite: true, wantNickname: "Live User", wantSnapshots: 1, softDeadline: 100 * time.Millisecond},
		{name: "slow profile with hidden suite data", upstream: live(300 * time.Millisecond), opts: payloadOnly, hideSuite: true, wantNickname: "Live User", softDeadline: 100 * time.Millisecond},
		{name: "unreachable without suite data", upstream: status(http.StatusBadGateway, "upstream unavailable"), opts: payloadOnly, noSuite: true, wantErrorCode: usererror.CodeUnavailable, wantErrorID: "common.unavailable", wantSnapshots: 1},
		{name: "no such player", upstream: http.NotFound, opts: payloadOnly, wantErrorCode: usererror.CodeNotFound, wantErrorID: "upstream.game_data.player_not_found"},
		{name: "maintenance", upstream: status(http.StatusServiceUnavailable, "Server under maintenance"), opts: payloadOnly, wantErrorCode: usererror.CodeUnavailable, wantErrorID: "upstream.maintenance"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(tc.upstream)
			t.Cleanup(server.Close)
			app := newWarmTestApp(t, &warmProfileServer{sekai: &config.SekaiAPIConfig{
				BaseURL: server.URL, Retry: config.UpstreamRetryConfig{MaxRetries: -1},
			}}, uid, !tc.hideSuite)
			app.SekaiProfiles = sekaiapi.NewProfileCache(sekaiapi.ProfileCacheConfig{TTL: time.Minute, SoftDeadline: cmp.Or(tc.softDeadline, 5*time.Second)})
			app.MySekai = rendermysekai.NewController(nil, nil, renderregion.JP, nil, rendermysekai.MasterdataOptions{AllowFallback: true})
			app.Profiles = renderprofile.NewController(runtimeProfileDataSourceStub{region: renderregion.JP}, nil, nil, nil)
			app.MySekaiPayloads = warmMySekaiPayloadProvider{}
			provider := &warmSnapshotProviderStub{snapshot: &runtimeSnapshotStub{card: &drawing.ProfileCardRequest{
				Profile: &drawing.BasicProfile{ID: "1", Nickname: "Suite User"},
			}}}
			if tc.noSuite {
				provider = &warmSnapshotProviderStub{err: sekaiapi.ErrGameDataNotFound}
			}
			resolver := appMysekaiResolver(app)
			resolver.rt.services.snapshots.providers = fixedSnapshotProviders(provider)

			// The second lookup finds a failed profile in the cache.
			for range 2 {
				provider.calls.Store(0)
				startedAt := time.Now()
				ctx, trace := commandtrace.WithNewTrace(context.Background())
				result, err := resolver.resolveRenderContextWithOptions(ctx, userQueryParams{Mode: "self", Platform: "qq", PlatformUserID: "warm-" + uid}, "jp", false, tc.opts)
				if elapsed := time.Since(startedAt); tc.wantFast && elapsed > 2*time.Second {
					t.Fatalf("waited %v for a profile that never arrives", elapsed)
				}
				wantUsed := int64(0)
				if tc.wantNotice != "" {
					wantUsed = 1
				}
				if got := suiteProfileUses(trace); got != wantUsed {
					t.Fatalf("recorded suite profile uses = %d, want %d", got, wantUsed)
				}
				if tc.wantErrorID != "" {
					testutil.RequireUserError(t, err, tc.wantErrorCode, tc.wantErrorID)
					continue
				}
				if err != nil {
					t.Fatalf("resolveRenderContextWithOptions() error = %v", err)
				}
				card := result.Profile
				if card == nil || card.Profile == nil || card.Profile.Nickname != tc.wantNickname || card.Profile.ID != uid {
					t.Fatalf("profile card = %+v, want %s with the bound account's ID", card, tc.wantNickname)
				}
				notice := ""
				if card.ErrorMessage != nil {
					notice = *card.ErrorMessage
				}
				if notice != tc.wantNotice {
					t.Fatalf("notice = %q, want %q", notice, tc.wantNotice)
				}
				if tc.wantNickname == "Live User" {
					break // the live profile is cached now
				}
				if got := provider.calls.Load(); got != tc.wantSnapshots {
					t.Fatalf("snapshot fetches = %d, want %d", got, tc.wantSnapshots)
				}
			}
			if tc.hideSuite && provider.calls.Load() != 0 {
				t.Fatal("hidden suite data was fetched")
			}
		})
	}
}

func suiteProfileUses(trace *commandtrace.Trace) int64 {
	for _, operation := range trace.Snapshot().Operations {
		if operation.Name == "mysekai.profile_from_suite" {
			return int64(operation.Count)
		}
	}
	return 0
}

// hangingSnapshotProvider answers only when its caller gives up.
type hangingSnapshotProvider struct{ started chan struct{} }

func (p hangingSnapshotProvider) Resolve(ctx context.Context, _ rendersnapshot.Selector, _ rendersnapshot.ResolveOptions) (rendersnapshot.Snapshot, error) {
	close(p.started)
	<-ctx.Done()
	return nil, ctx.Err()
}

// A public profile that arrives while the suite lookup hangs is used at once,
// and the lookup is cancelled instead of holding up the image.
func TestMySekaiProfileDoesNotWaitForSlowSuite(t *testing.T) {
	const uid = "20000000000202"
	provider := hangingSnapshotProvider{started: make(chan struct{})}
	server, _ := newSlowProfileServer(t, provider.started)
	app := newWarmTestApp(t, &warmProfileServer{sekai: &config.SekaiAPIConfig{BaseURL: server.URL}}, uid, true)
	app.SekaiProfiles = sekaiapi.NewProfileCache(sekaiapi.ProfileCacheConfig{TTL: time.Minute, SoftDeadline: 20 * time.Millisecond})
	app.MySekai = rendermysekai.NewController(nil, nil, renderregion.JP, nil, rendermysekai.MasterdataOptions{AllowFallback: true})
	app.Profiles = renderprofile.NewController(runtimeProfileDataSourceStub{region: renderregion.JP}, nil, nil, nil)
	app.MySekaiPayloads = warmMySekaiPayloadProvider{}
	resolver := appMysekaiResolver(app)
	resolver.rt.services.snapshots.providers = fixedSnapshotProviders(provider)

	ctx, trace := commandtrace.WithNewTrace(context.Background())
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	result, err := resolver.resolveRenderContextWithOptions(ctx, userQueryParams{Mode: "self", Platform: "qq", PlatformUserID: "warm-" + uid}, "jp", false,
		mySekaiRenderContextOptions{NeedProfile: true, PreferMySekaiPayload: true, MySekaiPayloadOnly: true})
	if err != nil || ctx.Err() != nil {
		t.Fatalf("resolveRenderContextWithOptions() error = %v, ctx = %v", err, ctx.Err())
	}
	if card := result.Profile; card == nil || card.Profile == nil || card.Profile.Nickname != "Slow User" || card.ErrorMessage != nil {
		t.Fatalf("profile card = %+v, want the public profile without a notice", card)
	}
	if got := suiteProfileUses(trace); got != 0 {
		t.Fatalf("recorded suite profile uses = %d, want none", got)
	}
}
