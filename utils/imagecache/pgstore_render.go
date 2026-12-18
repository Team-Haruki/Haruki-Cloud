package imagecache

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/lib/pq"
)

// ErrIndexMiss marks a render index miss for callers that fold the found flag
// into an error.
var ErrIndexMiss = errors.New("imagecache: render index miss")

// Render index queries (section 5.4). Drawing writes render_cache_index rows
// in artifact mode; in cache-ref mode Cloud writes them through AdoptRender.
// Cloud also touches rows on a hit and deletes them during GC.
const (
	// upsertRenderSQL is Drawing's request-row upsert: a re-render of the key
	// replaces the row and restarts its lifetime.
	upsertRenderSQL = `INSERT INTO render_cache_index
       (request_key, content_hash, api_path, user_id, group_name, key_version, ttl_seconds, expires_at,
        created_at, last_used_at)
VALUES ($1, $2, $3, $4, $5, $6, $7::bigint,
        CASE WHEN $7::bigint > 0 THEN now() + ($7::bigint || ' seconds')::interval ELSE NULL END,
        now(), now())
ON CONFLICT (request_key) DO UPDATE
   SET content_hash = EXCLUDED.content_hash, api_path = EXCLUDED.api_path, user_id = EXCLUDED.user_id,
       group_name = EXCLUDED.group_name, key_version = EXCLUDED.key_version,
       ttl_seconds = EXCLUDED.ttl_seconds, expires_at = EXCLUDED.expires_at, last_used_at = now()`

	lookupRenderSQL = `SELECT r.content_hash, r.api_path, r.user_id, r.group_name, r.key_version, r.ttl_seconds,
       r.expires_at, r.last_used_at,
       e.group_name, e.cdn_path, e.storage_backend, e.media_type, e.size_bytes, COALESCE(e.file_path, ''),
       e.expires_at, e.last_referenced_at, e.writer_node, e.written_at
  FROM render_cache_index r JOIN image_cache_entries e ON e.hash = r.content_hash
 WHERE r.request_key = $1`

	lookupRenderLegacySQL = `SELECT r.content_hash, r.api_path, r.user_id, r.group_name, r.key_version, r.ttl_seconds,
       r.expires_at, r.last_used_at,
       e.group_name, e.cdn_path, e.storage_backend, e.media_type, e.size_bytes, COALESCE(e.file_path, ''),
       e.expires_at, e.last_referenced_at
  FROM render_cache_index r JOIN image_cache_entries e ON e.hash = r.content_hash
 WHERE r.request_key = $1`

	// touchRenderSQL is the sliding TTL: a hit restarts the row's lifetime.
	touchRenderSQL = `UPDATE render_cache_index r
   SET last_used_at = now(),
       expires_at   = CASE WHEN r.ttl_seconds > 0
                           THEN now() + (r.ttl_seconds || ' seconds')::interval
                           ELSE NULL END
 WHERE r.request_key = ANY($1)`

	deleteRenderSQL = `DELETE FROM render_cache_index WHERE request_key = ANY($1)`

	deleteExpiredRenderSQL = `DELETE FROM render_cache_index WHERE request_key = ANY($1) AND expires_at IS NOT NULL AND expires_at <= $2`

	expiredRenderKeysSQL = `SELECT request_key FROM render_cache_index
 WHERE expires_at IS NOT NULL AND expires_at < $1
 ORDER BY expires_at LIMIT $2`

	// idleNeverExpiringRenderKeysSQL selects rows without an expiry (written
	// by binaries whose rules had an infinite TTL, or by a writer sending TTL
	// 0) that no lookup has touched since the cutoff. A hit slides
	// last_used_at, so a row still in use is never selected.
	idleNeverExpiringRenderKeysSQL = `SELECT request_key FROM render_cache_index
 WHERE expires_at IS NULL AND last_used_at < $1
 ORDER BY last_used_at LIMIT $2`

	// deleteIdleNeverExpiringRenderSQL re-applies the selection at delete
	// time: a row touched or replaced since the SELECT survives.
	deleteIdleNeverExpiringRenderSQL = `DELETE FROM render_cache_index WHERE request_key = ANY($1) AND expires_at IS NULL AND last_used_at < $2`

	// storeRefEntriesSQL is orphanGarageEntriesSQL restricted to store-ref
	// rows, with the shorter store-ref cutoff. A row any render index row
	// references is never selected, whatever its class.
	storeRefEntriesSQL = `SELECT hash, group_name, cdn_path, COALESCE(file_path, ''), storage_backend, media_type,
       size_bytes, expires_at, last_referenced_at
  FROM image_cache_entries e
 WHERE e.retention_class = 'store_ref'
   AND e.storage_backend = 'garage'
   AND e.last_referenced_at < $1
   AND NOT EXISTS (SELECT 1 FROM render_cache_index r WHERE r.content_hash = e.hash)
 ORDER BY e.last_referenced_at LIMIT $2`

	// orphanGarageEntriesSQL deliberately ignores e.expires_at: Drawing only
	// ever extends it, so the reference check plus the retention window is the
	// whole lifetime rule (addendum A6).
	orphanGarageEntriesSQL = `SELECT hash, group_name, cdn_path, COALESCE(file_path, ''), storage_backend, media_type,
       size_bytes, expires_at, last_referenced_at
  FROM image_cache_entries e
 WHERE e.storage_backend = 'garage'
   AND e.last_referenced_at < $1
   AND NOT EXISTS (SELECT 1 FROM render_cache_index r WHERE r.content_hash = e.hash)
 ORDER BY e.last_referenced_at LIMIT $2`

	// deleteOrphanEntrySQL re-applies the orphan predicate at delete time: a
	// row re-referenced since the SELECT (a bumped last_referenced_at or a new
	// render_cache_index row) is left alone.
	deleteOrphanEntrySQL = `DELETE FROM image_cache_entries e
 WHERE e.hash = $1
   AND e.storage_backend = 'garage'
   AND e.last_referenced_at < $2
   AND NOT EXISTS (SELECT 1 FROM render_cache_index r WHERE r.content_hash = e.hash)`

	// garageTotalBytesSQL measures the size cap input. It scans the garage
	// rows once per GC cycle and only runs when gc_max_total_bytes is set.
	garageTotalBytesSQL = `SELECT COALESCE(sum(size_bytes), 0)::BIGINT FROM image_cache_entries WHERE storage_backend = 'garage'`

	// liveEntryPathsSQL finds rows that were re-inserted for a hash GC already
	// collected. Object keys are content-addressed, so a re-insert of the same
	// bytes records the same cdn_path; the lookup stays on the primary key.
	liveEntryPathsSQL = `SELECT hash, cdn_path FROM image_cache_entries WHERE hash = ANY($1)`
)

// RenderIndexEntry is one render_cache_index row joined with its
// image_cache_entries row.
type RenderIndexEntry struct {
	RequestKey  string
	ContentHash string
	APIPath     string
	UserID      string
	GroupName   string
	KeyVersion  int
	// TTLSeconds <= 0 means infinite.
	TTLSeconds int64
	// ExpiresAt is zero for "never".
	ExpiresAt  time.Time
	LastUsedAt time.Time
	// Entry is the joined image_cache_entries row.
	Entry ImageEntry
}

// LookupRender returns the render index row for requestKey. A missing row is
// (RenderIndexEntry{}, false, nil); any other failure is returned.
func (s *PGStore) LookupRender(ctx context.Context, requestKey string) (RenderIndexEntry, bool, error) {
	if s == nil {
		return RenderIndexEntry{}, false, nil
	}
	out := RenderIndexEntry{RequestKey: requestKey}
	var (
		expiresAt, entryExpiresAt, writtenAt sql.NullTime
		backend, mediaType, writerNode       sql.NullString
	)
	fields := []any{
		&out.ContentHash, &out.APIPath, &out.UserID, &out.GroupName, &out.KeyVersion, &out.TTLSeconds,
		&expiresAt, &out.LastUsedAt,
		&out.Entry.GroupName, &out.Entry.CDNPath, &backend, &mediaType, &out.Entry.SizeBytes, &out.Entry.FilePath,
		&entryExpiresAt, &out.Entry.LastReferencedAt,
	}
	query := lookupRenderLegacySQL
	if s.metadata.Load() {
		query = lookupRenderSQL
		fields = append(fields, &writerNode, &writtenAt)
	}
	err := s.executor().QueryRowContext(ctx, query, requestKey).Scan(fields...)
	if errors.Is(err, sql.ErrNoRows) {
		return RenderIndexEntry{}, false, nil
	}
	if err != nil {
		return RenderIndexEntry{}, false, fmt.Errorf("imagecache pgstore: lookup render: %w", err)
	}
	out.ExpiresAt = nullTime(expiresAt)
	out.Entry.Hash = out.ContentHash
	out.Entry.StorageBackend = backend.String
	if out.Entry.StorageBackend == "" {
		out.Entry.StorageBackend = inferBackend(out.Entry.FilePath)
	}
	out.Entry.MediaType = mediaType.String
	out.Entry.WriterNode = writerNode.String
	out.Entry.WrittenAt = nullTime(writtenAt)
	out.Entry.ExpiresAt = nullTime(entryExpiresAt)
	return out, true, nil
}

// upsertRender writes the render_cache_index row for hash. Callers hold the
// hash's content lock (AdoptRender).
func (s *PGStore) upsertRender(ctx context.Context, hash string, render AdoptedRender) error {
	_, err := s.executor().ExecContext(ctx, upsertRenderSQL, render.RequestKey, hash, render.APIPath, render.UserID,
		render.GroupName, render.KeyVersion, max(render.TTLSeconds, 0))
	if err != nil {
		return fmt.Errorf("imagecache pgstore: upsert render: %w", err)
	}
	return nil
}

// TouchRender slides the TTL of the given request keys and returns the number
// of rows updated. An empty key list issues no statement.
func (s *PGStore) TouchRender(ctx context.Context, keys []string) (int64, error) {
	return s.execKeys(ctx, "touch render", touchRenderSQL, keys)
}

// DeleteRender deletes the given render index rows.
func (s *PGStore) DeleteRender(ctx context.Context, keys []string) (int64, error) {
	return s.execKeys(ctx, "delete render", deleteRenderSQL, keys)
}

// DeleteExpiredRender only deletes rows still expired at the observation cutoff.
// A concurrent touch or replacement with a later expiry must survive stale cleanup.
// DeleteRender is reserved for explicit invalidation, which has different semantics.
func (s *PGStore) DeleteExpiredRender(ctx context.Context, keys []string, cutoff time.Time) (int64, error) {
	if s == nil || len(keys) == 0 {
		return 0, nil
	}
	res, err := s.executor().ExecContext(ctx, deleteExpiredRenderSQL, pq.Array(keys), cutoff)
	if err != nil {
		return 0, fmt.Errorf("imagecache pgstore: delete expired render: %w", err)
	}
	return res.RowsAffected()
}

// DeleteOrphanEntry deletes one garage image_cache_entries row only while it
// is still an orphan older than retentionCutoff, and returns the rows deleted.
func (s *PGStore) DeleteOrphanEntry(ctx context.Context, hash string, retentionCutoff time.Time) (int64, error) {
	if s == nil || hash == "" {
		return 0, nil
	}
	res, err := s.executor().ExecContext(ctx, deleteOrphanEntrySQL, hash, retentionCutoff)
	if err != nil {
		return 0, fmt.Errorf("imagecache pgstore: delete orphan entry: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("imagecache pgstore: delete orphan entry rows: %w", err)
	}
	return n, nil
}

// GarageTotalBytes returns the summed size_bytes of every garage row.
func (s *PGStore) GarageTotalBytes(ctx context.Context) (int64, error) {
	if s == nil {
		return 0, nil
	}
	var total int64
	if err := s.executor().QueryRowContext(ctx, garageTotalBytesSQL).Scan(&total); err != nil {
		return 0, fmt.Errorf("imagecache pgstore: garage total bytes: %w", err)
	}
	return total, nil
}

// LiveEntryPaths returns the cdn_path of every image_cache_entries row whose
// hash is in hashes, keyed by liveEntryKey(hash, cdn_path). An empty list issues no
// statement.
func (s *PGStore) LiveEntryPaths(ctx context.Context, hashes []string) (map[string]struct{}, error) {
	live := make(map[string]struct{})
	if s == nil || len(hashes) == 0 {
		return live, nil
	}
	rows, err := s.executor().QueryContext(ctx, liveEntryPathsSQL, pq.Array(hashes))
	if err != nil {
		return nil, fmt.Errorf("imagecache pgstore: live entry paths: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var hash, cdnPath string
		if err := rows.Scan(&hash, &cdnPath); err != nil {
			return nil, fmt.Errorf("imagecache pgstore: live entry paths scan: %w", err)
		}
		live[liveEntryKey(hash, cdnPath)] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("imagecache pgstore: live entry paths: %w", err)
	}
	return live, nil
}

func liveEntryKey(hash, cdnPath string) string {
	return hash + "\x00" + cdnPath
}

func (s *PGStore) execKeys(ctx context.Context, op, query string, keys []string) (int64, error) {
	if s == nil || len(keys) == 0 {
		return 0, nil
	}
	res, err := s.executor().ExecContext(ctx, query, pq.Array(keys))
	if err != nil {
		return 0, fmt.Errorf("imagecache pgstore: %s: %w", op, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("imagecache pgstore: %s rows: %w", op, err)
	}
	return n, nil
}

// ExpiredRenderKeys returns up to limit request keys whose finite expiry is
// before now, oldest first. Infinite rows (expires_at NULL) are never returned.
func (s *PGStore) ExpiredRenderKeys(ctx context.Context, now time.Time, limit int) ([]string, error) {
	if s == nil || limit <= 0 {
		return nil, nil
	}
	rows, err := s.executor().QueryContext(ctx, expiredRenderKeysSQL, now, limit)
	if err != nil {
		return nil, fmt.Errorf("imagecache pgstore: expired render keys: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var keys []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, fmt.Errorf("imagecache pgstore: expired render keys scan: %w", err)
		}
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("imagecache pgstore: expired render keys: %w", err)
	}
	return keys, nil
}

// IdleNeverExpiringRenderKeys returns up to limit request keys of rows that
// never expire and were last used before cutoff, least recently used first.
func (s *PGStore) IdleNeverExpiringRenderKeys(ctx context.Context, cutoff time.Time, limit int) ([]string, error) {
	if s == nil || limit <= 0 {
		return nil, nil
	}
	rows, err := s.executor().QueryContext(ctx, idleNeverExpiringRenderKeysSQL, cutoff, limit)
	if err != nil {
		return nil, fmt.Errorf("imagecache pgstore: idle render keys: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var keys []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, fmt.Errorf("imagecache pgstore: idle render keys scan: %w", err)
		}
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("imagecache pgstore: idle render keys: %w", err)
	}
	return keys, nil
}

// DeleteIdleNeverExpiringRender deletes the given rows only while they still
// never expire and were last used before cutoff.
func (s *PGStore) DeleteIdleNeverExpiringRender(ctx context.Context, keys []string, cutoff time.Time) (int64, error) {
	if s == nil || len(keys) == 0 {
		return 0, nil
	}
	res, err := s.executor().ExecContext(ctx, deleteIdleNeverExpiringRenderSQL, pq.Array(keys), cutoff)
	if err != nil {
		return 0, fmt.Errorf("imagecache pgstore: delete idle render: %w", err)
	}
	return res.RowsAffected()
}

// StoreRefEntries returns up to limit unreferenced store-ref garage rows last
// referenced before cutoff, oldest first. It returns nothing without the
// retention_class column.
func (s *PGStore) StoreRefEntries(ctx context.Context, cutoff time.Time, limit int) ([]ImageEntry, error) {
	if !s.RetentionClasses() || limit <= 0 {
		return nil, nil
	}
	return s.queryEntries(ctx, "store-ref entries", storeRefEntriesSQL, cutoff, limit)
}

// OrphanGarageEntries returns up to limit garage rows that no render index row
// references and that were last referenced before retentionCutoff, oldest
// first. legacy_disk rows are never returned.
func (s *PGStore) OrphanGarageEntries(ctx context.Context, retentionCutoff time.Time, limit int) ([]ImageEntry, error) {
	if s == nil || limit <= 0 {
		return nil, nil
	}
	return s.queryEntries(ctx, "orphan garage entries", orphanGarageEntriesSQL, retentionCutoff, limit)
}

func (s *PGStore) queryEntries(ctx context.Context, op, query string, cutoff time.Time, limit int) ([]ImageEntry, error) {
	rows, err := s.executor().QueryContext(ctx, query, cutoff, limit)
	if err != nil {
		return nil, fmt.Errorf("imagecache pgstore: %s: %w", op, err)
	}
	defer func() { _ = rows.Close() }()
	var entries []ImageEntry
	for rows.Next() {
		var (
			entry              ImageEntry
			backend, mediaType sql.NullString
			expiresAt          sql.NullTime
		)
		if err := rows.Scan(&entry.Hash, &entry.GroupName, &entry.CDNPath, &entry.FilePath, &backend, &mediaType,
			&entry.SizeBytes, &expiresAt, &entry.LastReferencedAt); err != nil {
			return nil, fmt.Errorf("imagecache pgstore: %s scan: %w", op, err)
		}
		entry.StorageBackend = backend.String
		entry.MediaType = mediaType.String
		entry.ExpiresAt = nullTime(expiresAt)
		entries = append(entries, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("imagecache pgstore: %s: %w", op, err)
	}
	return entries, nil
}

func nullTime(value sql.NullTime) time.Time {
	if value.Valid {
		return value.Time
	}
	return time.Time{}
}
