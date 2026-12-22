package imagecache

import (
	"context"
	"database/sql"
	"errors"
	"expvar"
	"fmt"
	"sync"
	"time"

	"haruki-cloud/internal/storage"
	"haruki-cloud/utils/logger"
)

// GC defaults (addendum A6).
const (
	DefaultGCInterval            = time.Hour
	DefaultGCBatch               = 500
	DefaultGCObjectRetentionDays = 30
	// DefaultGCSizeCapMinAge protects recently referenced rows from the size
	// cap: their URLs were just sent and bots may still be fetching them.
	DefaultGCSizeCapMinAge = 24 * time.Hour
	// DefaultGCStoreRefRetention is how long an unreferenced store-ref row
	// (a per-user render Cloud asked Drawing not to cache) is kept after its
	// last reference: its URL only has to outlive the bot's delivery.
	DefaultGCStoreRefRetention = 72 * time.Hour
	// MinGCStoreRefRetention is the floor of a positive StoreRefRetention:
	// a just-sent store-ref URL always gets at least an hour to be fetched.
	MinGCStoreRefRetention = time.Hour
	// minGCSizeCapMinAge keeps a delivery margin above the client's
	// last_referenced_at touch throttle: a dedup hit inside entryTouchInterval
	// re-emits the URL without bumping the row, so the effective protection is
	// SizeCapMinAge - entryTouchInterval and must stay positive.
	minGCSizeCapMinAge = entryTouchInterval + gcSizeCapDeliveryMargin
	// gcSizeCapDeliveryMargin is the minimum time a just-sent URL survives the
	// size cap even when its touch was throttled.
	gcSizeCapDeliveryMargin = time.Hour
	gcSampleKeys            = 10
)

// gcMetrics is the expvar "image_cache_gc" map (diagnostics /debug/vars):
// cumulative counters across cycles plus last-cycle gauges.
var gcMetrics = expvar.NewMap("image_cache_gc")

// GCConfig is the image_cache.gc_* block. Zero Interval, Batch,
// ObjectRetentionDays and SizeCapMinAge select the defaults.
type GCConfig struct {
	Enabled bool
	DryRun  bool
	// Enable only after every content writer implements ContentLockSQL.
	ObjectDeleteEnabled bool
	Interval            time.Duration
	Batch               int
	ObjectRetentionDays int
	// MaxTotalBytes caps the summed size_bytes of garage rows; <= 0 disables
	// the cap. Over the cap, unreferenced rows still inside the retention
	// window but last referenced before SizeCapMinAge are retired
	// oldest-first until the excess is covered (at most Batch per cycle).
	// Rows referenced by render_cache_index are never candidates.
	MaxTotalBytes int64
	// SizeCapMinAge is clamped to at least entryTouchInterval plus a 1h
	// delivery margin (2h); the effective protection for a just-sent URL is
	// SizeCapMinAge minus the 1h touch throttle.
	SizeCapMinAge time.Duration
	// StoreRefRetention is the retention of unreferenced store-ref rows
	// (retention_class = store_ref). 0 selects DefaultGCStoreRefRetention, a
	// positive value is raised to MinGCStoreRefRetention, a negative value
	// turns the store-ref pass off (those rows then follow
	// ObjectRetentionDays). A value at or above the object retention adds
	// nothing.
	StoreRefRetention time.Duration
}

func (c GCConfig) normalized() GCConfig {
	if c.Interval <= 0 {
		c.Interval = DefaultGCInterval
	}
	if c.Batch <= 0 {
		c.Batch = DefaultGCBatch
	}
	if c.ObjectRetentionDays <= 0 {
		c.ObjectRetentionDays = DefaultGCObjectRetentionDays
	}
	c.Batch = min(c.Batch, 1000)
	if c.MaxTotalBytes < 0 {
		c.MaxTotalBytes = 0
	}
	if c.SizeCapMinAge <= 0 {
		c.SizeCapMinAge = DefaultGCSizeCapMinAge
	}
	c.SizeCapMinAge = max(c.SizeCapMinAge, minGCSizeCapMinAge)
	switch {
	case c.StoreRefRetention == 0:
		c.StoreRefRetention = DefaultGCStoreRefRetention
	case c.StoreRefRetention < 0:
		c.StoreRefRetention = -1
	default:
		c.StoreRefRetention = max(c.StoreRefRetention, MinGCStoreRefRetention)
	}
	return c
}

// storeRefPass reports whether the store-ref pass runs.
func (c GCConfig) storeRefPass() bool {
	return c.StoreRefRetention > 0
}

// GCReport summarises one GC cycle.
type GCReport struct {
	ExpiredRenderRows int
	DeletedRenderRows int
	// IdleRenderRows counts render index rows without an expiry that were
	// unused for the object retention window; DeletedIdleRenderRows the ones
	// deleted.
	IdleRenderRows        int
	DeletedIdleRenderRows int
	// StoreRefEntries / StoreRefBytes describe the unreferenced store-ref rows
	// past StoreRefRetention; DeletedStoreRefEntries the ones retired (also
	// counted in DeletedEntries and RetiredBytes).
	StoreRefEntries        int
	StoreRefBytes          int64
	DeletedStoreRefEntries int
	OrphanEntries          int
	DeletedEntries         int
	DeletedObjects         int
	ObjectLeaks            int
	RetriedObjectDeletes   int
	PendingObjectDeletes   int
	// SkippedLiveObjectDeletes counts object deletes dropped because a live
	// row records the same cdn_path again (the bytes were re-stored).
	SkippedLiveObjectDeletes int
	// OrphanBytes sums size_bytes of the retention-window candidates.
	OrphanBytes int64
	// RetiredBytes sums size_bytes of rows retired this cycle (both passes);
	// their objects are deleted now or owed in the durable outbox.
	RetiredBytes int64
	// TotalBytes is the summed size_bytes of garage rows measured after the
	// retention pass; only measured when MaxTotalBytes is set.
	TotalBytes int64
	// SizeCapExcessBytes is how far TotalBytes exceeded the cap (after the
	// dry-run retention estimate); SizeCapEntries/SizeCapBytes describe the
	// oldest-first candidates chosen to cover it.
	SizeCapExcessBytes int64
	SizeCapEntries     int
	SizeCapBytes       int64
	DryRun             bool
}

// GC collects the render index and its garage objects. It deletes index rows
// first and objects second (C6): phase 1 drops expired render_cache_index
// rows, phase 2 drops unreferenced garage image_cache_entries rows older than
// the retention window and then their recorded cdn_path objects, phase 3
// does the same for store-ref rows past the shorter store-ref retention,
// phase 4 enforces the size cap, and phase 5 drops render_cache_index rows
// that never expire and were unused for the retention window. Phase 5 runs
// last so a row a lookup returned just before its delete keeps its object
// for at least one more interval: the next cycle collects the content.
type GC struct {
	index   *PGStore
	objects storage.Store
	cfg     GCConfig
	log     *logger.Logger
	now     func() time.Time

	mu sync.Mutex
}

// pendingObjectDelete is an object delete owed for a collected row.
type pendingObjectDelete struct {
	Hash string
	Key  storage.Key
}

// NewGC returns nil when GC is disabled or the index is unavailable. A nil
// objects store is treated as Disabled.
func NewGC(index *PGStore, objects storage.Store, cfg GCConfig, log *logger.Logger) *GC {
	if !cfg.Enabled || index == nil {
		return nil
	}
	if objects == nil {
		objects = storage.Disabled()
	}
	if log == nil {
		log = logger.NewLoggerFromGlobal("ImageCacheGC")
	}
	if cfg.StoreRefRetention > 0 && cfg.StoreRefRetention < MinGCStoreRefRetention {
		log.Warn("image cache gc store-ref retention raised to the minimum",
			"configured", cfg.StoreRefRetention.String(), "minimum", MinGCStoreRefRetention.String())
	}
	return &GC{index: index, objects: objects, cfg: cfg.normalized(), log: log, now: time.Now}
}

// Start runs a cycle every Interval (the first after one Interval) until ctx
// is cancelled.
func (g *GC) Start(ctx context.Context) {
	if g == nil {
		return
	}
	ticker := time.NewTicker(g.cfg.Interval)
	g.log.InfoContext(ctx, "image cache gc started",
		"interval", g.cfg.Interval.String(), "dry_run", g.cfg.DryRun,
		"object_delete_enabled", g.cfg.ObjectDeleteEnabled,
		"batch", g.cfg.Batch, "object_retention_days", g.cfg.ObjectRetentionDays,
		"max_total_bytes", g.cfg.MaxTotalBytes, "size_cap_min_age", g.cfg.SizeCapMinAge.String(),
		"store_ref_retention", g.cfg.StoreRefRetention.String(), "store_ref_classes", g.index.RetentionClasses())
	go func() {
		defer ticker.Stop()
		g.loop(ctx, ticker.C)
	}()
}

func (g *GC) loop(ctx context.Context, ticks <-chan time.Time) {
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-ticks:
			if !ok {
				return
			}
			_, _ = g.RunOnce(ctx)
		}
	}
}

// RunOnce performs one cycle and logs one summary line. Dry-run performs the
// SELECTs only. Errors from each phase are joined; a failing phase does not
// stop the next one.
func (g *GC) RunOnce(ctx context.Context) (GCReport, error) {
	if g == nil {
		return GCReport{}, nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	ctx = storage.WithBackgroundIO(ctx)
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	report := GCReport{DryRun: g.cfg.DryRun}
	now := g.now()
	seen := make(map[string]struct{})
	err := errors.Join(
		g.retryPending(ctx, &report),
		g.collectRenderRows(ctx, now, &report),
		g.collectEntries(ctx, now, &report, seen),
		g.collectStoreRefEntries(ctx, now, &report, seen),
		g.collectSizeCap(ctx, now, &report, seen),
		g.collectIdleRenderRows(ctx, now, &report),
	)
	if g.cfg.ObjectDeleteEnabled && !g.cfg.DryRun {
		var pending int
		countErr := g.index.executor().QueryRowContext(ctx, countObjectDeletesSQL).Scan(&pending)
		err = errors.Join(err, countErr)
		report.PendingObjectDeletes = pending
	}
	args := []any{
		"dry_run", report.DryRun,
		"expired_render_rows", report.ExpiredRenderRows, "deleted_render_rows", report.DeletedRenderRows,
		"idle_render_rows", report.IdleRenderRows, "deleted_idle_render_rows", report.DeletedIdleRenderRows,
		"store_ref_entries", report.StoreRefEntries, "store_ref_bytes", report.StoreRefBytes,
		"deleted_store_ref_entries", report.DeletedStoreRefEntries,
		"orphan_entries", report.OrphanEntries, "deleted_entries", report.DeletedEntries,
		"deleted_objects", report.DeletedObjects, "object_leaks", report.ObjectLeaks,
		"retried_object_deletes", report.RetriedObjectDeletes, "pending_object_deletes", report.PendingObjectDeletes,
		"skipped_live_object_deletes", report.SkippedLiveObjectDeletes,
		"orphan_bytes", report.OrphanBytes, "retired_bytes", report.RetiredBytes,
	}
	if g.cfg.MaxTotalBytes > 0 {
		args = append(args, "max_total_bytes", g.cfg.MaxTotalBytes, "total_bytes", report.TotalBytes,
			"size_cap_excess_bytes", report.SizeCapExcessBytes, "size_cap_entries", report.SizeCapEntries,
			"size_cap_bytes", report.SizeCapBytes)
	}
	recordGCMetrics(report, err, now)
	if err != nil {
		g.log.ErrorContext(ctx, "image cache gc cycle failed", append(args, "error", err)...)
		return report, err
	}
	g.log.InfoContext(ctx, "image cache gc cycle", args...)
	return report, nil
}

// retryPending reads a bounded durable batch. Failed work survives restarts;
// the next cycle does not re-scan the entire outstanding deletion queue.
func (g *GC) retryPending(ctx context.Context, report *GCReport) error {
	if g.cfg.DryRun || !g.cfg.ObjectDeleteEnabled {
		return nil
	}
	if g.objects == storage.Disabled() {
		return storage.ErrNotConfigured
	}
	if !g.index.lifecycle.Load() {
		return errors.New("imagecache: object deletion requires initialized content lock protocol")
	}
	pending, err := g.index.pendingObjects(ctx, g.now(), g.cfg.Batch)
	if err != nil {
		return err
	}
	var errs []error
	for _, owed := range pending {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(errs, err)...)
		}
		if err := g.deletePending(ctx, owed, report, true); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// deletePending runs only after the retirement transaction committed. A crash
// after Delete leaves an idempotent outbox retry, never a resurrected index row.
func (g *GC) deletePending(ctx context.Context, owed pendingObjectDelete, report *GCReport, retry bool) error {
	return g.index.WithContentLock(ctx, owed.Hash, func(ctx context.Context, index *PGStore) error {
		var one int
		err := index.executor().QueryRowContext(ctx, pendingObjectSQL, owed.Hash, string(owed.Key)).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		live, err := index.LiveEntryPaths(ctx, []string{owed.Hash})
		if err != nil {
			return err
		}
		if _, exists := live[liveEntryKey(owed.Hash, string(owed.Key))]; exists {
			_, err := index.executor().ExecContext(ctx, finishObjectDeleteSQL, owed.Hash, string(owed.Key))
			if err == nil {
				report.SkippedLiveObjectDeletes++
			}
			return err
		}
		key, err := storage.CleanKey(string(owed.Key))
		if err == nil {
			err = g.objects.Delete(ctx, key)
		}
		if err != nil && (errors.Is(err, storage.ErrNotConfigured) || !errors.Is(err, storage.ErrNotExist)) {
			report.ObjectLeaks++
			g.log.WarnContext(ctx, "image cache gc object delete failed; retained in durable queue", "error", err)
			_, err = index.executor().ExecContext(ctx, retryObjectDeleteSQL, owed.Hash, string(owed.Key))
			return err
		}
		if _, err := index.executor().ExecContext(ctx, finishObjectDeleteSQL, owed.Hash, string(owed.Key)); err != nil {
			return err
		}
		if retry {
			report.RetriedObjectDeletes++
		} else {
			report.DeletedObjects++
		}
		return nil
	})
}

func (g *GC) collectRenderRows(ctx context.Context, now time.Time, report *GCReport) error {
	keys, err := g.index.ExpiredRenderKeys(ctx, now, g.cfg.Batch)
	if err != nil {
		return err
	}
	report.ExpiredRenderRows = len(keys)
	if g.cfg.DryRun {
		g.log.InfoContext(ctx, "image cache gc dry run: expired render rows",
			"count", len(keys), "sample", sampleStrings(keys))
		return nil
	}
	deleted, err := g.index.DeleteExpiredRender(ctx, keys, now)
	report.DeletedRenderRows = int(deleted)
	return err
}

// collectIdleRenderRows drops render index rows that never expire (written by
// binaries whose rules had an infinite TTL) once no lookup touched them for
// the object retention window. Their content then ages out like any orphan.
func (g *GC) collectIdleRenderRows(ctx context.Context, now time.Time, report *GCReport) error {
	cutoff := g.retentionCutoff(now)
	keys, err := g.index.IdleNeverExpiringRenderKeys(ctx, cutoff, g.cfg.Batch)
	if err != nil {
		return err
	}
	report.IdleRenderRows = len(keys)
	if g.cfg.DryRun {
		g.log.InfoContext(ctx, "image cache gc dry run: idle never-expiring render rows",
			"count", len(keys), "idle_cutoff", cutoff, "sample", sampleStrings(keys))
		return nil
	}
	deleted, err := g.index.DeleteIdleNeverExpiringRender(ctx, keys, cutoff)
	report.DeletedIdleRenderRows = int(deleted)
	return err
}

func (g *GC) retentionCutoff(now time.Time) time.Time {
	return now.Add(-time.Duration(g.cfg.ObjectRetentionDays) * 24 * time.Hour)
}

// collectStoreRefEntries retires unreferenced store-ref rows last referenced
// before now-StoreRefRetention. A row a render index row references, or one
// a default-retention holder adopted (retention_class cleared), is never
// retired here.
func (g *GC) collectStoreRefEntries(ctx context.Context, now time.Time, report *GCReport, seen map[string]struct{}) error {
	if !g.cfg.storeRefPass() || !g.index.RetentionClasses() {
		return nil
	}
	cutoff := now.Add(-g.cfg.StoreRefRetention)
	if !cutoff.After(g.retentionCutoff(now)) {
		// The retention pass already covers everything this one would.
		return nil
	}
	found, err := g.index.StoreRefEntries(ctx, cutoff, g.cfg.Batch)
	if err != nil {
		return err
	}
	entries := make([]ImageEntry, 0, len(found))
	for _, entry := range found {
		if _, dup := seen[entry.Hash]; dup {
			continue
		}
		seen[entry.Hash] = struct{}{}
		entries = append(entries, entry)
		report.StoreRefBytes += entry.SizeBytes
	}
	report.StoreRefEntries = len(entries)
	if !g.deleting() {
		g.log.InfoContext(ctx, "image cache gc dry run: store-ref entries",
			"count", len(entries), "bytes", report.StoreRefBytes, "store_ref_cutoff", cutoff,
			"sample", sampleEntryPaths(entries), "object_delete_enabled", g.cfg.ObjectDeleteEnabled)
		return nil
	}
	if len(entries) == 0 {
		return nil
	}
	before := report.DeletedEntries
	err = g.retireEntries(ctx, entries, cutoff, true, report)
	report.DeletedStoreRefEntries = report.DeletedEntries - before
	return err
}

func (g *GC) collectEntries(ctx context.Context, now time.Time, report *GCReport, seen map[string]struct{}) error {
	cutoff := g.retentionCutoff(now)
	entries, err := g.index.OrphanGarageEntries(ctx, cutoff, g.cfg.Batch)
	if err != nil {
		return err
	}
	report.OrphanEntries = len(entries)
	for _, entry := range entries {
		seen[entry.Hash] = struct{}{}
		report.OrphanBytes += entry.SizeBytes
	}
	if !g.deleting() {
		g.log.InfoContext(ctx, "image cache gc dry run: orphan garage entries",
			"count", len(entries), "bytes", report.OrphanBytes, "retention_cutoff", cutoff,
			"sample", sampleEntryPaths(entries), "object_delete_enabled", g.cfg.ObjectDeleteEnabled)
		return nil
	}
	return g.retireEntries(ctx, entries, cutoff, false, report)
}

// collectSizeCap enforces MaxTotalBytes after the retention pass. It only
// retires rows the retention pass would retire with a later cutoff: garage,
// unreferenced by render_cache_index and last referenced before
// now-SizeCapMinAge. retireObjectSQL re-applies that predicate under the
// content lock, so a row re-referenced since the SELECT survives.
func (g *GC) collectSizeCap(ctx context.Context, now time.Time, report *GCReport, seen map[string]struct{}) error {
	if g.cfg.MaxTotalBytes <= 0 {
		return nil
	}
	total, err := g.index.GarageTotalBytes(ctx)
	if err != nil {
		return err
	}
	report.TotalBytes = total
	excess := total - g.cfg.MaxTotalBytes
	if !g.deleting() {
		// Nothing was retired; assume the retention passes would have been.
		excess -= report.OrphanBytes + report.StoreRefBytes
	}
	if excess <= 0 {
		return nil
	}
	report.SizeCapExcessBytes = excess
	cutoff := now.Add(-g.cfg.SizeCapMinAge)
	entries, err := g.index.OrphanGarageEntries(ctx, cutoff, g.cfg.Batch)
	if err != nil {
		return err
	}
	candidates := make([]ImageEntry, 0, len(entries))
	for _, entry := range entries {
		if report.SizeCapBytes >= excess {
			break
		}
		if _, dup := seen[entry.Hash]; dup {
			continue
		}
		candidates = append(candidates, entry)
		report.SizeCapBytes += entry.SizeBytes
	}
	report.SizeCapEntries = len(candidates)
	if report.SizeCapBytes < excess && len(entries) < g.cfg.Batch {
		// Every eligible row is already a candidate: the rest of the excess
		// is referenced by the render index or younger than min_age.
		g.log.WarnContext(ctx, "image cache gc size cap not reachable",
			"total_bytes", total, "max_total_bytes", g.cfg.MaxTotalBytes, "excess_bytes", excess,
			"candidate_bytes", report.SizeCapBytes, "min_age", g.cfg.SizeCapMinAge.String(), "batch", g.cfg.Batch)
	}
	if !g.deleting() {
		g.log.InfoContext(ctx, "image cache gc dry run: size cap entries",
			"count", len(candidates), "bytes", report.SizeCapBytes, "excess_bytes", excess,
			"min_age_cutoff", cutoff, "sample", sampleEntryPaths(candidates), "object_delete_enabled", g.cfg.ObjectDeleteEnabled)
		return nil
	}
	if len(candidates) == 0 {
		return nil
	}
	return g.retireEntries(ctx, candidates, cutoff, false, report)
}

// deleting reports whether this collector performs physical deletes.
func (g *GC) deleting() bool {
	return !g.cfg.DryRun && g.cfg.ObjectDeleteEnabled
}

// retireEntries retires each entry under its content lock with the given
// cutoff (and, for storeRefOnly, only while it is still a store-ref row),
// then deletes (or queues) its object.
func (g *GC) retireEntries(ctx context.Context, entries []ImageEntry, cutoff time.Time, storeRefOnly bool, report *GCReport) error {
	if g.objects == storage.Disabled() {
		return storage.ErrNotConfigured
	}
	if !g.index.lifecycle.Load() {
		return errors.New("imagecache: object deletion requires initialized content lock protocol")
	}
	var errs []error
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(errs, err)...)
		}
		if err := g.collectEntry(ctx, entry, cutoff, storeRefOnly, report); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// collectEntry durably retires ownership first. A writer may acquire the same
// hash lock between these transactions; deletePending then keeps its object.
func (g *GC) collectEntry(ctx context.Context, entry ImageEntry, cutoff time.Time, storeRefOnly bool, report *GCReport) error {
	if g.objects == storage.Disabled() {
		return storage.ErrNotConfigured
	}
	if !g.cfg.ObjectDeleteEnabled || !g.index.lifecycle.Load() {
		return errors.New("imagecache: object deletion protocol not enabled")
	}
	var deleted int64
	err := g.index.WithContentLock(ctx, entry.Hash, func(ctx context.Context, index *PGStore) error {
		var err error
		deleted, err = index.retireObject(ctx, entry, cutoff, storeRefOnly)
		return err
	})
	if err != nil || deleted == 0 {
		return err
	}
	report.DeletedEntries += int(deleted)
	report.RetiredBytes += entry.SizeBytes
	owed := pendingObjectDelete{Hash: entry.Hash, Key: storage.Key(entry.CDNPath)}
	if err := g.deletePending(ctx, owed, report, false); err != nil {
		return fmt.Errorf("imagecache: durable object delete: %w", err)
	}
	return nil
}

func sampleStrings(values []string) []string {
	return values[:min(len(values), gcSampleKeys)]
}

func sampleEntryPaths(entries []ImageEntry) []string {
	sample := make([]string, 0, min(len(entries), gcSampleKeys))
	for _, entry := range entries[:min(len(entries), gcSampleKeys)] {
		sample = append(sample, entry.CDNPath)
	}
	return sample
}

// recordGCMetrics folds one cycle into the expvar map. Counters accumulate;
// last_* entries are gauges of the latest cycle.
func recordGCMetrics(report GCReport, err error, now time.Time) {
	gcMetrics.Add("cycles", 1)
	if err != nil {
		gcMetrics.Add("failed_cycles", 1)
	}
	gcMetrics.Add("deleted_render_rows", int64(report.DeletedRenderRows))
	gcMetrics.Add("deleted_idle_render_rows", int64(report.DeletedIdleRenderRows))
	gcMetrics.Add("deleted_store_ref_entries", int64(report.DeletedStoreRefEntries))
	gcMetrics.Add("deleted_entries", int64(report.DeletedEntries))
	gcMetrics.Add("deleted_objects", int64(report.DeletedObjects))
	gcMetrics.Add("retried_object_deletes", int64(report.RetriedObjectDeletes))
	gcMetrics.Add("object_leaks", int64(report.ObjectLeaks))
	gcMetrics.Add("retired_bytes", report.RetiredBytes)
	setGCGauge("last_cycle_unix", now.Unix())
	setGCGauge("last_orphan_entries", int64(report.OrphanEntries))
	setGCGauge("last_orphan_bytes", report.OrphanBytes)
	setGCGauge("last_idle_render_rows", int64(report.IdleRenderRows))
	setGCGauge("last_store_ref_entries", int64(report.StoreRefEntries))
	setGCGauge("last_store_ref_bytes", report.StoreRefBytes)
	setGCGauge("last_pending_object_deletes", int64(report.PendingObjectDeletes))
	setGCGauge("last_total_bytes", report.TotalBytes)
	setGCGauge("last_size_cap_excess_bytes", report.SizeCapExcessBytes)
}

func setGCGauge(name string, value int64) {
	gauge := new(expvar.Int)
	gauge.Set(value)
	gcMetrics.Set(name, gauge)
}
