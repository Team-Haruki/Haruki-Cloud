package education

import (
	"context"
	"time"

	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/assets"
	"haruki-cloud/internal/pjsk/render/provider"
	"haruki-cloud/internal/pjsk/render/snapshot"
	rendersource "haruki-cloud/internal/pjsk/render/source"
)

// ── Data source ─────────────────────────────────────────────────────────────

type DataSource interface {
	DefaultRegion() renderregion.Value
	GetChallengeRewardsByCharacter(charID int) []*ChallengeReward
	GetResourceBoxByPurpose(purpose string, id int) *ResourceBox
	GetResourceBoxesByPurpose(purpose string) []*ResourceBox
	GetAreaItems() []*AreaItem
	GetAreaItem(id int) *AreaItem
	GetAreaItemLevels(areaItemID int) []*AreaItemLevel
	GetAreaItemLevelRows(areaItemID, level int) []*AreaItemLevel
	GetCharacterLevels() []*CharacterLevel
	GetCharacterRank(characterID, rank int) *CharacterRank
	GetBonds() []*Bond
	GetBondLevels() []*BondLevel
	GetGameCharacterStyle(gameID int) *GameCharacterStyle
	GetCharacterMissions(characterID int) ([]*CharacterMission, error)
	GetCharacterMissionParameterGroups(parameterGroupID int) ([]*CharacterMissionParameterGroup, error)
	GetLeaderMissionRequirements() ([]LeaderMissionRequirement, int, error)
	GetMysekaiGateLevel(gateID, level int) *MysekaiGateLevel
	GetShopItemByResourceBoxID(resourceBoxID int) *ShopItem
	GetShopItems() []*ShopItem
}

// ── Data structs ────────────────────────────────────────────────────────────

// The education masterdata rows are the provider's value types: the
// DataSource boundary shares them instead of copying field by field, the
// same as vlive and the render/masterdata Card, Music and Event types.
// ProviderAdapter still hands out its own slices, because the builders
// sort them in place. Treat the rows themselves as read-only.
type (
	ChallengeReward                = provider.ChallengeReward
	ResourceBox                    = provider.ResourceBox
	ResourceBoxDetail              = provider.ResourceBoxDetail
	AreaItem                       = provider.AreaItem
	AreaItemLevel                  = provider.AreaItemLevel
	CharacterLevel                 = provider.CharacterLevel
	CharacterRank                  = provider.CharacterRank
	Bond                           = provider.Bond
	BondLevel                      = provider.BondLevel
	GameCharacterStyle             = provider.GameCharacterStyle
	CharacterMission               = provider.CharacterMission
	CharacterMissionParameterGroup = provider.CharacterMissionParameterGroup
	LeaderMissionRequirement       = provider.LeaderMissionRequirement
	MysekaiGateLevel               = provider.MysekaiGateLevel
	ShopItem                       = provider.ShopItem
	ShopItemCost                   = provider.ShopItemCost
)

// ── Controller ──────────────────────────────────────────────────────────────

type Controller struct {
	drawing    *drawing.HarukiDrawingClient
	assets     *assets.AssetHelper
	sources    *rendersource.Registry[DataSource]
	snapshot   snapshot.Snapshot
	requestCtx context.Context
	now        func() time.Time
}

// ProviderAdapter bridges provider.MasterDataProvider to education.DataSource.
type ProviderAdapter struct {
	provider.PjskProviderAdapterBase
}

// ── Snapshot helpers ────────────────────────────────────────────────────────

const maxRenderedBonds = 20

const areaCoinMaterialID = -1

const (
	areaTreeAreaID   = 11
	areaFlowerAreaID = 13
)

type resolvedSnapshotContext struct {
	region   renderregion.Value
	source   DataSource
	snapshot snapshot.Snapshot
	raw      *snapshot.RawUserData
	profile  *drawing.DetailedProfileCardRequest
}

type areaItemShopTarget struct {
	itemID       int
	sortedLevels []int
}

// ── Query types ─────────────────────────────────────────────────────────────

type ChallengeLiveQuery struct {
	Region   renderregion.Value                  `json:"region,omitempty"`
	Profile  *drawing.DetailedProfileCardRequest `json:"-"`
	Snapshot snapshot.Snapshot                   `json:"-"`
}

type PowerBonusQuery struct {
	Region   renderregion.Value                  `json:"region,omitempty"`
	Profile  *drawing.DetailedProfileCardRequest `json:"-"`
	Snapshot snapshot.Snapshot                   `json:"-"`
}

type BondsQuery struct {
	Region         renderregion.Value                  `json:"region,omitempty"`
	Profile        *drawing.DetailedProfileCardRequest `json:"-"`
	Snapshot       snapshot.Snapshot                   `json:"-"`
	Cid            int                                 `json:"cid,omitempty"`
	CharacterQuery string                              `json:"character_query,omitempty"`
}

type LeaderCountQuery struct {
	Region   renderregion.Value                  `json:"region,omitempty"`
	Profile  *drawing.DetailedProfileCardRequest `json:"-"`
	Snapshot snapshot.Snapshot                   `json:"-"`
}

type CharacterMissionQuery struct {
	Region         renderregion.Value                  `json:"region,omitempty"`
	Profile        *drawing.DetailedProfileCardRequest `json:"-"`
	Snapshot       snapshot.Snapshot                   `json:"-"`
	Cid            int                                 `json:"cid,omitempty"`
	CharacterQuery string                              `json:"character_query,omitempty"`
	MissionType    string                              `json:"mission_type,omitempty"`
	ShowAll        bool                                `json:"show_all,omitempty"`
}

type AreaItemQuery struct {
	Region         renderregion.Value                  `json:"region,omitempty"`
	Profile        *drawing.DetailedProfileCardRequest `json:"-"`
	Snapshot       snapshot.Snapshot                   `json:"-"`
	ShowFull       bool                                `json:"show_full,omitempty"`
	Unit           string                              `json:"unit,omitempty"`
	Cid            int                                 `json:"cid,omitempty"`
	CharacterQuery string                              `json:"character_query,omitempty"`
	Attr           string                              `json:"attr,omitempty"`
	Tree           bool                                `json:"tree,omitempty"`
	Flower         bool                                `json:"flower,omitempty"`
	// AllCharacter selects area items whose bonus has no single target:
	// every-character rows or deck-conditional multi_unit rows (JP 7.0.0
	// 想いの大樹).
	AllCharacter bool `json:"all_character,omitempty"`
}
