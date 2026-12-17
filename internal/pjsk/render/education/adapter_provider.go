package education

import (
	"context"

	"haruki-cloud/internal/pjsk/render/provider"
)

func NewProviderAdapter(p provider.MasterDataProvider) *ProviderAdapter {
	return &ProviderAdapter{PjskProviderAdapterBase: provider.NewProviderAdapterBase(p)}
}

func (a *ProviderAdapter) WithContext(ctx context.Context) DataSource {
	if a == nil {
		return nil
	}
	return &ProviderAdapter{PjskProviderAdapterBase: a.CloneWithContext(ctx)}
}

// cloneList returns a fresh, never-nil copy of items. Every list getter goes
// through it so a builder that sorts or trims its result never reorders a
// list the provider has cached.
func cloneList[T any](items []T) []T {
	out := make([]T, len(items))
	copy(out, items)
	return out
}

func (a *ProviderAdapter) GetChallengeRewardsByCharacter(charID int) []*ChallengeReward {
	return cloneList(a.P.Education().GetChallengeRewardsByCharacter(a.Context(), charID))
}

func (a *ProviderAdapter) GetResourceBoxByPurpose(purpose string, id int) *ResourceBox {
	return a.P.Education().GetResourceBoxByPurpose(a.Context(), purpose, id)
}

func (a *ProviderAdapter) GetResourceBoxesByPurpose(purpose string) []*ResourceBox {
	return cloneList(a.P.Education().GetResourceBoxesByPurpose(a.Context(), purpose))
}

func (a *ProviderAdapter) GetAreaItems() []*AreaItem {
	return cloneList(a.P.Education().GetAreaItems(a.Context()))
}

func (a *ProviderAdapter) GetAreaItem(id int) *AreaItem {
	return a.P.Education().GetAreaItem(a.Context(), id)
}

func (a *ProviderAdapter) GetAreaItemLevels(areaItemID int) []*AreaItemLevel {
	return cloneList(a.P.Education().GetAreaItemLevels(a.Context(), areaItemID))
}

func (a *ProviderAdapter) GetAreaItemLevelRows(areaItemID, level int) []*AreaItemLevel {
	return cloneList(a.P.Education().GetAreaItemLevelRows(a.Context(), areaItemID, level))
}

func (a *ProviderAdapter) GetCharacterLevels() []*CharacterLevel {
	return cloneList(a.P.Education().GetCharacterLevels(a.Context()))
}

func (a *ProviderAdapter) GetCharacterRank(characterID, rank int) *CharacterRank {
	return a.P.Education().GetCharacterRank(a.Context(), characterID, rank)
}

func (a *ProviderAdapter) GetBonds() []*Bond {
	return cloneList(a.P.Education().GetBonds(a.Context()))
}

func (a *ProviderAdapter) GetBondLevels() []*BondLevel {
	return cloneList(a.P.Education().GetBondLevels(a.Context()))
}

func (a *ProviderAdapter) GetGameCharacterStyle(gameID int) *GameCharacterStyle {
	return a.P.Education().GetGameCharacterStyle(a.Context(), gameID)
}

func (a *ProviderAdapter) GetCharacterMissions(characterID int) ([]*CharacterMission, error) {
	items, err := a.P.Education().GetCharacterMissions(a.Context(), characterID)
	if err != nil {
		return nil, err
	}
	return cloneList(items), nil
}

func (a *ProviderAdapter) GetCharacterMissionParameterGroups(parameterGroupID int) ([]*CharacterMissionParameterGroup, error) {
	items, err := a.P.Education().GetCharacterMissionParameterGroups(a.Context(), parameterGroupID)
	if err != nil {
		return nil, err
	}
	return cloneList(items), nil
}

func (a *ProviderAdapter) GetLeaderMissionRequirements() ([]LeaderMissionRequirement, int, error) {
	requirements, maxPlayLimit, err := a.P.Education().GetLeaderMissionRequirements(a.Context())
	if err != nil {
		return nil, 0, err
	}
	return cloneList(requirements), maxPlayLimit, nil
}

func (a *ProviderAdapter) GetMysekaiGateLevel(gateID, level int) *MysekaiGateLevel {
	return a.P.Education().GetMysekaiGateLevel(a.Context(), gateID, level)
}

func (a *ProviderAdapter) GetShopItemByResourceBoxID(resourceBoxID int) *ShopItem {
	return a.P.Education().GetShopItemByResourceBoxID(a.Context(), resourceBoxID)
}

func (a *ProviderAdapter) GetShopItems() []*ShopItem {
	return cloneList(a.P.Education().GetShopItems(a.Context()))
}
