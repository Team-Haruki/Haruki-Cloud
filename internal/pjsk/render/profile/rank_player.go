package profile

import (
	"context"
	"strings"

	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/common"
	renderhonor "haruki-cloud/internal/pjsk/render/honor"
	"haruki-cloud/internal/pjsk/render/playerframe"
	"haruki-cloud/internal/pjsk/render/snapshot"
)

// RankPlayer is what a ranking source knows about how a ranked player looks.
// It is the display half of another player's profile, so nothing here comes
// from the requester's own account data.
type RankPlayer struct {
	UserID                    string
	CardID                    int
	CardLevel                 *int
	CardMasterRank            int
	CardSpecialTrainingStatus string
	CardDefaultImage          string
	Honors                    []snapshot.RawUserProfileHonor
	Frames                    []snapshot.RawUserFrame
}

// BuildRankPlayerProfile resolves a ranked player's leader thumbnail, honor
// plates and player frame the way the profile page does. The leader card is
// sent both as the card box's composed thumbnail and as bare art. It returns nil when
// the region has no masterdata or the player has nothing to draw.
//
// The frame is the operator override for the account, else the one equipped in
// game. Supporter preferences are not consulted: they are a per-account remote
// lookup, and a ranking page draws many accounts.
func (c *Controller) BuildRankPlayerProfile(ctx context.Context, region renderregion.Value, player RankPlayer) *drawing.RankPlayerProfile {
	if c == nil || c.sources == nil {
		return nil
	}
	if ctx != nil {
		c = c.WithContext(ctx)
	}
	region = c.sources.ResolveRegion(region)
	source, ok := c.sources.SourceForRegion(region)
	if !ok {
		return nil
	}

	profile := &drawing.RankPlayerProfile{}
	if player.CardID > 0 {
		trained := strings.EqualFold(strings.TrimSpace(player.CardDefaultImage), "special_training")
		if card, err := c.cardByIDWithFallback(source, region, player.CardID); err == nil && card != nil {
			if path := c.buildLeaderImagePathFromSource(source, player.CardID, trained, region); strings.TrimSpace(path) != "" {
				profile.LeaderImagePath = &path
			}
			profile.LeaderCard = new(common.BuildOwnedCardThumbnail(c.assets, card, region, common.OwnedCard{
				Level:                 player.CardLevel,
				MasterRank:            player.CardMasterRank,
				SpecialTrainingStatus: player.CardSpecialTrainingStatus,
				DefaultImage:          player.CardDefaultImage,
			}))
		}
	}
	if len(player.Honors) > 0 {
		builder := renderhonor.NewBuilder(source, c.assets).WithAssetReader(c.requestCtx, c.assetReader)
		profile.Honors = buildSelectedProfileHonors(builder, region, player.Honors, nil)
	}
	profile.FramePaths = playerframe.ResolveAccount(source, c.frameOverrides, region, strings.TrimSpace(player.UserID), player.Frames)

	if profile.LeaderImagePath == nil && profile.LeaderCard == nil && len(profile.Honors) == 0 && profile.FramePaths == nil {
		return nil
	}
	return profile
}
