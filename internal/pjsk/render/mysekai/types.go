package mysekai

import (
	"context"
	"sync"
	"time"

	"haruki-cloud/internal/core/urlhost"
	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/assets"
	"haruki-cloud/internal/pjsk/render/snapshot"
	"haruki-cloud/internal/storage"
)

// ── Controller ──────────────────────────────────────────────────────────────

type Controller struct {
	drawing                   *drawing.HarukiDrawingClient
	snapshot                  snapshot.Snapshot
	rawMySekaiJSON            []byte
	masterdata                masterdataSource
	resolver                  *masterdataResolver
	defaultRegion             renderregion.Value
	nicknames                 map[string]int
	assets                    *assets.AssetHelper
	assetReader               *assets.AssetReader
	housingCompetitionStats   *housingCompetitionStatsCache
	housingCompetitionBanners *housingCompetitionBannerCache
	friendcodes               *fixtureFriendcodeSource
	requestCtx                context.Context
	// decoded memoizes the full decode of the request's MySekai document. It
	// is installed by WithSnapshot / WithMySekaiData (one per document) and
	// shared by the clones derived from that controller (WithContext,
	// withRegion), so all builders of one request decode once. Nil (base
	// controllers, tests) decodes on every call.
	decoded *snapshotDecodeMemo
}

type masterdataResolver struct {
	registryURL   string
	databases     map[renderregion.Value]DatabaseMasterdata
	localDir      string
	allowFallback bool

	mu    sync.RWMutex
	cache map[string]masterdataSource
}

type mysekaiMapSiteConfig struct {
	SiteImageName string
	GridSize      float64
	OffsetX       float64
	OffsetZ       float64
	DirX          float64
	DirZ          float64
	RevXZ         bool
	CropBBox      []int
}

type MasterdataOptions struct {
	RegistryURL string
	// Databases holds each region's sekai database row store (the render
	// provider's MySekai rows). A region without one reads only the
	// registry and, with AllowFallback, the local files.
	Databases     map[renderregion.Value]DatabaseMasterdata
	LocalDir      string
	AllowFallback bool
	// AssetReader reads public asset objects (nil -> local AssetHelper
	// probing); AssetHosts is the per-node public asset host set used for the
	// banner HTTP fallback (nil or empty -> no fallback).
	AssetReader *assets.AssetReader
	AssetHosts  *urlhost.Set
	// HousingCompetitionCacheStore holds the stats object (at
	// HousingCompetitionStatsCacheKey, "" -> DefaultHousingCompetitionStatsCacheKey)
	// and the banner cache. When nil, HousingCompetitionStatsCachePath (a
	// local file, "" -> no persistence) is used instead.
	HousingCompetitionCacheStore      storage.Store
	HousingCompetitionStatsCacheKey   storage.Key
	HousingCompetitionStatsCachePath  string
	HousingCompetitionRefreshInterval time.Duration
	// FixtureFriendcodes configures the third-party fixture friend-code
	// source shown on fixture detail cards.
	FixtureFriendcodes FixtureFriendcodeConfig
}

// DefaultHousingCompetitionStatsCacheKey is the stats object key on the cache slot.
const DefaultHousingCompetitionStatsCacheKey storage.Key = "mysekai_housing_competition_stats.json"

type SnapshotStatus struct {
	Expired       bool
	LastUpdatedAt time.Time
}

// ── Helpers ─────────────────────────────────────────────────────────────────

type pathResolver func(relPath string) string

// ── Data source ─────────────────────────────────────────────────────────────

type masterdataSource interface {
	Configured() bool
	loadList(filename string) []map[string]any
	loadMapByID(filename string) map[int]map[string]any
	loadObject(filename string, target any) bool
}

type contextualMasterdataSource interface {
	WithContext(ctx context.Context) masterdataSource
}

type resettableMasterdataSource interface {
	resetCache()
}

// ── Query types ─────────────────────────────────────────────────────────────

type ResourceQuery struct {
	Region  string                      `json:"region,omitempty"`
	Profile *drawing.ProfileCardRequest `json:"-"`
	// NowMillis overrides the clock (tests).
	NowMillis int64 `json:"-"`
}

type MapQuery struct {
	Region        string `json:"region,omitempty"`
	ShowHarvested *bool  `json:"show_harvested,omitempty"`
	MapIDs        []int  `json:"map_ids,omitempty"`
	// HighlightMaterialIDs are mysekai_material IDs whose harvest points get the
	// rare point outline although the material itself is not rare, e.g. the
	// birthday monitor's battery and amethyst. The drop icon stays plain.
	HighlightMaterialIDs []int `json:"highlight_material_ids,omitempty"`
}

type FixtureListQuery struct {
	Region         string                      `json:"region,omitempty"`
	ShowID         *bool                       `json:"show_id,omitempty"`
	OnlyCraftable  *bool                       `json:"only_craftable,omitempty"`
	ShowProfile    *bool                       `json:"show_profile,omitempty"`
	ShowProgress   *bool                       `json:"show_progress,omitempty"`
	ShowObtained   *bool                       `json:"show_obtained,omitempty"`
	ObtainedSource string                      `json:"obtained_source,omitempty"`
	CategoryQuery  string                      `json:"category_query,omitempty"`
	Profile        *drawing.ProfileCardRequest `json:"-"`
}

type FixtureDetailQuery struct {
	Region string `json:"region,omitempty"`
	Query  string `json:"query"`
	// NowMillis overrides the clock for the blueprint term lines (tests).
	NowMillis int64 `json:"-"`
	// WithUserData adds the user's first-craft state from the controller's
	// snapshot. Without a usable snapshot the detail stays static.
	WithUserData bool `json:"-"`
}

type DoorUpgradeQuery struct {
	Region   string                      `json:"region,omitempty"`
	Query    string                      `json:"query,omitempty"`
	ShowAll  *bool                       `json:"show_all,omitempty"`
	ShowFull *bool                       `json:"show_full,omitempty"`
	Profile  *drawing.ProfileCardRequest `json:"-"`
}

type InfoPanelQuery struct {
	Region  string                      `json:"region,omitempty"`
	Profile *drawing.ProfileCardRequest `json:"-"`
	// IncludeSuite keeps the Suite source next to MySekai's (/信息面板 all),
	// the combined panel the shop and talk-list renders carry.
	IncludeSuite bool `json:"-"`
}

type MusicRecordQuery struct {
	Region  string                      `json:"region,omitempty"`
	ShowID  *bool                       `json:"show_id,omitempty"`
	Profile *drawing.ProfileCardRequest `json:"-"`
}

type TalkListQuery struct {
	Region       string                      `json:"region,omitempty"`
	Query        string                      `json:"query"`
	ShowAllTalks *bool                       `json:"show_all_talks,omitempty"`
	Profile      *drawing.ProfileCardRequest `json:"-"`
}

type PhotoQuery struct {
	Region string `json:"region,omitempty"`
	Seq    int    `json:"seq"`
}

type PhotoResult struct {
	Region     string    `json:"region"`
	Seq        int       `json:"seq"`
	Total      int       `json:"total"`
	ImagePath  string    `json:"image_path"`
	ObtainedAt time.Time `json:"obtained_at"`
}
