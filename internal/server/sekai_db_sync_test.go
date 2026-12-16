package server

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	harukiConfig "haruki-cloud/config"
	renderapp "haruki-cloud/internal/pjsk/render/app"
)

func TestBuildSekaiDBSyncSettingsDefaults(t *testing.T) {
	original := harukiConfig.Cfg
	t.Cleanup(func() {
		harukiConfig.Cfg = original
	})

	harukiConfig.Cfg.Sekai.DBType = "postgres"
	harukiConfig.Cfg.Sekai.DBURL = "host=local port=5432 user=sekai dbname=local sslmode=disable"
	harukiConfig.Cfg.Sekai.RemoteSync.SourceDBURL = "host=remote port=5432 user=sekai dbname=source sslmode=disable"

	got, err := buildSekaiDBSyncSettings()
	if err != nil {
		t.Fatalf("build settings: %v", err)
	}
	if got.PgDumpPath != "pg_dump" {
		t.Fatalf("unexpected pg_dump path: %q", got.PgDumpPath)
	}
	if got.PgRestorePath != "pg_restore" {
		t.Fatalf("unexpected pg_restore path: %q", got.PgRestorePath)
	}
	if got.Timeout != defaultSekaiDBSyncTimeout {
		t.Fatalf("unexpected timeout: %v", got.Timeout)
	}
}

func TestBuildSekaiDBSyncSettingsRejectsUnsupportedTarget(t *testing.T) {
	original := harukiConfig.Cfg
	t.Cleanup(func() {
		harukiConfig.Cfg = original
	})

	harukiConfig.Cfg.Sekai.DBType = "sqlite"
	harukiConfig.Cfg.Sekai.DBURL = "file:test.db"
	harukiConfig.Cfg.Sekai.RemoteSync.SourceDBURL = "host=remote port=5432 user=sekai dbname=source sslmode=disable"

	_, err := buildSekaiDBSyncSettings()
	if err == nil || !strings.Contains(err.Error(), "only postgres") {
		t.Fatalf("expected unsupported target error, got %v", err)
	}
}

func TestBuildSekaiDBSyncSettingsRejectsSameSourceAndTarget(t *testing.T) {
	original := harukiConfig.Cfg
	t.Cleanup(func() {
		harukiConfig.Cfg = original
	})

	dsn := "host=same port=5432 user=sekai dbname=haruki_sekai sslmode=disable"
	harukiConfig.Cfg.Sekai.DBType = "postgres"
	harukiConfig.Cfg.Sekai.DBURL = dsn
	harukiConfig.Cfg.Sekai.RemoteSync.SourceDBURL = dsn
	harukiConfig.Cfg.Sekai.RemoteSync.Timeout = 2 * time.Minute

	_, err := buildSekaiDBSyncSettings()
	if err == nil || !strings.Contains(err.Error(), "different databases") {
		t.Fatalf("expected same database error, got %v", err)
	}
}

func TestSekaiDBRemoteSyncResetsMasterdataOnlyAfterSuccess(t *testing.T) {
	var output bytes.Buffer
	syncErr := errors.New("pg_restore failed")
	loop := &sekaiDBRemoteSync{
		logger: startupTestLogger(&output),
		run: func(context.Context, sekaiDBSyncSettings) error {
			return syncErr
		},
	}
	resets := 0
	onSynced := func(context.Context) { resets++ }

	if loop.syncOnce(context.Background(), onSynced) {
		t.Fatal("failed sync reported success")
	}
	if resets != 0 {
		t.Fatalf("failed sync must keep the caches, got %d resets", resets)
	}

	syncErr = nil
	if !loop.syncOnce(context.Background(), onSynced) {
		t.Fatal("successful sync reported failure")
	}
	if resets != 1 {
		t.Fatalf("successful sync must reset the caches once, got %d", resets)
	}
	if !loop.syncOnce(context.Background(), nil) {
		t.Fatal("successful sync without a hook reported failure")
	}

	// A sync that finishes after shutdown leaves the caches alone.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	loop.syncOnce(ctx, onSynced)
	if resets != 1 {
		t.Fatalf("sync finished after shutdown must not reset, got %d", resets)
	}
	if !strings.Contains(output.String(), sekaiDBRemoteSyncFailed) {
		t.Fatalf("missing failure log: %s", output.String())
	}
}

func TestRenderMasterdataResetHook(t *testing.T) {
	if hook := renderMasterdataResetHook(nil); hook != nil {
		t.Fatal("no render runtime must yield no hook")
	}
	hook := renderMasterdataResetHook(&renderapp.App{})
	if hook == nil {
		t.Fatal("render runtime must yield a hook")
	}
	hook(context.Background())
}
