package provider

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"entgo.io/ent"

	"haruki-cloud/database/sekai/charactermissionv2"
	"haruki-cloud/database/sekai/resourceboxe"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/testutil"
)

// holdQueries returns an interceptor that counts the queries it sees and
// blocks each one until release is closed; started is closed on the first.
func holdQueries(queries *atomic.Int32, started chan<- struct{}, release <-chan struct{}) ent.Interceptor {
	var once sync.Once
	return ent.InterceptFunc(func(next ent.Querier) ent.Querier {
		return ent.QuerierFunc(func(ctx context.Context, query ent.Query) (ent.Value, error) {
			queries.Add(1)
			once.Do(func() { close(started) })
			<-release
			return next.Query(ctx, query)
		})
	})
}

func TestDBHonorEventIndexLoadSurvivesCancelledLeader(t *testing.T) {
	ctx := context.Background()
	provider := openProviderBehaviorDB(t, "event_honor_flight")
	client := provider.client
	_, err := client.Event.Create().
		SetGameID(40).
		SetEventRankingRewardRanges(json.RawMessage(`[{"eventRankingRewardDetails":[{"resourceType":"honor","resourceId":7}]}]`)).
		SetServerRegion(renderregion.JP.String()).
		Save(ctx)
	testutil.Require(t, err == nil, "create event: %v", err)

	var queries atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	client.Event.Intercept(holdQueries(&queries, started, release))

	leaderCtx, cancelLeader := context.WithCancel(ctx)
	leaderDone := make(chan int, 1)
	go func() { leaderDone <- provider.honors.GetEventIDByHonorID(leaderCtx, 7) }()
	<-started

	const waiters = 4
	results := make([]int, waiters)
	var wg sync.WaitGroup
	for i := range waiters {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = provider.honors.GetEventIDByHonorID(ctx, 7)
		}()
	}

	// The leader's request goes away while the load is still running. It
	// returns at once; the load keeps going for the waiters.
	cancelLeader()
	select {
	case got := <-leaderDone:
		testutil.Require(t, got == 0, "cancelled leader = %d, want 0", got)
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled leader stayed blocked on the shared load")
	}
	close(release)
	wg.Wait()

	for i, got := range results {
		testutil.Require(t, got == 40, "waiter %d event = %d, want 40", i, got)
	}
	testutil.Require(t, queries.Load() == 1, "event honor index ran %d queries, want 1", queries.Load())
	testutil.Require(t, provider.honors.GetEventIDByHonorID(ctx, 7) == 40, "cached lookup failed")
	testutil.Require(t, queries.Load() == 1, "cached lookup queried again: %d", queries.Load())
}

func TestDBHonorBirthdayCharacterLoadFailureIsNotCached(t *testing.T) {
	ctx := context.Background()
	provider := openProviderBehaviorDB(t, "birthday_retry")
	client := provider.client
	_, err := client.Gamecharacter.Create().
		SetGameID(5).
		SetFirstName("花里").
		SetGivenName("实乃理").
		SetFirstNameEnglish("Hanasato").
		SetGivenNameEnglish("Minori").
		SetServerRegion(renderregion.JP.String()).
		Save(ctx)
	testutil.Require(t, err == nil, "create game character: %v", err)

	var attempts atomic.Int32
	client.Gamecharacter.Intercept(ent.InterceptFunc(func(next ent.Querier) ent.Querier {
		return ent.QuerierFunc(func(ctx context.Context, query ent.Query) (ent.Value, error) {
			if attempts.Add(1) == 1 {
				return nil, errors.New("synthetic character query failure")
			}
			return next.Query(ctx, query)
		})
	}))

	_, ok := provider.honors.deriveBirthdayAssetsForGroup(ctx, 11, "花里实乃理 生日")
	testutil.Require(t, !ok, "failed load derived assets")
	assets, ok := provider.honors.deriveBirthdayAssetsForGroup(ctx, 11, "花里实乃理 生日")
	testutil.Require(t, ok && assets.background == "honor_bg_birthday_01_05", "retry after a failed load = %+v ok=%v", assets, ok)
	testutil.Require(t, attempts.Load() == 2, "character queries = %d, want 2", attempts.Load())
}

func TestDBEducationIndexesShareOneDetachedLoad(t *testing.T) {
	ctx := context.Background()
	provider := openProviderBehaviorDB(t, "education_flight")
	client := provider.client
	_, err := client.Characterrank.Create().
		SetCharacterID(5).SetCharacterRank(3).SetPower1BonusRate(1.5).
		SetServerRegion(renderregion.JP.String()).
		Save(ctx)
	testutil.Require(t, err == nil, "create character rank: %v", err)

	var queries atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	client.Characterrank.Intercept(holdQueries(&queries, started, release))

	leaderCtx, cancelLeader := context.WithCancel(ctx)
	leaderDone := make(chan *CharacterRank, 1)
	go func() { leaderDone <- provider.education.GetCharacterRank(leaderCtx, 5, 3) }()
	<-started

	// Another education index is not blocked by the rank load in flight.
	levelsDone := make(chan []*CharacterLevel, 1)
	go func() { levelsDone <- provider.education.GetCharacterLevels(ctx) }()
	select {
	case <-levelsDone:
	case <-time.After(5 * time.Second):
		t.Fatal("character levels waited for the rank load")
	}

	waiter := make(chan *CharacterRank, 1)
	go func() { waiter <- provider.education.GetCharacterRank(ctx, 5, 3) }()
	cancelLeader()
	select {
	case got := <-leaderDone:
		testutil.Require(t, got == nil, "cancelled leader = %+v, want nil", got)
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled leader stayed blocked on the shared load")
	}
	close(release)
	got := <-waiter
	testutil.Require(t, got != nil && got.Power1BonusRate == 1.5, "waiter rank = %+v", got)
	testutil.Require(t, queries.Load() == 1, "rank index ran %d queries, want 1", queries.Load())

	got.Power1BonusRate = -1
	again := provider.education.GetCharacterRank(ctx, 5, 3)
	testutil.Require(t, again != nil && again.Power1BonusRate == 1.5, "callers mutated the shared index: %+v", again)
}

func TestDBEducationMissionFillStraddlingResetIsDiscarded(t *testing.T) {
	ctx := context.Background()
	provider := openProviderBehaviorDB(t, "missions_stale")
	client := provider.client
	_, err := client.Charactermissionv2.Create().
		SetGameID(501).SetCharacterID(5).SetCharacterMissionType("old").SetParameterGroupID(101).
		SetServerRegion(renderregion.JP.String()).
		Save(ctx)
	testutil.Require(t, err == nil, "create mission: %v", err)

	queried := make(chan struct{})
	release := make(chan struct{})
	client.Charactermissionv2.Intercept(holdAfterFirstQuery(queried, release))

	type outcome struct {
		missions []*CharacterMission
		err      error
	}
	done := make(chan outcome, 1)
	go func() {
		missions, err := provider.education.GetCharacterMissions(ctx, 5)
		done <- outcome{missions: missions, err: err}
	}()

	<-queried
	// The fill holds rows read before the ingest; the mission lock is free
	// while it does, so readers are not blocked behind the query.
	locked := make(chan bool, 1)
	go func() {
		provider.education.missionMu.Lock()
		loaded := provider.education.leaderMissionsLoaded
		provider.education.missionMu.Unlock()
		locked <- loaded
	}()
	select {
	case loaded := <-locked:
		testutil.Require(t, !loaded, "missions were marked loaded before the fill finished")
	case <-time.After(5 * time.Second):
		t.Fatal("mission fill held the mission lock during its query")
	}
	err = client.Charactermissionv2.Update().Where(charactermissionv2.GameIDEQ(501)).SetCharacterMissionType("new").Exec(ctx)
	testutil.Require(t, err == nil, "update mission: %v", err)
	provider.ResetMasterdataCache()
	close(release)

	got := <-done
	testutil.Require(t, got.err == nil && len(got.missions) == 1 && got.missions[0].CharacterMissionType == "new",
		"request straddling the reset = %+v, %v; want the post-ingest row", got.missions, got.err)
}

func TestDBEducationResourceBoxFillStraddlingResetIsDiscarded(t *testing.T) {
	ctx := context.Background()
	provider := openProviderBehaviorDB(t, "boxes_stale")
	client := provider.client
	_, err := client.Resourceboxe.Create().
		SetGameID(100).SetResourceBoxPurpose("challenge").SetResourceBoxType("expand").SetDescription("old").
		SetServerRegion(renderregion.JP.String()).
		Save(ctx)
	testutil.Require(t, err == nil, "create resource box: %v", err)

	queried := make(chan struct{})
	release := make(chan struct{})
	client.Resourceboxe.Intercept(holdAfterFirstQuery(queried, release))

	done := make(chan *ResourceBox, 1)
	go func() { done <- provider.education.GetResourceBoxByPurpose(ctx, "challenge", 100) }()

	<-queried
	err = client.Resourceboxe.Update().Where(resourceboxe.GameIDEQ(100)).SetDescription("new").Exec(ctx)
	testutil.Require(t, err == nil, "update resource box: %v", err)
	provider.ResetMasterdataCache()
	close(release)

	got := <-done
	testutil.Require(t, got != nil && got.Description == "new", "request straddling the reset = %+v; want the post-ingest row", got)
}

func TestLocalStoreCachesReadsUntilResetAndNeverCachesErrors(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "a.json", `[1]`)
	writeTestFile(t, root, "b.json", `[2]`)
	store := newLocalStore(root)

	data, err := store.readFile("a.json")
	testutil.Require(t, err == nil && string(data) == `[1]`, "read a = %q, %v", data, err)

	data, err = store.readFile("b.json")
	testutil.Require(t, err == nil && string(data) == `[2]`, "read b = %q, %v", data, err)

	// A reset drops the cached bytes, and the next read sees the new file.
	writeTestFile(t, root, "a.json", `[3]`)
	store.ResetCache()
	data, err = store.readFile("a.json")
	testutil.Require(t, err == nil && string(data) == `[3]`, "read after reset = %q, %v", data, err)

	// Errors are not cached.
	_, err = store.readFile("missing.json")
	testutil.Require(t, errors.Is(err, os.ErrNotExist), "missing read = %v", err)
	testutil.Require(t, os.WriteFile(filepath.Join(root, "missing.json"), []byte(`[4]`), 0o600) == nil, "write missing.json")
	data, err = store.readFile("missing.json")
	testutil.Require(t, err == nil && string(data) == `[4]`, "read after the file appeared = %q, %v", data, err)
}

func TestLocalStoreConcurrentColdReadsShareOneRead(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "cards.json", `[1]`)
	store := newLocalStore(root)

	const readers = 16
	var wg sync.WaitGroup
	results := make([]string, readers)
	for i := range readers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			data, err := store.readFile("cards.json")
			if err == nil {
				results[i] = string(data)
			}
		}()
	}
	wg.Wait()
	for i, got := range results {
		testutil.Require(t, got == `[1]`, "reader %d = %q", i, got)
	}
}

func TestDBStampIndexLoadSurvivesCancelledLeader(t *testing.T) {
	ctx := context.Background()
	provider := openProviderBehaviorDB(t, "stamp_flight")
	client := provider.client
	_, err := client.Stamp.Create().
		SetGameID(40).
		SetAssetbundleName("stamp0040").
		SetCharacterId1(1).
		SetCharacterId2(2).
		SetServerRegion(renderregion.JP.String()).
		Save(ctx)
	testutil.Require(t, err == nil, "create stamp: %v", err)

	var queries atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	client.Stamp.Intercept(holdQueries(&queries, started, release))

	leaderCtx, cancelLeader := context.WithCancel(ctx)
	leaderDone := make(chan error, 1)
	go func() {
		_, err := provider.stamps.GetAll(leaderCtx)
		leaderDone <- err
	}()
	<-started

	const waiters = 4
	results := make([][]int, waiters)
	errs := make([]error, waiters)
	var wg sync.WaitGroup
	for i := range waiters {
		wg.Add(1)
		go func() {
			defer wg.Done()
			stamps, err := provider.stamps.GetAll(ctx)
			errs[i] = err
			for _, stamp := range stamps {
				results[i] = append(results[i], stamp.ID)
			}
		}()
	}

	// The leader's request goes away while the query is still running. It
	// returns at once with its own error; the load keeps going for waiters.
	cancelLeader()
	select {
	case err := <-leaderDone:
		testutil.Require(t, errors.Is(err, context.Canceled), "cancelled leader err = %v, want context.Canceled", err)
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled leader stayed blocked on the shared stamp load")
	}
	close(release)
	wg.Wait()

	for i := range waiters {
		testutil.Require(t, errs[i] == nil, "waiter %d err = %v", i, errs[i])
		testutil.Require(t, len(results[i]) == 1 && results[i][0] == 40, "waiter %d stamps = %v, want [40]", i, results[i])
	}
	testutil.Require(t, queries.Load() == 1, "stamp index ran %d queries, want 1", queries.Load())

	cached, err := provider.stamps.GetAll(ctx)
	testutil.Require(t, err == nil && len(cached) == 1, "cached stamps = %+v, %v", cached, err)
	testutil.Require(t, queries.Load() == 1, "cached lookup queried again: %d", queries.Load())

	// A reset drops the index; the next read loads it again.
	provider.stamps.resetMasterdataCache()
	reloaded, err := provider.stamps.GetAll(ctx)
	testutil.Require(t, err == nil && len(reloaded) == 1, "reloaded stamps = %+v, %v", reloaded, err)
	testutil.Require(t, queries.Load() == 2, "stamp reload queries = %d, want 2", queries.Load())
}
