package server

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	harukiConfig "haruki-cloud/config"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	harukiLogger "haruki-cloud/utils/logger"
)

const (
	defaultSekaiDBSyncInterval = 30 * time.Minute
	defaultSekaiDBSyncTimeout  = 15 * time.Minute
)

type sekaiDBSyncSettings struct {
	SourceDBURL   string
	TargetDBURL   string
	PgDumpPath    string
	PgRestorePath string
	Timeout       time.Duration
}

// sekaiDBRemoteSync is the background half of the Sekai DB remote sync. The
// initial sync runs before the Sekai client and the render runtime are
// built; the loop starts once the runtime exists so every successful sync
// can reset the masterdata caches that read the restored database.
type sekaiDBRemoteSync struct {
	settings sekaiDBSyncSettings
	interval time.Duration
	logger   *harukiLogger.Logger
	// run performs one sync; nil means runSekaiDBRemoteSync. Tests replace it.
	run func(context.Context, sekaiDBSyncSettings) error
}

// initSekaiDBRemoteSync validates the remote sync settings and runs the
// initial sync when configured. It returns the background loop, or nil when
// the sync is disabled or has no background interval.
func initSekaiDBRemoteSync(ctx context.Context, mainLogger *harukiLogger.Logger) *sekaiDBRemoteSync {
	cfg := harukiConfig.Cfg.Sekai.RemoteSync
	if !harukiConfig.Cfg.Sekai.Enabled || !cfg.Enabled {
		return nil
	}
	ctx = ensureContext(ctx)

	settings, err := buildSekaiDBSyncSettings()
	if err != nil {
		fatalStartup(mainLogger, "Sekai DB remote sync configuration invalid", "error_type", fmt.Sprintf("%T", err))
	}

	if cfg.Initial {
		mainLogger.Info("Sekai DB remote sync started", "mode", "initial")
		if err := runSekaiDBRemoteSync(ctx, settings); err != nil {
			if cfg.FailStartup {
				fatalStartup(mainLogger, sekaiDBRemoteSyncFailed,
					"mode", "initial",
					"error_type", fmt.Sprintf("%T", err),
				)
			}
			mainLogger.Warn(sekaiDBRemoteSyncFailed,
				"mode", "initial",
				"error_type", fmt.Sprintf("%T", err),
			)
		} else {
			mainLogger.Info("Sekai DB remote sync completed", "mode", "initial")
		}
	}

	interval := cfg.Interval
	if interval == 0 {
		interval = defaultSekaiDBSyncInterval
	}
	if interval < 0 {
		mainLogger.Info("Sekai DB remote sync disabled", "mode", "background")
		return nil
	}
	return &sekaiDBRemoteSync{settings: settings, interval: interval, logger: mainLogger}
}

// renderMasterdataResetHook returns the callback a successful background
// sync runs: it resets the render runtime's masterdata caches, which have no
// other way to learn that pg_restore replaced the tables they were read
// from. It returns nil without a runtime.
func renderMasterdataResetHook(runtime *renderapp.App) func(context.Context) {
	if runtime == nil {
		return nil
	}
	return func(ctx context.Context) {
		runtime.ResetMasterdataCaches(ctx, "remote_sync")
	}
}

// start runs the background sync loop until ctx ends. onSynced, when set,
// runs after every successful sync.
func (s *sekaiDBRemoteSync) start(ctx context.Context, onSynced func(context.Context)) {
	if s == nil {
		return
	}
	ctx = ensureContext(ctx)
	s.logger.Info("Sekai DB remote sync loop started", "mode", "background", "interval", s.interval)
	go func() {
		ticker := time.NewTicker(s.interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.syncOnce(ctx, onSynced)
			}
		}
	}()
}

// syncOnce runs one background sync and, when it succeeded, onSynced. A
// failed sync leaves the database as it was (pg_restore runs in a single
// transaction), so the caches are kept. It reports whether the sync
// succeeded.
func (s *sekaiDBRemoteSync) syncOnce(ctx context.Context, onSynced func(context.Context)) bool {
	run := s.run
	if run == nil {
		run = runSekaiDBRemoteSync
	}
	if err := run(ctx, s.settings); err != nil {
		s.logger.WarnContext(ctx, sekaiDBRemoteSyncFailed,
			"mode", "background",
			"error_type", fmt.Sprintf("%T", err),
		)
		return false
	}
	s.logger.InfoContext(ctx, "Sekai DB remote sync completed", "mode", "background")
	if onSynced != nil && ctx.Err() == nil {
		onSynced(ctx)
	}
	return true
}

func buildSekaiDBSyncSettings() (sekaiDBSyncSettings, error) {
	sekaiCfg := harukiConfig.Cfg.Sekai
	syncCfg := sekaiCfg.RemoteSync

	sourceType := strings.TrimSpace(syncCfg.SourceDBType)
	if sourceType == "" {
		sourceType = sekaiCfg.DBType
	}
	if sourceType == "" {
		sourceType = "postgres"
	}
	if !isPostgresDBType(sourceType) {
		return sekaiDBSyncSettings{}, fmt.Errorf("source_db_type %q is not supported; only postgres is supported", sourceType)
	}
	if !isPostgresDBType(sekaiCfg.DBType) {
		return sekaiDBSyncSettings{}, fmt.Errorf("target sekai db_type %q is not supported; only postgres is supported", sekaiCfg.DBType)
	}

	sourceURL := strings.TrimSpace(syncCfg.SourceDBURL)
	if sourceURL == "" {
		return sekaiDBSyncSettings{}, fmt.Errorf("source_db_url is required")
	}
	targetURL := strings.TrimSpace(sekaiCfg.DBURL)
	if targetURL == "" {
		return sekaiDBSyncSettings{}, fmt.Errorf("sekai.db_url is required")
	}
	if sourceURL == targetURL {
		return sekaiDBSyncSettings{}, fmt.Errorf("source_db_url and sekai.db_url must point to different databases")
	}

	timeout := syncCfg.Timeout
	if timeout <= 0 {
		timeout = defaultSekaiDBSyncTimeout
	}

	pgDumpPath := strings.TrimSpace(syncCfg.PgDumpPath)
	if pgDumpPath == "" {
		pgDumpPath = "pg_dump"
	}
	pgRestorePath := strings.TrimSpace(syncCfg.PgRestorePath)
	if pgRestorePath == "" {
		pgRestorePath = "pg_restore"
	}

	return sekaiDBSyncSettings{
		SourceDBURL:   sourceURL,
		TargetDBURL:   targetURL,
		PgDumpPath:    pgDumpPath,
		PgRestorePath: pgRestorePath,
		Timeout:       timeout,
	}, nil
}

func runSekaiDBRemoteSync(ctx context.Context, cfg sekaiDBSyncSettings) error {
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()

	dumpFile, err := os.CreateTemp("", "haruki-sekai-db-sync-*.dump")
	if err != nil {
		return fmt.Errorf("create temporary dump file: %w", err)
	}
	dumpPath := dumpFile.Name()
	_ = dumpFile.Close()
	defer func() { _ = os.Remove(dumpPath) }()

	// The DSNs carry passwords, and a child's argv is world-readable through
	// ps and /proc/<pid>/cmdline, so each tool gets its connection string
	// without the password and reads the password from a private passfile.
	source, err := splitPGConnPassword(cfg.SourceDBURL)
	if err != nil {
		return fmt.Errorf("source db url: %w", err)
	}
	target, err := splitPGConnPassword(cfg.TargetDBURL)
	if err != nil {
		return fmt.Errorf("target db url: %w", err)
	}

	if err := runPGCommand(runCtx, "pg_dump", cfg.PgDumpPath, source.Password,
		"--format=custom",
		"--no-owner",
		"--no-privileges",
		"--file", dumpPath,
		"--dbname", source.Conn,
	); err != nil {
		return err
	}

	if err := runPGCommand(runCtx, "pg_restore", cfg.PgRestorePath, target.Password,
		"--clean",
		"--if-exists",
		"--no-owner",
		"--no-privileges",
		"--single-transaction",
		"--exit-on-error",
		"--dbname", target.Conn,
		dumpPath,
	); err != nil {
		return err
	}
	return nil
}

// runPGCommand runs a libpq client tool. A non-empty password is written to
// a temporary passfile that only lives for the duration of the command.
func runPGCommand(ctx context.Context, label, path, password string, args ...string) error {
	var passFile string
	if password != "" {
		var err error
		passFile, err = writePGPassFile(password)
		if err != nil {
			return fmt.Errorf("%s: %w", label, err)
		}
		defer func() { _ = os.Remove(passFile) }()
	}
	return runCommand(ctx, label, path, pgChildEnv(passFile), args...)
}

func runCommand(ctx context.Context, label, path string, env []string, args ...string) error {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s failed: %w: %s", label, err, truncateCommandOutput(stderr.String()))
	}
	return nil
}

func isPostgresDBType(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "postgres", "postgresql", "pg":
		return true
	default:
		return false
	}
}

func truncateCommandOutput(output string) string {
	output = strings.TrimSpace(output)
	if output == "" {
		return "<no stderr>"
	}
	const max = 4096
	if len(output) <= max {
		return output
	}
	return output[:max] + "...(truncated)"
}
