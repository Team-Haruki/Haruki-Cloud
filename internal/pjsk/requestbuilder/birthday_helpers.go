package requestbuilder

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	"haruki-cloud/internal/pjsk/render/assets"
	renderprovider "haruki-cloud/internal/pjsk/render/provider"
	"haruki-cloud/utils/usererror"
)

// loadBirthdayCards lists the character's birthday cards in release order
// from the region's card provider.
func loadBirthdayCards(ctx context.Context, app *renderapp.App, src renderprovider.MasterDataProvider, region renderregion.Value, cid int) ([]drawing.CharaBirthdayCard, string, error) {
	if src == nil || src.Cards() == nil {
		return nil, "", usererror.Misconfigured(fmt.Errorf("misc birthday service unavailable: card masterdata not configured for region %s", region))
	}
	entities, err := src.Cards().Filter(ctx, &renderprovider.CardFilter{CharacterID: cid, Rarity: "rarity_birthday"})
	if err != nil {
		return nil, "", fmt.Errorf("query birthday cards failed: %w", err)
	}
	if len(entities) == 0 {
		return nil, "", usererror.New(usererror.CodeNotFound, i18n.M("misc.birthday.cards_missing"))
	}

	cards := make([]drawing.CharaBirthdayCard, 0, len(entities))
	cardImagePath := ""
	for _, entity := range entities {
		thumbPath := assets.ResolveRegionAssetPath(
			app.Assets,
			region.String(),
			filepath.Join("thumbnail", "chara", entity.AssetBundleName+"_normal.png"),
		)

		cards = append(cards, drawing.CharaBirthdayCard{
			ID:            entity.ID,
			ThumbnailPath: thumbPath,
		})

		cardImagePath = birthdayCardImagePath(app, region, entity.AssetBundleName)
		if cardImagePath == "" {
			cardImagePath = thumbPath
		}
	}

	return cards, cardImagePath, nil
}

func birthdayCardImagePath(app *renderapp.App, region renderregion.Value, assetBundleName string) string {
	if strings.TrimSpace(assetBundleName) == "" {
		return ""
	}
	return assets.ResolveRegionAssetPath(
		app.Assets,
		region.String(),
		filepath.Join("character", "member", assetBundleName, "card_normal.png"),
	)
}

func resolveBirthdayColorCode(ctx context.Context, src renderprovider.MasterDataProvider, cid int) string {
	if src != nil && src.Characters() != nil {
		if color, ok := src.Characters().GetColorCode(ctx, cid); ok {
			return color
		}
	}
	return "#FFFFFF"
}

func buildBirthdayCalendar(app *renderapp.App, infos []birthdayCharacterInfo) []drawing.CharaBirthdayData {
	items := make([]drawing.CharaBirthdayData, 0, len(infos))
	for _, info := range infos {
		items = append(items, drawing.CharaBirthdayData{
			Cid:      info.Cid,
			Month:    info.Month,
			Day:      info.Day,
			IconPath: app.Assets.RelativePath(charaIconPath(app.Assets, info.Cid)),
		})
	}
	return items
}

func nextBirthdayTime(region renderregion.Value, month, day int, now time.Time) time.Time {
	location := birthdayRegionLocation(region)
	regionNow := now.In(location)
	next := time.Date(regionNow.Year(), time.Month(month), day, 0, 0, 0, 0, location)
	if !regionNow.Before(next.AddDate(0, 0, 1)) {
		next = time.Date(regionNow.Year()+1, time.Month(month), day, 0, 0, 0, 0, location)
	}
	return next.In(birthdayDisplayLocation)
}

func birthdayRegionLocation(region renderregion.Value) *time.Location {
	offset, ok := birthdayRegionOffsets[region]
	if !ok {
		offset = 9
	}
	return time.FixedZone(fmt.Sprintf("UTC%+d", offset), offset*3600)
}

// birthdayRegionName is the bare region name; Drawing draws it in brackets
// itself, so the birthday image cannot take RegionLabel yet.
func birthdayRegionName(region renderregion.Value) string {
	if region.IsZero() {
		region = renderregion.JP
	}
	return i18n.RegionName(region.String()).String()
}

func isBirthdayFifthAnniv(region renderregion.Value) bool {
	_, ok := birthdayFifthAnnivRegions[region]
	return ok
}

func birthdayDaysUntil(now, next time.Time) int {
	if !next.After(now) {
		return 0
	}
	return int(next.Sub(now).Hours() / 24)
}

func buildBirthdayEventTime(start, end time.Time) drawing.BirthdayEventTime {
	displayEnd := end.Add(-time.Minute)
	if displayEnd.Before(start) {
		displayEnd = end
	}
	return drawing.BirthdayEventTime{
		StartAt: start.UnixMilli(),
		EndAt:   displayEnd.UnixMilli(),
	}
}

func charaIconPath(helper *assets.AssetHelper, charID int) string {
	if nickname, ok := assets.CharacterIDToNickname[charID]; ok {
		return assets.ResolveAssetPath(helper, assets.StaticImagesDir,
			filepath.Join("chara_icon", nickname+".png"),
			filepath.Join("chara_icon", fmt.Sprintf("chr_icon_%d.png", charID)))
	}
	return assets.ResolveAssetPath(helper, assets.StaticImagesDir,
		filepath.Join("chara_icon", fmt.Sprintf("chr_icon_%d.png", charID)))
}
