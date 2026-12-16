package mysekai

import (
	"context"
	"errors"

	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/pjsk/render/provider"
)

// DatabaseMasterdata serves MySekai master tables from the sekai database.
// The render provider's raw-row store (provider.DatabaseProvider.MySekai())
// implements it and owns the connection, the shared fills with their
// failure backoff, and the cache reset after an ingest; MySekai only reads.
type DatabaseMasterdata interface {
	// DatabaseConfigured reports whether a database connection backs the
	// store.
	DatabaseConfigured() bool
	// LoadDatabaseList serves one master file's rows from the database
	// only. A table that cannot be served (unmapped file, failed or
	// backed-off query) returns an error; a served but empty table returns
	// no rows and a nil error.
	LoadDatabaseList(ctx context.Context, filename string) ([]map[string]any, error)
	// LoadDatabaseMapByID is LoadDatabaseList indexed by the game id.
	LoadDatabaseMapByID(ctx context.Context, filename string) (map[int]map[string]any, error)
}

// databaseMasterdataSource adapts a DatabaseMasterdata to the controller's
// masterdataSource. It keeps no cache or connection of its own.
type databaseMasterdataSource struct {
	rows DatabaseMasterdata
	ctx  context.Context
}

// newDatabaseMasterdataSource returns nil when rows has no database.
func newDatabaseMasterdataSource(rows DatabaseMasterdata) *databaseMasterdataSource {
	if rows == nil || !rows.DatabaseConfigured() {
		return nil
	}
	return &databaseMasterdataSource{rows: rows}
}

func (s *databaseMasterdataSource) Configured() bool {
	return s != nil && s.rows != nil && s.rows.DatabaseConfigured()
}

func (s *databaseMasterdataSource) WithContext(ctx context.Context) masterdataSource {
	if s == nil {
		return nil
	}
	clone := *s
	clone.ctx = ctx
	return &clone
}

// loadList returns nil for a table the database cannot serve, so a layered
// source falls back to the local files, and for a served empty table.
func (s *databaseMasterdataSource) loadList(filename string) []map[string]any {
	if !s.Configured() {
		return nil
	}
	items, err := s.rows.LoadDatabaseList(s.ctx, filename)
	if err != nil {
		s.recordUnavailable(err)
		return nil
	}
	if len(items) == 0 {
		return nil
	}
	return items
}

func (s *databaseMasterdataSource) loadMapByID(filename string) map[int]map[string]any {
	if !s.Configured() {
		return map[int]map[string]any{}
	}
	items, err := s.rows.LoadDatabaseMapByID(s.ctx, filename)
	if err != nil || items == nil {
		s.recordUnavailable(err)
		return map[int]map[string]any{}
	}
	return items
}

// loadObject is not served from the database; the only object file
// (fixture_reaction_data.json) has no table.
func (s *databaseMasterdataSource) loadObject(string, any) bool {
	return false
}

// recordUnavailable marks the request trace when a mapped table could not
// be served. The fill failure itself is logged by the row store once per
// backoff window; files without a table are expected and not recorded.
func (s *databaseMasterdataSource) recordUnavailable(err error) {
	if err == nil || errors.Is(err, provider.ErrMySekaiTableUnmapped) || s.ctx == nil {
		return
	}
	commandtrace.RecordOperation(s.ctx, "mysekai.masterdata_unavailable", 0)
}
