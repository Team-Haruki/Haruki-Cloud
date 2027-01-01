package app

import (
	"context"
	"haruki-cloud/config"
	"time"

	pjskDB "haruki-cloud/database/pjsk"
	sekaiDB "haruki-cloud/database/sekai"
	"haruki-cloud/internal/core/dbpool"
	"haruki-cloud/internal/core/upstream"
	"haruki-cloud/internal/core/urlhost"
	"haruki-cloud/internal/pjsk/accountdata"
	pjskalias "haruki-cloud/internal/pjsk/alias"
	"haruki-cloud/internal/pjsk/connection"
	"haruki-cloud/internal/pjsk/drawing"
	"haruki-cloud/internal/pjsk/meta"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/assetindex"
	"haruki-cloud/internal/pjsk/render/assets"
	"haruki-cloud/internal/pjsk/render/card"
	"haruki-cloud/internal/pjsk/render/costume"
	"haruki-cloud/internal/pjsk/render/deck"
	"haruki-cloud/internal/pjsk/render/education"
	"haruki-cloud/internal/pjsk/render/event"
	"haruki-cloud/internal/pjsk/render/gacha"
	"haruki-cloud/internal/pjsk/render/honor"
	"haruki-cloud/internal/pjsk/render/inventory"
	"haruki-cloud/internal/pjsk/render/misc"
	"haruki-cloud/internal/pjsk/render/music"
	"haruki-cloud/internal/pjsk/render/mysekai"
	"haruki-cloud/internal/pjsk/render/playerframe"
	"haruki-cloud/internal/pjsk/render/profile"
	"haruki-cloud/internal/pjsk/render/provider"
	"haruki-cloud/internal/pjsk/render/score"
	"haruki-cloud/internal/pjsk/render/sk"
	"haruki-cloud/internal/pjsk/render/snapshot"
	"haruki-cloud/internal/pjsk/render/stamp"
	"haruki-cloud/internal/pjsk/render/vlive"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/internal/pjsk/subscription"
	"haruki-cloud/internal/realtime"
	"haruki-cloud/internal/storage"
	"haruki-cloud/utils/censor"
	"haruki-cloud/utils/imagecache"
)

// ── Config types ────────────────────────────────────────────────────────────

// OverseasConfig is the render chain outside China (pjsk_render.overseas).
type OverseasConfig struct {
	DrawingTargets []upstream.TargetConfig
	DrawingTimeout time.Duration
	DialTimeout    time.Duration
	PGURL          string
	PGMaxOpen      int
	// Objects is the image bucket of the chain, Bucket its name and Hosts its
	// public base URLs.
	Objects storage.Store
	Bucket  string
	Hosts   *urlhost.Set
	// AssetHosts serve game assets to requests of the chain; empty = those in
	// China.
	AssetHosts *urlhost.Set
	// ChinaStore keeps the pictures for closed platforms that are drawn in
	// China.
	ChinaStore ShortLivedStore
}

// ShortLivedStore is an image store whose pictures are deleted once they are
// three days old.
type ShortLivedStore struct {
	PGURL     string
	PGMaxOpen int
	Objects   storage.Store
	Hosts     *urlhost.Set
}

type Config struct {
	// Overseas is nil while pictures are drawn in China only.
	Overseas             *OverseasConfig
	PlayerFrameOverrides []config.PlayerFrameOverride
	// SponsorFrame sets how long Toolbox sponsor-frame answers are reused.
	SponsorFrame playerframe.PreferencesConfig
	// LegacyGrantReminders limits how often a user is reminded to confirm an old
	// grant; nil sends no reminders.
	LegacyGrantReminders connection.ReminderLimiter
	InitContext          context.Context
	DefaultRegion        renderregion.Value
	DrawingBaseURL       string
	DrawingTargets       []upstream.TargetConfig
	DrawingTimeout       time.Duration
	DrawingRetryCount    int
	DrawingCache         drawing.RenderCacheConfig
	// DrawingForceCooldown is pjsk_render.drawing_cache.force_cooldown: how
	// often one user may force a fresh render of one command; 0 selects the
	// default (60s), a negative value disables --force.
	DrawingForceCooldown    time.Duration
	DrawingCacheVersions    drawing.CacheVersionConfig
	DrawingSKMaxConcurrency int
	DrawingSKAcquireTimeout time.Duration
	DrawingMaxConcurrency   int
	// DrawingArtifact enables Drawing artifact mode; nil Objects/Hosts are
	// filled from Stores.ImageCache / ImageHosts.
	DrawingArtifact     drawing.ArtifactConfig
	ImageCachePGURL     string // PostgreSQL DSN for image cache deduplication (optional)
	ImageCachePGMaxOpen int    // image cache index pool bound; <= 0 selects the default (8)
	// ImageCacheRenderIndexDDL runs the render index DDL at index Init.
	ImageCacheRenderIndexDDL bool
	// ImageCacheRenderIndexLookup serves render cache hits from the render
	// index (needs the index DSN); ImageCacheRenderIndexTouchInterval is its
	// per-key sliding-TTL throttle (0 = default 60s).
	ImageCacheRenderIndexLookup        bool
	ImageCacheRenderIndexTouchInterval time.Duration
	// ImageCacheLocalRoot is the absolute directory of the image_cache slot
	// when it resolved to local, "" otherwise.
	ImageCacheLocalRoot string
	CensorService       *censor.Service
	AssetPrimaryDir     string
	AssetLegacyDirs     []string
	// AssetProbe tunes the store-backed path probe the asset helper runs
	// against Stores.Assets when no local root answers.
	AssetProbe                assets.StoreProbeConfig
	AssetIndex                assetindex.Config
	CachePersistenceNamespace string
	LocalMasterdata           LocalMasterdataConfig
	MasterdataRegistry        MasterdataRegistryConfig
	SekaiDBType               string
	SekaiDSN                  string // sekai DB DSN for the render provider's raw-row store (MySekai tables, forwarded rows)
	// SekaiProviderPool bounds the per-region raw sekai pool the render
	// provider opens from SekaiDSN; the MySekai controller reads through it.
	SekaiProviderPool        dbpool.Config
	UserSnapshot             UserSnapshotConfig
	MusicMetaRefreshInterval time.Duration
	MusicMetaOutputDir       string
	// MusicMetaStore, when non-nil, replaces MusicMetaOutputDir for the
	// loader New builds when MetaLoader is nil.
	MusicMetaStore                     storage.Store
	MusicMetaSource                    string
	MusicMetaBaseURL                   string
	MetaLoader                         *meta.Loader
	SharedUpstreamResources            *upstream.SharedResources
	SKForecast                         sk.ForecastConfig
	MySekaiHousingCompetitionCachePath string
	// MySekaiHousingCompetitionCacheStore/Key name the housing stats object
	// (and hold the banner cache); nil falls back to the path above.
	MySekaiHousingCompetitionCacheStore      storage.Store
	MySekaiHousingCompetitionCacheKey        storage.Key
	MySekaiHousingCompetitionRefreshInterval time.Duration
	// MySekaiFixtureFriendcodes configures the third-party fixture
	// friend-code source of the MySekai controller.
	MySekaiFixtureFriendcodes mysekai.FixtureFriendcodeConfig
	// AllowCNMySekai is pjsk.allow_cn_mysekai: the groups (optionally
	// pinned to one cloud bot) that may run CN MySekai commands and the
	// CN birthday monitor. Empty allows none.
	AllowCNMySekai []config.MySekaiCNWhitelistEntry
	ReadOnly       bool
	// TempProfile is profile == "temp": binding failures then get the
	// temporary-environment notice instead of the usual binding replies.
	TempProfile   bool
	DeckRecommend DeckRecommendConfig
	Preview3D     costume.Preview3DConfig
	// Stores holds one storage.Store per slot, built by storage.BuildSet at
	// the composition root. Zero fields are normalised to storage.Disabled().
	Stores storage.Set
	// ImageHosts (image_cache.hosts, named by Drawing node) and AssetHosts
	// (asset_dirs.assets_base_urls, ordered) select public base URLs. Nil
	// fields derive a single-host set from ImageCacheURI / AssetsBaseURL.
	ImageHosts *urlhost.Set
	AssetHosts *urlhost.Set
	// Upstream HTTP clients. Caller constructs these from its own config
	// (see cmd/server) and passes them here so the render runtime does not
	// depend on package-level singletons.
	SekaiAPI *sekaiapi.HarukiSekaiAPIClient
	Toolbox  *sekaiapi.HarukiToolboxClient
	Tracker  *sekaiapi.TrackerClient
	// SekaiProfileCache configures the App-owned SekaiAPI profile cache:
	// TTL is backend.api_cache_ttl (<= 0 disables it), the rest
	// sekai_api.profile_cache.
	SekaiProfileCache sekaiapi.ProfileCacheConfig

	// Process-wide services the composition root builds before New, so New
	// wires one instance into every consumer instead of the caller assigning
	// App fields afterwards.
	//
	// Aliases is the single alias service of the process (identity resolver,
	// read-only flag and change listeners already set). Nil makes New build
	// one from the database clients, without an identity resolver.
	Aliases *pjskalias.Service
	// Bindings, when set, backs the Toolbox snapshot and MySekai payload
	// providers New builds in front of the local static snapshot.
	Bindings   *accountdata.BindingService
	BanChecker *accountdata.BanService
	// EventStreams closes the realtime streams of a replaced or cancelled
	// birthday subscription; nil when no events role is configured.
	EventStreams realtime.Closer
	// HMES locates the legacy HMES close endpoint; New builds App.HMES
	// from it (no internal base URL -> no client). HMES.PublicBaseURL is
	// the client-facing SSE base the birthday monitor routes hand out.
	HMES subscription.HMESConfig
}

const defaultMusicMetaRefreshInterval = 30 * time.Minute

type LocalMasterdataConfig struct {
	Enabled         bool
	AllowFallback   bool // when false, DB failure is fatal; when true, fallback to local files
	AllowLeaks      bool // when true, unopened event/worldbloom deck queries may fall back to local masterdata
	Dir             string
	RefreshInterval time.Duration
}

// MasterdataRegistryConfig names the master registry whose per-region
// manifest pointer drives DB-backed masterdata cache resets. An empty URL
// derives from DeckRecommend.RegistryURL, then MusicMetaBaseURL when the
// music meta source is the registry; PollInterval 0 selects the default and
// a negative value disables the loop. SettleDelays schedules follow-up
// resets after a change because the DB ingest commits after the registry
// pointer moves; nil selects the default [5m, 15m], an empty slice disables.
type MasterdataRegistryConfig struct {
	URL          string
	PollInterval time.Duration
	SettleDelays []time.Duration
}

type UserSnapshotConfig struct {
	Provider      string
	AllowFallback bool // when false, Toolbox failure is fatal; when true, fallback to local snapshot
	UserJSON      string
	MusicMetaJSON string
	MySekaiJSON   string
	// PrivateDataCache and BuiltCache bound the process-wide snapshot
	// caches; zero fields select the defaults.
	PrivateDataCache snapshot.CacheLimits
	BuiltCache       snapshot.CacheLimits
	// NegativeCacheTTL keeps Toolbox private-data denials per request
	// identity; zero selects the default, negative disables.
	NegativeCacheTTL time.Duration
}

type DeckRecommendConfig struct {
	Enabled                   bool
	Disable                   bool
	DisableReason             string
	ServiceBaseURL            string
	Targets                   []upstream.TargetConfig
	SharedResources           *upstream.SharedResources
	MasterdataDir             string
	MasterdataRefreshInterval time.Duration
	RegistryURL               string
	AdminToken                string
	Timeout                   time.Duration
	MaxRetries                int
	RetryWaitTime             time.Duration
	DefaultAlgs               []string
}

type SKForecastConfig = sk.ForecastConfig

// ── App composite root ──────────────────────────────────────────────────────

type App struct {
	Sekai              *sekaiDB.Client
	PJSK               *pjskDB.Client
	Drawing            *drawing.HarukiDrawingClient
	Assets             *assets.AssetHelper
	MetaLoader         *meta.Loader
	Provider           provider.MasterDataProvider
	Providers          map[renderregion.Value]provider.MasterDataProvider
	Cards              *card.Controller
	Costumes           *costume.Controller
	Decks              *deck.Controller
	Edu                *education.Controller
	Events             *event.Controller
	Gachas             *gacha.Controller
	Honors             *honor.Controller
	Inventory          *inventory.Controller
	Misc               *misc.Controller
	MySekai            *mysekai.Controller
	Music              *music.Controller
	Aliases            *pjskalias.Service
	Profiles           *profile.Controller
	FrameOverrides     playerframe.Overrides // file-configured account frames; see playerframe.ResolveAccount
	FramePreferences   playerframe.Preferences
	Score              *score.Controller
	SK                 *sk.Controller
	Stamps             *stamp.Controller
	VLive              *vlive.Controller
	Bindings           *accountdata.BindingService
	BanChecker         *accountdata.BanService
	Snapshots          snapshot.HarukiSnapshotProvider
	MySekaiPayloads    snapshot.MySekaiPayloadProvider
	PrivateDataCache   *snapshot.PrivateDataCache
	BuiltSnapshotCache *snapshot.BuiltSnapshotCache
	ImageCache         *imagecache.Client
	// ImageIndex is the image cache index (image_cache.pg_url), nil when it
	// is not configured or failed to open. Image cache GC runs on it.
	ImageIndex *imagecache.PGStore
	// OverseasImageIndex is the index of the overseas render chain
	// (pjsk_render.overseas), nil unless that chain is in use.
	OverseasImageIndex *imagecache.PGStore
	// OverseasAssetHosts serve game assets to requests of that chain; nil or
	// empty while AssetHosts serve them to everyone.
	OverseasAssetHosts *urlhost.Set
	// ClosedPlatformImages stores the pictures for closed platforms that are
	// drawn in China. While Config.Overseas is set they go nowhere else, so nil
	// then means that they cannot be sent.
	ClosedPlatformImages *imagecache.Client
	// ImageAgeLimits delete the pictures of the stores that keep them for three
	// days; such a store is not used without its limit.
	ImageAgeLimits []*imagecache.AgeLimit
	Censor         *censor.Service
	SekaiAPI       *sekaiapi.HarukiSekaiAPIClient
	// SekaiProfiles caches SekaiAPI profile responses as configured by
	// Config.SekaiProfileCache; nil fetches every profile directly.
	SekaiProfiles *sekaiapi.ProfileCache
	Toolbox       *sekaiapi.HarukiToolboxClient
	// EventStreams closes the realtime streams of a replaced or cancelled
	// birthday subscription; nil when no events role is configured.
	EventStreams realtime.Closer
	// HMES closes legacy HMES birthday streams; nil when not configured.
	HMES            *subscription.HMESClient
	Tracker         *sekaiapi.TrackerClient
	Stores          storage.Set
	ImageHosts      *urlhost.Set
	AssetHosts      *urlhost.Set
	AssetReader     *assets.AssetReader
	AssetIndex      *assetindex.Manager
	lifecycleCancel context.CancelFunc
	masterdataWarm  *masterdataWarmup
	// masterdataRefresh is the registry poll loop's reset state, nil when
	// the loop does not run; ResetMasterdataCaches records through it.
	masterdataRefresh *registryMasterdataRefreshState
	// cardNicknames reloads the approved character aliases into the card
	// controller's nicknames; it also runs on masterdata cache resets.
	cardNicknames *cardNicknameRefresher
	Config        Config

	// initErr records a non-fatal initialisation failure (today: the image
	// cache index) for startup to classify.
	initErr error
}

// InitError reports the initialisation failure New recorded, or nil. A
// zero-value App returns nil.
func (a *App) InitError() error {
	if a == nil {
		return nil
	}
	return a.initErr
}

// ── Masterdata types ────────────────────────────────────────────────────────

type renderMasterdataDirKind int

const (
	masterdataDirInvalid renderMasterdataDirKind = iota
	masterdataDirFlat
	masterdataDirRegionRoot
	masterdataDirRepoRoot
)
