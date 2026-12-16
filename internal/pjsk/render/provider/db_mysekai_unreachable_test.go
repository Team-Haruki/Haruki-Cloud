package provider

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/cachefill"
	"haruki-cloud/internal/testutil"
)

// A sekai database that is not up yet when Cloud starts must not leave the
// row store without a database until a restart: the handle is kept, reads
// fail into the fill backoff, and rows are served once the database answers.
func TestDBMySekaiProviderRecoversWhenDatabaseComesUpAfterStartup(t *testing.T) {
	ctx := context.Background()
	base := openProviderBehaviorDB(t, "mysekai_unreachable")
	dir := filepath.Join(t.TempDir(), "not-yet")
	path := filepath.Join(dir, "sekai.sqlite")

	p := newDBMySekaiProvider(base.client, renderregion.JP, databaseProviderConfig{sekaiDBType: "sqlite3", sekaiDSN: path + "?mode=rw"})
	t.Cleanup(func() { _ = p.Close() })
	clock := testutil.NewFakeClock()
	p.fill.Now = clock.Now

	testutil.Require(t, p.DatabaseConfigured(), "unreachable database must keep its handle")
	testutil.Require(t, p.Configured(), "unreachable database must keep the store configured")

	_, err := p.LoadDatabaseList(ctx, "mysekaiMaterials.json")
	testutil.Require(t, err != nil && !errors.Is(err, ErrMySekaiDatabaseUnconfigured), "read while down = %v, want a query error", err)
	_, err = p.LoadDatabaseList(ctx, "mysekaiMaterials.json")
	testutil.Require(t, errors.Is(err, cachefill.ErrBackoff), "read inside the backoff = %v, want ErrBackoff", err)

	testutil.Require(t, os.MkdirAll(dir, 0o755) == nil, "create database directory")
	boot, err := sql.Open("sqlite3", path)
	testutil.Require(t, err == nil, "open database: %v", err)
	t.Cleanup(func() { _ = boot.Close() })
	_, err = boot.ExecContext(ctx, `CREATE TABLE mysekaimaterials (id INTEGER PRIMARY KEY, game_id INTEGER, name TEXT, server_region TEXT)`)
	testutil.Require(t, err == nil, "create table: %v", err)
	_, err = boot.ExecContext(ctx, `INSERT INTO mysekaimaterials (id, game_id, name, server_region) VALUES (1, 11, 'wood', 'jp')`)
	testutil.Require(t, err == nil, "insert row: %v", err)

	clock.Advance(cachefill.DefaultBackoff + time.Second)
	rows, err := p.LoadDatabaseMapByID(ctx, "mysekaiMaterials.json")
	testutil.Require(t, err == nil, "read after the database came up = %v", err)
	testutil.Require(t, len(rows) == 1 && rows[11]["name"] == "wood", "rows after recovery = %#v", rows)
}
