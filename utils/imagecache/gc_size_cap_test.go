package imagecache

import (
	"context"
	"errors"
	"expvar"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func sizedOrphanRow(rows *sqlmock.Rows, hash, path string, size int64, lastReferenced time.Time) *sqlmock.Rows {
	return rows.AddRow(hash, "pjsk", path, "", BackendGarage, "image/png", size, nil, lastReferenced)
}

func expectRetireAt(mock sqlmock.Sqlmock, hash, key string, cutoff time.Time) {
	expectContentLock(mock, hash)
	mock.ExpectQuery(retireObjectSQL).WithArgs(hash, cutoff, key).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectCommit()
	expectPending(mock, hash, key)
	mock.ExpectExec(finishObjectDeleteSQL).WithArgs(hash, key).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
}

func gcMetric(t *testing.T, name string) int64 {
	t.Helper()
	value, ok := gcMetrics.Get(name).(*expvar.Int)
	if !ok {
		return 0
	}
	return value.Value()
}

func TestGCConfigSizeCapDefaults(t *testing.T) {
	cfg := GCConfig{MaxTotalBytes: -1}.normalized()
	if cfg.MaxTotalBytes != 0 || cfg.SizeCapMinAge != DefaultGCSizeCapMinAge {
		t.Fatalf("defaults = %+v", cfg)
	}
	for _, in := range []time.Duration{time.Minute, time.Hour, entryTouchInterval, 90 * time.Minute} {
		if got := (GCConfig{SizeCapMinAge: in}).normalized().SizeCapMinAge; got != 2*time.Hour {
			t.Fatalf("min age floor for %v = %v, want 2h", in, got)
		}
	}
	// A URL re-emitted by a throttled dedup hit (no last_referenced_at bump)
	// must still be protected by at least the delivery margin.
	if floor := (GCConfig{SizeCapMinAge: time.Nanosecond}).normalized().SizeCapMinAge; floor-entryTouchInterval < time.Hour {
		t.Fatalf("min age floor %v leaves under 1h past the %v touch throttle", floor, entryTouchInterval)
	}
	if got := (GCConfig{SizeCapMinAge: 3 * time.Hour}).normalized().SizeCapMinAge; got != 3*time.Hour {
		t.Fatalf("min age = %v", got)
	}
	var nilStore *PGStore
	if total, err := nilStore.GarageTotalBytes(context.Background()); total != 0 || err != nil {
		t.Fatalf("nil store total = %d, %v", total, err)
	}
}

// Both the candidate SELECT and the retirement DELETE must keep the render
// index guard: the size cap may shorten the retention window but must never
// remove an entry a live render_cache_index row points at.
func TestGCSizeCapKeepsRenderIndexGuard(t *testing.T) {
	const guard = "NOT EXISTS (SELECT 1 FROM render_cache_index r WHERE r.content_hash = e.hash)"
	for name, query := range map[string]string{"select": orphanGarageEntriesSQL, "retire": retireObjectSQL} {
		if !strings.Contains(query, guard) || !strings.Contains(query, "storage_backend = 'garage'") {
			t.Fatalf("%s query lost the live-reference guard:\n%s", name, query)
		}
	}
}

func TestGCSizeCapRetiresOldestUntilUnderCap(t *testing.T) {
	gc, mock, objects, logs := newTestGC(t, GCConfig{ObjectDeleteEnabled: true, Batch: 5, MaxTotalBytes: 10, SizeCapMinAge: 2 * time.Hour})
	objects.Seed(map[string][]byte{"a.png": []byte("aaa"), "b.png": []byte("bbb"), "c.png": []byte("ccc")})
	capCutoff := gcTestNow.Add(-2 * time.Hour)
	recent := gcTestNow.Add(-3 * time.Hour)
	retiredBefore := gcMetric(t, "retired_bytes")

	mock.ExpectQuery(pendingObjectsSQL).WithArgs(gcTestNow, 5).WillReturnRows(sqlmock.NewRows([]string{"content_hash", "cdn_path"}))
	mock.ExpectQuery(expiredRenderKeysSQL).WithArgs(gcTestNow, 5).WillReturnRows(sqlmock.NewRows([]string{"request_key"}))
	mock.ExpectQuery(orphanGarageEntriesSQL).WithArgs(gcRetentionCutoff(30), 5).WillReturnRows(sqlmock.NewRows(orphanColumns))
	mock.ExpectQuery(garageTotalBytesSQL).WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow(int64(16)))
	rows := sqlmock.NewRows(orphanColumns)
	sizedOrphanRow(rows, "a", "a.png", 3, recent.Add(-2*time.Hour))
	sizedOrphanRow(rows, "b", "b.png", 3, recent.Add(-time.Hour))
	sizedOrphanRow(rows, "c", "c.png", 3, recent)
	mock.ExpectQuery(orphanGarageEntriesSQL).WithArgs(capCutoff, 5).WillReturnRows(rows)
	expectRetireAt(mock, "a", "a.png", capCutoff)
	expectRetireAt(mock, "b", "b.png", capCutoff)
	expectNoIdleRenderRows(mock)
	mock.ExpectQuery(countObjectDeletesSQL).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))

	report, err := gc.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if report.TotalBytes != 16 || report.SizeCapExcessBytes != 6 || report.SizeCapEntries != 2 || report.SizeCapBytes != 6 ||
		report.DeletedEntries != 2 || report.DeletedObjects != 2 || report.RetiredBytes != 6 {
		t.Fatalf("report = %+v", report)
	}
	if _, err := objects.Get(context.Background(), "c.png"); err != nil {
		t.Fatalf("entry beyond the excess was deleted: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
	if got := gcMetric(t, "retired_bytes") - retiredBefore; got != 6 {
		t.Fatalf("retired_bytes metric delta = %d", got)
	}
	if got := gcMetric(t, "last_total_bytes"); got != 16 {
		t.Fatalf("last_total_bytes = %d", got)
	}
	if !strings.Contains(logs.String(), "retired_bytes=6") {
		t.Fatalf("cycle log lacks reclaimed bytes:\n%s", logs.String())
	}
}

func TestGCSizeCapDryRunCountsRetentionCandidatesOnce(t *testing.T) {
	gc, mock, objects, _ := newTestGC(t, GCConfig{DryRun: true, ObjectDeleteEnabled: true, Batch: 10, MaxTotalBytes: 10})
	capCutoff := gcTestNow.Add(-DefaultGCSizeCapMinAge)
	mock.ExpectQuery(expiredRenderKeysSQL).WillReturnRows(sqlmock.NewRows([]string{"request_key"}))
	old := sqlmock.NewRows(orphanColumns)
	sizedOrphanRow(old, "old", "old.png", 3, gcRetentionCutoff(31))
	mock.ExpectQuery(orphanGarageEntriesSQL).WithArgs(gcRetentionCutoff(30), 10).WillReturnRows(old)
	mock.ExpectQuery(garageTotalBytesSQL).WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow(int64(20)))
	rows := sqlmock.NewRows(orphanColumns)
	sizedOrphanRow(rows, "old", "old.png", 3, gcRetentionCutoff(31))
	for _, hash := range []string{"a", "b", "c", "d"} {
		sizedOrphanRow(rows, hash, hash+".png", 3, gcRetentionCutoff(2))
	}
	mock.ExpectQuery(orphanGarageEntriesSQL).WithArgs(capCutoff, 10).WillReturnRows(rows)

	expectNoIdleRenderRows(mock)
	report, err := gc.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// 20 total - 10 cap - 3 the retention pass would reclaim = 7 excess,
	// covered by a, b, c; "old" is not counted twice.
	if report.OrphanBytes != 3 || report.SizeCapExcessBytes != 7 || report.SizeCapEntries != 3 || report.SizeCapBytes != 9 ||
		report.DeletedEntries != 0 || report.RetiredBytes != 0 || len(objects.Calls()) != 0 {
		t.Fatalf("report = %+v calls = %v", report, objects.Calls())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestGCSizeCapUnderCapSkipsCandidateQuery(t *testing.T) {
	gc, mock, _, _ := newTestGC(t, GCConfig{DryRun: true, MaxTotalBytes: 100})
	mock.ExpectQuery(expiredRenderKeysSQL).WillReturnRows(sqlmock.NewRows([]string{"request_key"}))
	mock.ExpectQuery(orphanGarageEntriesSQL).WillReturnRows(sqlmock.NewRows(orphanColumns))
	mock.ExpectQuery(garageTotalBytesSQL).WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow(int64(100)))
	expectNoIdleRenderRows(mock)
	report, err := gc.RunOnce(context.Background())
	if err != nil || report.TotalBytes != 100 || report.SizeCapExcessBytes != 0 || report.SizeCapEntries != 0 {
		t.Fatalf("report = %+v err = %v", report, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestGCSizeCapDisabledDoesNotMeasure(t *testing.T) {
	gc, mock, _, _ := newTestGC(t, GCConfig{DryRun: true})
	mock.ExpectQuery(expiredRenderKeysSQL).WillReturnRows(sqlmock.NewRows([]string{"request_key"}))
	mock.ExpectQuery(orphanGarageEntriesSQL).WillReturnRows(sqlmock.NewRows(orphanColumns))
	expectNoIdleRenderRows(mock)
	if _, err := gc.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestGCSizeCapMeasureFailureFailsCycle(t *testing.T) {
	gc, mock, _, _ := newTestGC(t, GCConfig{DryRun: true, MaxTotalBytes: 1})
	failedBefore := gcMetric(t, "failed_cycles")
	mock.ExpectQuery(expiredRenderKeysSQL).WillReturnRows(sqlmock.NewRows([]string{"request_key"}))
	mock.ExpectQuery(orphanGarageEntriesSQL).WillReturnRows(sqlmock.NewRows(orphanColumns))
	mock.ExpectQuery(garageTotalBytesSQL).WillReturnError(errors.New("statement timeout"))
	expectNoIdleRenderRows(mock)
	if _, err := gc.RunOnce(context.Background()); err == nil || !strings.Contains(err.Error(), "garage total bytes") {
		t.Fatalf("err = %v", err)
	}
	if got := gcMetric(t, "failed_cycles") - failedBefore; got != 1 {
		t.Fatalf("failed_cycles delta = %d", got)
	}
}

func TestGCRetentionPassReportsRetiredBytes(t *testing.T) {
	gc, mock, objects, _ := newTestGC(t, GCConfig{ObjectDeleteEnabled: true, Batch: 2})
	objects.Seed(map[string][]byte{"old.png": []byte("old")})
	mock.ExpectQuery(pendingObjectsSQL).WillReturnRows(sqlmock.NewRows([]string{"content_hash", "cdn_path"}))
	mock.ExpectQuery(expiredRenderKeysSQL).WillReturnRows(sqlmock.NewRows([]string{"request_key"}))
	rows := sqlmock.NewRows(orphanColumns)
	sizedOrphanRow(rows, "h", "old.png", 42, gcRetentionCutoff(31))
	mock.ExpectQuery(orphanGarageEntriesSQL).WithArgs(gcRetentionCutoff(30), 2).WillReturnRows(rows)
	expectRetireAt(mock, "h", "old.png", gcRetentionCutoff(30))
	expectNoIdleRenderRows(mock)
	mock.ExpectQuery(countObjectDeletesSQL).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	report, err := gc.RunOnce(context.Background())
	if err != nil || report.OrphanBytes != 42 || report.RetiredBytes != 42 || report.DeletedObjects != 1 {
		t.Fatalf("report = %+v err = %v", report, err)
	}
}
