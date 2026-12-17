// Package commandlogs owns the lifecycle of the haruki_bot command_logs table
// after the bot auth telemetry writer inserts a row: today only retention.
package commandlogs

import (
	"context"
	"errors"
	"expvar"
	"time"

	botDB "haruki-cloud/database/bot"
	"haruki-cloud/database/bot/commandlog"
	"haruki-cloud/internal/cluster"
	"haruki-cloud/utils/logger"
)

// Retention defaults. DefaultRetentionDays keeps half a year of history: the
// table has no application reader, and the readers that exist are operators
// looking up a bot's recent users and incident forensics that correlate a
// uid across bots over months.
const (
	DefaultRetentionDays = 180
	DefaultBatch         = 5000
	MaxBatch             = 10000
	// MaxRetentionDays caps days so the cutoff arithmetic cannot overflow
	// time.Duration (about 292 years) and land in the future.
	MaxRetentionDays    = 36500
	DefaultBatchPause   = time.Second
	DefaultInterval     = 24 * time.Hour
	DefaultInitialDelay = 10 * time.Minute
	// batchTimeout bounds one SELECT + DELETE round.
	batchTimeout = 30 * time.Second
)

// metrics is the expvar "command_log_retention" map (diagnostics
// /debug/vars): cumulative counters across runs plus last-run gauges.
var metrics = expvar.NewMap("command_log_retention")

// Config configures the retention job. Zero values select the defaults;
// Days < 0 disables the job.
type Config struct {
	Days         int
	Batch        int
	BatchPause   time.Duration
	Interval     time.Duration
	InitialDelay time.Duration
	// ReadOnly is node.read_only: a read-only node never deletes.
	ReadOnly bool
}

// Enabled reports whether the job should run at all.
func (c Config) Enabled() bool {
	return c.Days >= 0
}

func (c Config) normalized() Config {
	if c.Days == 0 {
		c.Days = DefaultRetentionDays
	}
	c.Days = min(c.Days, MaxRetentionDays)
	if c.Batch <= 0 {
		c.Batch = DefaultBatch
	}
	c.Batch = min(c.Batch, MaxBatch)
	if c.BatchPause <= 0 {
		c.BatchPause = DefaultBatchPause
	}
	if c.Interval <= 0 {
		c.Interval = DefaultInterval
	}
	if c.InitialDelay <= 0 {
		c.InitialDelay = DefaultInitialDelay
	}
	return c
}

// Report summarises one run.
type Report struct {
	Cutoff  time.Time
	Deleted int
	Batches int
}

// Retention deletes command_logs rows older than the retention window.
type Retention struct {
	client *botDB.Client
	cfg    Config
	log    *logger.Logger
	now    func() time.Time
	sleep  func(context.Context, time.Duration) error
}

// NewRetention returns nil when the job is disabled, the node is read-only
// or there is no client; a nil *Retention is safe to Start and RunOnce.
func NewRetention(client *botDB.Client, cfg Config, log *logger.Logger) *Retention {
	if client == nil || !cfg.Enabled() || cluster.EnsureWritable(cfg.ReadOnly) != nil {
		return nil
	}
	if log == nil {
		log = logger.NewLoggerFromGlobal("CommandLogRetention")
	}
	return &Retention{client: client, cfg: cfg.normalized(), log: log, now: time.Now, sleep: sleepContext}
}

// Start runs the first cycle after InitialDelay and then one every Interval
// until ctx is cancelled.
func (r *Retention) Start(ctx context.Context) {
	if r == nil {
		return
	}
	r.log.InfoContext(ctx, "command log retention started",
		"days", r.cfg.Days, "batch", r.cfg.Batch, "batch_pause", r.cfg.BatchPause.String(),
		"interval", r.cfg.Interval.String(), "initial_delay", r.cfg.InitialDelay.String())
	go r.loop(ctx)
}

func (r *Retention) loop(ctx context.Context) {
	timer := time.NewTimer(r.cfg.InitialDelay)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			_, _ = r.RunOnce(ctx)
			timer.Reset(r.cfg.Interval)
		}
	}
}

// RunOnce deletes every row older than the cutoff, oldest first, Batch rows
// per statement with BatchPause between statements, and logs one summary.
// Cancelling ctx stops it between or inside batches; rows already deleted
// stay deleted and the next run continues from the oldest remaining row.
func (r *Retention) RunOnce(ctx context.Context) (Report, error) {
	if r == nil {
		return Report{}, nil
	}
	start := r.now()
	report := Report{Cutoff: start.Add(-time.Duration(r.cfg.Days) * 24 * time.Hour)}
	err := r.run(ctx, &report)
	elapsed := r.now().Sub(start)
	record(report, err, start, elapsed)
	args := []any{"deleted_rows", report.Deleted, "batches", report.Batches,
		"cutoff", report.Cutoff.UTC().Format(time.RFC3339), "duration_ms", elapsed.Milliseconds()}
	switch {
	case err == nil:
		r.log.InfoContext(ctx, "command log retention run finished", args...)
	case errors.Is(err, context.Canceled):
		r.log.InfoContext(ctx, "command log retention run cancelled", args...)
	default:
		r.log.WarnContext(ctx, "command log retention run failed", append(args, "error", err)...)
	}
	return report, err
}

func (r *Retention) run(ctx context.Context, report *Report) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		selected, n, err := r.deleteBatch(ctx, report.Cutoff)
		if err != nil {
			return err
		}
		report.Batches++
		report.Deleted += n
		metrics.Add("deleted_rows", int64(n))
		// Stop on the selected count: another writable node deleting the
		// same rows shrinks n without the backlog being done.
		if selected < r.cfg.Batch {
			return nil
		}
		if err := r.sleep(ctx, r.cfg.BatchPause); err != nil {
			return err
		}
	}
}

// deleteBatch removes up to Batch of the oldest rows created before cutoff.
// The id lookup walks the created_at index; the delete hits the primary key.
// Two statements instead of DELETE ... WHERE id IN (SELECT ... LIMIT n)
// because MySQL rejects LIMIT inside an IN subquery; command_logs is
// append-only, so only a concurrent retention run can change the rows
// between the two. It returns the ids selected and the rows deleted.
func (r *Retention) deleteBatch(ctx context.Context, cutoff time.Time) (selected, deleted int, err error) {
	ctx, cancel := context.WithTimeout(ctx, batchTimeout)
	defer cancel()
	ids, err := r.client.CommandLog.Query().
		Where(commandlog.CreatedAtLT(cutoff)).
		Order(commandlog.ByCreatedAt()).
		Limit(r.cfg.Batch).
		IDs(ctx)
	if err != nil || len(ids) == 0 {
		return 0, 0, err
	}
	deleted, err = r.client.CommandLog.Delete().Where(commandlog.IDIn(ids...)).Exec(ctx)
	return len(ids), deleted, err
}

func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func record(report Report, err error, start time.Time, elapsed time.Duration) {
	metrics.Add("runs", 1)
	if err != nil && !errors.Is(err, context.Canceled) {
		metrics.Add("failed_runs", 1)
	}
	setGauge("last_run_unix", start.Unix())
	setGauge("last_cutoff_unix", report.Cutoff.Unix())
	setGauge("last_deleted_rows", int64(report.Deleted))
	setGauge("last_batches", int64(report.Batches))
	setGauge("last_duration_ms", elapsed.Milliseconds())
}

func setGauge(name string, value int64) {
	gauge := new(expvar.Int)
	gauge.Set(value)
	metrics.Set(name, gauge)
}
