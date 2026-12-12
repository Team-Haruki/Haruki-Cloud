package sk

import (
	"strings"

	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	renderprofile "haruki-cloud/internal/pjsk/render/profile"
	"haruki-cloud/internal/pjsk/render/snapshot"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
)

// normalizeSKLayout maps a requested layout onto a value Drawing knows. Only
// the rich layout has a key; everything else is the classic layout, which
// Drawing draws when the field is absent.
func normalizeSKLayout(layout string) string {
	if strings.EqualFold(strings.TrimSpace(layout), drawing.SKLayoutRich) {
		return drawing.SKLayoutRich
	}
	return ""
}

// attachRankProfiles adds the display profile of every listed player for the
// rich layout. It is one extra tracker read after the page's own data is
// settled, so the classic layout never pays for it and a failure here costs
// only the profiles: the rows are still drawn with name and score.
//
// A profile is attached only to the player the row already shows. The two
// reads are milliseconds apart, but a tracker update can land between them and
// hand the rank to someone else; drawing that player's card next to the
// earlier holder's name would be wrong, so such a row keeps no profile.
func (c *Controller) attachRankProfiles(query TrackerRankQuery, infos []drawing.RankInfo) {
	if c == nil || c.profiles == nil || c.tracker == nil || len(infos) == 0 {
		return
	}
	source, ok := c.tracker.(trackerRankProfileSource)
	if !ok {
		return
	}
	ranks := make([]int, 0, len(infos))
	for _, info := range infos {
		if info.Rank > 0 {
			ranks = append(ranks, info.Rank)
		}
	}
	if len(ranks) == 0 {
		return
	}
	resp, err := source.GetCloudSKRankProfiles(query.Region, query.EventID, query.WlCharacterID, ranks)
	if err != nil || resp == nil {
		return
	}
	byRank := make(map[int]sekaiapi.CloudRankInfo, len(resp.Ranks))
	for _, item := range resp.Ranks {
		if item.Profile != nil {
			byRank[item.Rank] = item
		}
	}
	region := renderregion.Normalize(query.Region)
	for i := range infos {
		item, ok := byRank[infos[i].Rank]
		if !ok || !sameRankHolder(infos[i], item) {
			continue
		}
		infos[i].Profile = c.profiles.BuildRankPlayerProfile(c.contextOrBackground(), region, rankPlayerFromCloud(item))
	}
}

// tracedPlayerProfiles returns the display profile of the player each trace
// ends on, in the order given, for the rich layout. The latest point of a
// trace carries the player's tracker id, so attachRankProfiles keeps a
// profile only while that player still holds the rank; an empty trace, or a
// player whose profile cannot be read, gives nil. All traces share one read.
func (c *Controller) tracedPlayerProfiles(query TrackerRankQuery, traces ...[]drawing.RankInfo) []*drawing.RankPlayerProfile {
	out := make([]*drawing.RankPlayerProfile, len(traces))
	latest := make([]drawing.RankInfo, 0, len(traces))
	owners := make([]int, 0, len(traces))
	for i, trace := range traces {
		if len(trace) == 0 {
			continue
		}
		latest = append(latest, trace[len(trace)-1])
		owners = append(owners, i)
	}
	c.attachRankProfiles(query, latest)
	for j, info := range latest {
		out[owners[j]] = info.Profile
	}
	return out
}

// sameRankHolder reports whether a profile row describes the player a built
// row shows: the same tracker user when both sides name one, else the same
// score at the same rank.
func sameRankHolder(info drawing.RankInfo, item sekaiapi.CloudRankInfo) bool {
	built := strings.TrimSpace(info.TrackerUserID)
	if item.UserID != nil {
		if fetched := strings.TrimSpace(*item.UserID); built != "" && fetched != "" {
			return built == fetched
		}
	}
	return info.Score != nil && *info.Score == item.Score
}

func rankPlayerFromCloud(item sekaiapi.CloudRankInfo) renderprofile.RankPlayer {
	player := renderprofile.RankPlayer{}
	if item.UserID != nil {
		player.UserID = strings.TrimSpace(*item.UserID)
	}
	profile := item.Profile
	if profile == nil {
		return player
	}
	if profile.CardID != nil {
		player.CardID = *profile.CardID
	}
	player.CardLevel = profile.CardLevel
	player.CardMasterRank = derefInt(profile.CardMasterRank)
	player.CardSpecialTrainingStatus = derefString(profile.CardSpecialTrainingStatus)
	if profile.CardDefaultImage != nil {
		player.CardDefaultImage = *profile.CardDefaultImage
	}
	for _, honor := range profile.ProfileHonors {
		player.Honors = append(player.Honors, snapshot.RawUserProfileHonor{
			Seq:                derefInt(honor.Seq),
			ProfileHonorType:   derefString(honor.ProfileHonorType),
			HonorID:            derefInt(honor.HonorID),
			HonorLevel:         derefInt(honor.HonorLevel),
			BondsHonorViewType: derefString(honor.BondsHonorViewType),
			BondsHonorWordId:   derefInt(honor.BondsHonorWordID),
		})
	}
	for _, frame := range profile.UserPlayerFrames {
		if frame.PlayerFrameID == nil {
			continue
		}
		player.Frames = append(player.Frames, snapshot.RawUserFrame{
			PlayerFrameID:           *frame.PlayerFrameID,
			PlayerFrameAttachStatus: derefString(frame.PlayerFrameAttachStatus),
		})
	}
	return player
}

func derefInt(value *int) int {
	if value == nil {
		return 0
	}
	return *value
}

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
