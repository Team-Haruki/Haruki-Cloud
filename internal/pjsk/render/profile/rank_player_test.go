package profile

import (
	"context"
	"strings"
	"testing"

	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/assets"
	"haruki-cloud/internal/pjsk/render/masterdata"
	"haruki-cloud/internal/pjsk/render/snapshot"
)

func newRankPlayerTestController() *Controller {
	source := &testProfileSource{
		region: renderregion.JP,
		cards: map[int]*masterdata.Card{
			1001: {ID: 1001, CharacterID: 1, AssetBundleName: "res001_no001", CardRarityType: "rarity_4", Attr: "cool"},
		},
		honors: map[int]*masterdata.Honor{
			10052: {
				ID:              10052,
				GroupID:         100016,
				HonorRarity:     "low",
				AssetBundleName: "honor_exp_1",
				Levels:          []masterdata.HonorLevel{{Level: 1}},
			},
		},
		honorGroups: map[int]*masterdata.HonorGroup{
			100016: {ID: 100016, HonorType: "achievement", Name: "EXP"},
		},
		frames: map[int]*masterdata.PlayerFrame{
			7: {ID: 7, PlayerFrameGroupID: 70},
		},
		frameGroups: map[int]*masterdata.PlayerFrameGroup{
			70: {ID: 70, AssetBundleName: "frame_0007"},
		},
	}
	return NewController(source, nil, assets.NewAssetHelper("", nil), nil)
}

func TestBuildRankPlayerProfileResolvesCardHonorsAndFrame(t *testing.T) {
	controller := newRankPlayerTestController()

	profile := controller.BuildRankPlayerProfile(context.Background(), renderregion.JP, RankPlayer{
		UserID:           "10001",
		CardID:           1001,
		CardDefaultImage: "special_training",
		Honors: []snapshot.RawUserProfileHonor{
			{Seq: 2, HonorID: 999999, HonorLevel: 1},
			{Seq: 1, HonorID: 10052, HonorLevel: 1},
		},
		Frames: []snapshot.RawUserFrame{
			{PlayerFrameID: 3, PlayerFrameAttachStatus: "none"},
			{PlayerFrameID: 7, PlayerFrameAttachStatus: "first"},
		},
	})
	if profile == nil {
		t.Fatal("expected a profile")
	}
	if profile.LeaderImagePath == nil || !strings.HasSuffix(*profile.LeaderImagePath, "thumbnail/chara/res001_no001_after_training.png") {
		t.Fatalf("unexpected leader image: %v", profile.LeaderImagePath)
	}
	// The unknown honor is dropped; the known one is the main plate.
	if len(profile.Honors) != 1 || !profile.Honors[0].IsMainHonor {
		t.Fatalf("unexpected honors: %+v", profile.Honors)
	}
	if profile.FramePaths == nil || !strings.Contains(profile.FramePaths.Base, "player_frame/frame_0007/7/") {
		t.Fatalf("unexpected frame paths: %+v", profile.FramePaths)
	}
}

func TestBuildRankPlayerProfileKeepsOnlyWhatResolves(t *testing.T) {
	controller := newRankPlayerTestController()

	normal := controller.BuildRankPlayerProfile(context.Background(), renderregion.JP, RankPlayer{CardID: 1001, CardDefaultImage: "original"})
	if normal == nil || normal.LeaderImagePath == nil || !strings.HasSuffix(*normal.LeaderImagePath, "res001_no001_normal.png") {
		t.Fatalf("unexpected profile: %+v", normal)
	}
	if len(normal.Honors) != 0 || normal.FramePaths != nil {
		t.Fatalf("nothing but the card was sent: %+v", normal)
	}

	// An unknown card must not fall back to the placeholder avatar: the row is
	// drawn without one instead.
	if profile := controller.BuildRankPlayerProfile(context.Background(), renderregion.JP, RankPlayer{CardID: 424242}); profile != nil {
		t.Fatalf("expected no profile for an unknown card, got %+v", profile)
	}
	if profile := controller.BuildRankPlayerProfile(context.Background(), renderregion.JP, RankPlayer{}); profile != nil {
		t.Fatalf("expected no profile for an empty player, got %+v", profile)
	}
	if profile := (*Controller)(nil).BuildRankPlayerProfile(context.Background(), renderregion.JP, RankPlayer{CardID: 1001}); profile != nil {
		t.Fatalf("expected no profile from a nil controller, got %+v", profile)
	}
}

func TestBuildRankPlayerProfileComposesTheLeaderCardAsTheCardBoxDoes(t *testing.T) {
	controller := newRankPlayerTestController()

	profile := controller.BuildRankPlayerProfile(context.Background(), renderregion.JP, RankPlayer{
		CardID:                    1001,
		CardLevel:                 new(60),
		CardMasterRank:            5,
		CardSpecialTrainingStatus: "done",
		CardDefaultImage:          "special_training",
	})
	if profile == nil || profile.LeaderCard == nil {
		t.Fatalf("expected a composed leader card, got %+v", profile)
	}
	card := profile.LeaderCard
	if card.CardID != 1001 || card.Rare != "rarity_4" || !card.IsPcard || card.Level == nil || *card.Level != 60 {
		t.Fatalf("unexpected leader card: %+v", card)
	}
	if !strings.HasSuffix(card.CardThumbnailPath, "thumbnail/chara/res001_no001_after_training.png") ||
		!strings.HasSuffix(card.RareImgPath, "card/rare_star_after_training.png") ||
		!strings.HasSuffix(card.FrameImgPath, "card/frame_rarity_4.png") ||
		!strings.HasSuffix(card.AttrImgPath, "card/attr_cool.png") {
		t.Fatalf("unexpected leader card images: %+v", card)
	}
	if card.TrainRank == nil || *card.TrainRank != 5 || card.TrainRankImgPath == nil || !strings.HasSuffix(*card.TrainRankImgPath, "card/train_rank_5.png") {
		t.Fatalf("unexpected master rank: %+v", card)
	}
	if profile.LeaderImagePath == nil {
		t.Fatal("the bare art stays for a Drawing that does not read leader_card")
	}

	// A tracker row without the card's level draws the thumbnail without the level bar.
	untrained := controller.BuildRankPlayerProfile(context.Background(), renderregion.JP, RankPlayer{CardID: 1001, CardDefaultImage: "original"})
	if untrained == nil || untrained.LeaderCard == nil {
		t.Fatalf("expected a composed leader card, got %+v", untrained)
	}
	card = untrained.LeaderCard
	if card.IsPcard || card.Level != nil || card.TrainRankImgPath != nil ||
		!strings.HasSuffix(card.CardThumbnailPath, "res001_no001_normal.png") ||
		!strings.HasSuffix(card.RareImgPath, "card/rare_star_normal.png") {
		t.Fatalf("unexpected leader card without a level: %+v", card)
	}
}
