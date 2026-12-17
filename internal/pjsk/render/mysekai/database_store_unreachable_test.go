package mysekai

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	sekaienttest "haruki-cloud/database/sekai/enttest"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/provider"

	_ "github.com/mattn/go-sqlite3"
)

// The sekai database may still be coming up when Cloud starts (production
// keeps AllowFallback off). The region's MySekai source must still be built
// over the provider rows, and serve them once the database answers, without
// a restart.
func TestMySekaiServesRowsOnceTheDatabaseComesUpAfterStartup(t *testing.T) {
	ctx := context.Background()
	client := sekaienttest.Open(t, "sqlite3", fmt.Sprintf("file:mysekai_late_db_%d?mode=memory&cache=shared&_fk=1", time.Now().UnixNano()))
	t.Cleanup(func() { _ = client.Close() })
	dir := filepath.Join(t.TempDir(), "not-yet")
	path := filepath.Join(dir, "sekai.sqlite")
	p := provider.NewDatabaseProvider(client, renderregion.JP, provider.WithSekaiDatabase("sqlite3", path+"?mode=rw"))
	t.Cleanup(func() { _ = p.Close() })
	rows, ok := p.MySekai().(DatabaseMasterdata)
	if !ok || !rows.DatabaseConfigured() {
		t.Fatalf("provider over an unreachable database = %T, want a configured row store", p.MySekai())
	}

	resolver := newMasterdataResolver(MasterdataOptions{
		RegistryURL: "http://registry.invalid",
		Databases:   map[renderregion.Value]DatabaseMasterdata{renderregion.JP: rows},
	})
	if source := resolver.ResolveContext(ctx, renderregion.JP); source == nil {
		t.Fatal("a database that is down at startup must still get a source")
	} else if got := source.loadList("mysekaiMaterials.json"); got != nil {
		t.Fatalf("rows while the database is down = %+v", got)
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create database directory: %v", err)
	}
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(ctx, `CREATE TABLE mysekaimaterials (id INTEGER PRIMARY KEY, game_id INTEGER, name TEXT, server_region TEXT)`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO mysekaimaterials (id, game_id, name, server_region) VALUES (1, 11, 'wood', 'jp')`); err != nil {
		t.Fatalf("insert row: %v", err)
	}
	// The next masterdata reset (or the fill backoff elapsing) lets the
	// failed table be queried again.
	p.ResetMasterdataCache()

	got := resolver.ResolveContext(ctx, renderregion.JP).loadMapByID("mysekaiMaterials.json")
	if stringValue(got[11]["name"]) != "wood" {
		t.Fatalf("rows after the database came up = %+v", got)
	}
}
