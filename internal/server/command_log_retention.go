package server

import (
	"context"

	harukiConfig "haruki-cloud/config"
	botDB "haruki-cloud/database/bot"
	"haruki-cloud/internal/bot/commandlogs"
	harukiLogger "haruki-cloud/utils/logger"
)

// startCommandLogRetention starts the daily command_logs retention job on
// writable API nodes. It returns the job (nil when disabled, on a read-only
// node or without a bot DB client); the job stops with ctx.
func startCommandLogRetention(ctx context.Context, cfg harukiConfig.CommandLogRetentionConfig, readOnly bool, client *botDB.Client, log *harukiLogger.Logger) *commandlogs.Retention {
	retentionCfg := commandlogs.Config{
		Days:         cfg.Days,
		Batch:        cfg.Batch,
		BatchPause:   cfg.BatchPause,
		Interval:     cfg.Interval,
		InitialDelay: cfg.InitialDelay,
		ReadOnly:     readOnly,
	}
	switch {
	case !retentionCfg.Enabled():
		log.Info("command log retention disabled (haruki_bot.command_log_retention.days < 0)")
		return nil
	case readOnly:
		log.Info("command log retention skipped on a read-only node")
		return nil
	}
	retention := commandlogs.NewRetention(client, retentionCfg, harukiLogger.NewLoggerFromGlobal("CommandLogRetention"))
	retention.Start(ctx)
	return retention
}
