package imagecache

import (
	"context"
	"errors"
	"expvar"
	"fmt"
	"regexp"
	"sync"
	"time"

	"haruki-cloud/internal/storage"
	"haruki-cloud/utils/logger"
)

const (
	// AgeLimitPromise is how long users are told a picture is kept at most.
	AgeLimitPromise = 72 * time.Hour
	// ageLimitMaxAge leaves time for a few failed cycles before the promise.
	ageLimitMaxAge     = 69 * time.Hour
	ageLimitInterval   = 30 * time.Minute
	ageLimitFirstDelay = time.Minute
	ageLimitTimeout    = 20 * time.Minute
	ageLimitRowBatch   = 1000
)

// ageLimitMetrics is the expvar "image_cache_age_limit" map (/debug/vars), with
// one map per bucket. last_success_unix standing still means pictures are no longer deleted.
var ageLimitMetrics = expvar.NewMap("image_cache_age_limit")

// ageLimitKey matches the keys Cloud and Drawing give to pictures.
var ageLimitKey = regexp.MustCompile(`^[A-Za-z0-9._-]+(?:/[A-Za-z0-9._-]+)*/([0-9a-f]{64})-[A-Za-z0-9]{1,64}\.(?:jpg|png)$`)

// AgeLimit deletes every picture of a bucket a fixed time after it was stored,
// whether it is still used or not. GC counts from the last use instead and
// keeps what the render index references.
//
// It works from the objects, not from the index, so a picture whose index row
// was never written is found too. It deletes everything old that looks like a
// picture, so the bucket must belong to one image cache alone.
type AgeLimit struct {
	name    string
	metrics *expvar.Map
	index   *PGStore
	objects storage.Store
	log     *logger.Logger
	now     func() time.Time

	mu sync.Mutex
}

// AgeLimitReport is the outcome of one cycle.
type AgeLimitReport struct {
	Objects        int
	DeletedObjects int
	DeletedRows    int
	// Unknown counts old objects that are not pictures; they are left alone.
	Unknown int
	// Oldest is the age of the oldest object that is still there.
	Oldest time.Duration
}

// NewAgeLimit names the bucket in logs and metrics. It needs an index whose writers hold content locks: with them a
// picture that is drawn again never reuses the key of the object just deleted.
func NewAgeLimit(name string, index *PGStore, objects storage.Store, log *logger.Logger) (*AgeLimit, error) {
	if index == nil || objects == nil || objects == storage.Disabled() {
		return nil, errors.New("imagecache: the age limit requires index and objects")
	}
	if !index.lifecycle.Load() {
		return nil, errors.New("imagecache: the age limit requires the content lock protocol (render index schema)")
	}
	if log == nil {
		log = logger.NewLoggerFromGlobal("ImageCacheAgeLimit")
	}
	metrics := new(expvar.Map).Init()
	ageLimitMetrics.Set(name, metrics)
	return &AgeLimit{name: name, metrics: metrics, index: index, objects: objects, log: log, now: time.Now}, nil
}

// Start runs a cycle soon after startup and then every half hour, until ctx is
// cancelled.
func (a *AgeLimit) Start(ctx context.Context) {
	if a == nil {
		return
	}
	a.log.InfoContext(ctx, "image cache age limit started", "bucket", a.name, "max_age", ageLimitMaxAge.String(), "interval", ageLimitInterval.String())
	go func() {
		timer := time.NewTimer(ageLimitFirstDelay)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				_, _ = a.RunOnce(ctx)
				timer.Reset(ageLimitInterval)
			}
		}
	}()
}

// RunOnce performs one cycle. One object that cannot be deleted does not stop
// the others; the next cycle finds it again.
func (a *AgeLimit) RunOnce(ctx context.Context) (AgeLimitReport, error) {
	if a == nil {
		return AgeLimitReport{}, nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	ctx, cancel := context.WithTimeout(storage.WithBackgroundIO(ctx), ageLimitTimeout)
	defer cancel()

	var report AgeLimitReport
	now := a.now()
	cutoff := now.Add(-ageLimitMaxAge)
	err := errors.Join(a.deleteObjects(ctx, now, cutoff, &report), a.deleteRows(ctx, cutoff, &report))

	a.record(report, err, now)
	args := []any{
		"bucket", a.name, "objects", report.Objects, "deleted_objects", report.DeletedObjects, "deleted_rows", report.DeletedRows,
		"unknown_objects", report.Unknown, "oldest", report.Oldest.Round(time.Minute).String(),
	}
	switch {
	case err != nil:
		a.log.ErrorContext(ctx, "image cache age limit cycle failed", append(args, "error", err)...)
	case report.Oldest > AgeLimitPromise:
		a.log.ErrorContext(ctx, "image cache keeps objects longer than promised", args...)
	default:
		a.log.InfoContext(ctx, "image cache age limit cycle", args...)
	}
	return report, err
}

func (a *AgeLimit) deleteObjects(ctx context.Context, now, cutoff time.Time, report *AgeLimitReport) error {
	var old []storage.Object
	err := a.objects.List(ctx, "", func(object storage.Object) error {
		report.Objects++
		if object.ModTime.Before(cutoff) {
			old = append(old, object)
		} else {
			report.Oldest = max(report.Oldest, now.Sub(object.ModTime))
		}
		return nil
	})
	if err != nil {
		// What was listed is old all the same.
		err = fmt.Errorf("imagecache: list objects: %w", err)
	}
	errs := []error{err}
	for _, object := range old {
		if ctx.Err() != nil {
			report.Oldest = max(report.Oldest, now.Sub(object.ModTime))
			errs = append(errs, ctx.Err())
			break
		}
		match := ageLimitKey.FindStringSubmatch(string(object.Key))
		if match == nil {
			report.Unknown++
			report.Oldest = max(report.Oldest, now.Sub(object.ModTime))
			continue
		}
		if err := a.deleteObject(ctx, match[1], object.Key, report); err != nil {
			report.Oldest = max(report.Oldest, now.Sub(object.ModTime))
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// deleteObject removes the index rows first, so that nobody is given the
// address of an object that is gone.
func (a *AgeLimit) deleteObject(ctx context.Context, hash string, key storage.Key, report *AgeLimitReport) error {
	rows, err := a.dropRows(ctx, hash, string(key))
	if err != nil {
		return err
	}
	report.DeletedRows += rows
	if err := a.objects.Delete(ctx, key); err != nil {
		return fmt.Errorf("imagecache: delete an old object: %w", err)
	}
	report.DeletedObjects++
	return nil
}

// deleteRows drops rows that are past the limit and had no object to be found
// by. They also name the player a picture was drawn for.
func (a *AgeLimit) deleteRows(ctx context.Context, cutoff time.Time, report *AgeLimitReport) error {
	// Notes about uploads and deletions that were never finished.
	if _, err := a.index.db.ExecContext(ctx, `DELETE FROM image_cache_object_deletions WHERE queued_at < $1`, cutoff); err != nil {
		return fmt.Errorf("imagecache: old deletion notes: %w", err)
	}
	rows, err := a.index.db.QueryContext(ctx,
		`SELECT hash, cdn_path FROM image_cache_entries WHERE created_at < $1 ORDER BY created_at LIMIT $2`, cutoff, ageLimitRowBatch)
	if err != nil {
		return fmt.Errorf("imagecache: old rows: %w", err)
	}
	defer func() { _ = rows.Close() }()
	type entry struct{ hash, path string }
	var old []entry
	for rows.Next() {
		var e entry
		if err := rows.Scan(&e.hash, &e.path); err != nil {
			return fmt.Errorf("imagecache: old rows: %w", err)
		}
		old = append(old, e)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("imagecache: old rows: %w", err)
	}
	var errs []error
	for _, e := range old {
		dropped, err := a.dropRows(ctx, e.hash, e.path)
		report.DeletedRows += dropped
		if err != nil {
			errs = append(errs, err)
			if ctx.Err() != nil {
				break
			}
		}
	}
	return errors.Join(errs...)
}

// dropRows deletes the entry of (hash, path) and the renders that lead to it.
// An entry that meanwhile names a newer object stays.
func (a *AgeLimit) dropRows(ctx context.Context, hash, path string) (int, error) {
	dropped := 0
	err := a.index.WithContentLock(ctx, hash, func(ctx context.Context, index *PGStore) error {
		for _, query := range []string{
			`DELETE FROM render_cache_index WHERE content_hash = $1 AND EXISTS (SELECT 1 FROM image_cache_entries WHERE hash = $1 AND cdn_path = $2)`,
			`DELETE FROM image_cache_entries WHERE hash = $1 AND cdn_path = $2`,
			`DELETE FROM image_cache_object_deletions WHERE content_hash = $1 AND cdn_path = $2`,
		} {
			result, err := index.executor().ExecContext(ctx, query, hash, path)
			if err != nil {
				return fmt.Errorf("imagecache: delete rows of an old picture: %w", err)
			}
			n, _ := result.RowsAffected()
			dropped += int(n)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return dropped, nil
}

func (a *AgeLimit) record(report AgeLimitReport, err error, now time.Time) {
	a.metrics.Add("cycles", 1)
	a.metrics.Add("deleted_objects", int64(report.DeletedObjects))
	gauges := map[string]int64{
		"last_objects": int64(report.Objects), "last_unknown_objects": int64(report.Unknown),
		"last_oldest_age_seconds": int64(report.Oldest.Seconds()),
	}
	if err != nil {
		a.metrics.Add("failed_cycles", 1)
	} else {
		gauges["last_success_unix"] = now.Unix()
	}
	for name, value := range gauges {
		gauge := new(expvar.Int)
		gauge.Set(value)
		a.metrics.Set(name, gauge)
	}
}
