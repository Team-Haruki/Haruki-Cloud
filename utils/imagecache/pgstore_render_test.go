package imagecache

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

// canonicalRenderIndexDDL is the addendum A5 listing, copied verbatim from the
// plan (and mirrored verbatim in Drawing's plan section 9.3).
const canonicalRenderIndexDDL = `ALTER TABLE image_cache_entries ADD COLUMN IF NOT EXISTS storage_backend TEXT;
ALTER TABLE image_cache_entries ADD COLUMN IF NOT EXISTS media_type TEXT;
ALTER TABLE image_cache_entries ADD COLUMN IF NOT EXISTS expires_at TIMESTAMPTZ NULL;
ALTER TABLE image_cache_entries ADD COLUMN IF NOT EXISTS last_referenced_at TIMESTAMPTZ NOT NULL DEFAULT NOW();
ALTER TABLE image_cache_entries ALTER COLUMN file_path DROP NOT NULL;
UPDATE image_cache_entries SET storage_backend = 'legacy_disk' WHERE storage_backend IS NULL;
CREATE INDEX IF NOT EXISTS idx_ice_group_created ON image_cache_entries (group_name, created_at);
CREATE INDEX IF NOT EXISTS idx_ice_expires ON image_cache_entries (expires_at) WHERE expires_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_ice_last_referenced ON image_cache_entries (last_referenced_at);
CREATE TABLE IF NOT EXISTS render_cache_index (
    request_key  TEXT PRIMARY KEY,
    content_hash TEXT NOT NULL REFERENCES image_cache_entries(hash),
    api_path     TEXT NOT NULL,
    user_id      TEXT NOT NULL DEFAULT 'public',
    group_name   TEXT NOT NULL DEFAULT 'pjsk',
    key_version  INT NOT NULL DEFAULT 3,
    ttl_seconds  BIGINT NOT NULL DEFAULT 0,
    expires_at   TIMESTAMPTZ NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_used_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_rci_expires ON render_cache_index (expires_at) WHERE expires_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_rci_api_path_user ON render_cache_index (api_path, user_id);
CREATE INDEX IF NOT EXISTS idx_rci_content_hash ON render_cache_index (content_hash);
CREATE TABLE IF NOT EXISTS image_cache_object_deletions (
    content_hash TEXT NOT NULL,
    cdn_path TEXT NOT NULL,
    queued_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    attempts INT NOT NULL DEFAULT 0,
    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (content_hash, cdn_path)
);
CREATE INDEX IF NOT EXISTS idx_icod_next_attempt ON image_cache_object_deletions (next_attempt_at);
ALTER TABLE image_cache_entries ADD COLUMN IF NOT EXISTS writer_node TEXT NULL;
ALTER TABLE image_cache_entries ADD COLUMN IF NOT EXISTS written_at TIMESTAMPTZ NULL;`

func TestRenderIndexDDLCanonicalText(t *testing.T) {
	if got := strings.Join(renderIndexDDL, ";\n") + ";"; got != canonicalRenderIndexDDL {
		t.Fatalf("renderIndexDDL drifted from the canonical text:\n%s", got)
	}
	if len(renderIndexDDL) != 17 {
		t.Fatalf("statement count = %d, want 17", len(renderIndexDDL))
	}
	all := strings.ToUpper(strings.Join(renderIndexDDL, "\n"))
	for _, forbidden := range []string{"SET DEFAULT", "ON DELETE CASCADE", "ON DELETE", "LAST_USED_AT)", "(STORAGE_BACKEND)"} {
		if strings.Contains(all, forbidden) {
			t.Fatalf("DDL contains forbidden %q", forbidden)
		}
	}
	if got := strings.Count(all, "CREATE INDEX IF NOT EXISTS"); got != 7 {
		t.Fatalf("index count = %d, want 7", got)
	}
	if renderIndexDDL[5] != legacyBackfillSQL {
		t.Fatalf("statement 6 = %q, want the legacy backfill", renderIndexDDL[5])
	}
	for _, stmt := range renderIndexDDL {
		upper := strings.ToUpper(stmt)
		idempotent := strings.Contains(upper, "IF NOT EXISTS") || strings.Contains(upper, "DROP NOT NULL") ||
			strings.Contains(upper, "WHERE STORAGE_BACKEND IS NULL")
		if !idempotent {
			t.Fatalf("statement is not re-runnable: %s", stmt)
		}
	}
	copied := RenderIndexDDL()
	copied[0] = "mutated"
	if renderIndexDDL[0] == "mutated" {
		t.Fatal("RenderIndexDDL returned the backing slice")
	}
}

func newEqualMockPGStore(t *testing.T, opts PGStoreOptions) (*PGStore, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	if err != nil {
		t.Fatalf("create SQL mock: %v", err)
	}
	store := NewPGStoreFromDB(db, opts)
	store.metadata.Store(true)
	return store, mock
}

func TestPGStoreInitRunsRenderIndexDDLInOrder(t *testing.T) {
	ctx := context.Background()
	store, mock := newEqualMockPGStore(t, PGStoreOptions{RenderIndexDDL: true})
	mock.ExpectExec(initSQL).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(migrateSQL).WillReturnResult(sqlmock.NewResult(0, 0))
	expectRenderIndexDDL(mock, false)
	mock.ExpectQuery(widenedProbeSQL).WillReturnRows(sqlmock.NewRows([]string{"?column?"}).AddRow(1))
	mock.ExpectQuery(inspectLifecycleSQL).WillReturnRows(sqlmock.NewRows([]string{"ready"}).AddRow(true))
	expectRetentionProbe(mock, true)
	if err := store.Init(ctx); err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	if !store.Widened() {
		t.Fatal("widened schema not detected after DDL")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// expectRenderIndexDDL expects the canonical statements in order. The
// backfill UPDATE is preceded by the concurrent partial index build, its
// validity check and the pending probe, and runs only when a row is pending.
func expectRenderIndexDDL(mock sqlmock.Sqlmock, backfillPending bool) {
	for _, stmt := range renderIndexDDL {
		if stmt != legacyBackfillSQL {
			mock.ExpectExec(stmt).WillReturnResult(sqlmock.NewResult(0, 0))
			continue
		}
		mock.ExpectExec(legacyBackfillIndexConcurrentlySQL).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(legacyBackfillIndexInvalidSQL).WillReturnRows(sqlmock.NewRows([]string{"?column?"}))
		pending := sqlmock.NewRows([]string{"?column?"})
		if backfillPending {
			pending.AddRow(1)
		}
		mock.ExpectQuery(legacyBackfillPendingSQL).WillReturnRows(pending)
		if backfillPending {
			mock.ExpectExec(legacyBackfillSQL).WillReturnResult(sqlmock.NewResult(0, 3))
		}
	}
	expectRetentionDDL(mock)
}

// expectRetentionDDL expects the Cloud-side retention DDL that follows the
// canonical statements: the column, then each partial index built
// concurrently and checked for validity.
func expectRetentionDDL(mock sqlmock.Sqlmock) {
	mock.ExpectExec(retentionClassColumnSQL).WillReturnResult(sqlmock.NewResult(0, 0))
	for _, index := range []pgIndex{retentionClassIndex, neverExpiringRenderIndex} {
		mock.ExpectExec(index.concurrent).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(index.invalid).WillReturnRows(sqlmock.NewRows([]string{"?column?"}))
	}
}

// expectRetentionProbe expects the retention_class column probe that follows
// a ready lifecycle probe.
func expectRetentionProbe(mock sqlmock.Sqlmock, present bool) {
	rows := sqlmock.NewRows([]string{"?column?"})
	if present {
		rows.AddRow(1)
	}
	mock.ExpectQuery(retentionProbeSQL).WillReturnRows(rows)
}

func TestPGStoreInitBackfillsLegacyBackendOnlyWhenPending(t *testing.T) {
	ctx := context.Background()
	store, mock := newEqualMockPGStore(t, PGStoreOptions{RenderIndexDDL: true})
	mock.ExpectExec(initSQL).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(migrateSQL).WillReturnResult(sqlmock.NewResult(0, 0))
	expectRenderIndexDDL(mock, true)
	mock.ExpectQuery(widenedProbeSQL).WillReturnRows(sqlmock.NewRows([]string{"?column?"}).AddRow(1))
	mock.ExpectQuery(inspectLifecycleSQL).WillReturnRows(sqlmock.NewRows([]string{"ready"}).AddRow(true))
	expectRetentionProbe(mock, true)
	if err := store.Init(ctx); err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}

	// A failing probe surfaces as the backfill step's error.
	store, mock = newEqualMockPGStore(t, PGStoreOptions{RenderIndexDDL: true})
	wantErr := errors.New("probe down")
	mock.ExpectExec(initSQL).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(migrateSQL).WillReturnResult(sqlmock.NewResult(0, 0))
	for _, stmt := range renderIndexDDL[:5] {
		mock.ExpectExec(stmt).WillReturnResult(sqlmock.NewResult(0, 0))
	}
	mock.ExpectExec(legacyBackfillIndexConcurrentlySQL).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(legacyBackfillIndexInvalidSQL).WillReturnRows(sqlmock.NewRows([]string{"?column?"}))
	mock.ExpectQuery(legacyBackfillPendingSQL).WillReturnError(wantErr)
	err := store.Init(ctx)
	if !errors.Is(err, wantErr) || !strings.Contains(err.Error(), "step 6") {
		t.Fatalf("Init() error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestPGStoreRebuildsInvalidLegacyBackfillIndex(t *testing.T) {
	ctx := context.Background()
	store, mock := newEqualMockPGStore(t, PGStoreOptions{RenderIndexDDL: true})
	// An interrupted concurrent build left an invalid index: drop and rebuild once.
	mock.ExpectExec(legacyBackfillIndexConcurrentlySQL).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(legacyBackfillIndexInvalidSQL).WillReturnRows(sqlmock.NewRows([]string{"?column?"}).AddRow(1))
	mock.ExpectExec(legacyBackfillIndexDropSQL).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(legacyBackfillIndexConcurrentlySQL).WillReturnResult(sqlmock.NewResult(0, 0))
	if err := store.ensureLegacyBackfillIndex(ctx); err != nil {
		t.Fatalf("ensureLegacyBackfillIndex() error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}

	// Inside a transaction only the plain CREATE INDEX is allowed.
	store, mock = newEqualMockPGStore(t, PGStoreOptions{RenderIndexDDL: true})
	mock.ExpectBegin()
	mock.ExpectExec(legacyBackfillIndexSQL).WillReturnResult(sqlmock.NewResult(0, 0))
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	store.tx = tx
	if err := store.ensureLegacyBackfillIndex(ctx); err != nil {
		t.Fatalf("ensureLegacyBackfillIndex() in tx error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestPGStoreInitSkipsRenderIndexDDLWhenDisabled(t *testing.T) {
	ctx := context.Background()
	store, mock := newEqualMockPGStore(t, PGStoreOptions{})
	mock.ExpectExec(initSQL).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(migrateSQL).WillReturnResult(sqlmock.NewResult(0, 0))
	// Any DDL exec here would be unexpected and fail Init.
	mock.ExpectQuery(widenedProbeSQL).WillReturnRows(sqlmock.NewRows([]string{"?column?"}))
	if err := store.Init(ctx); err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestPGStoreInitRenderIndexDDLFailure(t *testing.T) {
	ctx := context.Background()
	store, mock := newEqualMockPGStore(t, PGStoreOptions{RenderIndexDDL: true})
	wantErr := errors.New("lock timeout")
	mock.ExpectExec(initSQL).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(migrateSQL).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(renderIndexDDL[0]).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(renderIndexDDL[1]).WillReturnError(wantErr)
	err := store.Init(ctx)
	if !errors.Is(err, wantErr) || !strings.Contains(err.Error(), "step 2") {
		t.Fatalf("Init() error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

var lookupRenderColumns = []string{
	"content_hash", "api_path", "user_id", "group_name", "key_version", "ttl_seconds", "expires_at", "last_used_at",
	"group_name", "cdn_path", "storage_backend", "media_type", "size_bytes", "file_path", "expires_at", "last_referenced_at", "writer_node", "written_at",
}

func TestPGStoreLookupRender(t *testing.T) {
	ctx := context.Background()
	store, mock := newEqualMockPGStore(t, PGStoreOptions{})
	expires := time.Date(2026, 9, 15, 0, 0, 0, 0, time.UTC)
	used := time.Date(2026, 9, 14, 1, 0, 0, 0, time.UTC)
	referenced := time.Date(2026, 9, 14, 2, 0, 0, 0, time.UTC)

	mock.ExpectQuery(lookupRenderSQL).WithArgs("key-1").WillReturnRows(sqlmock.NewRows(lookupRenderColumns).AddRow(
		"h1", "api/event/list", "public", "pjsk", 5, int64(3600), expires, used,
		"pjsk", "pjsk/api/event/list/h1.png", BackendGarage, "image/png", int64(42), "", expires, referenced, nil, nil,
	))
	got, ok, err := store.LookupRender(ctx, "key-1")
	want := RenderIndexEntry{
		RequestKey: "key-1", ContentHash: "h1", APIPath: "api/event/list", UserID: "public", GroupName: "pjsk",
		KeyVersion: 5, TTLSeconds: 3600, ExpiresAt: expires, LastUsedAt: used,
		Entry: ImageEntry{
			Hash: "h1", GroupName: "pjsk", CDNPath: "pjsk/api/event/list/h1.png", StorageBackend: BackendGarage,
			MediaType: "image/png", SizeBytes: 42, ExpiresAt: expires, LastReferencedAt: referenced,
		},
	}
	if !ok || err != nil || got != want {
		t.Fatalf("LookupRender() = (%+v, %v, %v)", got, ok, err)
	}

	// Infinite TTL (NULL expires_at) and a NULL file_path/backend/media_type on a legacy row.
	mock.ExpectQuery(lookupRenderSQL).WithArgs("key-2").WillReturnRows(sqlmock.NewRows(lookupRenderColumns).AddRow(
		"h2", "api/card", "123", "pjsk", 3, int64(0), nil, used,
		"pjsk", "pjsk/h2.png", nil, nil, int64(1), "/cache/pjsk/h2.png", nil, referenced, nil, nil,
	))
	got, ok, err = store.LookupRender(ctx, "key-2")
	if !ok || err != nil || !got.ExpiresAt.IsZero() || !got.Entry.ExpiresAt.IsZero() ||
		got.Entry.StorageBackend != BackendLegacyDisk || got.Entry.MediaType != "" || got.Entry.FilePath != "/cache/pjsk/h2.png" {
		t.Fatalf("LookupRender(NULLs) = (%+v, %v, %v)", got, ok, err)
	}

	mock.ExpectQuery(lookupRenderSQL).WithArgs("key-3").WillReturnRows(sqlmock.NewRows(lookupRenderColumns).AddRow(
		"h3", "api/x", "public", "pjsk", 3, int64(0), nil, used,
		"pjsk", "pjsk/api/x/h3.png", nil, nil, int64(1), "", nil, referenced, nil, nil,
	))
	if got, ok, err = store.LookupRender(ctx, "key-3"); !ok || err != nil || got.Entry.StorageBackend != BackendGarage {
		t.Fatalf("LookupRender(NULL file_path) = (%+v, %v, %v)", got, ok, err)
	}

	mock.ExpectQuery(lookupRenderSQL).WithArgs("miss").WillReturnError(sql.ErrNoRows)
	if got, ok, err := store.LookupRender(ctx, "miss"); ok || err != nil || got != (RenderIndexEntry{}) {
		t.Fatalf("LookupRender(miss) = (%+v, %v, %v)", got, ok, err)
	}

	driverErr := errors.New("relation render_cache_index does not exist")
	mock.ExpectQuery(lookupRenderSQL).WithArgs("broken").WillReturnError(driverErr)
	if got, ok, err := store.LookupRender(ctx, "broken"); ok || !errors.Is(err, driverErr) || got != (RenderIndexEntry{}) {
		t.Fatalf("LookupRender(error) = (%+v, %v, %v)", got, ok, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRenderIndexQueryTexts(t *testing.T) {
	join := regexp.MustCompile(`JOIN image_cache_entries e ON e\.hash = r\.content_hash\s+WHERE r\.request_key = \$1`)
	if !join.MatchString(lookupRenderSQL) {
		t.Fatalf("lookupRenderSQL join = %s", lookupRenderSQL)
	}
	if !strings.Contains(touchRenderSQL, "THEN now() + (r.ttl_seconds || ' seconds')::interval") ||
		!strings.Contains(touchRenderSQL, "ELSE NULL END") || !strings.Contains(touchRenderSQL, "r.request_key = ANY($1)") {
		t.Fatalf("touchRenderSQL = %s", touchRenderSQL)
	}
	if !strings.Contains(expiredRenderKeysSQL, "expires_at IS NOT NULL AND expires_at < $1") ||
		!strings.Contains(expiredRenderKeysSQL, "ORDER BY expires_at LIMIT $2") {
		t.Fatalf("expiredRenderKeysSQL = %s", expiredRenderKeysSQL)
	}
	orphan := orphanGarageEntriesSQL
	for _, want := range []string{
		"e.storage_backend = 'garage'",
		"e.last_referenced_at < $1",
		"NOT EXISTS (SELECT 1 FROM render_cache_index r WHERE r.content_hash = e.hash)",
		"ORDER BY e.last_referenced_at LIMIT $2",
	} {
		if !strings.Contains(orphan, want) {
			t.Fatalf("orphanGarageEntriesSQL missing %q", want)
		}
	}
	// entries.expires_at is selected but never part of the predicate (addendum A6).
	where := orphan[strings.Index(orphan, "WHERE"):]
	if strings.Contains(where, "expires_at") || strings.Contains(where, "legacy_disk") {
		t.Fatalf("orphan predicate must key only on last_referenced_at and references: %s", where)
	}
	for _, text := range []string{lookupRenderSQL, touchRenderSQL, deleteRenderSQL, expiredRenderKeysSQL, orphanGarageEntriesSQL, deleteOrphanEntrySQL, liveEntryPathsSQL} {
		if strings.Contains(strings.ToUpper(text), "INSERT INTO RENDER_CACHE_INDEX") {
			t.Fatalf("Cloud must not insert into render_cache_index: %s", text)
		}
	}
}

func TestPGStoreRenderKeyStatements(t *testing.T) {
	ctx := context.Background()
	store, mock := newEqualMockPGStore(t, PGStoreOptions{})
	cases := []struct {
		name  string
		query string
		call  func([]string) (int64, error)
	}{
		{"touch", touchRenderSQL, func(k []string) (int64, error) { return store.TouchRender(ctx, k) }},
		{"delete render", deleteRenderSQL, func(k []string) (int64, error) { return store.DeleteRender(ctx, k) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if n, err := tc.call(nil); n != 0 || err != nil {
				t.Fatalf("empty keys = (%d, %v)", n, err)
			}
			mock.ExpectExec(tc.query).WithArgs("{\"a\",\"b\"}").WillReturnResult(sqlmock.NewResult(0, 2))
			if n, err := tc.call([]string{"a", "b"}); n != 2 || err != nil {
				t.Fatalf("batch = (%d, %v)", n, err)
			}
			execErr := errors.New("exec failed")
			mock.ExpectExec(tc.query).WillReturnError(execErr)
			if n, err := tc.call([]string{"a"}); n != 0 || !errors.Is(err, execErr) {
				t.Fatalf("exec error = (%d, %v)", n, err)
			}
			rowsErr := errors.New("rows affected unsupported")
			mock.ExpectExec(tc.query).WillReturnResult(sqlmock.NewErrorResult(rowsErr))
			if n, err := tc.call([]string{"a"}); n != 0 || !errors.Is(err, rowsErr) {
				t.Fatalf("rows error = (%d, %v)", n, err)
			}
		})
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestPGStoreExpiredRenderKeys(t *testing.T) {
	ctx := context.Background()
	store, mock := newEqualMockPGStore(t, PGStoreOptions{})
	now := time.Date(2026, 9, 14, 12, 0, 0, 0, time.UTC)

	if keys, err := store.ExpiredRenderKeys(ctx, now, 0); keys != nil || err != nil {
		t.Fatalf("limit 0 = (%v, %v)", keys, err)
	}
	mock.ExpectQuery(expiredRenderKeysSQL).WithArgs(now, 2).
		WillReturnRows(sqlmock.NewRows([]string{"request_key"}).AddRow("old").AddRow("older"))
	if keys, err := store.ExpiredRenderKeys(ctx, now, 2); err != nil || strings.Join(keys, ",") != "old,older" {
		t.Fatalf("ExpiredRenderKeys() = (%v, %v)", keys, err)
	}

	queryErr := errors.New("query failed")
	mock.ExpectQuery(expiredRenderKeysSQL).WillReturnError(queryErr)
	if _, err := store.ExpiredRenderKeys(ctx, now, 2); !errors.Is(err, queryErr) {
		t.Fatalf("query error = %v", err)
	}

	mock.ExpectQuery(expiredRenderKeysSQL).WillReturnRows(sqlmock.NewRows([]string{"request_key"}).AddRow(nil))
	if _, err := store.ExpiredRenderKeys(ctx, now, 2); err == nil || !strings.Contains(err.Error(), "scan") {
		t.Fatalf("scan error = %v", err)
	}

	iterErr := errors.New("iteration failed")
	mock.ExpectQuery(expiredRenderKeysSQL).WillReturnRows(
		sqlmock.NewRows([]string{"request_key"}).AddRow("a").RowError(0, iterErr))
	if _, err := store.ExpiredRenderKeys(ctx, now, 2); !errors.Is(err, iterErr) {
		t.Fatalf("rows error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

var orphanColumns = []string{
	"hash", "group_name", "cdn_path", "file_path", "storage_backend", "media_type", "size_bytes", "expires_at", "last_referenced_at",
}

func TestPGStoreOrphanGarageEntries(t *testing.T) {
	ctx := context.Background()
	store, mock := newEqualMockPGStore(t, PGStoreOptions{})
	cutoff := time.Date(2026, 8, 15, 0, 0, 0, 0, time.UTC)
	referenced := cutoff.Add(-time.Hour)
	expires := cutoff.Add(24 * time.Hour)

	if entries, err := store.OrphanGarageEntries(ctx, cutoff, -1); entries != nil || err != nil {
		t.Fatalf("limit -1 = (%v, %v)", entries, err)
	}
	mock.ExpectQuery(orphanGarageEntriesSQL).WithArgs(cutoff, 10).WillReturnRows(sqlmock.NewRows(orphanColumns).
		AddRow("h1", "pjsk", "pjsk/api/a/h1.png", "", BackendGarage, "image/png", int64(5), expires, referenced).
		AddRow("h2", "pjsk", "pjsk/api/a/h2.png", "", BackendGarage, nil, int64(6), nil, referenced))
	entries, err := store.OrphanGarageEntries(ctx, cutoff, 10)
	if err != nil || len(entries) != 2 {
		t.Fatalf("OrphanGarageEntries() = (%+v, %v)", entries, err)
	}
	want := ImageEntry{Hash: "h1", GroupName: "pjsk", CDNPath: "pjsk/api/a/h1.png", StorageBackend: BackendGarage,
		MediaType: "image/png", SizeBytes: 5, ExpiresAt: expires, LastReferencedAt: referenced}
	if entries[0] != want || entries[1].MediaType != "" || !entries[1].ExpiresAt.IsZero() {
		t.Fatalf("entries = %+v", entries)
	}

	queryErr := errors.New("query failed")
	mock.ExpectQuery(orphanGarageEntriesSQL).WillReturnError(queryErr)
	if _, err := store.OrphanGarageEntries(ctx, cutoff, 10); !errors.Is(err, queryErr) {
		t.Fatalf("query error = %v", err)
	}

	mock.ExpectQuery(orphanGarageEntriesSQL).WillReturnRows(sqlmock.NewRows(orphanColumns).
		AddRow("h1", "pjsk", "p", "", BackendGarage, nil, "not-a-number", nil, referenced))
	if _, err := store.OrphanGarageEntries(ctx, cutoff, 10); err == nil || !strings.Contains(err.Error(), "scan") {
		t.Fatalf("scan error = %v", err)
	}

	iterErr := errors.New("iteration failed")
	mock.ExpectQuery(orphanGarageEntriesSQL).WillReturnRows(sqlmock.NewRows(orphanColumns).
		AddRow("h1", "pjsk", "p", "", BackendGarage, nil, int64(1), nil, referenced).RowError(0, iterErr))
	if _, err := store.OrphanGarageEntries(ctx, cutoff, 10); !errors.Is(err, iterErr) {
		t.Fatalf("rows error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestPGStoreRenderIndexNilReceiver(t *testing.T) {
	var store *PGStore
	ctx := context.Background()
	if got, ok, err := store.LookupRender(ctx, "k"); ok || err != nil || got != (RenderIndexEntry{}) {
		t.Fatalf("LookupRender() = (%+v, %v, %v)", got, ok, err)
	}
	for _, call := range []func() (int64, error){
		func() (int64, error) { return store.TouchRender(ctx, []string{"k"}) },
		func() (int64, error) { return store.DeleteRender(ctx, []string{"k"}) },
		func() (int64, error) { return store.DeleteOrphanEntry(ctx, "k", time.Now()) },
	} {
		if n, err := call(); n != 0 || err != nil {
			t.Fatalf("nil store exec = (%d, %v)", n, err)
		}
	}
	if keys, err := store.ExpiredRenderKeys(ctx, time.Now(), 1); keys != nil || err != nil {
		t.Fatalf("ExpiredRenderKeys() = (%v, %v)", keys, err)
	}
	if entries, err := store.OrphanGarageEntries(ctx, time.Now(), 1); entries != nil || err != nil {
		t.Fatalf("OrphanGarageEntries() = (%v, %v)", entries, err)
	}
	if live, err := store.LiveEntryPaths(ctx, []string{"k"}); len(live) != 0 || err != nil {
		t.Fatalf("LiveEntryPaths() = (%v, %v)", live, err)
	}
	if !errors.Is(ErrIndexMiss, ErrIndexMiss) || ErrIndexMiss.Error() == "" {
		t.Fatal("ErrIndexMiss")
	}
}

func TestPGStoreDeleteOrphanEntry(t *testing.T) {
	ctx := context.Background()
	store, mock := newEqualMockPGStore(t, PGStoreOptions{})
	cutoff := time.Date(2026, 8, 15, 0, 0, 0, 0, time.UTC)

	if n, err := store.DeleteOrphanEntry(ctx, "", cutoff); n != 0 || err != nil {
		t.Fatalf("empty hash = (%d, %v)", n, err)
	}
	mock.ExpectExec(deleteOrphanEntrySQL).WithArgs("h1", cutoff).WillReturnResult(sqlmock.NewResult(0, 1))
	if n, err := store.DeleteOrphanEntry(ctx, "h1", cutoff); n != 1 || err != nil {
		t.Fatalf("delete = (%d, %v)", n, err)
	}
	execErr := errors.New("exec failed")
	mock.ExpectExec(deleteOrphanEntrySQL).WillReturnError(execErr)
	if n, err := store.DeleteOrphanEntry(ctx, "h1", cutoff); n != 0 || !errors.Is(err, execErr) {
		t.Fatalf("exec error = (%d, %v)", n, err)
	}
	rowsErr := errors.New("rows affected unsupported")
	mock.ExpectExec(deleteOrphanEntrySQL).WillReturnResult(sqlmock.NewErrorResult(rowsErr))
	if n, err := store.DeleteOrphanEntry(ctx, "h1", cutoff); n != 0 || !errors.Is(err, rowsErr) {
		t.Fatalf("rows error = (%d, %v)", n, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
	// The delete re-applies the whole orphan predicate.
	for _, want := range []string{
		"e.hash = $1",
		"e.storage_backend = 'garage'",
		"e.last_referenced_at < $2",
		"NOT EXISTS (SELECT 1 FROM render_cache_index r WHERE r.content_hash = e.hash)",
	} {
		if !strings.Contains(deleteOrphanEntrySQL, want) {
			t.Fatalf("guarded delete missing %q", want)
		}
	}
}

var liveEntryColumns = []string{"hash", "cdn_path"}

func TestPGStoreLiveEntryPaths(t *testing.T) {
	ctx := context.Background()
	store, mock := newEqualMockPGStore(t, PGStoreOptions{})

	if live, err := store.LiveEntryPaths(ctx, nil); len(live) != 0 || err != nil {
		t.Fatalf("empty = (%v, %v)", live, err)
	}
	mock.ExpectQuery(liveEntryPathsSQL).WithArgs(`{"h1","h2"}`).WillReturnRows(sqlmock.NewRows(liveEntryColumns).
		AddRow("h1", "pjsk/api/a/h1.png"))
	live, err := store.LiveEntryPaths(ctx, []string{"h1", "h2"})
	if err != nil || len(live) != 1 {
		t.Fatalf("LiveEntryPaths() = (%v, %v)", live, err)
	}
	if _, ok := live[liveEntryKey("h1", "pjsk/api/a/h1.png")]; !ok {
		t.Fatalf("live = %v", live)
	}

	queryErr := errors.New("query failed")
	mock.ExpectQuery(liveEntryPathsSQL).WillReturnError(queryErr)
	if _, err := store.LiveEntryPaths(ctx, []string{"h1"}); !errors.Is(err, queryErr) {
		t.Fatalf("query error = %v", err)
	}
	mock.ExpectQuery(liveEntryPathsSQL).WillReturnRows(sqlmock.NewRows(liveEntryColumns).AddRow("h1", nil))
	if _, err := store.LiveEntryPaths(ctx, []string{"h1"}); err == nil || !strings.Contains(err.Error(), "scan") {
		t.Fatalf("scan error = %v", err)
	}
	iterErr := errors.New("iteration failed")
	mock.ExpectQuery(liveEntryPathsSQL).WillReturnRows(sqlmock.NewRows(liveEntryColumns).
		AddRow("h1", "p").RowError(0, iterErr))
	if _, err := store.LiveEntryPaths(ctx, []string{"h1"}); !errors.Is(err, iterErr) {
		t.Fatalf("rows error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestEnsureLegacyBackfillIndexSurfacesEachFailure(t *testing.T) {
	ctx := context.Background()
	wantErr := errors.New("index down")
	for _, tc := range []struct {
		name   string
		expect func(mock sqlmock.Sqlmock)
	}{
		{"concurrent build", func(mock sqlmock.Sqlmock) {
			mock.ExpectExec(legacyBackfillIndexConcurrentlySQL).WillReturnError(wantErr)
		}},
		{"validity probe", func(mock sqlmock.Sqlmock) {
			mock.ExpectExec(legacyBackfillIndexConcurrentlySQL).WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectQuery(legacyBackfillIndexInvalidSQL).WillReturnError(wantErr)
		}},
		{"drop of an invalid index", func(mock sqlmock.Sqlmock) {
			mock.ExpectExec(legacyBackfillIndexConcurrentlySQL).WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectQuery(legacyBackfillIndexInvalidSQL).WillReturnRows(sqlmock.NewRows([]string{"?column?"}).AddRow(1))
			mock.ExpectExec(legacyBackfillIndexDropSQL).WillReturnError(wantErr)
		}},
		{"rebuild", func(mock sqlmock.Sqlmock) {
			mock.ExpectExec(legacyBackfillIndexConcurrentlySQL).WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectQuery(legacyBackfillIndexInvalidSQL).WillReturnRows(sqlmock.NewRows([]string{"?column?"}).AddRow(1))
			mock.ExpectExec(legacyBackfillIndexDropSQL).WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectExec(legacyBackfillIndexConcurrentlySQL).WillReturnError(wantErr)
		}},
	} {
		store, mock := newEqualMockPGStore(t, PGStoreOptions{RenderIndexDDL: true})
		tc.expect(mock)
		if err := store.ensureLegacyBackfillIndex(ctx); !errors.Is(err, wantErr) {
			t.Fatalf("%s: error = %v, want %v", tc.name, err, wantErr)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
	}

	// The in-transaction form surfaces its error too, and a pending backfill
	// whose UPDATE fails is reported.
	store, mock := newEqualMockPGStore(t, PGStoreOptions{RenderIndexDDL: true})
	mock.ExpectBegin()
	mock.ExpectExec(legacyBackfillIndexSQL).WillReturnError(wantErr)
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	store.tx = tx
	if err := store.ensureLegacyBackfillIndex(ctx); !errors.Is(err, wantErr) {
		t.Fatalf("in-tx error = %v", err)
	}
	store, mock = newEqualMockPGStore(t, PGStoreOptions{RenderIndexDDL: true})
	mock.ExpectExec(legacyBackfillIndexConcurrentlySQL).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(legacyBackfillIndexInvalidSQL).WillReturnRows(sqlmock.NewRows([]string{"?column?"}))
	mock.ExpectQuery(legacyBackfillPendingSQL).WillReturnRows(sqlmock.NewRows([]string{"?column?"}).AddRow(1))
	mock.ExpectExec(legacyBackfillSQL).WillReturnError(wantErr)
	if err := store.backfillLegacyBackend(ctx); !errors.Is(err, wantErr) {
		t.Fatalf("pending backfill error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
