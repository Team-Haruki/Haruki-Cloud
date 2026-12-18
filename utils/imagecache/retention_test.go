package imagecache

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"haruki-cloud/internal/storage"
	"haruki-cloud/internal/storage/storagetest"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestGCConfigStoreRefRetention(t *testing.T) {
	cases := []struct {
		in, want time.Duration
		pass     bool
	}{
		{0, DefaultGCStoreRefRetention, true},
		{time.Second, MinGCStoreRefRetention, true},
		{59 * time.Minute, MinGCStoreRefRetention, true},
		{time.Hour, time.Hour, true},
		{6 * time.Hour, 6 * time.Hour, true},
		{-time.Second, -1, false},
	}
	for _, tc := range cases {
		got := GCConfig{StoreRefRetention: tc.in}.normalized()
		if got.StoreRefRetention != tc.want || got.storeRefPass() != tc.pass {
			t.Fatalf("StoreRefRetention %v -> %v (pass %v), want %v (pass %v)", tc.in, got.StoreRefRetention, got.storeRefPass(), tc.want, tc.pass)
		}
	}
	if DefaultGCStoreRefRetention != 72*time.Hour || MinGCStoreRefRetention != time.Hour {
		t.Fatalf("defaults = %v / %v", DefaultGCStoreRefRetention, MinGCStoreRefRetention)
	}
}

func TestNewGCWarnsWhenStoreRefRetentionIsRaised(t *testing.T) {
	_, _, _, logs := newTestGC(t, GCConfig{StoreRefRetention: 10 * time.Minute})
	if !strings.Contains(logs.String(), "store-ref retention raised to the minimum") {
		t.Fatalf("no clamp warning:\n%s", logs.String())
	}
	gc, _, _, logs := newTestGC(t, GCConfig{StoreRefRetention: 2 * time.Hour})
	if strings.Contains(logs.String(), "raised") || gc.cfg.StoreRefRetention != 2*time.Hour {
		t.Fatalf("cfg = %v, logs:\n%s", gc.cfg.StoreRefRetention, logs.String())
	}
}

// The store-ref pass may only shorten the retention of rows nothing else
// holds: both its SELECT and its retirement keep the render index guard and
// the class predicate, re-checked under the content lock.
func TestStoreRefQueriesKeepTheLongestHolderGuards(t *testing.T) {
	const guard = "NOT EXISTS (SELECT 1 FROM render_cache_index r WHERE r.content_hash = e.hash)"
	for name, query := range map[string]string{"select": storeRefEntriesSQL, "retire": retireStoreRefObjectSQL} {
		if !strings.Contains(query, guard) || !strings.Contains(query, "storage_backend = 'garage'") ||
			!strings.Contains(query, "retention_class = 'store_ref'") {
			t.Fatalf("%s query lost a guard:\n%s", name, query)
		}
	}
	if !strings.Contains(insertRetentionSQL, "WHEN image_cache_entries.retention_class IS NULL OR EXCLUDED.retention_class IS NULL THEN NULL") {
		t.Fatalf("insert lost the longest-holder rule:\n%s", insertRetentionSQL)
	}
}

func newRetentionTestGC(t *testing.T, cfg GCConfig) (*GC, sqlmock.Sqlmock, *storagetest.Memory) {
	t.Helper()
	gc, mock, objects, _ := newTestGC(t, cfg)
	gc.index.retention.Store(true)
	return gc, mock, objects
}

func emptyRows(columns ...string) *sqlmock.Rows { return sqlmock.NewRows(columns) }

func TestGCStoreRefPassRetiresShortLivedRows(t *testing.T) {
	gc, mock, objects := newRetentionTestGC(t, GCConfig{ObjectDeleteEnabled: true, Batch: 5, ObjectRetentionDays: 7})
	objects.Seed(map[string][]byte{"s.png": []byte("sss"), "o.png": []byte("ooo")})
	storeRefCutoff := gcTestNow.Add(-DefaultGCStoreRefRetention)
	deletedBefore, gaugeBefore := gcMetric(t, "deleted_store_ref_entries"), gcMetric(t, "retired_bytes")

	mock.ExpectQuery(pendingObjectsSQL).WillReturnRows(emptyRows("content_hash", "cdn_path"))
	mock.ExpectQuery(expiredRenderKeysSQL).WillReturnRows(emptyRows("request_key"))
	// "o" is already a retention candidate: the store-ref pass skips it.
	old := sqlmock.NewRows(orphanColumns)
	sizedOrphanRow(old, "o", "o.png", 3, gcRetentionCutoff(8))
	mock.ExpectQuery(orphanGarageEntriesSQL).WithArgs(gcRetentionCutoff(7), 5).WillReturnRows(old)
	expectRetireAt(mock, "o", "o.png", gcRetentionCutoff(7))
	short := sqlmock.NewRows(orphanColumns)
	sizedOrphanRow(short, "o", "o.png", 3, gcRetentionCutoff(8))
	sizedOrphanRow(short, "s", "s.png", 40, gcTestNow.Add(-80*time.Hour))
	mock.ExpectQuery(storeRefEntriesSQL).WithArgs(storeRefCutoff, 5).WillReturnRows(short)
	expectContentLock(mock, "s")
	mock.ExpectQuery(retireStoreRefObjectSQL).WithArgs("s", storeRefCutoff, "s.png").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectCommit()
	expectPending(mock, "s", "s.png")
	mock.ExpectExec(finishObjectDeleteSQL).WithArgs("s", "s.png").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	expectNoIdleRenderRows(mock)
	mock.ExpectQuery(countObjectDeletesSQL).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))

	report, err := gc.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if report.StoreRefEntries != 1 || report.StoreRefBytes != 40 || report.DeletedStoreRefEntries != 1 ||
		report.DeletedEntries != 2 || report.DeletedObjects != 2 || report.RetiredBytes != 43 {
		t.Fatalf("report = %+v", report)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
	if got := gcMetric(t, "deleted_store_ref_entries") - deletedBefore; got != 1 {
		t.Fatalf("deleted_store_ref_entries delta = %d", got)
	}
	if got := gcMetric(t, "retired_bytes") - gaugeBefore; got != 43 {
		t.Fatalf("retired_bytes delta = %d", got)
	}
	if got := gcMetric(t, "last_store_ref_bytes"); got != 40 {
		t.Fatalf("last_store_ref_bytes = %d", got)
	}
}

// A row a default holder adopted between the SELECT and the retirement keeps
// its object: the locked DELETE re-checks the class and retires nothing.
func TestGCStoreRefPassLeavesARowPromotedMeanwhile(t *testing.T) {
	gc, mock, objects := newRetentionTestGC(t, GCConfig{ObjectDeleteEnabled: true, Batch: 5})
	objects.Seed(map[string][]byte{"s.png": []byte("sss")})
	cutoff := gcTestNow.Add(-DefaultGCStoreRefRetention)
	mock.ExpectQuery(pendingObjectsSQL).WillReturnRows(emptyRows("content_hash", "cdn_path"))
	mock.ExpectQuery(expiredRenderKeysSQL).WillReturnRows(emptyRows("request_key"))
	mock.ExpectQuery(orphanGarageEntriesSQL).WillReturnRows(emptyRows(orphanColumns...))
	mock.ExpectQuery(storeRefEntriesSQL).WithArgs(cutoff, 5).WillReturnRows(sizedOrphanRow(sqlmock.NewRows(orphanColumns), "s", "s.png", 3, gcTestNow.Add(-80*time.Hour)))
	expectContentLock(mock, "s")
	mock.ExpectQuery(retireStoreRefObjectSQL).WithArgs("s", cutoff, "s.png").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectCommit()
	expectNoIdleRenderRows(mock)
	mock.ExpectQuery(countObjectDeletesSQL).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	report, err := gc.RunOnce(context.Background())
	if err != nil || report.StoreRefEntries != 1 || report.DeletedStoreRefEntries != 0 || len(objects.Calls()) != 0 {
		t.Fatalf("report = %+v err = %v calls = %v", report, err, objects.Calls())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestGCStoreRefPassSkipped(t *testing.T) {
	cases := map[string]struct {
		cfg       GCConfig
		retention bool
	}{
		"column missing": {cfg: GCConfig{DryRun: true}},
		"disabled":       {cfg: GCConfig{DryRun: true, StoreRefRetention: -1}, retention: true},
		// 30 days is not shorter than the 7-day object retention.
		"not shorter": {cfg: GCConfig{DryRun: true, ObjectRetentionDays: 7, StoreRefRetention: 30 * 24 * time.Hour}, retention: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			gc, mock, _, _ := newTestGC(t, tc.cfg)
			gc.index.retention.Store(tc.retention)
			mock.ExpectQuery(expiredRenderKeysSQL).WillReturnRows(emptyRows("request_key"))
			mock.ExpectQuery(orphanGarageEntriesSQL).WillReturnRows(emptyRows(orphanColumns...))
			expectNoIdleRenderRows(mock)
			if _, err := gc.RunOnce(context.Background()); err != nil {
				t.Fatal(err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestGCStoreRefDryRunReportsOnly(t *testing.T) {
	gc, mock, objects := newRetentionTestGC(t, GCConfig{DryRun: true, ObjectDeleteEnabled: true, Batch: 5, StoreRefRetention: 6 * time.Hour})
	mock.ExpectQuery(expiredRenderKeysSQL).WillReturnRows(emptyRows("request_key"))
	mock.ExpectQuery(orphanGarageEntriesSQL).WillReturnRows(emptyRows(orphanColumns...))
	mock.ExpectQuery(storeRefEntriesSQL).WithArgs(gcTestNow.Add(-6*time.Hour), 5).
		WillReturnRows(sizedOrphanRow(sqlmock.NewRows(orphanColumns), "s", "s.png", 9, gcTestNow.Add(-7*time.Hour)))
	expectNoIdleRenderRows(mock)
	report, err := gc.RunOnce(context.Background())
	if err != nil || report.StoreRefEntries != 1 || report.StoreRefBytes != 9 || report.DeletedStoreRefEntries != 0 || len(objects.Calls()) != 0 {
		t.Fatalf("report = %+v err = %v", report, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestGCDropsIdleNeverExpiringRenderRowsLast(t *testing.T) {
	gc, mock, _, _ := newTestGC(t, GCConfig{Batch: 5, ObjectRetentionDays: 7})
	deletedBefore := gcMetric(t, "deleted_idle_render_rows")
	mock.ExpectQuery(expiredRenderKeysSQL).WillReturnRows(emptyRows("request_key"))
	mock.ExpectQuery(orphanGarageEntriesSQL).WillReturnRows(emptyRows(orphanColumns...))
	mock.ExpectQuery(idleNeverExpiringRenderKeysSQL).WithArgs(gcRetentionCutoff(7), 5).
		WillReturnRows(sqlmock.NewRows([]string{"request_key"}).AddRow("old-epoch").AddRow("touched-meanwhile"))
	mock.ExpectExec(deleteIdleNeverExpiringRenderSQL).WithArgs(`{"old-epoch","touched-meanwhile"}`, gcRetentionCutoff(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	report, err := gc.RunOnce(context.Background())
	if err != nil || report.IdleRenderRows != 2 || report.DeletedIdleRenderRows != 1 {
		t.Fatalf("report = %+v err = %v", report, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
	if got := gcMetric(t, "deleted_idle_render_rows") - deletedBefore; got != 1 {
		t.Fatalf("deleted_idle_render_rows delta = %d", got)
	}
	if got := gcMetric(t, "last_idle_render_rows"); got != 2 {
		t.Fatalf("last_idle_render_rows = %d", got)
	}
}

func TestGCIdleNeverExpiringRenderRowsDryRunAndErrors(t *testing.T) {
	gc, mock, _, _ := newTestGC(t, GCConfig{DryRun: true, Batch: 5})
	mock.ExpectQuery(expiredRenderKeysSQL).WillReturnRows(emptyRows("request_key"))
	mock.ExpectQuery(orphanGarageEntriesSQL).WillReturnRows(emptyRows(orphanColumns...))
	mock.ExpectQuery(idleNeverExpiringRenderKeysSQL).WillReturnRows(sqlmock.NewRows([]string{"request_key"}).AddRow("old"))
	report, err := gc.RunOnce(context.Background())
	if err != nil || report.IdleRenderRows != 1 || report.DeletedIdleRenderRows != 0 {
		t.Fatalf("dry run report = %+v err = %v", report, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}

	gc, mock, _, _ = newTestGC(t, GCConfig{Batch: 5})
	mock.ExpectQuery(expiredRenderKeysSQL).WillReturnRows(emptyRows("request_key"))
	mock.ExpectQuery(orphanGarageEntriesSQL).WillReturnRows(emptyRows(orphanColumns...))
	mock.ExpectQuery(idleNeverExpiringRenderKeysSQL).WillReturnError(errors.New("statement timeout"))
	if _, err := gc.RunOnce(context.Background()); err == nil || !strings.Contains(err.Error(), "idle render keys") {
		t.Fatalf("err = %v", err)
	}

	var nilStore *PGStore
	if keys, err := nilStore.IdleNeverExpiringRenderKeys(context.Background(), gcTestNow, 5); keys != nil || err != nil {
		t.Fatalf("nil store keys = %v, %v", keys, err)
	}
	if n, err := nilStore.DeleteIdleNeverExpiringRender(context.Background(), []string{"k"}, gcTestNow); n != 0 || err != nil {
		t.Fatalf("nil store delete = %d, %v", n, err)
	}
	if entries, err := nilStore.StoreRefEntries(context.Background(), gcTestNow, 5); entries != nil || err != nil {
		t.Fatalf("nil store entries = %v, %v", entries, err)
	}
}

func TestAdoptObjectStampsTheStoreRefRetentionClass(t *testing.T) {
	store, mock := lockedMockPGStore(t)
	store.retention.Store(true)
	expectContentLock(mock, adoptHash)
	mock.ExpectQuery(lookupWidenedSQL).WithArgs(adoptHash).WillReturnRows(sqlmock.NewRows(widenedLookupColumns))
	mock.ExpectExec(insertRetentionSQL).
		WithArgs(adoptHash, "pjsk", adoptPath, nil, int64(270000), BackendGarage, "image/jpeg", "gw-1", adoptNow, RetentionStoreRef).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	obj := adoptObject()
	obj.RetentionClass = RetentionStoreRef
	if _, err := store.AdoptObject(t.Context(), obj, adoptNow); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// A render index row always holds the default retention, even when the
// caller passes an object marked store-ref.
func TestAdoptRenderRecordsTheDefaultRetention(t *testing.T) {
	store, mock := lockedMockPGStore(t)
	store.retention.Store(true)
	render := adoptRender()
	expectContentLock(mock, adoptHash)
	mock.ExpectQuery(lookupWidenedSQL).WithArgs(adoptHash).WillReturnRows(sqlmock.NewRows(widenedLookupColumns))
	mock.ExpectExec(insertRetentionSQL).
		WithArgs(adoptHash, "pjsk", adoptPath, nil, int64(270000), BackendGarage, "image/jpeg", "gw-1", adoptNow, nil).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(upsertRenderSQL).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	obj := adoptObject()
	obj.RetentionClass = RetentionStoreRef
	if _, err := store.AdoptRender(t.Context(), obj, render, adoptNow); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// A store-ref that dedups onto another row only refreshes it; a default
// holder (cache-ref render, Cloud's own write) also clears a shorter class.
func TestDuplicateAdoptTouchKeepsTheLongestHolder(t *testing.T) {
	existing := "pjsk/" + adoptHash + "-ZYXWVUTSRQPONMLKJIHGFEDCBA.jpg"
	for _, tc := range []struct {
		class string
		touch string
	}{
		{RetentionStoreRef, touchEntrySQL},
		{"", touchEntryDefaultSQL},
	} {
		store, mock := lockedMockPGStore(t)
		store.retention.Store(true)
		expectContentLock(mock, adoptHash)
		mock.ExpectQuery(lookupWidenedSQL).WithArgs(adoptHash).WillReturnRows(sqlmock.NewRows(widenedLookupColumns).
			AddRow(existing, "", 1, BackendGarage, "image/jpeg", nil, "gw-2", adoptNow))
		mock.ExpectExec(tc.touch).WithArgs(adoptHash).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(registerUploadSQL).WithArgs(adoptHash, adoptPath).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
		obj := adoptObject()
		obj.RetentionClass = tc.class
		if got, err := store.AdoptObject(t.Context(), obj, adoptNow); err != nil || !got.Duplicate {
			t.Fatalf("class %q: %+v, %v", tc.class, got, err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("class %q: %v", tc.class, err)
		}
	}
}

func TestRetentionProbeFailureFailsInit(t *testing.T) {
	store, mock := newEqualMockPGStore(t, PGStoreOptions{})
	mock.ExpectExec(initSQL).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(migrateSQL).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(widenedProbeSQL).WillReturnRows(sqlmock.NewRows([]string{"?column?"}).AddRow(1))
	mock.ExpectQuery(inspectLifecycleSQL).WillReturnRows(sqlmock.NewRows([]string{"ready"}).AddRow(true))
	mock.ExpectQuery(retentionProbeSQL).WillReturnError(errors.New("permission denied"))
	if err := store.Init(t.Context()); err == nil || !strings.Contains(err.Error(), "retention probe") {
		t.Fatalf("Init() = %v", err)
	}
	// The un-widened schema never probes and never stamps.
	var nilStore *PGStore
	if nilStore.RetentionClasses() {
		t.Fatal("nil store reports retention classes")
	}
}

func TestRetentionDDLFailureFailsInit(t *testing.T) {
	store, mock := newEqualMockPGStore(t, PGStoreOptions{RenderIndexDDL: true})
	mock.ExpectExec(initSQL).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(migrateSQL).WillReturnResult(sqlmock.NewResult(0, 0))
	for _, stmt := range renderIndexDDL {
		if stmt == legacyBackfillSQL {
			mock.ExpectExec(legacyBackfillIndexConcurrentlySQL).WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectQuery(legacyBackfillIndexInvalidSQL).WillReturnRows(sqlmock.NewRows([]string{"?column?"}))
			mock.ExpectQuery(legacyBackfillPendingSQL).WillReturnRows(sqlmock.NewRows([]string{"?column?"}))
			continue
		}
		mock.ExpectExec(stmt).WillReturnResult(sqlmock.NewResult(0, 0))
	}
	mock.ExpectExec(retentionClassColumnSQL).WillReturnResult(sqlmock.NewResult(0, 0))
	// An interrupted concurrent build left the index invalid: drop and rebuild once.
	mock.ExpectExec(retentionClassIndex.concurrent).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(retentionClassIndex.invalid).WillReturnRows(sqlmock.NewRows([]string{"?column?"}).AddRow(1))
	mock.ExpectExec(retentionClassIndex.drop).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(retentionClassIndex.concurrent).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(neverExpiringRenderIndex.concurrent).WillReturnError(errors.New("lock timeout"))
	if err := store.Init(t.Context()); err == nil || !strings.Contains(err.Error(), "retention ddl") {
		t.Fatalf("Init() = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// --- PostgreSQL lifecycle tests (HARUKI_IMAGECACHE_TEST_DSN) ---

func retentionPGGC(t *testing.T, store *PGStore, objects storage.Store) *GC {
	t.Helper()
	if !store.RetentionClasses() {
		t.Fatal("retention_class column missing after Init")
	}
	return NewGC(store, objects, GCConfig{Enabled: true, ObjectDeleteEnabled: true, ObjectRetentionDays: 7}, nil)
}

func ageEntry(t *testing.T, store *PGStore, hash string, age time.Duration) {
	t.Helper()
	if _, err := store.db.ExecContext(t.Context(), `UPDATE image_cache_entries SET last_referenced_at = NOW() - $2 * INTERVAL '1 second' WHERE hash = $1`,
		hash, int64(age/time.Second)); err != nil {
		t.Fatal(err)
	}
}

func retentionClassOf(t *testing.T, store *PGStore, hash string) (string, bool) {
	t.Helper()
	var class sql.NullString
	err := store.db.QueryRowContext(t.Context(), `SELECT retention_class FROM image_cache_entries WHERE hash = $1`, hash).Scan(&class)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false
	}
	if err != nil {
		t.Fatal(err)
	}
	return class.String, true
}

func runGCAndDrain(t *testing.T, store *PGStore, gc *GC) GCReport {
	t.Helper()
	report, err := gc.RunOnce(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(t.Context(), `UPDATE image_cache_object_deletions SET next_attempt_at = NOW() - INTERVAL '1 second'`); err != nil {
		t.Fatal(err)
	}
	return report
}

func pgAdoptedObject(t *testing.T, objects storage.Store, seed string, class string) AdoptedObject {
	t.Helper()
	hash := strings.Repeat(seed, 64)
	obj := AdoptedObject{Hash: hash, Group: "pjsk", CDNPath: "pjsk/" + hash + "-GEN.png", MediaType: "image/png",
		SizeBytes: 100, WriterNode: "gw-1", RetentionClass: class}
	if err := objects.Put(t.Context(), storage.Key(obj.CDNPath), []byte("png"), storage.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	return obj
}

func TestLifecyclePGStoreRefRowsUseTheShortRetention(t *testing.T) {
	store := lifecyclePG(t)
	objects := storagetest.NewMemory()
	gc := retentionPGGC(t, store, objects)
	short := pgAdoptedObject(t, objects, "1", RetentionStoreRef)
	long := pgAdoptedObject(t, objects, "2", "")
	fresh := pgAdoptedObject(t, objects, "3", RetentionStoreRef)
	for _, obj := range []AdoptedObject{short, long, fresh} {
		if _, err := store.AdoptObject(t.Context(), obj, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if class, _ := retentionClassOf(t, store, short.Hash); class != RetentionStoreRef {
		t.Fatalf("store-ref row class = %q", class)
	}
	ageEntry(t, store, short.Hash, 73*time.Hour)
	ageEntry(t, store, long.Hash, 73*time.Hour)
	ageEntry(t, store, fresh.Hash, 71*time.Hour)
	report := runGCAndDrain(t, store, gc)
	if report.StoreRefEntries != 1 || report.DeletedStoreRefEntries != 1 || report.OrphanEntries != 0 {
		t.Fatalf("report = %+v", report)
	}
	if _, ok := retentionClassOf(t, store, short.Hash); ok {
		t.Fatal("store-ref row past 72h survived")
	}
	if _, err := objects.Stat(t.Context(), storage.Key(short.CDNPath)); !errors.Is(err, storage.ErrNotExist) {
		t.Fatalf("store-ref object survived: %v", err)
	}
	for _, kept := range []AdoptedObject{long, fresh} {
		if _, ok := retentionClassOf(t, store, kept.Hash); !ok {
			t.Fatalf("row %s collected early", kept.Hash[:4])
		}
	}
	// The default row follows the 7-day object retention.
	ageEntry(t, store, long.Hash, 8*24*time.Hour)
	if report = runGCAndDrain(t, store, gc); report.DeletedEntries != 1 || report.DeletedStoreRefEntries != 0 {
		t.Fatalf("report = %+v", report)
	}
}

// Rows shared by a store-ref and a longer holder are never collected by the
// store-ref pass while that holder keeps them.
func TestLifecyclePGStoreRefLongestHolderWins(t *testing.T) {
	store := lifecyclePG(t)
	objects := storagetest.NewMemory()
	gc := retentionPGGC(t, store, objects)
	ctx := t.Context()

	// A render index row (here written the way Drawing's artifact mode does,
	// which leaves retention_class alone) protects a store-ref row.
	referenced := pgAdoptedObject(t, objects, "4", RetentionStoreRef)
	if _, err := store.AdoptObject(ctx, referenced, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO render_cache_index (request_key, content_hash, api_path, ttl_seconds, expires_at)
VALUES ('drawing-key', $1, 'api/pjsk/card/detail', 604800, NOW() + INTERVAL '7 days')`, referenced.Hash); err != nil {
		t.Fatal(err)
	}
	// A cache-ref render of the same bytes (Cloud's AdoptRender) clears the class.
	promoted := pgAdoptedObject(t, objects, "5", RetentionStoreRef)
	if _, err := store.AdoptObject(ctx, promoted, time.Now()); err != nil {
		t.Fatal(err)
	}
	render := adoptRender()
	render.RequestKey = strings.Repeat("d", 64)
	if _, err := store.AdoptRender(ctx, promoted, render, time.Now()); err != nil {
		t.Fatal(err)
	}
	// A store-ref of bytes a default holder already recorded does not shorten it.
	kept := pgAdoptedObject(t, objects, "6", "")
	if _, err := store.AdoptObject(ctx, kept, time.Now()); err != nil {
		t.Fatal(err)
	}
	again := kept
	again.RetentionClass = RetentionStoreRef
	if _, err := store.AdoptObject(ctx, again, time.Now()); err != nil {
		t.Fatal(err)
	}
	// A dedup hit by a default holder (Cloud's own write path) clears the class.
	touched := pgAdoptedObject(t, objects, "7", RetentionStoreRef)
	if _, err := store.AdoptObject(ctx, touched, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := store.TouchEntry(ctx, touched.Hash); err != nil {
		t.Fatal(err)
	}
	for hash, want := range map[string]string{referenced.Hash: RetentionStoreRef, promoted.Hash: "", kept.Hash: "", touched.Hash: ""} {
		if class, ok := retentionClassOf(t, store, hash); !ok || class != want {
			t.Fatalf("row %s class = %q (%v), want %q", hash[:4], class, ok, want)
		}
	}

	if _, err := store.db.ExecContext(ctx, `UPDATE render_cache_index SET expires_at = NOW() - INTERVAL '1 second' WHERE request_key = $1`, render.RequestKey); err != nil {
		t.Fatal(err)
	}
	for _, hash := range []string{referenced.Hash, promoted.Hash, kept.Hash, touched.Hash} {
		ageEntry(t, store, hash, 73*time.Hour)
	}
	report := runGCAndDrain(t, store, gc)
	if report.ExpiredRenderRows != 1 || report.StoreRefEntries != 0 || report.DeletedEntries != 0 {
		t.Fatalf("report = %+v", report)
	}
	for _, hash := range []string{referenced.Hash, promoted.Hash, kept.Hash, touched.Hash} {
		if _, ok := retentionClassOf(t, store, hash); !ok {
			t.Fatalf("row %s collected while a longer holder keeps it", hash[:4])
		}
	}
	// Once the render row is gone, the still-store-ref row ages out on the short clock.
	if _, err := store.DeleteRender(ctx, []string{"drawing-key"}); err != nil {
		t.Fatal(err)
	}
	if report = runGCAndDrain(t, store, gc); report.DeletedStoreRefEntries != 1 {
		t.Fatalf("report = %+v", report)
	}
	if _, ok := retentionClassOf(t, store, referenced.Hash); ok {
		t.Fatal("unreferenced store-ref row survived")
	}
}

// Rows that never expire (written while rules had an infinite TTL) are
// dropped once unused for the object retention window. The idle pass runs
// last, so their content survives that cycle and goes in the next one.
func TestLifecyclePGIdleNeverExpiringRenderRows(t *testing.T) {
	store := lifecyclePG(t)
	objects := storagetest.NewMemory()
	gc := retentionPGGC(t, store, objects)
	ctx := t.Context()
	idle := pgAdoptedObject(t, objects, "8", "")
	used := pgAdoptedObject(t, objects, "9", "")
	for i, obj := range []AdoptedObject{idle, used} {
		render := adoptRender()
		render.RequestKey = strings.Repeat(string(rune('e'+i)), 64)
		render.TTLSeconds = 0
		if _, err := store.AdoptRender(ctx, obj, render, time.Now()); err != nil {
			t.Fatal(err)
		}
		ageEntry(t, store, obj.Hash, 30*24*time.Hour)
	}
	idleKey, usedKey := strings.Repeat("e", 64), strings.Repeat("f", 64)
	if _, err := store.db.ExecContext(ctx, `UPDATE render_cache_index SET last_used_at = NOW() - INTERVAL '8 days' WHERE request_key = $1`, idleKey); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE render_cache_index SET last_used_at = NOW() - INTERVAL '6 days' WHERE request_key = $1`, usedKey); err != nil {
		t.Fatal(err)
	}

	report := runGCAndDrain(t, store, gc)
	if report.IdleRenderRows != 1 || report.DeletedIdleRenderRows != 1 || report.DeletedEntries != 0 {
		t.Fatalf("first cycle = %+v", report)
	}
	if _, ok, _ := store.LookupRender(ctx, idleKey); ok {
		t.Fatal("idle never-expiring row survived")
	}
	if _, ok, _ := store.LookupRender(ctx, usedKey); !ok {
		t.Fatal("never-expiring row used within the retention window was dropped")
	}
	if _, err := objects.Stat(ctx, storage.Key(idle.CDNPath)); err != nil {
		t.Fatalf("content went in the same cycle as its render row: %v", err)
	}

	if report = runGCAndDrain(t, store, gc); report.DeletedEntries != 1 || report.DeletedObjects != 1 {
		t.Fatalf("second cycle = %+v", report)
	}
	if _, err := objects.Stat(ctx, storage.Key(idle.CDNPath)); !errors.Is(err, storage.ErrNotExist) {
		t.Fatalf("idle content survived: %v", err)
	}
	if _, err := objects.Stat(ctx, storage.Key(used.CDNPath)); err != nil {
		t.Fatalf("used content deleted: %v", err)
	}
}
