package imagecache

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"haruki-cloud/internal/core/dbpool"
	"haruki-cloud/utils/logger"

	_ "github.com/lib/pq"
)

// initSQL creates the table with cdn_path (relative path only, no domain).
const initSQL = `
CREATE TABLE IF NOT EXISTS image_cache_entries (
	hash       TEXT PRIMARY KEY,
	group_name TEXT NOT NULL,
	cdn_path   TEXT NOT NULL,
	file_path  TEXT NOT NULL,
	size_bytes BIGINT NOT NULL,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
)`

// migrateSQL renames the old cdn_url column (which stored full URLs) to cdn_path,
// then strips the domain prefix from any existing rows so that only the relative
// path is stored going forward. This is idempotent — it is a no-op once migrated.
const migrateSQL = `
DO $$ BEGIN
	IF EXISTS (
		SELECT 1 FROM information_schema.columns
		WHERE table_name = 'image_cache_entries' AND column_name = 'cdn_url'
	) AND NOT EXISTS (
		SELECT 1 FROM information_schema.columns
		WHERE table_name = 'image_cache_entries' AND column_name = 'cdn_path'
	) THEN
		ALTER TABLE image_cache_entries RENAME COLUMN cdn_url TO cdn_path;
		UPDATE image_cache_entries
			SET cdn_path = regexp_replace(cdn_path, '^https?://[^/]+/', '');
	END IF;
END $$`

// Storage backend values recorded in image_cache_entries.storage_backend.
const (
	BackendLegacyDisk = "legacy_disk"
	BackendGarage     = "garage"
)

// DefaultPGMaxOpen bounds the index pool when PGStoreOptions.MaxOpen is
// unset. The other limits are the shared dbpool defaults (MaxIdle = MaxOpen,
// 30m lifetime, 5m idle time).
const DefaultPGMaxOpen = 8

// pgPoolName is the expvar "db_pools" entry of the index pool.
const pgPoolName = "image_cache"

// widenedProbeSQL detects the widened image_cache_entries schema. The widening
// DDL ships in a later release, so the store reads and writes both shapes.
const widenedProbeSQL = `SELECT 1 FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = 'image_cache_entries' AND column_name = 'storage_backend'`

const lookupSQL = `SELECT cdn_path, COALESCE(file_path, ''), size_bytes FROM image_cache_entries WHERE hash = $1`

const lookupWidenedLegacySQL = `SELECT cdn_path, COALESCE(file_path, ''), size_bytes, storage_backend, media_type, expires_at FROM image_cache_entries WHERE hash = $1`

const lookupWidenedSQL = `SELECT cdn_path, COALESCE(file_path, ''), size_bytes, storage_backend, media_type, expires_at, writer_node, written_at FROM image_cache_entries WHERE hash = $1`

const insertSQL = `
		INSERT INTO image_cache_entries (hash, group_name, cdn_path, file_path, size_bytes)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (hash) DO UPDATE
			SET cdn_path   = EXCLUDED.cdn_path,
			    file_path  = EXCLUDED.file_path,
			    size_bytes = EXCLUDED.size_bytes`

// insertWidenedSQL never rewrites a garage row's location: Drawing may already
// serve its recorded cdn_path, and a Cloud write must not move it. Every
// conflict still bumps last_referenced_at, the GC retention input (addendum
// A6), matching Drawing's UPSERT_CONTENT.
const insertWidenedSQL = `
        INSERT INTO image_cache_entries (hash, group_name, cdn_path, file_path, size_bytes, storage_backend, media_type)
        VALUES ($1, $2, $3, $4, $5, $6, $7)
        ON CONFLICT (hash) DO UPDATE
            SET cdn_path = CASE WHEN image_cache_entries.storage_backend = 'garage' THEN image_cache_entries.cdn_path ELSE EXCLUDED.cdn_path END,
                file_path = CASE WHEN image_cache_entries.storage_backend = 'garage' THEN image_cache_entries.file_path ELSE EXCLUDED.file_path END,
                size_bytes = CASE WHEN image_cache_entries.storage_backend = 'garage' THEN image_cache_entries.size_bytes ELSE EXCLUDED.size_bytes END,
                storage_backend = CASE WHEN image_cache_entries.storage_backend = 'garage' THEN image_cache_entries.storage_backend ELSE EXCLUDED.storage_backend END,
                media_type = CASE WHEN image_cache_entries.storage_backend = 'garage' THEN image_cache_entries.media_type ELSE EXCLUDED.media_type END,
                last_referenced_at = NOW()`

const insertWidenedWithWriterSQL = `
        INSERT INTO image_cache_entries (hash, group_name, cdn_path, file_path, size_bytes, storage_backend, media_type, writer_node, written_at)
        VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
        ON CONFLICT (hash) DO UPDATE
            SET cdn_path = CASE WHEN image_cache_entries.storage_backend = 'garage' THEN image_cache_entries.cdn_path ELSE EXCLUDED.cdn_path END,
                file_path = CASE WHEN image_cache_entries.storage_backend = 'garage' THEN image_cache_entries.file_path ELSE EXCLUDED.file_path END,
                size_bytes = CASE WHEN image_cache_entries.storage_backend = 'garage' THEN image_cache_entries.size_bytes ELSE EXCLUDED.size_bytes END,
                storage_backend = CASE WHEN image_cache_entries.storage_backend = 'garage' THEN image_cache_entries.storage_backend ELSE EXCLUDED.storage_backend END,
                media_type = CASE WHEN image_cache_entries.storage_backend = 'garage' THEN image_cache_entries.media_type ELSE EXCLUDED.media_type END,
                writer_node = CASE WHEN image_cache_entries.storage_backend = 'garage' THEN image_cache_entries.writer_node ELSE EXCLUDED.writer_node END,
                written_at = CASE WHEN image_cache_entries.storage_backend = 'garage' THEN image_cache_entries.written_at ELSE EXCLUDED.written_at END,
                last_referenced_at = NOW()`

// insertRetentionSQL is insertWidenedWithWriterSQL plus retention_class. The
// longest holder wins: a conflict keeps NULL (the default retention) when
// either the stored row or the new write has it, so a short-lived write never
// shortens a row another writer recorded, and any default write lengthens it.
// Drawing's own upsert leaves the column alone.
const insertRetentionSQL = `
        INSERT INTO image_cache_entries (hash, group_name, cdn_path, file_path, size_bytes, storage_backend, media_type, writer_node, written_at, retention_class)
        VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
        ON CONFLICT (hash) DO UPDATE
            SET cdn_path = CASE WHEN image_cache_entries.storage_backend = 'garage' THEN image_cache_entries.cdn_path ELSE EXCLUDED.cdn_path END,
                file_path = CASE WHEN image_cache_entries.storage_backend = 'garage' THEN image_cache_entries.file_path ELSE EXCLUDED.file_path END,
                size_bytes = CASE WHEN image_cache_entries.storage_backend = 'garage' THEN image_cache_entries.size_bytes ELSE EXCLUDED.size_bytes END,
                storage_backend = CASE WHEN image_cache_entries.storage_backend = 'garage' THEN image_cache_entries.storage_backend ELSE EXCLUDED.storage_backend END,
                media_type = CASE WHEN image_cache_entries.storage_backend = 'garage' THEN image_cache_entries.media_type ELSE EXCLUDED.media_type END,
                writer_node = CASE WHEN image_cache_entries.storage_backend = 'garage' THEN image_cache_entries.writer_node ELSE EXCLUDED.writer_node END,
                written_at = CASE WHEN image_cache_entries.storage_backend = 'garage' THEN image_cache_entries.written_at ELSE EXCLUDED.written_at END,
                retention_class = CASE WHEN image_cache_entries.retention_class IS NULL OR EXCLUDED.retention_class IS NULL THEN NULL ELSE EXCLUDED.retention_class END,
                last_referenced_at = NOW()`

// touchEntrySQL marks a garage row as re-referenced so GC's retention window
// restarts; Cloud runs it when a dedup hit re-emits the row's URL.
const touchEntrySQL = `UPDATE image_cache_entries SET last_referenced_at = NOW() WHERE hash = $1`

// touchEntryDefaultSQL is touchEntrySQL for a holder with the default
// retention: it also clears a shorter retention_class (longest holder wins).
const touchEntryDefaultSQL = `UPDATE image_cache_entries SET last_referenced_at = NOW(), retention_class = NULL WHERE hash = $1`

// RetentionStoreRef is the retention_class of a store-ref object: a per-user
// render Cloud asked Drawing not to cache (X-Haruki-Cache-Store: 0), whose
// URL only has to outlive the bot's delivery. GC collects such a row after
// the shorter gc_store_ref_retention once nothing references it.
const RetentionStoreRef = "store_ref"

// ImageEntry is one image_cache_entries row.
type ImageEntry struct {
	Hash      string
	GroupName string
	CDNPath   string
	// FilePath is "" when the column is NULL (garage rows).
	FilePath string
	// StorageBackend is BackendLegacyDisk or BackendGarage. On the un-widened
	// schema, or when the column is NULL, it is inferred from FilePath.
	StorageBackend string
	MediaType      string
	SizeBytes      int64
	// ExpiresAt is zero for "never". It is not a lifetime signal for garage rows.
	ExpiresAt time.Time
	// LastReferencedAt is written on every re-reference and drives GC. It is
	// only read by the render index queries; Lookup leaves it zero.
	LastReferencedAt time.Time
	WriterNode       string
	WrittenAt        time.Time
	// RetentionClass is "" for the default retention or RetentionStoreRef.
	// It is written only (InsertEntry); reads leave it empty.
	RetentionClass string
}

// FreshWriterNode only pins recently uploaded objects while replicas converge.
func (e ImageEntry) FreshWriterNode(now time.Time) string {
	age := now.Sub(e.WrittenAt)
	if e.WriterNode != "" && !e.WrittenAt.IsZero() && age >= -30*time.Second && age < 120*time.Second {
		return e.WriterNode
	}
	return ""
}

// PGStoreOptions tunes the connection pool.
type PGStoreOptions struct {
	// MaxOpen bounds open connections; <= 0 selects DefaultPGMaxOpen.
	MaxOpen int
	// RenderIndexDDL runs the canonical render index DDL (renderIndexDDL) in
	// Init. Off keeps Init to today's schema statements.
	RenderIndexDDL bool
}

// PGStore is a PostgreSQL-backed metadata store for the image cache.
// It enables deduplication across restarts and multi-instance deployments.
// A nil PGStore is safe to use — all methods become no-ops.
type PGStore struct {
	db         *sql.DB
	widened    atomic.Bool
	ddlEnabled bool
	lifecycle  atomic.Bool
	metadata   atomic.Bool
	// retention reports the retention_class column (retentionDDL).
	retention atomic.Bool
	tx        *sql.Tx
}

// NewPGStore opens a PostgreSQL connection pool using the given DSN with the
// default pool limits.
func NewPGStore(dsn string) (*PGStore, error) {
	return NewPGStoreWithOptions(dsn, PGStoreOptions{})
}

// NewPGStoreWithOptions opens a PostgreSQL connection pool using the given DSN.
func NewPGStoreWithOptions(dsn string, opts PGStoreOptions) (*PGStore, error) {
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return nil, fmt.Errorf("imagecache pgstore: open: %w", err)
	}
	store := NewPGStoreFromDB(db, opts)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("imagecache pgstore: ping: %w", err)
	}
	dbpool.Register(pgPoolName, db)
	return store, nil
}

// NewPGStoreFromDB wraps an already opened pool (tests pass a sqlmock pool)
// and applies the pool limits. Init must still run before use.
func NewPGStoreFromDB(db *sql.DB, opts PGStoreOptions) *PGStore {
	configurePool(db, opts)
	return &PGStore{db: db, ddlEnabled: opts.RenderIndexDDL}
}

func configurePool(db *sql.DB, opts PGStoreOptions) {
	dbpool.Apply(db, pgPoolConfig(opts))
}

// pgPoolConfig is the index pool's limits: the shared dbpool defaults sized
// by opts.MaxOpen (<= 0 selects DefaultPGMaxOpen).
func pgPoolConfig(opts PGStoreOptions) dbpool.Config {
	maxOpen := opts.MaxOpen
	if maxOpen <= 0 {
		maxOpen = DefaultPGMaxOpen
	}
	return dbpool.Defaults(maxOpen)
}

// Init creates the image_cache_entries table if it does not exist, runs any
// pending schema migrations (e.g. renaming cdn_url → cdn_path), runs the
// render index DDL when enabled, then probes whether the widened columns exist.
func (s *PGStore) Init(ctx context.Context) error {
	if s == nil {
		return nil
	}
	if _, err := s.executor().ExecContext(ctx, initSQL); err != nil {
		return err
	}
	if _, err := s.executor().ExecContext(ctx, migrateSQL); err != nil {
		return err
	}
	if s.ddlEnabled {
		for i, stmt := range renderIndexDDL {
			var err error
			if stmt == legacyBackfillSQL {
				err = s.backfillLegacyBackend(ctx)
			} else {
				_, err = s.executor().ExecContext(ctx, stmt)
			}
			if err != nil {
				return fmt.Errorf("imagecache pgstore: render index ddl step %d: %w", i+1, err)
			}
		}
		if err := s.applyRetentionDDL(ctx); err != nil {
			return err
		}
	}
	if err := s.probeSchema(ctx); err != nil {
		return err
	}
	return s.probeLifecycleSchema(ctx)
}

// backfillLegacyBackend runs the storage_backend backfill only while a row
// still needs it. The partial index over the NULL rows is created first so
// the existence probe (and the UPDATE itself) never scans the table; after
// the one-shot backfill the index stays empty and the probe costs one
// round-trip.
func (s *PGStore) backfillLegacyBackend(ctx context.Context) error {
	if err := s.ensureLegacyBackfillIndex(ctx); err != nil {
		return err
	}
	var one int
	err := s.executor().QueryRowContext(ctx, legacyBackfillPendingSQL).Scan(&one)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return err
	}
	_, err = s.executor().ExecContext(ctx, legacyBackfillSQL)
	return err
}

// ensureLegacyBackfillIndex creates the pending-row index (ensureIndex).
func (s *PGStore) ensureLegacyBackfillIndex(ctx context.Context) error {
	return s.ensureIndex(ctx, legacyBackfillIndex)
}

// ensureIndex creates a Cloud-side index. Without an open transaction it
// builds CONCURRENTLY (writers keep going) and rebuilds an index a previous
// interrupted build left invalid; inside a transaction only the plain form is
// allowed.
func (s *PGStore) ensureIndex(ctx context.Context, index pgIndex) error {
	if s.tx != nil {
		_, err := s.tx.ExecContext(ctx, index.plain)
		return err
	}
	if _, err := s.db.ExecContext(ctx, index.concurrent); err != nil {
		return err
	}
	var one int
	err := s.db.QueryRowContext(ctx, index.invalid).Scan(&one)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return err
	}
	if _, err := s.db.ExecContext(ctx, index.drop); err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, index.concurrent)
	return err
}

// applyRetentionDDL runs retentionDDL: the retention_class column, then its
// partial index and the never-expiring render row index.
func (s *PGStore) applyRetentionDDL(ctx context.Context) error {
	if _, err := s.executor().ExecContext(ctx, retentionClassColumnSQL); err != nil {
		return fmt.Errorf("imagecache pgstore: retention ddl: %w", err)
	}
	for _, index := range []pgIndex{retentionClassIndex, neverExpiringRenderIndex} {
		if err := s.ensureIndex(ctx, index); err != nil {
			return fmt.Errorf("imagecache pgstore: retention ddl: %w", err)
		}
	}
	return nil
}

func (s *PGStore) probeSchema(ctx context.Context) error {
	var one int
	err := s.executor().QueryRowContext(ctx, widenedProbeSQL).Scan(&one)
	switch {
	case err == nil:
		s.widened.Store(true)
	case errors.Is(err, sql.ErrNoRows):
		s.widened.Store(false)
	default:
		return fmt.Errorf("imagecache pgstore: schema probe: %w", err)
	}
	return nil
}

// Widened reports whether Init found the widened schema.
func (s *PGStore) Widened() bool {
	return s != nil && s.widened.Load()
}

// Lookup returns the stored row for a previously stored image hash. A missing
// row is (ImageEntry{}, false, nil); any other failure is returned so the
// caller can log it instead of treating it as a silent miss. CDNPath is
// relative: the caller prepends a public base URL.
func (s *PGStore) Lookup(ctx context.Context, hash string) (ImageEntry, bool, error) {
	if s == nil {
		return ImageEntry{}, false, nil
	}
	entry := ImageEntry{Hash: hash}
	var err error
	if s.Widened() {
		var backend, mediaType, writerNode sql.NullString
		var expiresAt, writtenAt sql.NullTime
		query := lookupWidenedLegacySQL
		fields := []any{&entry.CDNPath, &entry.FilePath, &entry.SizeBytes, &backend, &mediaType, &expiresAt}
		if s.metadata.Load() {
			query = lookupWidenedSQL
			fields = append(fields, &writerNode, &writtenAt)
		}
		err = s.executor().QueryRowContext(ctx, query, hash).Scan(fields...)
		entry.StorageBackend = backend.String
		entry.MediaType = mediaType.String
		entry.WriterNode = writerNode.String
		entry.WrittenAt = nullTime(writtenAt)
		if expiresAt.Valid {
			entry.ExpiresAt = expiresAt.Time
		}
	} else {
		err = s.executor().QueryRowContext(ctx, lookupSQL, hash).Scan(&entry.CDNPath, &entry.FilePath, &entry.SizeBytes)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return ImageEntry{}, false, nil
	}
	if err != nil {
		return ImageEntry{}, false, fmt.Errorf("imagecache pgstore: lookup: %w", err)
	}
	if entry.StorageBackend == "" {
		entry.StorageBackend = inferBackend(entry.FilePath)
	}
	return entry, true, nil
}

func inferBackend(filePath string) string {
	if filePath == "" {
		return BackendGarage
	}
	return BackendLegacyDisk
}

// InsertEntry records an image cache row. CDNPath must be a relative path (no
// scheme or domain), e.g. "pjsk/abc123.png". An existing row for the same hash
// is updated in place (on the widened schema, never a garage row).
func (s *PGStore) InsertEntry(ctx context.Context, e ImageEntry) error {
	if s == nil {
		return nil
	}
	var err error
	if s.Widened() {
		backend := e.StorageBackend
		if backend == "" {
			backend = inferBackend(e.FilePath)
		}
		query := insertWidenedSQL
		args := []any{e.Hash, e.GroupName, e.CDNPath, nullIfEmpty(e.FilePath), e.SizeBytes, backend, nullIfEmpty(e.MediaType)}
		if s.metadata.Load() {
			query = insertWidenedWithWriterSQL
			args = append(args, nullIfEmpty(e.WriterNode), sql.NullTime{Time: e.WrittenAt, Valid: !e.WrittenAt.IsZero()})
			if s.retention.Load() {
				query = insertRetentionSQL
				args = append(args, nullIfEmpty(e.RetentionClass))
			}
		}
		_, err = s.executor().ExecContext(ctx, query, args...)
	} else {
		_, err = s.executor().ExecContext(ctx, insertSQL, e.Hash, e.GroupName, e.CDNPath, e.FilePath, e.SizeBytes)
	}
	if err != nil {
		return fmt.Errorf("imagecache pgstore: insert: %w", err)
	}
	return nil
}

// TouchEntry bumps last_referenced_at for hash on behalf of a holder with the
// default retention, which also clears a shorter retention_class. It is a
// no-op on the un-widened schema, which has no such column.
func (s *PGStore) TouchEntry(ctx context.Context, hash string) error {
	return s.touchEntry(ctx, hash, "")
}

// touchEntry bumps last_referenced_at for a holder of retentionClass. Only a
// default holder ("") clears the row's retention_class.
func (s *PGStore) touchEntry(ctx context.Context, hash, retentionClass string) error {
	if !s.Widened() || hash == "" {
		return nil
	}
	query := touchEntrySQL
	if retentionClass == "" && s.retention.Load() {
		query = touchEntryDefaultSQL
	}
	if _, err := s.executor().ExecContext(ctx, query, hash); err != nil {
		return fmt.Errorf("imagecache pgstore: touch entry: %w", err)
	}
	return nil
}

func nullIfEmpty(value string) sql.NullString {
	return sql.NullString{String: value, Valid: value != ""}
}

// Insert records a legacy disk row and logs a failure at ERROR. It is kept
// for the drawing render cache's legacy write side.
func (s *PGStore) Insert(ctx context.Context, hash, groupName, cdnPath, filePath string, sizeBytes int64) {
	if s == nil {
		return
	}
	err := s.InsertEntry(ctx, ImageEntry{
		Hash: hash, GroupName: groupName, CDNPath: cdnPath, FilePath: filePath,
		StorageBackend: BackendLegacyDisk, MediaType: mediaTypeFromPath(cdnPath), SizeBytes: sizeBytes,
	})
	if err != nil {
		logger.ErrorContext(ctx, "image cache index insert failed", "error", err)
	}
}

// Close releases the database connection pool.
func (s *PGStore) Close() error {
	if s == nil {
		return nil
	}
	dbpool.Unregister(pgPoolName, s.db)
	return s.db.Close()
}
