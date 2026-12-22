package event

import (
	"fmt"
	"path/filepath"
	"strings"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/assets"
	"haruki-cloud/internal/pjsk/render/common"
	"haruki-cloud/internal/pjsk/render/masterdata"
)

func (b *Builder) buildEventInfo(eventInfo *masterdata.Event) (drawing.EventInfo, error) {
	isWLEvent := strings.EqualFold(eventInfo.EventType, "world_bloom")
	info := drawing.EventInfo{
		ID:            eventInfo.ID,
		EventType:     eventInfo.EventType,
		EventTypeName: b.displayEventType(eventInfo.EventType),
		StartAt:       eventInfo.StartAt,
		EndAt:         eventInfo.AggregateAt + 1000,
		IsWlEvent:     isWLEvent,
		BonusCharaID:  []int{},
	}

	if !isWLEvent && b.isBoxEvent(eventInfo.ID) {
		if bannerCID, err := b.source.GetEventBannerCharacterID(eventInfo.ID); err == nil && bannerCID != 0 {
			info.BannerCid = bannerCID
			if idx := b.getBannerIndex(bannerCID, eventInfo.ID); idx != nil {
				info.BannerIndex = *idx
			}
		}
	}

	attrs, chars := b.extractEventBonuses(eventInfo.ID)
	info.BonusAttrs = attrs
	if len(attrs) > 0 {
		info.BonusAttr = attrs[0]
	}
	if chars != nil {
		info.BonusCharaID = chars
	}
	if wlTimeline := b.buildWorldBloomTimeline(eventInfo.ID); len(wlTimeline) > 0 {
		info.WlTimeList = wlTimeline
	}

	return info, nil
}

func (b *Builder) buildEventAssets(eventInfo *masterdata.Event, info drawing.EventInfo, region renderregion.Value) drawing.EventAssets {
	assetName := eventInfo.AssetBundleName
	result := drawing.EventAssets{
		EventBgPath: assets.ResolveRegionAssetPath(b.assets, region.String(),
			filepath.Join("event", assetName, "screen", "bg.png"),
			filepath.Join("event", assetName, "bg.png"),
		),
		EventLogoPath: assets.ResolveRegionAssetPath(b.assets, region.String(),
			filepath.Join("event", assetName, "logo", "logo.png"),
			filepath.Join("event", assetName, "logo.png"),
		),
		BonusCharaPath: []string{},
	}

	if !strings.EqualFold(eventInfo.EventType, "world_bloom") {
		result.EventStoryBgPath = assets.ResolveRegionAssetPath(b.assets, region.String(), filepath.Join("event_story", assetName, "screen_image", "story_bg.png"))
		result.EventBanCharaImg = assets.ResolveRegionAssetPath(b.assets, region.String(), filepath.Join("event", assetName, "screen", "character.png"))
	}
	for _, attr := range info.BonusAttrs {
		result.EventAttrImagePaths = append(result.EventAttrImagePaths, assets.ResolveAssetPath(b.assets, assets.StaticImagesDir, filepath.Join("card", fmt.Sprintf("attr_icon_%s.png", attr))))
	}
	if len(result.EventAttrImagePaths) > 0 {
		result.EventAttrImagePath = result.EventAttrImagePaths[0]
	}
	if info.BannerCid != 0 {
		result.BanCharaIconPath = b.characterIconPath(info.BannerCid, region)
	}
	for _, cid := range info.BonusCharaID {
		result.BonusCharaPath = append(result.BonusCharaPath, b.characterIconPath(cid, region))
	}
	if result.BanCharaIconPath == "" && len(info.BonusCharaID) > 0 {
		result.BanCharaIconPath = b.characterIconPath(info.BonusCharaID[0], region)
	}

	return result
}

func (b *Builder) buildEventBrief(eventInfo *masterdata.Event, region renderregion.Value) (drawing.EventBrief, error) {
	brief := drawing.EventBrief{
		ID:              eventInfo.ID,
		EventName:       eventInfo.Name,
		EventType:       b.displayEventType(eventInfo.EventType),
		EventTypeName:   b.displayEventType(eventInfo.EventType),
		StartAt:         eventInfo.StartAt,
		EndAt:           eventInfo.AggregateAt + 1000,
		EventBannerPath: assets.ResolveEventListBannerPath(b.assets, region.String(), eventInfo.AssetBundleName),
	}

	cards, err := b.source.GetEventCards(eventInfo.ID)
	if err == nil && len(cards) > 0 {
		brief.EventCards = b.eventCardThumbnails(cards, region)
	}
	attrs, _ := b.extractEventBonuses(eventInfo.ID)
	for _, attr := range attrs {
		brief.EventAttrPaths = append(brief.EventAttrPaths, assets.ResolveAssetPath(b.assets, assets.StaticImagesDir, filepath.Join("card", fmt.Sprintf("attr_%s.png", attr))))
	}
	if len(brief.EventAttrPaths) > 0 {
		brief.EventAttrPath = new(brief.EventAttrPaths[0])
	}

	isWLEvent := strings.EqualFold(eventInfo.EventType, "world_bloom")
	if !isWLEvent {
		b.applyEventBriefBanner(&brief, eventInfo.ID, region)
		return brief, nil
	}
	if len(cards) > 0 && len(cards) <= 6 {
		brief.EventUnitPath = nonEmptyStringPtr(b.unitIconPathByCharacter(cards[0].CharacterID, region))
	}
	return brief, nil
}

func (b *Builder) eventCardThumbnails(cards []*masterdata.Card, region renderregion.Value) []drawing.CardFullThumbnailRequest {
	result := make([]drawing.CardFullThumbnailRequest, 0, min(6, len(cards)))
	for _, card := range cards[:min(6, len(cards))] {
		result = append(result, common.BuildCardThumbnail(b.assets, card, region, common.ThumbnailOptions{}))
	}
	return result
}

func (b *Builder) applyEventBriefBanner(brief *drawing.EventBrief, eventID int, region renderregion.Value) {
	bannerCID, err := b.source.GetEventBannerCharacterID(eventID)
	if err != nil || bannerCID == 0 {
		return
	}
	brief.EventCharaPath = new(b.characterIconPath(bannerCID, region))
	brief.EventUnitPath = nonEmptyStringPtr(b.unitIconPathByCharacter(bannerCID, region))
}

func nonEmptyStringPtr(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func (b *Builder) characterIconPath(charID int, _ renderregion.Value) string {
	if nickname, ok := assets.CharacterIDToNickname[charID]; ok {
		return assets.ResolveAssetPath(b.assets, assets.StaticImagesDir, filepath.Join("chara_icon", nickname+".png"))
	}
	return assets.ResolveAssetPath(b.assets, assets.StaticImagesDir, filepath.Join("chara_icon", fmt.Sprintf("chr_icon_%d.png", charID)))
}

func (b *Builder) characterDisplayName(charID int) string {
	character, err := b.source.GetCharacterByID(charID)
	if err != nil || character == nil {
		return ""
	}
	return strings.TrimSpace(character.FirstName + character.GivenName)
}

func (b *Builder) unitIconPathByCharacter(charID int, region renderregion.Value) string {
	character, err := b.source.GetCharacterByID(charID)
	if err != nil || character == nil {
		return ""
	}
	unitIcon := assets.UnitIconFilename(character.Unit)
	if unitIcon == "" {
		return ""
	}
	return assets.ResolveAssetPath(b.assets, assets.StaticImagesDir, unitIcon+".png")
}

// eventTypeNames are the display names of the event types.
var eventTypeNames = map[string]i18n.Message{
	"marathon":          i18n.M("event.type.marathon"),
	"cheerful_carnival": i18n.M("event.type.cheerful_carnival"),
	"world_bloom":       i18n.M("event.type.world_bloom"),
}

func (b *Builder) displayEventType(code string) string {
	if name, ok := eventTypeNames[strings.ToLower(code)]; ok {
		return name.String()
	}
	return code
}
