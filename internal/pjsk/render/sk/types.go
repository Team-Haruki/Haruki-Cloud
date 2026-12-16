package sk

import (
	"context"

	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	renderassets "haruki-cloud/internal/pjsk/render/assets"
	renderevent "haruki-cloud/internal/pjsk/render/event"
	"haruki-cloud/internal/pjsk/render/masterdata"
	renderprofile "haruki-cloud/internal/pjsk/render/profile"
	regionsource "haruki-cloud/internal/pjsk/render/source"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/internal/storage"

	"github.com/go-resty/resty/v2"
)

// ── SK query ────────────────────────────────────────────────────────────────

type LineRequest struct {
	drawing.SklRequest
	Full bool `json:"full,omitempty"`
}

type TrackerRankQuery struct {
	EventID          int     `json:"event_id"`
	Region           string  `json:"region"`
	RegionExplicit   bool    `json:"region_explicit,omitempty"`
	Ranks            []int   `json:"ranks"`
	DefaultRanks     bool    `json:"default_ranks,omitempty"`
	SpeedUnit        string  `json:"speed_unit,omitempty"`
	SpeedPeriodSecs  int64   `json:"speed_period_seconds,omitempty"`
	UserID           *int64  `json:"user_id,omitempty"`
	TargetPlatform   string  `json:"target_platform,omitempty"`
	TargetUserID     string  `json:"target_user_id,omitempty"`
	TargetSelector   string  `json:"target_selector,omitempty"`
	CompareRank      int     `json:"compare_rank,omitempty"`
	WlCharacterID    *int    `json:"wl_character_id,omitempty"`
	WlCharacterQuery string  `json:"wl_character_query,omitempty"`
	Full             bool    `json:"full,omitempty"`
	EventName        *string `json:"event_name,omitempty"`
	EventStartAt     *int64  `json:"event_start_at,omitempty"`
	EventAggregateAt *int64  `json:"event_aggregate_at,omitempty"`
	BannerImgPath    *string `json:"banner_img_path,omitempty"`
	// Layout selects the page layout of the query, check-room, check-water-
	// meter and player-trace images (drawing.SKLayoutRich); anything else
	// draws the classic layout.
	Layout string `json:"layout,omitempty"`
}

// ── Data sources ────────────────────────────────────────────────────────────

type TrackerSource interface {
	trackerCloudV2Source
}

type trackerCloudV2Source interface {
	GetCloudSKQuery(server string, eventID int, characterID *int, ranks []int, userID *int64, includeAdjacent, skipMissing bool, intervalSeconds int64) (*sekaiapi.CloudRankQueryResponse, error)
	GetCloudSKCheckRoom(server string, eventID int, characterID *int, ranks []int, userID *int64, skipMissing bool, intervalSeconds int64) (*sekaiapi.CloudCheckRoomResponse, error)
	GetCloudSKLine(server string, eventID int, characterID *int, ranks []int, userID *int64, skipMissing bool, intervalSeconds int64) (*sekaiapi.CloudLineResponse, error)
	GetCloudSKSpeed(server string, eventID int, characterID *int, ranks []int, intervalSeconds, unitSeconds int64, skipMissing bool) (*sekaiapi.CloudSpeedResponse, error)
	GetCloudSKTrace(server string, eventID int, characterID *int, subjectType string, subject string, limit int) (*sekaiapi.CloudTraceResponse, error)
}

// trackerRankProfileSource is the optional tracker capability behind the rich
// layout: the current holders of ranks together with their display profile.
type trackerRankProfileSource interface {
	GetCloudSKRankProfiles(server string, eventID int, characterID *int, ranks []int) (*sekaiapi.CloudRankQueryResponse, error)
}

// PlayerProfileBuilder turns a tracked player's raw display data into the
// asset paths Drawing needs. *profile.Controller implements it.
type PlayerProfileBuilder interface {
	BuildRankPlayerProfile(ctx context.Context, region renderregion.Value, player renderprofile.RankPlayer) *drawing.RankPlayerProfile
}

type trackerEventStatusSource interface {
	GetEventStatus(server string, eventID int) (*sekaiapi.EventStatusResponse, error)
}

type contextualTrackerSource interface {
	WithContext(ctx context.Context) *sekaiapi.TrackerClient
}

type EventSource interface {
	DefaultRegion() renderregion.Value
	GetEventByID(id int) (*masterdata.Event, error)
	GetEvents() []*masterdata.Event
}

type contextualEventSource interface {
	WithContext(ctx context.Context) renderevent.DataSource
}

type WorldBloomChapterSource interface {
	GetWorldBloomChapters(ctx context.Context, eventID int) []*masterdata.WorldBloom
}

// CensorService is a minimal interface for name censoring, satisfied by *censor.Service.
type CensorService interface {
	CensorName(ctx context.Context, harukiUserID int, userID string, name string, server string) bool
}

// ── Controller ──────────────────────────────────────────────────────────────

type Controller struct {
	drawing       *drawing.HarukiDrawingClient
	drawingBase   *drawing.HarukiDrawingClient
	tracker       TrackerSource
	trackerBase   TrackerSource
	forecast      ForecastProvider
	forecastCache *forecastDataCache
	events        *regionsource.Registry[EventSource]
	assets        *renderassets.AssetHelper
	censor        CensorService
	profiles      PlayerProfileBuilder
	requestCtx    context.Context
}

// ── Forecast ────────────────────────────────────────────────────────────────

type ForecastScore struct {
	Score     int
	Timestamp int64
	Source    string
}

type ForecastSourceData struct {
	Scores    map[int]ForecastScore
	FetchedAt int64
}

type ForecastScope string

const (
	ForecastScopeTotal   ForecastScope = "total"
	ForecastScopeChapter ForecastScope = "chapter"
)

type ForecastQuery struct {
	Region        string
	EventID       int
	Ranks         []int
	Scope         ForecastScope
	WlCharacterID *int
}

type ForecastProvider interface {
	Fetch(ctx context.Context, region string, eventID int, ranks []int) (map[int]ForecastScore, error)
}

type ForecastProviderBySource interface {
	FetchBySource(ctx context.Context, region string, eventID int, ranks []int) (map[string]ForecastSourceData, error)
}

type ForecastProviderQuery interface {
	FetchQuery(ctx context.Context, query ForecastQuery) (map[int]ForecastScore, error)
}

type ForecastProviderBySourceQuery interface {
	FetchBySourceQuery(ctx context.Context, query ForecastQuery) (map[string]ForecastSourceData, error)
}

type RemoteForecastProvider struct {
	http *resty.Client
	// external serves the third-party sources; it differs from http only
	// when ForecastConfig.ProxyURL is set.
	external         *resty.Client
	localForecastURL string
	sources          ForecastSourceURLs
}

type ForecastConfig struct {
	LocalBaseURL string
	// ProxyURL routes the third-party forecast sources (not LocalBaseURL)
	// through an HTTP proxy, e.g. http://proxy:7890. Empty means direct.
	ProxyURL string
	// Sources overrides the third-party forecast source URLs.
	Sources ForecastSourceURLs
	// CacheStore/CacheKey name the persisted forecast cache object. When
	// CacheStore is nil, CachePath (a local file, "" -> no persistence) is
	// used instead.
	CacheStore storage.Store
	CacheKey   storage.Key
	CachePath  string
}

// ── Internal helpers ────────────────────────────────────────────────────────

type eventMeta struct {
	name        string
	startAt     int64
	aggregateAt int64
	bannerPath  string
}

type trackerScoreSample struct {
	score     int
	timestamp int64
}
