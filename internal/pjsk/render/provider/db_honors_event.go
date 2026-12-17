package provider

import (
	"context"
	json "haruki-cloud/internal/jsonutil"

	"haruki-cloud/database/sekai/event"
)

// GetEventIDByHonorID returns the event whose ranking rewards grant the
// honor, or 0. The honor-to-event index is built once per masterdata
// generation by one shared load detached from the caller, so a cancelled
// request neither fails nor serializes the others; a failed load is not
// cached.
func (p *dbHonorProvider) GetEventIDByHonorID(ctx context.Context, honorID int) int {
	if honorID == 0 {
		return 0
	}
	p.init()
	byHonor, err := p.eventHonors.get(ctx, "honors.event_honor_index", p.loadEventHonorIndex)
	if err != nil {
		return 0
	}
	return byHonor[honorID]
}

func (p *dbHonorProvider) loadEventHonorIndex(ctx context.Context) (map[int]int, error) {
	items, err := p.client.Event.Query().
		Where(event.ServerRegionEQ(p.region.String())).
		Select(event.FieldGameID, event.FieldEventRankingRewardRanges).
		All(ctx)
	if err != nil {
		return nil, err
	}
	byHonor := make(map[int]int)
	for _, item := range items {
		var ranges []honorRewardRange
		if err := json.Unmarshal(item.EventRankingRewardRanges, &ranges); err != nil {
			continue
		}
		eventID := int(item.GameID)
		for _, rr := range ranges {
			for _, detail := range rr.EventRankingRewardDetails {
				if detail.ResourceType == "honor" && detail.ResourceID > 0 {
					byHonor[detail.ResourceID] = eventID
				}
			}
		}
	}
	return byHonor, nil
}

type honorRewardRange struct {
	EventRankingRewardDetails []honorRewardDetail `json:"eventRankingRewardDetails"`
}

type honorRewardDetail struct {
	ResourceType string `json:"resourceType"`
	ResourceID   int    `json:"resourceId"`
}
