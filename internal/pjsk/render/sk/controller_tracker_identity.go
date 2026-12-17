package sk

import (
	"haruki-cloud/internal/i18n"

	"haruki-cloud/internal/pjsk/drawing"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
)

func (c *Controller) buildSingleRankFromTracker(server string, eventID, rank int, wlCharacterID *int) (drawing.RankInfo, error) {
	info, err := c.buildSingleRankLatestFromTracker(server, eventID, rank, wlCharacterID)
	if err != nil {
		return drawing.RankInfo{}, err
	}
	if c.isTrackerEventTitleName(server, eventID, info.Name) {
		info.Name = i18n.T("sk.rank_fallback_name", i18n.Data{"Rank": info.Rank})
	}
	return info, nil
}

// buildSingleRankLatestFromTracker reads one rank row. The row already
// carries the user id, so it does not re-query the same rank to resolve it.
func (c *Controller) buildSingleRankLatestFromTracker(server string, eventID, rank int, wlCharacterID *int) (drawing.RankInfo, error) {
	infos, _, _, ok, err := c.buildRanksFromTrackerV2(server, eventID, []int{rank}, wlCharacterID, false, false)
	if !ok {
		return drawing.RankInfo{}, errTrackerSourceNotConfigured
	}
	if err != nil {
		return drawing.RankInfo{}, err
	}
	if len(infos) == 0 {
		return drawing.RankInfo{}, sekaiapi.ErrRankingNotFound
	}
	return infos[0], nil
}

func (c *Controller) buildSingleUserFromTracker(server string, eventID int, userID int64, wlCharacterID *int) (drawing.RankInfo, error) {
	return c.buildSingleUserBaseFromTracker(server, eventID, userID, wlCharacterID)
}

func (c *Controller) buildSingleUserBaseFromTracker(server string, eventID int, userID int64, wlCharacterID *int) (drawing.RankInfo, error) {
	if info, ok, err := c.buildUserFromTrackerCloudV2(server, eventID, userID, wlCharacterID); ok {
		if err != nil {
			return drawing.RankInfo{}, err
		}
		return info, nil
	}
	return drawing.RankInfo{}, errTrackerSourceNotConfigured
}
