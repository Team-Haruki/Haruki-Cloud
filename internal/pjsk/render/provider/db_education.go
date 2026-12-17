package provider

import (
	"sync"

	sekaiDB "haruki-cloud/database/sekai"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/cachefill"
)

type dbEducationProvider struct {
	client *sekaiDB.Client
	region renderregion.Value
	store  *localStore
	once   sync.Once
	fill   cachefill.Group

	// fallback serves a request the database could not answer from the
	// local store; one instance keeps its decoded files between requests.
	fallbackMu    sync.Mutex
	fallback      *localEducationProvider
	fallbackStore *localStore

	// The small education master tables are read whole into immutable
	// indexes, one shared detached load per masterdata generation; getters
	// clone the rows they return.
	rewards    dbMasterIndex[map[int][]*ChallengeReward]
	areas      dbMasterIndex[edAreaMaster]
	levels     dbMasterIndex[[]*CharacterLevel]
	ranks      dbMasterIndex[map[int]map[int]*CharacterRank]
	bondMaster dbMasterIndex[edBondMaster]
	styles     dbMasterIndex[map[int]*GameCharacterStyle]
	gates      dbMasterIndex[map[int]map[int]*MysekaiGateLevel]
	shops      dbMasterIndex[edShopMaster]

	// Resource boxes and leader missions go through fill, which adds the
	// failure backoff and the local-file fallback. A fill reads outside the
	// mutex and publishes only when the generation it started in is still
	// current, so a reset during the read discards the stale rows.
	boxMu         sync.RWMutex
	boxByID       map[int]*ResourceBox
	boxByPurpose  map[string]map[int]*ResourceBox
	boxesLoaded   bool
	boxGeneration uint64

	missionMu                    sync.RWMutex
	characterMissionsByCharacter map[int][]*CharacterMission
	characterMissionGroupsByID   map[int][]*CharacterMissionParameterGroup
	leaderRequirements           []LeaderMissionRequirement
	leaderMaxPlayLimit           int
	leaderMissionsLoaded         bool
	missionGeneration            uint64
}

// edAreaMaster indexes areaitems and areaitemlevels.
type edAreaMaster struct {
	byID         map[int]*AreaItem
	levelsByItem map[int][]*AreaItemLevel
	levelByItem  map[int]map[int][]*AreaItemLevel
}

// edBondMaster holds the bonds table and the bonds level curve.
type edBondMaster struct {
	bonds  []*Bond
	levels []*BondLevel
}

// edShopMaster indexes shopitems by resource box and in shop order.
type edShopMaster struct {
	byBoxID map[int]*ShopItem
	items   []*ShopItem
}

func (p *dbEducationProvider) init() {
	p.once.Do(func() {
		p.boxByID = make(map[int]*ResourceBox)
		p.boxByPurpose = make(map[string]map[int]*ResourceBox)
		p.characterMissionsByCharacter = make(map[int][]*CharacterMission)
		p.characterMissionGroupsByID = make(map[int][]*CharacterMissionParameterGroup)
	})
}

// localFallback returns the local provider over the configured store, or
// nil when no local masterdata is configured.
func (p *dbEducationProvider) localFallback() *localEducationProvider {
	if p.store == nil || !p.store.Configured() {
		return nil
	}
	p.fallbackMu.Lock()
	defer p.fallbackMu.Unlock()
	if p.fallback == nil || p.fallbackStore != p.store {
		p.fallback = &localEducationProvider{store: p.store}
		p.fallbackStore = p.store
	}
	return p.fallback
}
