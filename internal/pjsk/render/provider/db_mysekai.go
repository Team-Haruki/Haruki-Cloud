package provider

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode"

	sekaiDB "haruki-cloud/database/sekai"
	"haruki-cloud/internal/core/dbpool"
	"haruki-cloud/internal/observability/commandtrace"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/cachefill"
	"haruki-cloud/utils/logger"
)

var providerLogger = logger.NewLoggerFromGlobal("MasterdataProvider")

// mysekaiFileToTable maps a master JSON file to the table that holds its
// rows. Besides the MySekai tables it lists the tables Cloud forwards as
// whole rows (custom profile resources, omikujis, unit story episode groups,
// event stories), which need the camelCase map shape rather than a typed
// model. It also serves every table the MySekai controller reads from the
// database; resourceBoxes.json carries only the MySekai converter boxes
// (see mysekaiPostgresTableQueries), typed resource box reads go through ent.
var mysekaiFileToTable = map[string]string{
	"playerFrameParts.json":                                   "playerframeparts",
	"cards.json":                                              "cards",
	"birthdayParties.json":                                    "birthdayparties",
	"birthdayPartyDeliveryTotalRewards.json":                  "birthdaypartydeliverytotalrewards",
	"boostItems.json":                                         "boostitems",
	"resourceBoxes.json":                                      "resourceboxes",
	"characterArchiveMysekaiCharacterTalkGroups.json":         "characterarchivemysekaicharactertalkgroups",
	"customMusicScoreTags.json":                               "custommusicscoretags",
	"customProfileCharacterIconResources.json":                "customprofilecharactericonresources",
	"customProfileCollectionResources.json":                   "customprofilecollectionresources",
	"customProfileEtcResources.json":                          "customprofileetcresources",
	"customProfileGeneralBackgroundResources.json":            "customprofilegeneralbackgroundresources",
	"customProfileMaterialResources.json":                     "customprofilematerialresources",
	"customProfileMemberStandingPictureResources.json":        "customprofilememberstandingpictureresources",
	"customProfilePlayerInfoResources.json":                   "customprofileplayerinforesources",
	"customProfileShapeResources.json":                        "customprofileshaperesources",
	"customProfileStoryBackgroundResources.json":              "customprofilestorybackgroundresources",
	"customProfileTextColors.json":                            "customprofiletextcolors",
	"customProfileTextFonts.json":                             "customprofiletextfonts",
	"customProfileUserInterfaceIconResources.json":            "customprofileuserinterfaceiconresources",
	"eventStories.json":                                       "eventstories",
	"gameCharacters.json":                                     "gamecharacters",
	"gameCharacterUnits.json":                                 "gamecharacterunits",
	"limitedTimeMusics.json":                                  "limitedtimemusics",
	"musicTags.json":                                          "musictags",
	"musics.json":                                             "musics",
	"mysekaiBlueprintMysekaiMaterialCosts.json":               "mysekaiblueprintmysekaimaterialcosts",
	"mysekaiBlueprints.json":                                  "mysekaiblueprints",
	"mysekaiCharacterTalkConditionGroups.json":                "mysekaicharactertalkconditiongroups",
	"mysekaiCharacterTalkConditions.json":                     "mysekaicharactertalkconditions",
	"mysekaiCharacterTalks.json":                              "mysekaicharactertalks",
	"mysekaiCustomFixtures.json":                              "mysekaicustomfixtures",
	"mysekaiFixtureGameCharacterGroupPerformanceBonuses.json": "mysekaifixturegamecharactergroupperformancebonuses",
	"mysekaiFixtureGameCharacterGroups.json":                  "mysekaifixturegamecharactergroups",
	"mysekaiFixtureMainGenres.json":                           "mysekaifixturemaingenres",
	"mysekaiFixtureOnlyDisassembleMaterials.json":             "mysekaifixtureonlydisassemblematerials",
	"mysekaiFixtureSubGenres.json":                            "mysekaifixturesubgenres",
	"mysekaiFixtureTags.json":                                 "mysekaifixturetags",
	"mysekaiFixtures.json":                                    "mysekaifixtures",
	"mysekaiGameCharacterUnitGroups.json":                     "mysekaigamecharacterunitgroups",
	"mysekaiGateCharacterLotteries.json":                      "mysekaigatecharacterlotteries",
	"mysekaiGateCommonSkins.json":                             "mysekaigatecommonskins",
	"mysekaiGateMaterialGroups.json":                          "mysekaigatematerialgroups",
	"mysekaiGateSkins.json":                                   "mysekaigateskins",
	"mysekaiGateUnitSkins.json":                               "mysekaigateunitskins",
	"mysekaiGates.json":                                       "mysekaigates",
	"mysekaiHousingCompetitions.json":                         "mysekaihousingcompetitions",
	"mysekaiItems.json":                                       "mysekaiitems",
	"mysekaiMaterialGameCharacterRelations.json":              "mysekaimaterialgamecharacterrelations",
	"mysekaiMaterials.json":                                   "mysekaimaterials",
	"mysekaiMusicRecords.json":                                "mysekaimusicrecords",
	"mysekaiPhenomenaBackgroundColors.json":                   "mysekaiphenomenabackgroundcolors",
	"mysekaiPhenomenas.json":                                  "mysekaiphenomenas",
	"mysekaiRankReleases.json":                                "mysekairankreleases",
	"mysekaiSiteHarvestFixtures.json":                         "mysekaisiteharvestfixtures",
	"mysekaiSiteLayouts.json":                                 "mysekaisitelayouts",
	"mysekaiSiteLevels.json":                                  "mysekaisitelevels",
	"omikujis.json":                                           "omikujis",
	"unitStoryEpisodeGroups.json":                             "unitstoryepisodegroups",
	"areas.json":                                              "areas",
	"honorBackgrounds.json":                                   "honorbackgrounds",
	"honorGroups.json":                                        "honorgroups",
	"honorWords.json":                                         "honorwords",
	"materials.json":                                          "materials",
	"mysekaiBlueprintTermMysekaiMaterialCosts.json":           "mysekaiblueprinttermmysekaimaterialcosts",
	"mysekaiBlueprintTerms.json":                              "mysekaiblueprintterms",
	"mysekaiShopCosts.json":                                   "mysekaishopcosts",
	"mysekaiTools.json":                                       "mysekaitools",
	"mysekaiBlueprintShops.json":                              "mysekaiblueprintshops",
	"mysekaiMaterialPossessions.json":                         "mysekaimaterialpossessions",
	"mysekaiRankObtainedExps.json":                            "mysekairankobtainedexps",
	"mysekaiShops.json":                                       "mysekaishops",
	"mysekaiSiteBulkHarvestTargetGroups.json":                 "mysekaisitebulkharvesttargetgroups",
	"mysekaiSiteBulkHarvestTargets.json":                      "mysekaisitebulkharvesttargets",
	"mysekaiSiteBulkHarvests.json":                            "mysekaisitebulkharvests",
	"virtualItems.json":                                       "virtualitems",
	"virtualLiveGroups.json":                                  "virtuallivegroups",
	"virtualLives.json":                                       "virtuallives",
	soloVirtualLivesFile:                                      "virtuallives_solo",
}

// MasterRowSource is implemented by row stores that can say whether a master
// table was served at all. ok is false only when neither the database nor a
// local store answered (no database, query error, or missing file); a served
// but empty table reports ok with no rows.
type MasterRowSource interface {
	LoadMasterRows(ctx context.Context, filename string) (rows map[int]map[string]any, ok bool)
}

// errCacheFillStale reports a fill whose result was discarded because the
// cache was reset while it ran; the caller fills again.
var errCacheFillStale = errors.New("cache fill result predates a reset")

// ErrMySekaiDatabaseUnconfigured reports a row store without a database
// handle (no DSN, or the driver rejected it). A database that is only
// unreachable keeps its handle and fails per fill instead.
var ErrMySekaiDatabaseUnconfigured = errors.New("master row database is not configured")

// ErrMySekaiTableUnmapped reports a master file that has no database table.
var ErrMySekaiTableUnmapped = errors.New("master file has no database table")

type dbMySekaiProvider struct {
	client *sekaiDB.Client
	region renderregion.Value
	local  *localMySekaiProvider

	db     *sql.DB
	dbType string
	// query reads one table's rows; nil means queryTable. Tests replace it
	// to hold a query open.
	query func(ctx context.Context, table string) ([]map[string]any, error)

	mu         sync.Mutex
	lists      map[string][]map[string]any
	mapsByID   map[string]map[int]map[string]any
	generation uint64
	fill       cachefill.Group
}

func newDBMySekaiProvider(client *sekaiDB.Client, region renderregion.Value, cfg databaseProviderConfig) *dbMySekaiProvider {
	p := &dbMySekaiProvider{
		client:   client,
		region:   region,
		dbType:   strings.TrimSpace(cfg.sekaiDBType),
		lists:    make(map[string][]map[string]any),
		mapsByID: make(map[string]map[int]map[string]any),
	}
	p.fill.Cache, p.fill.Region = "mysekai", region.String()
	if p.dbType == "" {
		p.dbType = "postgres"
	}
	dsn := strings.TrimSpace(cfg.sekaiDSN)
	if dsn == "" {
		return p
	}
	db, err := sql.Open(p.dbType, dsn)
	if err != nil {
		return p
	}
	dbpool.Apply(db, cfg.sekaiPool.WithDefaults(dbpool.Defaults(1)))
	// sql.DB connects lazily and reconnects on demand, so a database that
	// does not answer yet (Cloud started while PostgreSQL was still coming
	// up) keeps its handle: fills fail into the fill backoff until it
	// answers, and the rows come back without a restart.
	if err := pingMySekaiDatabase(db); err != nil {
		providerLogger.Warn("sekai row database did not answer at startup; rows load once it does",
			slog.String("region", region.String()), slog.Any("error", err))
	}
	dbpool.Register(providerPoolName, db)
	p.db = db
	return p
}

// mysekaiStartupPingTimeout bounds the startup reachability check so an
// unroutable database host does not stall provider construction.
const mysekaiStartupPingTimeout = 5 * time.Second

func pingMySekaiDatabase(db *sql.DB) error {
	// Lifecycle: startup reachability check during provider construction.
	ctx, cancel := context.WithTimeout(context.Background(), mysekaiStartupPingTimeout)
	defer cancel()
	return db.PingContext(ctx)
}

func (p *dbMySekaiProvider) Configured() bool {
	return p != nil && (p.db != nil || p.local != nil && p.local.Configured())
}

// DatabaseConfigured reports whether a database handle backs the store,
// whatever the local fallback. It stays true while the database is
// unreachable, so consumers keep asking and recover when it answers.
func (p *dbMySekaiProvider) DatabaseConfigured() bool {
	return p != nil && p.db != nil
}

func (p *dbMySekaiProvider) LoadList(filename string) []map[string]any {
	// Interface adapter: provider.MySekai.LoadList has no context.
	return p.LoadListContext(context.Background(), filename)
}

// LoadListContext serves a table from the database first. A served but
// empty table falls back to the local store when one is configured (the
// table exists before its first ingest), and a database that cannot answer
// falls back the same way.
func (p *dbMySekaiProvider) LoadListContext(ctx context.Context, filename string) []map[string]any {
	if p == nil {
		return nil
	}
	items, ok := p.loadDBList(ctx, filename)
	if ok && len(items) > 0 {
		return items
	}
	if p.local != nil {
		if fallback := p.local.LoadList(filename); fallback != nil {
			return fallback
		}
	}
	if ok {
		return items
	}
	return nil
}

func (p *dbMySekaiProvider) LoadMapByID(filename string) map[int]map[string]any {
	// Interface adapter: provider.MySekai.LoadMapByID has no context.
	return p.LoadMapByIDContext(context.Background(), filename)
}

func (p *dbMySekaiProvider) LoadMapByIDContext(ctx context.Context, filename string) map[int]map[string]any {
	rows, _ := p.LoadMasterRows(ctx, filename)
	return rows
}

// LoadMasterRows implements MasterRowSource with the LoadListContext
// precedence: database rows, else the local store, else the served empty
// table.
func (p *dbMySekaiProvider) LoadMasterRows(ctx context.Context, filename string) (map[int]map[string]any, bool) {
	if p == nil {
		return nil, false
	}
	items, ok := p.loadDBMapByID(ctx, filename)
	if ok && len(items) > 0 {
		return items, true
	}
	if p.local != nil {
		if fallback := p.local.LoadMapByID(filename); fallback != nil {
			return fallback, true
		}
	}
	if ok {
		return items, true
	}
	return nil, false
}

func (p *dbMySekaiProvider) LoadObject(filename string, target any) bool {
	if p == nil || p.local == nil {
		return false
	}
	return p.local.LoadObject(filename, target)
}

func (p *dbMySekaiProvider) Close() error {
	if p == nil || p.db == nil {
		return nil
	}
	dbpool.Unregister(providerPoolName, p.db)
	return p.db.Close()
}

const providerPoolName = "sekai_provider"

func (p *dbMySekaiProvider) loadDBList(ctx context.Context, filename string) ([]map[string]any, bool) {
	items, err := p.LoadDatabaseList(ctx, filename)
	return items, err == nil
}

// LoadDatabaseList serves one table from the database only, without the
// local fallback. The rows are cached until the masterdata cache is reset
// (the registry poll and the Sekai DB sync reset it after an ingest); a
// fill that straddles a reset is discarded and run again so rows read
// before the ingest are never cached. Concurrent callers share one query,
// and a query error is returned and not cached: the table is not queried
// again until the fill backoff elapses (the failure is logged once per
// window), after which the next call retries. A served but empty table
// returns no rows and a nil error.
func (p *dbMySekaiProvider) LoadDatabaseList(ctx context.Context, filename string) ([]map[string]any, error) {
	if p == nil || p.db == nil {
		return nil, ErrMySekaiDatabaseUnconfigured
	}
	table, ok := mysekaiFileToTable[filename]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrMySekaiTableUnmapped, filename)
	}

	for {
		p.mu.Lock()
		items, ok := p.lists[filename]
		p.mu.Unlock()
		if ok {
			return items, nil
		}

		err := p.fill.Do(ctx, filename, func(fillCtx context.Context) error {
			return p.fillDBList(fillCtx, filename, table)
		})
		if err != nil && !errors.Is(err, errCacheFillStale) {
			return nil, err
		}
	}
}

func (p *dbMySekaiProvider) fillDBList(ctx context.Context, filename, table string) error {
	p.mu.Lock()
	_, cached := p.lists[filename]
	generation := p.generation
	p.mu.Unlock()
	if cached {
		return nil
	}

	query := p.query
	if query == nil {
		query = p.queryTable
	}
	items, err := query(ctx, table)
	if err != nil {
		return err
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if generation != p.generation {
		return errCacheFillStale
	}
	if _, cached := p.lists[filename]; !cached {
		p.lists[filename] = items
	}
	return nil
}

func (p *dbMySekaiProvider) loadDBMapByID(ctx context.Context, filename string) (map[int]map[string]any, bool) {
	rows, err := p.LoadDatabaseMapByID(ctx, filename)
	return rows, err == nil
}

// LoadDatabaseMapByID is LoadDatabaseList indexed by the game id (rows
// without one are skipped). The index is cached with the rows and dropped
// by the same reset; an index built from rows that a reset replaced while
// it was built is discarded and built again.
func (p *dbMySekaiProvider) LoadDatabaseMapByID(ctx context.Context, filename string) (map[int]map[string]any, error) {
	if p == nil || p.db == nil {
		return nil, ErrMySekaiDatabaseUnconfigured
	}

	for {
		p.mu.Lock()
		if cached, ok := p.mapsByID[filename]; ok {
			p.mu.Unlock()
			return cached, nil
		}
		generation := p.generation
		p.mu.Unlock()

		items, err := p.LoadDatabaseList(ctx, filename)
		if err != nil {
			return nil, err
		}
		result := make(map[int]map[string]any, len(items))
		for _, item := range items {
			if id, ok := interfaceToInt(item["id"]); ok && id != 0 {
				result[id] = item
			}
		}

		p.mu.Lock()
		if generation != p.generation {
			p.mu.Unlock()
			continue
		}
		if cached, ok := p.mapsByID[filename]; ok {
			p.mu.Unlock()
			return cached, nil
		}
		p.mapsByID[filename] = result
		p.mu.Unlock()
		return result, nil
	}
}

func (p *dbMySekaiProvider) queryTable(ctx context.Context, table string) ([]map[string]any, error) {
	// The query duration includes iteration and the separately measured decode work.
	finishQuery := commandtrace.MeasureOperation(ctx, "mysekai.provider_query")
	defer finishQuery()

	rows, err := queryMySekaiTable(ctx, p.db, p.dbType, table, renderregion.WithDefault(p.region).String())
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	colTypes, _ := rows.ColumnTypes()

	result := make([]map[string]any, 0)
	hasTrace := commandtrace.FromContext(ctx) != nil
	var decodeElapsed time.Duration
	defer func() {
		commandtrace.RecordOperation(ctx, "mysekai.provider_decode", decodeElapsed)
	}()
	for rows.Next() {
		values := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}

		var decodeStarted time.Time
		if hasTrace {
			decodeStarted = time.Now()
		}
		item := make(map[string]any, len(cols))
		for i, col := range cols {
			key := mysekaiColumnKey(col)
			if key == "" || values[i] == nil {
				continue
			}
			item[key] = normalizeDBMasterdataValue(values[i], colTypes, i)
		}
		result = append(result, item)
		if hasTrace {
			decodeElapsed += time.Since(decodeStarted)
		}
	}
	return result, rows.Err()
}

// Keep complete statements in these whitelists because SQL identifiers cannot
// be passed as bind parameters.
var mysekaiPostgresTableQueries = map[string]string{
	"playerframeparts":                  `SELECT * FROM "playerframeparts" WHERE server_region = $1`,
	"cards":                             `SELECT * FROM "cards" WHERE server_region = $1`,
	"birthdayparties":                   `SELECT * FROM "birthdayparties" WHERE server_region = $1`,
	"birthdaypartydeliverytotalrewards": `SELECT * FROM "birthdaypartydeliverytotalrewards" WHERE server_region = $1`,
	"boostitems":                        `SELECT * FROM "boostitems" WHERE server_region = $1`,
	// Only the MySekai converter reads resource boxes as rows.
	"resourceboxes": `SELECT * FROM "resourceboxes" WHERE server_region = $1 AND resource_box_purpose IN ('mysekai_convert_consumption', 'mysekai_convert_obtain')`,
	"characterarchivemysekaicharactertalkgroups":         `SELECT * FROM "characterarchivemysekaicharactertalkgroups" WHERE server_region = $1`,
	"custommusicscoretags":                               `SELECT * FROM "custommusicscoretags" WHERE server_region = $1`,
	"customprofilecharactericonresources":                `SELECT * FROM "customprofilecharactericonresources" WHERE server_region = $1`,
	"customprofilecollectionresources":                   `SELECT * FROM "customprofilecollectionresources" WHERE server_region = $1`,
	"customprofileetcresources":                          `SELECT * FROM "customprofileetcresources" WHERE server_region = $1`,
	"customprofilegeneralbackgroundresources":            `SELECT * FROM "customprofilegeneralbackgroundresources" WHERE server_region = $1`,
	"customprofilematerialresources":                     `SELECT * FROM "customprofilematerialresources" WHERE server_region = $1`,
	"customprofilememberstandingpictureresources":        `SELECT * FROM "customprofilememberstandingpictureresources" WHERE server_region = $1`,
	"customprofileplayerinforesources":                   `SELECT * FROM "customprofileplayerinforesources" WHERE server_region = $1`,
	"customprofileshaperesources":                        `SELECT * FROM "customprofileshaperesources" WHERE server_region = $1`,
	"customprofilestorybackgroundresources":              `SELECT * FROM "customprofilestorybackgroundresources" WHERE server_region = $1`,
	"customprofiletextcolors":                            `SELECT * FROM "customprofiletextcolors" WHERE server_region = $1`,
	"customprofiletextfonts":                             `SELECT * FROM "customprofiletextfonts" WHERE server_region = $1`,
	"customprofileuserinterfaceiconresources":            `SELECT * FROM "customprofileuserinterfaceiconresources" WHERE server_region = $1`,
	"eventstories":                                       `SELECT * FROM "eventstories" WHERE server_region = $1`,
	"gamecharacters":                                     `SELECT * FROM "gamecharacters" WHERE server_region = $1`,
	"gamecharacterunits":                                 `SELECT * FROM "gamecharacterunits" WHERE server_region = $1`,
	"limitedtimemusics":                                  `SELECT * FROM "limitedtimemusics" WHERE server_region = $1`,
	"musics":                                             `SELECT * FROM "musics" WHERE server_region = $1`,
	"musictags":                                          `SELECT * FROM "musictags" WHERE server_region = $1`,
	"mysekaiblueprintmysekaimaterialcosts":               `SELECT * FROM "mysekaiblueprintmysekaimaterialcosts" WHERE server_region = $1`,
	"mysekaiblueprints":                                  `SELECT * FROM "mysekaiblueprints" WHERE server_region = $1`,
	"mysekaicharactertalkconditiongroups":                `SELECT * FROM "mysekaicharactertalkconditiongroups" WHERE server_region = $1`,
	"mysekaicharactertalkconditions":                     `SELECT * FROM "mysekaicharactertalkconditions" WHERE server_region = $1`,
	"mysekaicharactertalks":                              `SELECT * FROM "mysekaicharactertalks" WHERE server_region = $1`,
	"mysekaicustomfixtures":                              `SELECT * FROM "mysekaicustomfixtures" WHERE server_region = $1`,
	"mysekaifixturegamecharactergroupperformancebonuses": `SELECT * FROM "mysekaifixturegamecharactergroupperformancebonuses" WHERE server_region = $1`,
	"mysekaifixturegamecharactergroups":                  `SELECT * FROM "mysekaifixturegamecharactergroups" WHERE server_region = $1`,
	"mysekaifixturemaingenres":                           `SELECT * FROM "mysekaifixturemaingenres" WHERE server_region = $1`,
	"mysekaifixtureonlydisassemblematerials":             `SELECT * FROM "mysekaifixtureonlydisassemblematerials" WHERE server_region = $1`,
	"mysekaifixtures":                                    `SELECT * FROM "mysekaifixtures" WHERE server_region = $1`,
	"mysekaifixturesubgenres":                            `SELECT * FROM "mysekaifixturesubgenres" WHERE server_region = $1`,
	"mysekaifixturetags":                                 `SELECT * FROM "mysekaifixturetags" WHERE server_region = $1`,
	"mysekaigamecharacterunitgroups":                     `SELECT * FROM "mysekaigamecharacterunitgroups" WHERE server_region = $1`,
	"mysekaigatecharacterlotteries":                      `SELECT * FROM "mysekaigatecharacterlotteries" WHERE server_region = $1`,
	"mysekaigatecommonskins":                             `SELECT * FROM "mysekaigatecommonskins" WHERE server_region = $1`,
	"mysekaigatematerialgroups":                          `SELECT * FROM "mysekaigatematerialgroups" WHERE server_region = $1`,
	"mysekaigates":                                       `SELECT * FROM "mysekaigates" WHERE server_region = $1`,
	"mysekaigateskins":                                   `SELECT * FROM "mysekaigateskins" WHERE server_region = $1`,
	"mysekaigateunitskins":                               `SELECT * FROM "mysekaigateunitskins" WHERE server_region = $1`,
	"mysekaihousingcompetitions":                         `SELECT * FROM "mysekaihousingcompetitions" WHERE server_region = $1`,
	"mysekaiitems":                                       `SELECT * FROM "mysekaiitems" WHERE server_region = $1`,
	"mysekaimaterialgamecharacterrelations":              `SELECT * FROM "mysekaimaterialgamecharacterrelations" WHERE server_region = $1`,
	"mysekaimaterials":                                   `SELECT * FROM "mysekaimaterials" WHERE server_region = $1`,
	"mysekaimusicrecords":                                `SELECT * FROM "mysekaimusicrecords" WHERE server_region = $1`,
	"mysekaiphenomenabackgroundcolors":                   `SELECT * FROM "mysekaiphenomenabackgroundcolors" WHERE server_region = $1`,
	"mysekaiphenomenas":                                  `SELECT * FROM "mysekaiphenomenas" WHERE server_region = $1`,
	"mysekairankreleases":                                `SELECT * FROM "mysekairankreleases" WHERE server_region = $1`,
	"mysekaisiteharvestfixtures":                         `SELECT * FROM "mysekaisiteharvestfixtures" WHERE server_region = $1`,
	"mysekaisitelayouts":                                 `SELECT * FROM "mysekaisitelayouts" WHERE server_region = $1`,
	"mysekaisitelevels":                                  `SELECT * FROM "mysekaisitelevels" WHERE server_region = $1`,
	"omikujis":                                           `SELECT * FROM "omikujis" WHERE server_region = $1`,
	"unitstoryepisodegroups":                             `SELECT * FROM "unitstoryepisodegroups" WHERE server_region = $1`,
	"areas":                                              `SELECT * FROM "areas" WHERE server_region = $1`,
	"honorbackgrounds":                                   `SELECT * FROM "honorbackgrounds" WHERE server_region = $1`,
	"honorgroups":                                        `SELECT * FROM "honorgroups" WHERE server_region = $1`,
	"honorwords":                                         `SELECT * FROM "honorwords" WHERE server_region = $1`,
	"materials":                                          `SELECT * FROM "materials" WHERE server_region = $1`,
	"mysekaiblueprinttermmysekaimaterialcosts":           `SELECT * FROM "mysekaiblueprinttermmysekaimaterialcosts" WHERE server_region = $1`,
	"mysekaiblueprintterms":                              `SELECT * FROM "mysekaiblueprintterms" WHERE server_region = $1`,
	"mysekaishopcosts":                                   `SELECT * FROM "mysekaishopcosts" WHERE server_region = $1`,
	"mysekaitools":                                       `SELECT * FROM "mysekaitools" WHERE server_region = $1`,
	"mysekaiblueprintshops":                              `SELECT * FROM "mysekaiblueprintshops" WHERE server_region = $1`,
	"mysekaimaterialpossessions":                         `SELECT * FROM "mysekaimaterialpossessions" WHERE server_region = $1`,
	"mysekairankobtainedexps":                            `SELECT * FROM "mysekairankobtainedexps" WHERE server_region = $1`,
	"mysekaishops":                                       `SELECT * FROM "mysekaishops" WHERE server_region = $1`,
	"mysekaisitebulkharvests":                            `SELECT * FROM "mysekaisitebulkharvests" WHERE server_region = $1`,
	"mysekaisitebulkharvesttargetgroups":                 `SELECT * FROM "mysekaisitebulkharvesttargetgroups" WHERE server_region = $1`,
	"mysekaisitebulkharvesttargets":                      `SELECT * FROM "mysekaisitebulkharvesttargets" WHERE server_region = $1`,
	"virtualitems":                                       `SELECT * FROM "virtualitems" WHERE server_region = $1`,
	"virtuallivegroups":                                  `SELECT * FROM "virtuallivegroups" WHERE server_region = $1`,
	"virtuallives":                                       `SELECT * FROM "virtuallives" WHERE server_region = $1`,
	"virtuallives_solo":                                  `SELECT * FROM "virtuallives" WHERE server_region = $1 AND virtual_live_type = 'solo_virtual_live'`,
}

var mysekaiQuestionMarkTableQueries = map[string]string{
	"playerframeparts":                  "SELECT * FROM playerframeparts WHERE server_region = ?",
	"cards":                             `SELECT * FROM cards WHERE server_region = ?`,
	"birthdayparties":                   `SELECT * FROM birthdayparties WHERE server_region = ?`,
	"birthdaypartydeliverytotalrewards": `SELECT * FROM birthdaypartydeliverytotalrewards WHERE server_region = ?`,
	"boostitems":                        `SELECT * FROM boostitems WHERE server_region = ?`,
	"resourceboxes":                     `SELECT * FROM resourceboxes WHERE server_region = ? AND resource_box_purpose IN ('mysekai_convert_consumption', 'mysekai_convert_obtain')`,
	"characterarchivemysekaicharactertalkgroups":         `SELECT * FROM characterarchivemysekaicharactertalkgroups WHERE server_region = ?`,
	"custommusicscoretags":                               `SELECT * FROM custommusicscoretags WHERE server_region = ?`,
	"customprofilecharactericonresources":                `SELECT * FROM customprofilecharactericonresources WHERE server_region = ?`,
	"customprofilecollectionresources":                   `SELECT * FROM customprofilecollectionresources WHERE server_region = ?`,
	"customprofileetcresources":                          `SELECT * FROM customprofileetcresources WHERE server_region = ?`,
	"customprofilegeneralbackgroundresources":            `SELECT * FROM customprofilegeneralbackgroundresources WHERE server_region = ?`,
	"customprofilematerialresources":                     `SELECT * FROM customprofilematerialresources WHERE server_region = ?`,
	"customprofilememberstandingpictureresources":        `SELECT * FROM customprofilememberstandingpictureresources WHERE server_region = ?`,
	"customprofileplayerinforesources":                   `SELECT * FROM customprofileplayerinforesources WHERE server_region = ?`,
	"customprofileshaperesources":                        `SELECT * FROM customprofileshaperesources WHERE server_region = ?`,
	"customprofilestorybackgroundresources":              `SELECT * FROM customprofilestorybackgroundresources WHERE server_region = ?`,
	"customprofiletextcolors":                            `SELECT * FROM customprofiletextcolors WHERE server_region = ?`,
	"customprofiletextfonts":                             `SELECT * FROM customprofiletextfonts WHERE server_region = ?`,
	"customprofileuserinterfaceiconresources":            `SELECT * FROM customprofileuserinterfaceiconresources WHERE server_region = ?`,
	"eventstories":                                       `SELECT * FROM eventstories WHERE server_region = ?`,
	"gamecharacters":                                     `SELECT * FROM gamecharacters WHERE server_region = ?`,
	"gamecharacterunits":                                 `SELECT * FROM gamecharacterunits WHERE server_region = ?`,
	"limitedtimemusics":                                  `SELECT * FROM limitedtimemusics WHERE server_region = ?`,
	"musics":                                             `SELECT * FROM musics WHERE server_region = ?`,
	"musictags":                                          `SELECT * FROM musictags WHERE server_region = ?`,
	"mysekaiblueprintmysekaimaterialcosts":               `SELECT * FROM mysekaiblueprintmysekaimaterialcosts WHERE server_region = ?`,
	"mysekaiblueprints":                                  `SELECT * FROM mysekaiblueprints WHERE server_region = ?`,
	"mysekaicharactertalkconditiongroups":                `SELECT * FROM mysekaicharactertalkconditiongroups WHERE server_region = ?`,
	"mysekaicharactertalkconditions":                     `SELECT * FROM mysekaicharactertalkconditions WHERE server_region = ?`,
	"mysekaicharactertalks":                              `SELECT * FROM mysekaicharactertalks WHERE server_region = ?`,
	"mysekaicustomfixtures":                              `SELECT * FROM mysekaicustomfixtures WHERE server_region = ?`,
	"mysekaifixturegamecharactergroupperformancebonuses": `SELECT * FROM mysekaifixturegamecharactergroupperformancebonuses WHERE server_region = ?`,
	"mysekaifixturegamecharactergroups":                  `SELECT * FROM mysekaifixturegamecharactergroups WHERE server_region = ?`,
	"mysekaifixturemaingenres":                           `SELECT * FROM mysekaifixturemaingenres WHERE server_region = ?`,
	"mysekaifixtureonlydisassemblematerials":             `SELECT * FROM mysekaifixtureonlydisassemblematerials WHERE server_region = ?`,
	"mysekaifixtures":                                    `SELECT * FROM mysekaifixtures WHERE server_region = ?`,
	"mysekaifixturesubgenres":                            `SELECT * FROM mysekaifixturesubgenres WHERE server_region = ?`,
	"mysekaifixturetags":                                 `SELECT * FROM mysekaifixturetags WHERE server_region = ?`,
	"mysekaigamecharacterunitgroups":                     `SELECT * FROM mysekaigamecharacterunitgroups WHERE server_region = ?`,
	"mysekaigatecharacterlotteries":                      `SELECT * FROM mysekaigatecharacterlotteries WHERE server_region = ?`,
	"mysekaigatecommonskins":                             `SELECT * FROM mysekaigatecommonskins WHERE server_region = ?`,
	"mysekaigatematerialgroups":                          `SELECT * FROM mysekaigatematerialgroups WHERE server_region = ?`,
	"mysekaigates":                                       `SELECT * FROM mysekaigates WHERE server_region = ?`,
	"mysekaigateskins":                                   `SELECT * FROM mysekaigateskins WHERE server_region = ?`,
	"mysekaigateunitskins":                               `SELECT * FROM mysekaigateunitskins WHERE server_region = ?`,
	"mysekaihousingcompetitions":                         `SELECT * FROM mysekaihousingcompetitions WHERE server_region = ?`,
	"mysekaiitems":                                       `SELECT * FROM mysekaiitems WHERE server_region = ?`,
	"mysekaimaterialgamecharacterrelations":              `SELECT * FROM mysekaimaterialgamecharacterrelations WHERE server_region = ?`,
	"mysekaimaterials":                                   `SELECT * FROM mysekaimaterials WHERE server_region = ?`,
	"mysekaimusicrecords":                                `SELECT * FROM mysekaimusicrecords WHERE server_region = ?`,
	"mysekaiphenomenabackgroundcolors":                   `SELECT * FROM mysekaiphenomenabackgroundcolors WHERE server_region = ?`,
	"mysekaiphenomenas":                                  `SELECT * FROM mysekaiphenomenas WHERE server_region = ?`,
	"mysekairankreleases":                                `SELECT * FROM mysekairankreleases WHERE server_region = ?`,
	"mysekaisiteharvestfixtures":                         `SELECT * FROM mysekaisiteharvestfixtures WHERE server_region = ?`,
	"mysekaisitelayouts":                                 `SELECT * FROM mysekaisitelayouts WHERE server_region = ?`,
	"mysekaisitelevels":                                  `SELECT * FROM mysekaisitelevels WHERE server_region = ?`,
	"omikujis":                                           `SELECT * FROM omikujis WHERE server_region = ?`,
	"unitstoryepisodegroups":                             `SELECT * FROM unitstoryepisodegroups WHERE server_region = ?`,
	"areas":                                              `SELECT * FROM areas WHERE server_region = ?`,
	"honorbackgrounds":                                   `SELECT * FROM honorbackgrounds WHERE server_region = ?`,
	"honorgroups":                                        `SELECT * FROM honorgroups WHERE server_region = ?`,
	"honorwords":                                         `SELECT * FROM honorwords WHERE server_region = ?`,
	"materials":                                          `SELECT * FROM materials WHERE server_region = ?`,
	"mysekaiblueprinttermmysekaimaterialcosts":           `SELECT * FROM mysekaiblueprinttermmysekaimaterialcosts WHERE server_region = ?`,
	"mysekaiblueprintterms":                              `SELECT * FROM mysekaiblueprintterms WHERE server_region = ?`,
	"mysekaishopcosts":                                   `SELECT * FROM mysekaishopcosts WHERE server_region = ?`,
	"mysekaitools":                                       `SELECT * FROM mysekaitools WHERE server_region = ?`,
	"mysekaiblueprintshops":                              `SELECT * FROM mysekaiblueprintshops WHERE server_region = ?`,
	"mysekaimaterialpossessions":                         `SELECT * FROM mysekaimaterialpossessions WHERE server_region = ?`,
	"mysekairankobtainedexps":                            `SELECT * FROM mysekairankobtainedexps WHERE server_region = ?`,
	"mysekaishops":                                       `SELECT * FROM mysekaishops WHERE server_region = ?`,
	"mysekaisitebulkharvests":                            `SELECT * FROM mysekaisitebulkharvests WHERE server_region = ?`,
	"mysekaisitebulkharvesttargetgroups":                 `SELECT * FROM mysekaisitebulkharvesttargetgroups WHERE server_region = ?`,
	"mysekaisitebulkharvesttargets":                      `SELECT * FROM mysekaisitebulkharvesttargets WHERE server_region = ?`,
	"virtualitems":                                       `SELECT * FROM virtualitems WHERE server_region = ?`,
	"virtuallivegroups":                                  `SELECT * FROM virtuallivegroups WHERE server_region = ?`,
	"virtuallives":                                       `SELECT * FROM virtuallives WHERE server_region = ?`,
	"virtuallives_solo":                                  `SELECT * FROM virtuallives WHERE server_region = ? AND virtual_live_type = 'solo_virtual_live'`,
}

func queryMySekaiTable(ctx context.Context, db *sql.DB, dbType, table, region string) (*sql.Rows, error) {
	queries := mysekaiQuestionMarkTableQueries
	if strings.EqualFold(dbType, "postgres") {
		queries = mysekaiPostgresTableQueries
	}
	query, ok := queries[table]
	if !ok {
		return nil, fmt.Errorf("unsupported MySekai masterdata table %q", table)
	}
	return db.QueryContext(ctx, query, region)
}

func mysekaiColumnKey(col string) string {
	switch col {
	case "id":
		return ""
	case "game_id":
		return "id"
	case "server_region":
		return ""
	default:
		return snakeToCamel(col)
	}
}

func snakeToCamel(s string) string {
	parts := strings.Split(s, "_")
	if len(parts) == 0 {
		return s
	}
	var b strings.Builder
	b.WriteString(parts[0])
	for _, part := range parts[1:] {
		if part == "" {
			continue
		}
		runes := []rune(part)
		runes[0] = unicode.ToUpper(runes[0])
		b.WriteString(string(runes))
	}
	return b.String()
}

func normalizeDBMasterdataValue(value any, _ []*sql.ColumnType, _ int) any {
	switch v := value.(type) {
	case []byte:
		var parsed any
		if err := decodeJSONUseNumber(v, &parsed); err == nil {
			return parsed
		}
		return string(v)
	default:
		return v
	}
}
