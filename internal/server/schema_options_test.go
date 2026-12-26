package server

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	harukiConfig "haruki-cloud/config"

	entsql "entgo.io/ent/dialect/sql"
	_ "github.com/mattn/go-sqlite3"
)

func migrateBotSchema(t *testing.T) {
	t.Helper()
	for _, migration := range schemaMigrations() {
		if migration.name == "Bot" {
			if err := migration.run(context.Background(), nil); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatal("no Bot migration")
}

// A CHECK constraint an operator added by hand must survive a migration.
func TestMigrationKeepsOperatorConstraints(t *testing.T) {
	preserveServerConfig(t)
	cfg := &harukiConfig.Cfg.HarukiBotDB
	cfg.DBType, cfg.DBURL = "sqlite3", "file:"+filepath.Join(t.TempDir(), "bot.db")+"?_fk=1"
	migrateBotSchema(t)

	drv, err := entsql.Open(cfg.DBType, cfg.DBURL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = drv.Close() }()
	exec := func(statement string) error {
		_, err := drv.DB().ExecContext(t.Context(), statement)
		return err
	}
	// SQLite adds a constraint only to a new table.
	var table string
	if err := drv.DB().QueryRowContext(t.Context(), `SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'user'`).Scan(&table); err != nil {
		t.Fatal(err)
	}
	table = strings.TrimSuffix(strings.TrimSpace(table), ")") +
		`, CONSTRAINT added_by_hand CHECK (bot_id < 100))`
	for _, statement := range []string{`DROP TABLE "user"`, table} {
		if err := exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}

	migrateBotSchema(t)
	if err := exec(`INSERT INTO "user" (owner_user_id, bot_id) VALUES (1, 99)`); err != nil {
		t.Fatalf("an allowed row was refused: %v", err)
	}
	if err := exec(`INSERT INTO "user" (owner_user_id, bot_id) VALUES (2, 100)`); err == nil {
		t.Fatal("the migration dropped the constraint")
	}
}
