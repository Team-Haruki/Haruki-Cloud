package server

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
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

func TestSplitPGConnPassword(t *testing.T) {
	cases := []struct {
		name     string
		dsn      string
		conn     string
		password string
	}{
		{
			name:     "keyword list",
			dsn:      "host=db port=5432 user=sekai password=s3cret dbname=sekai sslmode=disable",
			conn:     "host='db' port='5432' user='sekai' dbname='sekai' sslmode='disable'",
			password: "s3cret",
		},
		{
			name:     "quoted and escaped values",
			dsn:      `host = db  password = 'it\'s a \\ secret'  application_name='a b'`,
			conn:     `host='db' application_name='a b'`,
			password: `it's a \ secret`,
		},
		{
			name:     "unquoted backslash escape",
			dsn:      `password=a\ b dbname=x`,
			conn:     `dbname='x'`,
			password: "a b",
		},
		{
			name: "keyword list without password keeps passfile",
			dsn:  "host=db passfile=/run/pgpass dbname=x",
			conn: "host='db' dbname='x' passfile='/run/pgpass'",
		},
		{
			name:     "password drops passfile",
			dsn:      "host=db passfile=/run/pgpass password=pw dbname=x",
			conn:     "host='db' dbname='x'",
			password: "pw",
		},
		{
			name:     "uri userinfo",
			dsn:      "postgres://sekai:p%40ss@db:5432/sekai?sslmode=disable",
			conn:     "postgres://sekai@db:5432/sekai?sslmode=disable",
			password: "p@ss",
		},
		{
			name:     "uri password parameter",
			dsn:      "postgresql://db/sekai?password=pw&passfile=%2Fx&sslmode=require",
			conn:     "postgresql://db/sekai?sslmode=require",
			password: "pw",
		},
		{
			name: "uri without password",
			dsn:  "postgres://sekai@db/sekai",
			conn: "postgres://sekai@db/sekai",
		},
		{
			name:     "uri query keeps encoded spaces",
			dsn:      "postgres://u:pw@h/db?options=-c%20search_path%3Dfoo&application_name=my%20app",
			conn:     "postgres://u@h/db?options=-c%20search_path%3Dfoo&application_name=my%20app",
			password: "pw",
		},
		{
			name: "uri query without password is untouched",
			dsn:  "postgres://u@h/db?a=1;b=2&options=-c%20x%3Dy&c=d+e&passfile=%2Frun%2Fpgpass",
			conn: "postgres://u@h/db?a=1;b=2&options=-c%20x%3Dy&c=d+e&passfile=%2Frun%2Fpgpass",
		},
		{
			name:     "uri password parameter is decoded like libpq",
			dsn:      "postgres://h/db?options=-c%20x%3Dy&password=a+b%20c&a=1;b=2",
			conn:     "postgres://h/db?options=-c%20x%3Dy&a=1;b=2",
			password: "a+b c",
		},
		{
			name:     "uri last password parameter wins",
			dsn:      "postgres://u:first@h/db?password=second&sslmode=disable&password=third",
			conn:     "postgres://u@h/db?sslmode=disable",
			password: "third",
		},
		{
			name: "bare database name",
			dsn:  "haruki_sekai",
			conn: "haruki_sekai",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := splitPGConnPassword(tc.dsn)
			if err != nil {
				t.Fatalf("split: %v", err)
			}
			if got.Conn != tc.conn || got.Password != tc.password {
				t.Fatalf("split(%q) = {%q, %q}, want {%q, %q}", tc.dsn, got.Conn, got.Password, tc.conn, tc.password)
			}
		})
	}
}

func TestSplitPGConnPasswordRejectsMalformed(t *testing.T) {
	for _, dsn := range []string{
		"host=db password='unterminated",
		"host=db stray",
		"=value",
	} {
		got, err := splitPGConnPassword(dsn)
		if err == nil {
			t.Fatalf("split(%q) = %+v, want error", dsn, got)
		}
		if strings.Contains(err.Error(), "unterminated'") || strings.Contains(err.Error(), "password='") {
			t.Fatalf("error leaks the input: %v", err)
		}
	}
	if _, err := splitPGConnPassword("postgres://u:secret@db:bad-port/x"); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("invalid URI error = %v, want an error without the password", err)
	}
}

func TestWritePGPassFileEscapesAndRestrictsMode(t *testing.T) {
	path, err := writePGPassFile(`a:b\c`)
	if err != nil {
		t.Fatalf("write passfile: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(path) })
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read passfile: %v", err)
	}
	if got, want := string(data), `*:*:*:*:a\:b\\c`+"\n"; got != want {
		t.Fatalf("passfile = %q, want %q", got, want)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat passfile: %v", err)
		}
		if mode := info.Mode().Perm(); mode != 0o600 {
			t.Fatalf("passfile mode = %o, want 600", mode)
		}
	}
}

// TestRunSekaiDBRemoteSyncKeepsPasswordsOffArgv runs the sync against
// stand-in pg_dump/pg_restore scripts that record their argv and the
// passfile libpq would read.
func TestRunSekaiDBRemoteSyncKeepsPasswordsOffArgv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("stand-in tools are shell scripts")
	}
	dir := t.TempDir()
	record := filepath.Join(dir, "record")
	script := "#!/bin/sh\n" +
		"{ echo \"argv:$*\"; echo \"pgpassword:${PGPASSWORD-unset}\"; echo \"passfile:$(cat \"$PGPASSFILE\")\"; } >> \"" + record + "\"\n"
	tool := filepath.Join(dir, "pgtool")
	if err := os.WriteFile(tool, []byte(script), 0o700); err != nil {
		t.Fatalf("write stand-in: %v", err)
	}
	t.Setenv("PGPASSWORD", "inherited")

	err := runSekaiDBRemoteSync(context.Background(), sekaiDBSyncSettings{
		SourceDBURL:   "host=remote user=sekai password=source-secret dbname=src",
		TargetDBURL:   "postgres://sekai:target-secret@local/dst",
		PgDumpPath:    tool,
		PgRestorePath: tool,
		Timeout:       10 * time.Second,
	})
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	data, err := os.ReadFile(record)
	if err != nil {
		t.Fatalf("read record: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 6 {
		t.Fatalf("record = %q, want two invocations", data)
	}
	for _, line := range lines {
		if strings.HasPrefix(line, "argv:") && strings.Contains(line, "secret") {
			t.Fatalf("password leaked into argv: %q", line)
		}
		if strings.HasPrefix(line, "pgpassword:") && line != "pgpassword:unset" {
			t.Fatalf("inherited PGPASSWORD reached the child: %q", line)
		}
	}
	if !strings.Contains(lines[0], "--dbname host='remote' user='sekai' dbname='src'") {
		t.Fatalf("pg_dump argv = %q", lines[0])
	}
	if lines[2] != "passfile:*:*:*:*:source-secret" {
		t.Fatalf("pg_dump passfile = %q", lines[2])
	}
	if !strings.Contains(lines[3], "--dbname postgres://sekai@local/dst") {
		t.Fatalf("pg_restore argv = %q", lines[3])
	}
	if lines[5] != "passfile:*:*:*:*:target-secret" {
		t.Fatalf("pg_restore passfile = %q", lines[5])
	}
	leftovers, _ := filepath.Glob(filepath.Join(os.TempDir(), "haruki-pgpass-*"))
	for _, p := range leftovers {
		if data, err := os.ReadFile(p); err == nil && strings.Contains(string(data), "-secret") {
			t.Fatalf("passfile %s was not removed", p)
		}
	}
}
