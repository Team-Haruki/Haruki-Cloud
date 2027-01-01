package event

import (
	"context"

	"haruki-cloud/internal/pjsk/render/masterdata"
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

func (a *ProviderAdapter) GetEventByID(id int) (*masterdata.Event, error) {
	return a.P.Events().GetByID(a.Context(), id)
}

func (a *ProviderAdapter) GetEventByCardID(cardID int) (*masterdata.Event, error) {
	return a.P.Events().GetByCardID(a.Context(), cardID)
}

func (a *ProviderAdapter) GetCheerfulTeams(eventID int) ([]masterdata.CheerfulTeam, error) {
	return a.P.Events().GetCheerfulTeams(a.Context(), eventID)
}

func (a *ProviderAdapter) GetEvents() []*masterdata.Event {
	return a.P.Events().GetAll(a.Context())
}

func (a *ProviderAdapter) GetEventCards(eventID int) ([]*masterdata.Card, error) {
	return a.P.Events().GetCards(a.Context(), eventID)
}

func (a *ProviderAdapter) GetEventRankingHonorRewards(eventID int) ([]masterdata.EventRankingHonorReward, error) {
	return a.P.Events().GetRankingHonorRewards(a.Context(), eventID)
}

func (a *ProviderAdapter) GetEventBannerCharacterID(eventID int) (int, error) {
	return a.P.Events().GetBannerCharacterID(a.Context(), eventID)
}

func (a *ProviderAdapter) GetEventDeckBonuses(eventID int) ([]*masterdata.EventDeckBonus, error) {
	return a.P.Events().GetDeckBonuses(a.Context(), eventID)
}

func (a *ProviderAdapter) GetGameCharacterUnit(id int) (*masterdata.GameCharacterUnit, error) {
	return a.P.Characters().GetGameCharacterUnit(a.Context(), id)
}

func (a *ProviderAdapter) GetBanEvents(charID int) []*masterdata.Event {
	return a.P.Events().GetBanEvents(a.Context(), charID)
}

func (a *ProviderAdapter) GetWorldBloomChapters(eventID int) []*masterdata.WorldBloom {
	return a.P.Events().GetWorldBloomChapters(a.Context(), eventID)
}

func (a *ProviderAdapter) GetCharacterByID(id int) (*masterdata.Character, error) {
	return a.P.Characters().GetByID(a.Context(), id)
}

func (a *ProviderAdapter) GetCharacterColorCode(id int) (string, bool) {
	return a.P.Characters().GetColorCode(a.Context(), id)
}

// GetWorldBloomChapterRankingHonorRewards resolves chapter rewards, which are separate from the overall event ranking.
func (a *ProviderAdapter) GetWorldBloomChapterRankingHonorRewards(eventID, characterID int) ([]masterdata.EventRankingHonorReward, error) {
	ranges, err := a.P.Events().GetWorldBloomChapterRankingRewardRanges(a.Context(), eventID, characterID)
	if err != nil {
		return nil, err
	}
	var rewards []masterdata.EventRankingHonorReward
	for _, ranking := range ranges {
		box := a.P.Education().GetResourceBoxByPurpose(a.Context(), "world_bloom_chapter_ranking_reward", ranking.ResourceBoxID)
		if box == nil {
			continue
		}
		for _, detail := range box.Details {
			if detail.ResourceType == "honor" && detail.ResourceID > 0 {
				rewards = append(rewards, masterdata.EventRankingHonorReward{
					FromRank: ranking.FromRank, ToRank: ranking.ToRank, HonorID: detail.ResourceID,
				})
			}
		}
	}
	return rewards, nil
}

func (a *ProviderAdapter) PreloadEventList(eventIDs []int) error {
	if loader, ok := a.P.Events().(interface {
		PreloadList(context.Context, []int) error
	}); ok {
		return loader.PreloadList(a.Context(), eventIDs)
	}
	return nil
}
