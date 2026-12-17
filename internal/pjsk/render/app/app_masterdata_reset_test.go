package app

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	sekaienttest "haruki-cloud/database/sekai/enttest"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/provider"

	_ "github.com/mattn/go-sqlite3"
)

// fakeResetProvider is a region provider that counts cache resets and
// reports a settable ingest hash; the embedded nil interface satisfies
// MasterDataProvider.
type fakeResetProvider struct {
	provider.MasterDataProvider
	fakeIngestVersion
	resetMu sync.Mutex
	resetN  int
}

func (p *fakeResetProvider) ResetMasterdataCache() {
	p.resetMu.Lock()
	p.resetN++
	p.resetMu.Unlock()
}

func (p *fakeResetProvider) resets() int {
	p.resetMu.Lock()
	defer p.resetMu.Unlock()
	return p.resetN
}

func TestResetMasterdataCachesReloadsDatabaseProviderAfterSync(t *testing.T) {
	ctx := context.Background()
	client := sekaienttest.Open(t, "sqlite3", fmt.Sprintf("file:app_masterdata_reset_%d?mode=memory&cache=shared&_fk=1", time.Now().UnixNano()))
	entity, err := client.Skill.Create().
		SetGameID(11).
		SetDescriptionSpriteName("score_up").
		SetServerRegion(renderregion.JP.String()).
		Save(ctx)
	if err != nil {
		t.Fatalf("create skill: %v", err)
	}
	jp := provider.NewDatabaseProvider(client, renderregion.JP)
	app := &App{
		Providers:      map[renderregion.Value]provider.MasterDataProvider{renderregion.JP: jp},
		masterdataWarm: newMasterdataWarmup(),
	}
	if skill, err := jp.Skills().GetByID(ctx, 11); err != nil || skill.DescriptionSpriteName != "score_up" {
		t.Fatalf("initial skill = %+v, err=%v", skill, err)
	}

	// A remote sync restores the table in place: the cached row is stale
	// until the caches are reset.
	if _, err := entity.Update().SetDescriptionSpriteName("life_recovery").Save(ctx); err != nil {
		t.Fatalf("update skill: %v", err)
	}
	if skill, err := jp.Skills().GetByID(ctx, 11); err != nil || skill.DescriptionSpriteName != "score_up" {
		t.Fatalf("cached skill must be served before the reset: %+v, err=%v", skill, err)
	}

	// A cancelled context keeps the background reload from touching the
	// database after the test closes it; the reset itself does not need it.
	resetCtx, cancel := context.WithCancel(ctx)
	cancel()
	if got := app.ResetMasterdataCaches(resetCtx, "remote_sync"); got != 1 {
		t.Fatalf("ResetMasterdataCaches() = %d regions, want 1", got)
	}
	skill, err := jp.Skills().GetByID(ctx, 11)
	if err != nil {
		t.Fatalf("GetByID() after reset: %v", err)
	}
	if skill.DescriptionSpriteName != "life_recovery" {
		t.Fatalf("skill after reset = %q, want the synced row", skill.DescriptionSpriteName)
	}
}

func TestResetMasterdataCachesResetsEveryRegionAndRecordsIngestHash(t *testing.T) {
	ctx := context.Background()
	jp, cn := &fakeResetProvider{}, &fakeResetProvider{}
	app := &App{Providers: map[renderregion.Value]provider.MasterDataProvider{
		renderregion.JP: jp,
		renderregion.CN: cn,
	}}
	state := app.newMasterdataRefreshState(ctx, "http://registry.invalid")
	app.masterdataRefresh = state

	// The poll loop records the version the caches were filled from.
	jp.set("sha256:jp-1")
	cn.set("sha256:cn-1")
	state.pollIngest(ctx, renderregion.JP)
	state.pollIngest(ctx, renderregion.CN)
	if jp.resets() != 0 || cn.resets() != 0 {
		t.Fatalf("first observation must only record: jp=%d cn=%d", jp.resets(), cn.resets())
	}

	// The sync restores a database whose ingest hash moved for JP only;
	// every region is reset because pg_restore replaced every table.
	jp.set("sha256:jp-2")
	if got := app.ResetMasterdataCaches(ctx, "remote_sync"); got != 2 {
		t.Fatalf("ResetMasterdataCaches() = %d regions, want 2", got)
	}
	if jp.resets() != 1 || cn.resets() != 1 {
		t.Fatalf("every region must be reset once: jp=%d cn=%d", jp.resets(), cn.resets())
	}
	if loaded, _ := loadedIngestHash(state, renderregion.JP); loaded != "sha256:jp-2" {
		t.Fatalf("loaded JP hash = %q, want the synced hash", loaded)
	}

	// The poll loop sees the hash the reset recorded and does not reset the
	// same change a second time.
	state.pollIngest(ctx, renderregion.JP)
	state.pollIngest(ctx, renderregion.CN)
	if jp.resets() != 1 || cn.resets() != 1 {
		t.Fatalf("poll after the sync reset must not reset again: jp=%d cn=%d", jp.resets(), cn.resets())
	}
}

func TestResetMasterdataCachesWithoutRegistryLoop(t *testing.T) {
	ctx := context.Background()
	jp := &fakeResetProvider{}
	app := &App{Providers: map[renderregion.Value]provider.MasterDataProvider{renderregion.JP: jp}}
	// No registry URL: the loop does not start, and the sync is the only
	// signal the caches get.
	app.startRegistryMasterdataRefresh(ctx, Config{})
	if app.masterdataRefresh != nil {
		t.Fatal("registry state must not be kept when the loop does not run")
	}
	if got := app.ResetMasterdataCaches(ctx, "remote_sync"); got != 1 || jp.resets() != 1 {
		t.Fatalf("ResetMasterdataCaches() = %d, resets = %d; want 1 and 1", got, jp.resets())
	}

	if got := (*App)(nil).ResetMasterdataCaches(ctx, "remote_sync"); got != 0 {
		t.Fatalf("nil App reset %d regions", got)
	}
	if got := (&App{}).ResetMasterdataCaches(ctx, "remote_sync"); got != 0 {
		t.Fatalf("App without providers reset %d regions", got)
	}
}

func TestStartRegistryMasterdataRefreshKeepsStateForSyncResets(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	jp := &fakeResetProvider{}
	app := &App{Providers: map[renderregion.Value]provider.MasterDataProvider{renderregion.JP: jp}}
	app.startRegistryMasterdataRefresh(ctx, Config{MasterdataRegistry: MasterdataRegistryConfig{URL: "http://127.0.0.1:1", PollInterval: time.Hour}})
	cancel()
	if app.masterdataRefresh == nil {
		t.Fatal("running registry loop must expose its state to ResetMasterdataCaches")
	}
}
