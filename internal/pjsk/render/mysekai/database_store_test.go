package mysekai

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	sekaiDB "haruki-cloud/database/sekai"
	sekaienttest "haruki-cloud/database/sekai/enttest"
	"haruki-cloud/internal/observability/commandtrace"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/provider"

	_ "github.com/mattn/go-sqlite3"
)

type fakeDatabaseMasterdata struct {
	configured bool
	lists      map[string][]map[string]any
	maps       map[string]map[int]map[string]any
	errs       map[string]error
	ctxs       []context.Context
}

func (f *fakeDatabaseMasterdata) DatabaseConfigured() bool { return f != nil && f.configured }

func (f *fakeDatabaseMasterdata) LoadDatabaseList(ctx context.Context, filename string) ([]map[string]any, error) {
	f.ctxs = append(f.ctxs, ctx)
	if err := f.errs[filename]; err != nil {
		return nil, err
	}
	return f.lists[filename], nil
}

func (f *fakeDatabaseMasterdata) LoadDatabaseMapByID(ctx context.Context, filename string) (map[int]map[string]any, error) {
	f.ctxs = append(f.ctxs, ctx)
	if err := f.errs[filename]; err != nil {
		return nil, err
	}
	return f.maps[filename], nil
}

type databaseStoreTestKey string

func TestDatabaseMasterdataSourceReadsThroughTheRowStore(t *testing.T) {
	rows := &fakeDatabaseMasterdata{
		configured: true,
		lists:      map[string][]map[string]any{"musics.json": {{"id": int64(1), "title": "Song"}}, "mysekaiGateSkins.json": {}},
		maps:       map[string]map[int]map[string]any{"musics.json": {1: {"title": "Song"}}},
	}
	source := newDatabaseMasterdataSource(rows)
	if !source.Configured() {
		t.Fatal("source over a configured row store must be configured")
	}
	ctx := context.WithValue(context.Background(), databaseStoreTestKey("k"), "request")
	bound := bindMasterdataContext(source, ctx)
	if got := bound.loadList("musics.json"); len(got) != 1 || stringValue(got[0]["title"]) != "Song" {
		t.Fatalf("loadList = %+v", got)
	}
	if got := bound.loadMapByID("musics.json"); stringValue(got[1]["title"]) != "Song" {
		t.Fatalf("loadMapByID = %+v", got)
	}
	// A served empty table reads as nil, like a table that has no rows.
	if got := bound.loadList("mysekaiGateSkins.json"); got != nil {
		t.Fatalf("served empty table = %#v", got)
	}
	if bound.loadObject("fixture_reaction_data.json", &map[string]any{}) {
		t.Fatal("objects are not served from the database")
	}
	for i, got := range rows.ctxs {
		if got != ctx {
			t.Fatalf("read %d did not carry the request context", i)
		}
	}
	if source.ctx != nil {
		t.Fatal("binding a request context must not change the shared source")
	}
}

func TestDatabaseMasterdataSourceWithoutDatabase(t *testing.T) {
	if newDatabaseMasterdataSource(nil) != nil {
		t.Fatal("nil row store must not build a source")
	}
	if newDatabaseMasterdataSource(&fakeDatabaseMasterdata{}) != nil {
		t.Fatal("row store without a database must not build a source")
	}
	var nilSource *databaseMasterdataSource
	if nilSource.Configured() || nilSource.WithContext(context.Background()) != nil ||
		nilSource.loadList("musics.json") != nil || len(nilSource.loadMapByID("musics.json")) != 0 {
		t.Fatal("nil source must be defensive")
	}
}

func TestDatabaseMasterdataSourceFailedTableIsEmptyAndTraced(t *testing.T) {
	rows := &fakeDatabaseMasterdata{configured: true, errs: map[string]error{
		"mysekaiGates.json":        errors.New("connection refused"),
		"mysekaiConvertItems.json": fmt.Errorf("%w: mysekaiConvertItems.json", provider.ErrMySekaiTableUnmapped),
	}}
	ctx, trace := commandtrace.WithTrace(context.Background())
	bound := newDatabaseMasterdataSource(rows).WithContext(ctx)
	if got := bound.loadList("mysekaiGates.json"); got != nil {
		t.Fatalf("failed table served rows: %+v", got)
	}
	if got := bound.loadMapByID("mysekaiGates.json"); got == nil || len(got) != 0 {
		t.Fatalf("failed table index = %#v, want an empty map", got)
	}
	if got := bound.loadList("mysekaiConvertItems.json"); got != nil {
		t.Fatalf("unmapped file served rows: %+v", got)
	}
	unavailable := 0
	for _, operation := range trace.Snapshot().Operations {
		if operation.Name == "mysekai.masterdata_unavailable" {
			unavailable = operation.Count
		}
	}
	if unavailable != 2 {
		t.Fatalf("unavailable reads = %d, want 2 (the failed table only)", unavailable)
	}
}

func TestLayeredSourceFallsBackToLocalWhenTheDatabaseFails(t *testing.T) {
	root := t.TempDir()
	regionDir := filepath.Join(root, "jp")
	if err := os.MkdirAll(regionDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(regionDir, "mysekaiGates.json"), []byte(`[{"id":1,"assetbundleName":"local"}]`), 0o644); err != nil {
		t.Fatal(err)
	}
	rows := &fakeDatabaseMasterdata{configured: true, errs: map[string]error{"mysekaiGates.json": errors.New("connection refused")}}
	resolver := newMasterdataResolver(MasterdataOptions{
		Databases:     map[renderregion.Value]DatabaseMasterdata{renderregion.JP: rows},
		LocalDir:      root,
		AllowFallback: true,
	})
	source := resolver.ResolveContext(context.Background(), renderregion.JP)
	if got := stringValue(source.loadMapByID("mysekaiGates.json")[1]["assetbundleName"]); got != "local" {
		t.Fatalf("failed database table must fall back to local, got %q", got)
	}
}

func TestResolverBuildsEachRegionOnceFromTheRowStores(t *testing.T) {
	rows := &fakeDatabaseMasterdata{configured: true, lists: map[string][]map[string]any{"musics.json": {{"id": int64(7)}}}}
	resolver := newMasterdataResolver(MasterdataOptions{Databases: map[renderregion.Value]DatabaseMasterdata{
		renderregion.JP: rows,
		renderregion.EN: &fakeDatabaseMasterdata{},
		renderregion.TW: nil,
	}})
	if _, ok := resolver.databases[renderregion.TW]; ok {
		t.Fatal("nil row stores must be dropped")
	}
	jp := resolver.ResolveContext(context.Background(), renderregion.JP)
	if _, ok := jp.(*databaseMasterdataSource); !ok {
		t.Fatalf("JP source = %T, want the database source", jp)
	}
	if got := jp.loadList("musics.json"); len(got) != 1 {
		t.Fatalf("JP rows = %+v", got)
	}
	if got := resolver.ResolveContext(context.Background(), renderregion.EN); got != nil {
		t.Fatalf("region without a database or fallback = %T, want nil", got)
	}
	resolver.mu.RLock()
	_, cachedEN := resolver.cache[renderregion.EN.String()]
	cachedJP := resolver.cache[renderregion.JP.String()]
	resolver.mu.RUnlock()
	if !cachedEN {
		t.Fatal("a region without a source must be cached instead of rebuilt per request")
	}
	if again := resolver.ResolveContext(context.Background(), renderregion.JP); again.(*databaseMasterdataSource).rows != cachedJP.(*databaseMasterdataSource).rows {
		t.Fatal("the cached region source must be reused")
	}
}

// openMySekaiProviderRows opens a render provider over an in-memory SQLite
// database with the full sekai schema and returns its MySekai row store.
func openMySekaiProviderRows(t *testing.T, name string) (*sekaiDB.Client, *provider.DatabaseProvider, DatabaseMasterdata) {
	t.Helper()
	dsn := fmt.Sprintf("file:mysekai_rows_%s_%d?mode=memory&cache=shared&_fk=1", name, time.Now().UnixNano())
	client := sekaienttest.Open(t, "sqlite3", dsn)
	t.Cleanup(func() { _ = client.Close() })
	p := provider.NewDatabaseProvider(client, renderregion.JP, provider.WithSekaiDatabase("sqlite3", dsn))
	t.Cleanup(func() { _ = p.Close() })
	rows, ok := p.MySekai().(DatabaseMasterdata)
	if !ok || !rows.DatabaseConfigured() {
		t.Fatalf("provider MySekai rows = %T, want a configured DatabaseMasterdata", p.MySekai())
	}
	return client, p, rows
}

func TestConvertRecipeResourceBoxesFromProviderDatabase(t *testing.T) {
	ctx := context.Background()
	client, p, rows := openMySekaiProviderRows(t, "convert")
	for _, box := range []struct {
		purpose, region string
		details         string
	}{
		{"mysekai_convert_consumption", "jp", `[{"resourceType":"coin","resourceQuantity":1000}]`},
		{"mysekai_convert_obtain", "jp", `[{"resourceType":"coin","resourceQuantity":5}]`},
		{"mysekai_convert_obtain", "en", `[{"resourceType":"coin","resourceQuantity":999}]`},
		{"shop_item", "jp", `[{"resourceType":"coin","resourceQuantity":1}]`},
	} {
		if _, err := client.Resourceboxe.Create().SetGameID(1).SetResourceBoxPurpose(box.purpose).
			SetDetails(json.RawMessage(box.details)).SetServerRegion(box.region).Save(ctx); err != nil {
			t.Fatalf("create resource box: %v", err)
		}
	}
	resolver := newMasterdataResolver(MasterdataOptions{Databases: map[renderregion.Value]DatabaseMasterdata{renderregion.JP: rows}})
	source := resolver.ResolveContext(ctx, renderregion.JP)
	if got := source.loadList("resourceBoxes.json"); len(got) != 2 {
		t.Fatalf("resource boxes = %+v, want the two JP converter boxes", got)
	}
	catalog := loadConvertRecipeCatalog(source)
	if got := catalog.boxResources("mysekai_convert_consumption", 1); got != "金币 × 1000" {
		t.Fatalf("inputs = %q", got)
	}
	if got := catalog.boxResources("mysekai_convert_obtain", 1); got != "金币 × 5" {
		t.Fatalf("outputs = %q", got)
	}

	// The provider owns the cache: its reset (run by every masterdata
	// refresh) is what MySekai reloads from.
	if err := client.Resourceboxe.Update().SetDetails(json.RawMessage(`[{"resourceType":"coin","resourceQuantity":7}]`)).
		Exec(ctx); err != nil {
		t.Fatalf("update resource boxes: %v", err)
	}
	if got := loadConvertRecipeCatalog(source).boxResources("mysekai_convert_obtain", 1); got != "金币 × 5" {
		t.Fatalf("rows changed before the reset: %q", got)
	}
	p.ResetMasterdataCache()
	if got := loadConvertRecipeCatalog(source).boxResources("mysekai_convert_obtain", 1); got != "金币 × 7" {
		t.Fatalf("rows after the provider reset = %q", got)
	}
}

// testProviderRows is a render provider row store over an in-memory SQLite
// database without the ent schema; tests create the tables they read with
// raw SQL on db.
type testProviderRows struct {
	DatabaseMasterdata
	provider *provider.DatabaseProvider
	db       *sql.DB
}

// newTestProviderRows serves region from a fresh database holding one JP
// musics row ("Test Song", game id 1).
func newTestProviderRows(t *testing.T, region renderregion.Value) *testProviderRows {
	t.Helper()
	dsn := fmt.Sprintf("file:mysekai_raw_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`CREATE TABLE musics (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		game_id INTEGER NOT NULL,
		server_region TEXT NOT NULL,
		title TEXT NOT NULL
	)`); err != nil {
		t.Fatalf("create musics table: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO musics (game_id, server_region, title) VALUES (1, 'jp', 'Test Song')`); err != nil {
		t.Fatalf("insert music: %v", err)
	}
	client, err := sekaiDB.Open("sqlite3", dsn)
	if err != nil {
		t.Fatalf("open ent client: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	p := provider.NewDatabaseProvider(client, region, provider.WithSekaiDatabase("sqlite3", dsn))
	t.Cleanup(func() { _ = p.Close() })
	rows, ok := p.MySekai().(DatabaseMasterdata)
	if !ok || !rows.DatabaseConfigured() {
		t.Fatalf("provider MySekai rows = %T, want a configured DatabaseMasterdata", p.MySekai())
	}
	return &testProviderRows{DatabaseMasterdata: rows, provider: p, db: db}
}

// source is the controller's database source over the row store.
func (r *testProviderRows) source() masterdataSource {
	return newDatabaseMasterdataSource(r)
}
