package deck

import (
	"context"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"haruki-cloud/internal/core/upstream"
	"haruki-cloud/internal/httpcoding"
	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/assets"
	"haruki-cloud/internal/pjsk/render/masterdata"
	"haruki-cloud/internal/pjsk/render/snapshot"
	regionsource "haruki-cloud/internal/pjsk/render/source"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/utils/logger"

	"golang.org/x/sync/singleflight"
)

// ── Data sources ────────────────────────────────────────────────────────────

type CardSource interface {
	DefaultRegion() renderregion.Value
	GetCardByID(id int) (*masterdata.Card, error)
}

type EventSource interface {
	DefaultRegion() renderregion.Value
	GetEventByID(id int) (*masterdata.Event, error)
	GetEvents() []*masterdata.Event
}

type MusicSource interface {
	DefaultRegion() renderregion.Value
	GetMusicByID(id int) (*masterdata.Music, error)
}

type allCardSource interface {
	GetAllCards() ([]*masterdata.Card, error)
}

type areaItemLevelCapSource interface {
	AreaItemLevelCaps(limit int) map[int]int
}

type cardUnitSource interface {
	GetUnitByCardID(cardID int) (string, error)
}

type cardEpisodeSource interface {
	GetCardEpisodes(cardID int) ([]snapshot.RawUserCardEpisode, error)
}

type characterSource interface {
	GetCharacterByID(id int) (*masterdata.Character, error)
}

type maxProfileMySekaiSource interface {
	GetMaxProfileMysekaiGates() []snapshot.RawUserMysekaiGate
	GetMaxProfileMysekaiFixtureBonuses() []snapshot.RawUserFixtureBonus
}

type worldBloomRankingHonorSource interface {
	GetWorldBloomChapters(eventID int) []*masterdata.WorldBloom
	GetWorldBloomChapterRankingHonorRewards(eventID, characterID int) ([]masterdata.EventRankingHonorReward, error)
}

type eventRankingHonorSource interface {
	GetEventRankingHonorRewards(eventID int) ([]masterdata.EventRankingHonorReward, error)
}

// ── Controller ──────────────────────────────────────────────────────────────

type Controller struct {
	ctx           context.Context
	cardSources   *regionsource.Registry[CardSource]
	eventSources  *regionsource.Registry[EventSource]
	musicSources  *regionsource.Registry[MusicSource]
	drawing       *drawing.HarukiDrawingClient
	assets        *assets.AssetHelper
	snapshot      snapshot.Snapshot
	defaultRegion renderregion.Value
	recommendCfg  RecommendConfig
	metaLoader    MusicMetaSource
	musicCharts   MusicChartSource
	engine        engineProvider
	// logger and userDataFilePathFallbacks observe the C10 producer side. The
	// counter is a pointer so per-request clones share it; a nil logger falls
	// back to the global logger.
	logger                    *logger.Logger
	userDataFilePathFallbacks *atomic.Int64
}

// ── Recommender ─────────────────────────────────────────────────────────────

type RecommendConfig struct {
	Enabled                   bool
	Disable                   bool
	DisableReason             string
	ServiceBaseURL            string
	Targets                   []upstream.TargetConfig
	SharedResources           *upstream.SharedResources
	MasterdataDir             string
	MasterdataRefreshInterval time.Duration
	// RegistryURL is the Haruki master registry base URL. When set,
	// deck-service pulls master data from the registry itself and Cloud only
	// tracks the published contentHash; MasterdataDir is then optional.
	RegistryURL string
	// AdminToken is sent as a bearer token on deck-service admin routes
	// (/update/*), matching the service's DECK_ADMIN_TOKEN. Empty sends no
	// Authorization header.
	AdminToken    string
	Timeout       time.Duration
	MaxRetries    int
	RetryWaitTime time.Duration
	DefaultAlgs   []string
	// Lifecycle bounds the background masterdata refresh loop and its
	// registry polls. It should be the owning App's lifecycle context so
	// App.Close stops the loop; nil means the loop runs for the process
	// lifetime.
	Lifecycle context.Context
}

type MusicMetaSource interface {
	Get(region string) []byte
}

// MusicMetaDigestSource is a MusicMetaSource that already knows the hex
// SHA-256 of the payload it returns (meta.Loader). The deck engine compares
// that digest with what a target holds; a source without it is hashed on
// every request.
type MusicMetaDigestSource interface {
	GetWithDigest(region string) ([]byte, string)
}

type PjskDeckRecommender interface {
	Enabled() bool
	ExpandAlgorithms(option map[string]any) []map[string]any
	Recommend(req RecommendRequest) (*RecommendResult, error)
	Close()
}

type engineProvider interface {
	Get(region string) (PjskDeckRecommender, error)
}

type RecommendRequest struct {
	Region            string
	RecommendType     string
	UserData          []byte
	UserDataFilePath  string
	MusicMeta         []byte
	MusicMetaFilePath string
	BatchOption       []map[string]any
	// MusicCharts holds the charts BatchOption names by musicChartRefKey.
	MusicCharts map[string]string
	// musicMetaDigest is the hex SHA-256 of MusicMeta when its source
	// already had it; empty means the engine hashes MusicMeta itself.
	musicMetaDigest string
}

type RecommendResult struct {
	Decks     []RecommendDeck `json:"decks"`
	CostTimes map[string]float64
	WaitTimes map[string]float64
	DeckAlgs  []string
	// MicroPoints depend on the chart and the timing, not on the deck.
	MicroPoints []MicroPoint
}

type RecommendDeck struct {
	LimitedAutoScoreCoefficient float64         `json:"limited_auto_score_coefficient,omitempty"`
	SupportCards                []RecommendCard `json:"support_cards,omitempty"`
	Cards                       []RecommendCard `json:"cards"`
	Score                       int             `json:"score"`
	LiveScore                   int             `json:"live_score"`
	MysekaiEventPoint           int             `json:"mysekai_event_point"`
	TotalPower                  int             `json:"total_power"`
	EventBonusRate              float64         `json:"event_bonus_rate"`
	SupportDeckBonusRate        float64         `json:"support_deck_bonus_rate"`
	MultiLiveScoreUp            float64         `json:"multi_live_score_up"`
	ChallengeScoreDelta         int             `json:"challenge_score_delta"`
	// ScoreSource says where the scores come from: scoreSourceChart, or anything
	// else (also empty) for the music metas.
	ScoreSource string      `json:"score_source,omitempty"`
	ChartScore  *ChartScore `json:"chart_score,omitempty"`
	// ChallengeCharacterID is set only on all-character challenge results, where every
	// deck belongs to a different challenge character.
	ChallengeCharacterID int      `json:"-"`
	Algs                 []string `json:"-"`
}

type RecommendCard struct {
	CardID          int     `json:"card_id"`
	Level           int     `json:"level"`
	MasterRank      int     `json:"master_rank"`
	DefaultImage    string  `json:"default_image"`
	SkillLevel      int     `json:"skill_level"`
	SkillRate       float64 `json:"skill_rate"`
	EventBonusRate  float64 `json:"event_bonus_rate"`
	IsBeforeStory   bool    `json:"is_before_story"`
	IsAfterStory    bool    `json:"is_after_story"`
	IsAfterTraining bool    `json:"is_after_training"`
	HasCanvasBonus  bool    `json:"has_canvas_bonus"`
}

// ── Remote engine ───────────────────────────────────────────────────────────

const (
	defaultMaxRetries                  = 3
	defaultRetryWaitTime               = time.Second
	defaultMasterdataRefresh           = 5 * time.Minute
	maxConsecutiveFailures       int64 = 5
	targetAssignmentSkipFailures       = 1
	targetHealthProbeInterval          = 10 * time.Second
	circuitBreakerCooldown             = time.Minute
)

type remoteEngineProvider struct {
	cfg                       RecommendConfig
	client                    *http.Client
	pool                      *upstream.Pool
	targets                   []upstream.TargetConfig
	masterdataRefreshInterval time.Duration
	registryURL               string
	lifecycle                 context.Context
	// coding remembers which deck-service targets take zstd request bodies;
	// shared by every region's recommender.
	coding       *httpcoding.Negotiator
	mu           sync.Mutex
	recommenders map[string]PjskDeckRecommender
}

type RemoteDeckRecommender struct {
	client        *http.Client
	pool          *upstream.Pool
	targetStates  map[string]*remoteTargetState
	defaultAlgs   []string
	masterdataDir string
	masterdataMu  sync.Mutex
	masterdataSig string
	// Registry mode: the last published contentHash seen for this region
	// and the ETag of that manifest response (conditional polling).
	registryURL         string
	adminToken          string
	registryContentHash string
	registryETag        string
	region              string
	maxRetries          int
	retryWaitTime       time.Duration
	// lifecycle bounds background registry polls; nil polls with a
	// standalone timeout.
	lifecycle context.Context
	// coding negotiates zstd request bodies per target; nil sends identity.
	coding *httpcoding.Negotiator
	logger *logger.Logger
	// userDataFilePathFallbacks counts requests that sent user_data_file_path
	// instead of user data bytes (C10 observation).
	userDataFilePathFallbacks atomic.Int64

	now func() time.Time
}

type remoteTargetState struct {
	userdata remoteUserdataCache
	target   upstream.TargetConfig

	mu              sync.Mutex
	masterdataReady bool
	musicMetaHash   string
	readyGroup      singleflight.Group

	consecutiveFailures    atomic.Int64
	lastFailureAtNanos     atomic.Int64
	lastHealthProbeAtNanos atomic.Int64
	// probeInFlight is set while a background health probe of this target
	// runs (probeTargetInBackground).
	probeInFlight atomic.Bool
}

type remoteExecution struct {
	lease *upstream.Lease
	state *remoteTargetState
	// userdataKey is the request's userdata digest when it was computed
	// before the lease (hasUserdataKey), so the upload reuses it.
	userdataKey    [32]byte
	hasUserdataKey bool
	// failover is set while another target is left to try: a
	// connection-level failure is then not retried on this target but
	// returned at once, and the command moves on (RecommendBatchContext).
	failover bool
}

// shared is the execution handed to work shared between commands (ready
// and userdata upload flights): same target and failover setting, no lease.
func (e *remoteExecution) shared() *remoteExecution {
	if e == nil {
		return &remoteExecution{}
	}
	return &remoteExecution{state: e.state, failover: e.failover}
}

func (e *remoteExecution) Release() {
	if e == nil || e.lease == nil {
		return
	}
	e.lease.Release()
	e.lease = nil
}

func (e *remoteExecution) BaseURL() string {
	if e == nil || e.state == nil {
		return ""
	}
	return e.state.target.BaseURL
}

func remoteTargetKey(target upstream.TargetConfig) string {
	return target.Name + "\x00" + target.BaseURL
}

type remoteRecommendResult struct {
	Decks          []remoteRecommendDeck `json:"decks"`
	ScoreSource    string                `json:"score_source"`
	ChartErrorCode string                `json:"chart_error_code"`
	MicroPoints    []MicroPoint          `json:"micro_points"`
}

type remoteBatchRecommendResult struct {
	Alg      string                 `json:"alg,omitempty"`
	CostTime float64                `json:"cost_time,omitempty"`
	WaitTime float64                `json:"wait_time,omitempty"`
	Result   *remoteRecommendResult `json:"result,omitempty"`
	Decks    []remoteRecommendDeck  `json:"decks,omitempty"`
	Error    string                 `json:"error,omitempty"`
}

type remoteRecommendSupportCard struct {
	CardID        int     `json:"card_id"`
	Bonus         float64 `json:"bonus"`
	SkillLevel    int     `json:"skill_level"`
	MasterRank    int     `json:"master_rank"`
	Level         int     `json:"level"`
	AfterTraining bool    `json:"after_training"`
	DefaultImage  string  `json:"default_image"`
}

type remoteRecommendDeck struct {
	LimitedAutoScoreCoefficient float64                      `json:"limited_auto_score_coefficient,omitempty"`
	SupportDeckCards            []remoteRecommendSupportCard `json:"support_deck_cards"`
	Score                       int                          `json:"score"`
	LiveScore                   int                          `json:"live_score"`
	MysekaiEventPoint           int                          `json:"mysekai_event_point"`
	TotalPower                  int                          `json:"total_power"`
	EventBonusRate              float64                      `json:"event_bonus_rate"`
	SupportDeckBonusRate        float64                      `json:"support_deck_bonus_rate"`
	MultiLiveScoreUp            float64                      `json:"multi_live_score_up"`
	ChartScore                  *ChartScore                  `json:"chart_score"`
	Cards                       []remoteRecommendCard        `json:"cards"`
}

type remoteRecommendCard struct {
	CardID         int     `json:"card_id"`
	Level          int     `json:"level"`
	MasterRank     int     `json:"master_rank"`
	SkillLevel     int     `json:"skill_level"`
	SkillScoreUp   float64 `json:"skill_score_up"`
	EventBonusRate float64 `json:"event_bonus_rate"`
	Episode1Read   bool    `json:"episode1_read"`
	Episode2Read   bool    `json:"episode2_read"`
	AfterTraining  bool    `json:"after_training"`
	DefaultImage   string  `json:"default_image"`
	HasCanvasBonus bool    `json:"has_canvas_bonus"`
}

type remoteErrorResponse struct {
	Error string `json:"error"`
}

type remoteUserDataCacheResponse struct {
	UserdataHash string `json:"userdata_hash"`
}

// ── Query types ─────────────────────────────────────────────────────────────

type MusicCompareSelection struct {
	MusicID        int    `json:"music_id"`
	MusicDiff      string `json:"music_diff,omitempty"`
	MusicTitle     string `json:"music_title,omitempty"`
	MusicCoverPath string `json:"music_cover_path,omitempty"`
	MusicQuery     string `json:"music_query,omitempty"`
}

type CardConfigPatch struct {
	Disable     bool `json:"disable,omitempty"`
	LevelMax    bool `json:"level_max,omitempty"`
	EpisodeRead bool `json:"episode_read,omitempty"`
	MasterMax   bool `json:"master_max,omitempty"`
	SkillMax    bool `json:"skill_max,omitempty"`
	Canvas      bool `json:"canvas,omitempty"`
}

type SingleCardConfigPatch struct {
	CardID      int  `json:"card_id"`
	Disable     bool `json:"disable,omitempty"`
	LevelMax    bool `json:"level_max,omitempty"`
	EpisodeRead bool `json:"episode_read,omitempty"`
	MasterMax   bool `json:"master_max,omitempty"`
	SkillMax    bool `json:"skill_max,omitempty"`
	Canvas      bool `json:"canvas,omitempty"`
}

type AutoQuery struct {
	Region                        string                              `json:"region"`
	RecommendType                 string                              `json:"recommend_type"`
	EventID                       *int                                `json:"event_id,omitempty"`
	Limit                         int                                 `json:"limit,omitempty"`
	TargetBonuses                 []int                               `json:"target_bonuses,omitempty"`
	Boost                         *int                                `json:"boost,omitempty"`
	AreaItemLevel                 *int                                `json:"area_item_level,omitempty"`
	UnitFilter                    string                              `json:"unit_filter,omitempty"`
	AttrFilter                    string                              `json:"attr_filter,omitempty"`
	ExcludedCards                 []int                               `json:"excluded_cards,omitempty"`
	UseCurrentDeck                bool                                `json:"use_current_deck,omitempty"`
	UseExactCardState             bool                                `json:"use_exact_card_state,omitempty"`
	MaxProfile                    bool                                `json:"max_profile,omitempty"`
	SubMaxProfile                 bool                                `json:"sub_max_profile,omitempty"`
	SupportMasterMax              bool                                `json:"support_master_max,omitempty"`
	SupportSkillMax               bool                                `json:"support_skill_max,omitempty"`
	MusicCompare                  bool                                `json:"music_compare,omitempty"`
	MusicCompareQueries           []string                            `json:"music_compare_queries,omitempty"`
	MusicCompareSelections        []MusicCompareSelection             `json:"music_compare_selections,omitempty"`
	SpecificSkillOrder            []int                               `json:"specific_skill_order,omitempty"`
	Args                          string                              `json:"args,omitempty"`
	Algorithm                     string                              `json:"algorithm,omitempty"`
	LiveType                      string                              `json:"live_type,omitempty"`
	Target                        string                              `json:"target,omitempty"`
	MusicQuery                    string                              `json:"music_query,omitempty"`
	MusicID                       *int                                `json:"music_id,omitempty"`
	MusicDiff                     string                              `json:"music_diff,omitempty"`
	MusicTitle                    string                              `json:"music_title,omitempty"`
	MusicCoverPath                string                              `json:"music_cover_path,omitempty"`
	EventMEUnit                   string                              `json:"event_me_unit,omitempty"`
	EventAttr                     string                              `json:"event_attr,omitempty"`
	EventUnit                     string                              `json:"event_unit,omitempty"`
	WorldBloomCharacterID         *int                                `json:"world_bloom_character_id,omitempty"`
	WorldBloomCharacterQuery      string                              `json:"world_bloom_character_query,omitempty"`
	WorldBloomEventTurn           *int                                `json:"world_bloom_event_turn,omitempty"`
	WorldBloomFinaleTurn          *int                                `json:"world_bloom_finale_turn,omitempty"`
	MetadataWorldBloomCharacterID *int                                `json:"-"`
	MetadataWorldBloomEventTurn   *int                                `json:"-"`
	MetadataWorldBloomFinale      bool                                `json:"-"`
	ForcedLeaderCharacterID       *int                                `json:"forced_leader_character_id,omitempty"`
	ForcedLeaderCharacterQuery    string                              `json:"forced_leader_character_query,omitempty"`
	ChallengeLiveCharacterID      *int                                `json:"challenge_live_character_id,omitempty"`
	ChallengeLiveCharacterQuery   string                              `json:"challenge_live_character_query,omitempty"`
	FixedCards                    []int                               `json:"fixed_cards,omitempty"`
	FixedCharacters               []int                               `json:"fixed_characters,omitempty"`
	FixedCharacterQueries         []string                            `json:"fixed_character_queries,omitempty"`
	Rarity1Config                 *CardConfigPatch                    `json:"rarity_1_config,omitempty"`
	Rarity2Config                 *CardConfigPatch                    `json:"rarity_2_config,omitempty"`
	Rarity3Config                 *CardConfigPatch                    `json:"rarity_3_config,omitempty"`
	Rarity4Config                 *CardConfigPatch                    `json:"rarity_4_config,omitempty"`
	RarityBirthdayConfig          *CardConfigPatch                    `json:"rarity_birthday_config,omitempty"`
	SingleCardConfigs             []SingleCardConfigPatch             `json:"single_card_configs,omitempty"`
	MultiLiveTeammatePower        *int                                `json:"multi_live_teammate_power,omitempty"`
	MultiLiveTeammateScoreUp      *int                                `json:"multi_live_teammate_score_up,omitempty"`
	MultiLiveScoreUpLowerBound    *float64                            `json:"multi_live_score_up_lower_bound,omitempty"`
	SkillOrderChooseStrategy      string                              `json:"skill_order_choose_strategy,omitempty"`
	SkillReferenceChooseStrategy  string                              `json:"skill_reference_choose_strategy,omitempty"`
	KeepAfterTrainingState        bool                                `json:"keep_after_training_state,omitempty"`
	Profile                       *drawing.DetailedProfileCardRequest `json:"-"`
	PublicProfileResp             *sekaiapi.GetAnotherProfileResponse `json:"-"`
}

// ── Compare ─────────────────────────────────────────────────────────────────

const challengeCharacterCount = 26

const (
	musicCompareDefaultShowNum = 8
	musicCompareCandidateNum   = 40
)

type musicCompareResultItem struct {
	selection MusicCompareSelection
	deck      RecommendDeck
	alg       string
}
