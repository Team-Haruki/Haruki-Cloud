package common

import (
	"fmt"
	"path/filepath"
	"strings"

	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/assets"
	"haruki-cloud/internal/pjsk/render/masterdata"
)

func ResolveCardMemberImagePath(helper *assets.AssetHelper, region renderregion.Value, assetBundleName string, fileName string) string {
	assetBundleName = strings.TrimSpace(assetBundleName)
	fileName = strings.TrimSpace(fileName)
	if assetBundleName == "" || fileName == "" {
		return ""
	}

	relPaths := []string{
		filepath.Join("character", "member", assetBundleName, fileName),
	}
	if !strings.HasSuffix(assetBundleName, "_rip") {
		relPaths = append(relPaths, filepath.Join("character", "member", assetBundleName+"_rip", fileName))
	}
	return assets.ResolveRegionAssetPath(helper, region.String(), relPaths...)
}

func ResolveCardThumbnailPath(helper *assets.AssetHelper, region renderregion.Value, assetBundleName string, trainedArt bool) string {
	assetBundleName = strings.TrimSpace(assetBundleName)
	if assetBundleName == "" {
		return ""
	}

	fileSuffix := "_normal.png"
	if trainedArt {
		fileSuffix = "_after_training.png"
	}

	return assets.ResolveRegionAssetPath(helper, region.String(), filepath.Join("thumbnail", "chara", assetBundleName+fileSuffix))
}

func ResolveCardRareImagePath(helper *assets.AssetHelper, card *masterdata.Card, afterTraining bool) string {
	if card == nil {
		return ""
	}
	if card.CardRarityType == "rarity_birthday" {
		return assets.ResolveAssetPath(helper, assets.StaticImagesDir, filepath.Join("card", "rare_birthday.png"))
	}
	fileName := "rare_star_normal.png"
	if afterTraining {
		fileName = "rare_star_after_training.png"
	}
	return assets.ResolveAssetPath(helper, assets.StaticImagesDir, filepath.Join("card", fileName))
}

func BuildCardThumbnail(helper *assets.AssetHelper, card *masterdata.Card, region renderregion.Value, opts ThumbnailOptions) drawing.CardFullThumbnailRequest {
	thumbPath := opts.ThumbnailPath
	if thumbPath == "" {
		thumbPath = ResolveCardThumbnailPath(helper, region, card.AssetBundleName, opts.TrainedArt)
	} else {
		thumbPath = filepath.ToSlash(thumbPath)
	}

	rareImg := opts.RareImgPath
	if rareImg == "" {
		rareImg = ResolveCardRareImagePath(helper, card, opts.AfterTraining)
	} else {
		rareImg = filepath.ToSlash(rareImg)
	}

	birthdayIcon := opts.BirthdayIconPath
	if birthdayIcon == nil && card.CardRarityType == "rarity_birthday" {
		birthdayIcon = new(assets.ResolveAssetPath(helper, assets.StaticImagesDir, filepath.Join("card", "rare_birthday.png")))
	}

	trainRank := opts.TrainRank
	trainRankImgPath := opts.TrainRankImgPath
	if trainRank == nil {
		trainRank = new(0)
	} else if *trainRank > 0 && trainRankImgPath == nil {
		trainRankImgPath = new(assets.ResolveAssetPath(helper, assets.StaticImagesDir, filepath.Join("card", fmt.Sprintf("train_rank_%d.png", *trainRank))))
	}

	framePath := assets.ResolveAssetPath(helper, assets.StaticImagesDir, filepath.Join("card", fmt.Sprintf("frame_%s.png", card.CardRarityType)))
	attrPath := assets.ResolveAssetPath(helper, assets.StaticImagesDir, filepath.Join("card", fmt.Sprintf("attr_%s.png", strings.ToLower(card.Attr))))

	return drawing.CardFullThumbnailRequest{
		CardID:            card.ID,
		CardThumbnailPath: thumbPath,
		Rare:              card.CardRarityType,
		FrameImgPath:      framePath,
		AttrImgPath:       attrPath,
		RareImgPath:       rareImg,
		TrainRank:         trainRank,
		TrainRankImgPath:  trainRankImgPath,
		Level:             opts.Level,
		BirthdayIconPath:  birthdayIcon,
		IsAfterTraining:   new(opts.AfterTraining),
		CustomText:        opts.CustomText,
		CardLevel:         opts.CardLevel,
		IsPcard:           opts.IsPcard,
	}
}

// OwnedCard is how a player holds a card: the state an owned card's thumbnail
// shows. Level is nil when the source does not know it.
type OwnedCard struct {
	Level                 *int
	MasterRank            int
	SpecialTrainingStatus string
	DefaultImage          string
}

// BuildOwnedCardThumbnail is a card as its owner holds it, drawn the way the
// card box draws an owned card: the art the owner shows, after-training stars
// once trained, and the master rank. The level bar needs a known level, so a
// card without one is drawn without it.
func BuildOwnedCardThumbnail(helper *assets.AssetHelper, card *masterdata.Card, region renderregion.Value, owned OwnedCard) drawing.CardFullThumbnailRequest {
	afterTraining := strings.EqualFold(strings.TrimSpace(owned.DefaultImage), "special_training") && HasAfterTrainingArt(card)
	rareImageType := "normal"
	if strings.EqualFold(strings.TrimSpace(owned.SpecialTrainingStatus), "done") {
		rareImageType = "after_training"
	}
	rareImgPath := assets.ResolveAssetPath(helper, assets.StaticImagesDir, filepath.Join("card", "rare_star_"+rareImageType+".png"))
	if card.CardRarityType == "rarity_birthday" {
		rareImgPath = assets.ResolveAssetPath(helper, assets.StaticImagesDir, filepath.Join("card", "rare_birthday.png"))
	}
	return BuildCardThumbnail(helper, card, region, ThumbnailOptions{
		AfterTraining: afterTraining,
		ThumbnailPath: ResolveCardThumbnailPath(helper, region, card.AssetBundleName, afterTraining),
		RareImgPath:   rareImgPath,
		TrainRank:     new(owned.MasterRank),
		Level:         owned.Level,
		IsPcard:       owned.Level != nil,
	})
}

// HasAfterTrainingArt reports whether a card has after-training art: only
// 3- and 4-star cards do.
func HasAfterTrainingArt(card *masterdata.Card) bool {
	if card == nil {
		return false
	}
	return card.CardRarityType == "rarity_3" || card.CardRarityType == "rarity_4"
}
