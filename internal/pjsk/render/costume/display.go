package costume

import (
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/assets"
	"haruki-cloud/internal/pjsk/render/masterdata"
	"haruki-cloud/utils/usererror"
)

func (c *Controller) buildFilter(query ListQuery) (Filter, error) {
	filter := Filter{
		PartType: query.PartType,
		Keyword:  strings.TrimSpace(query.Keyword),
	}
	if err := applyCostumeCharacterFilter(query, &filter); err != nil {
		return Filter{}, err
	}
	if filter.CharacterID == 0 && strings.TrimSpace(query.Character) != "" {
		filter.Keyword = compactQuery(filter.Keyword, query.Character)
	}
	filter.CharacterIDs = characterIDsForGender(query.Gender)
	if filter.PartType == "" && len(filter.CharacterIDs) > 0 {
		filter.PartType = "body"
	}
	if !costumeCharacterFiltersOverlap(filter.CharacterID, filter.CharacterIDs) {
		return Filter{}, fmt.Errorf("character and gender filters do not overlap")
	}
	return filter, nil
}

func applyCostumeCharacterFilter(query ListQuery, filter *Filter) error {
	if query.Character3DID > 0 {
		characterID, ok := characterIDFor3DRole(query.Character3DID)
		if !ok {
			return characterIDRangeError()
		}
		filter.CharacterID = characterID
	} else if characterID, ok := resolveCharacterID(query.Character); ok {
		filter.CharacterID = characterID
	}
	return nil
}

func costumeCharacterFiltersOverlap(characterID int, characterIDs []int) bool {
	if characterID <= 0 || len(characterIDs) == 0 {
		return true
	}
	for _, candidate := range characterIDs {
		if candidate == characterID {
			return true
		}
	}
	return false
}

func (c *Controller) buildCostumeBasic(region renderregion.Value, source DataSource, costumeInfo *masterdata.Costume3d, variants []*masterdata.Costume3d, sourceCards map[int][]int) drawing.CostumeBasic {
	if costumeInfo == nil {
		return drawing.CostumeBasic{}
	}
	character, _ := source.GetCharacterByID(costumeInfo.CharacterID)
	basic := drawing.CostumeBasic{
		CostumeID:          costumeInfo.ID,
		CostumeGroupID:     costumeInfo.GroupID,
		Character3DIDs:     character3DIDsForCharacter(costumeInfo.CharacterID),
		Name:               costumeDisplayName(costumeInfo),
		PartType:           costumeInfo.PartType,
		PartName:           partTypeName(costumeInfo.PartType),
		Costume3DType:      costumeInfo.Costume3DType,
		CharacterID:        costumeInfo.CharacterID,
		CharacterName:      characterName(character, costumeInfo.CharacterID),
		CharacterGender:    characterGender(character),
		Rarity:             costumeInfo.Rarity,
		HowToObtain:        costumeInfo.HowToObtain,
		Designer:           costumeInfo.Designer,
		AssetBundleName:    costumeInfo.AssetBundleName,
		ColorID:            costumeInfo.ColorID,
		ColorName:          costumeInfo.ColorName,
		PublishedAt:        costumeInfo.PublishedAt,
		ArchivePublishedAt: costumeInfo.ArchivePublishedAt,
		ThumbnailPath:      c.buildThumbnailPath(region, costumeInfo),
		SourceCardIDs:      sourceCards[costumeInfo.ID],
	}
	if costumeInfo.PartType == "body" {
		basic.OutfitID = normalizedOutfitID(costumeInfo)
	}
	if len(variants) > 0 {
		basic.SourceCardIDs = uniqueCostumeSourceCardIDs(variants, sourceCards)
		basic.Variants = make([]drawing.CostumeColorVariant, 0, len(variants))
		for _, variant := range variants {
			if variant == nil {
				continue
			}
			basic.Variants = append(basic.Variants, drawing.CostumeColorVariant{
				CostumeID:       variant.ID,
				ColorID:         variant.ColorID,
				ColorName:       variant.ColorName,
				AssetBundleName: variant.AssetBundleName,
				ThumbnailPath:   c.buildThumbnailPath(region, variant),
				SourceCardIDs:   sourceCards[variant.ID],
			})
		}
	}
	return basic
}

func (c *Controller) apply3DRoleToCostumeBasic(source DataSource, basic *drawing.CostumeBasic, character3DID int) {
	if basic == nil {
		return
	}
	characterID, ok := characterIDFor3DRole(character3DID)
	if !ok {
		return
	}
	character, _ := source.GetCharacterByID(characterID)
	basic.CharacterID = characterID
	basic.CharacterName = characterName(character, characterID)
	basic.CharacterGender = characterGender(character)
}

func (c *Controller) sourceCardsForCostumes(source DataSource, costumes []*masterdata.Costume3d) (map[int][]int, error) {
	ids := make([]int, 0, len(costumes))
	seen := make(map[int]struct{}, len(costumes))
	for _, costumeInfo := range costumes {
		if costumeInfo == nil || costumeInfo.ID <= 0 {
			continue
		}
		if _, ok := seen[costumeInfo.ID]; ok {
			continue
		}
		seen[costumeInfo.ID] = struct{}{}
		ids = append(ids, costumeInfo.ID)
	}
	if len(ids) == 0 {
		return map[int][]int{}, nil
	}
	return source.GetCostumeSourceCardIDs(ids)
}

func (c *Controller) buildThumbnailPath(region renderregion.Value, costumeInfo *masterdata.Costume3d) string {
	assetBundleName := buildCostumeAssetBundleName(costumeInfo)
	if assetBundleName == "" {
		return ""
	}
	return assets.ResolveRegionAssetPath(c.assets, region.String(), filepath.Join("thumbnail", "costume", assetBundleName+".png"))
}

func (c *Controller) buildCharacterIconPath(characterID int, unit string) string {
	switch characterID {
	case 27:
		return assets.ResolveAssetPath(c.assets, assets.StaticImagesDir, filepath.Join("chara_icon", "miku_light_sound.png"))
	case 28:
		return assets.ResolveAssetPath(c.assets, assets.StaticImagesDir, filepath.Join("chara_icon", "miku_idol.png"))
	case 29:
		return assets.ResolveAssetPath(c.assets, assets.StaticImagesDir, filepath.Join("chara_icon", "miku_street.png"))
	case 30:
		return assets.ResolveAssetPath(c.assets, assets.StaticImagesDir, filepath.Join("chara_icon", "miku_theme_park.png"))
	case 31:
		return assets.ResolveAssetPath(c.assets, assets.StaticImagesDir, filepath.Join("chara_icon", "miku_school_refusal.png"))
	}
	if nickname, ok := assets.CharacterIDToNickname[characterID]; ok {
		return assets.ResolveAssetPath(c.assets, assets.StaticImagesDir, filepath.Join("chara_icon", nickname+".png"))
	}
	return assets.ResolveAssetPath(c.assets, assets.StaticImagesDir, filepath.Join("chara_icon", fmt.Sprintf("chr_icon_%d.png", characterID)))
}

func (c *Controller) buildUnitLogoPath(unit string) string {
	if strings.TrimSpace(unit) == "" {
		return ""
	}
	return assets.ResolveAssetPath(c.assets, assets.StaticImagesDir, fmt.Sprintf("logo_%s.png", unit))
}

func sortCostumesForDisplay(items []*masterdata.Costume3d) {
	sort.Slice(items, func(i, j int) bool {
		left := costumeSortTime(items[i])
		right := costumeSortTime(items[j])
		if left == right {
			if items[i].Seq == items[j].Seq {
				return items[i].ID > items[j].ID
			}
			return items[i].Seq > items[j].Seq
		}
		return left > right
	})
}

func costumeSortTime(costumeInfo *masterdata.Costume3d) int64 {
	if costumeInfo == nil {
		return 0
	}
	if costumeInfo.PublishedAt > 0 {
		return costumeInfo.PublishedAt
	}
	return costumeInfo.ArchivePublishedAt
}

func buildCostumeAssetBundleName(costumeInfo *masterdata.Costume3d) string {
	if costumeInfo == nil {
		return ""
	}
	override := strings.TrimSpace(costumeInfo.AssetBundleName)
	if strings.Contains(override, "_") {
		return override
	}
	partType := strings.TrimSpace(costumeInfo.PartType)
	if partType == "" {
		return override
	}
	baseName := override
	if baseName == "" {
		baseName = fmt.Sprintf("%04d", costumeInfo.ID/1000)
	}
	var sb strings.Builder
	sb.WriteString("cos")
	sb.WriteString(baseName)
	sb.WriteString("_")
	sb.WriteString(partType)
	if costumeInfo.ColorID >= 2 {
		fmt.Fprintf(&sb, "_%02d", costumeInfo.ColorID-1)
	}
	return sb.String()
}

func costumeDisplayName(costumeInfo *masterdata.Costume3d) string {
	if costumeInfo == nil {
		return ""
	}
	name := strings.TrimSpace(costumeInfo.Name)
	if name == "" {
		name = strings.TrimSpace(costumeInfo.Description)
	}
	if name == "" {
		name = strings.TrimSpace(costumeInfo.AssetBundleName)
	}
	return name
}

// partTypeLabel is the catalog name of a part type for error replies.
func partTypeLabel(partType string) i18n.Message {
	switch strings.TrimSpace(partType) {
	case "head":
		return i18n.M("costume.part.accessory")
	case "hair":
		return i18n.M("costume.part.hair")
	default:
		return i18n.M("costume.part.outfit")
	}
}

func characterIDRangeError() error {
	return usererror.OutOfRange(i18n.M("costume.param_name.character_id"), 1, 31)
}

// partTypeName is the display name of a costume part type (body, head,
// hair); an unknown type is shown as is.
func partTypeName(partType string) string {
	switch strings.TrimSpace(partType) {
	case "body":
		return i18n.T("costume.part.outfit")
	case "head":
		return i18n.T("costume.part.accessory")
	case "hair":
		return i18n.T("costume.part.hair")
	default:
		return partType
	}
}

// characterName is the character's name from game data, or "角色 <ID>" when
// the character is unknown.
func characterName(character *masterdata.Character, fallbackID int) string {
	if character == nil {
		return i18n.T("common.fallback.character", i18n.Data{"ID": fallbackID})
	}
	name := strings.TrimSpace(strings.TrimSpace(character.FirstName) + strings.TrimSpace(character.GivenName))
	if name == "" {
		name = strings.TrimSpace(character.GivenName)
	}
	if name == "" {
		return i18n.T("common.fallback.character", i18n.Data{"ID": fallbackID})
	}
	return name
}

func characterUnit(character *masterdata.Character) string {
	if character == nil {
		return ""
	}
	return strings.TrimSpace(character.Unit)
}

func characterGender(character *masterdata.Character) string {
	if character == nil {
		return ""
	}
	return strings.TrimSpace(character.Gender)
}

func compactQuery(parts ...string) string {
	clean := make([]string, 0, len(parts))
	for _, part := range parts {
		if strings.TrimSpace(part) != "" {
			clean = append(clean, strings.TrimSpace(part))
		}
	}
	return strings.Join(clean, " ")
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func uniqueCostumeSourceCardIDs(variants []*masterdata.Costume3d, sourceCards map[int][]int) []int {
	seen := make(map[int]struct{})
	for _, variant := range variants {
		if variant == nil {
			continue
		}
		for _, cardID := range sourceCards[variant.ID] {
			seen[cardID] = struct{}{}
		}
	}
	result := make([]int, 0, len(seen))
	for cardID := range seen {
		result = append(result, cardID)
	}
	sort.Ints(result)
	return result
}

func joinCostumeIDs(ids []int) string {
	labels := make([]string, 0, len(ids))
	for _, id := range ids {
		labels = append(labels, strconv.Itoa(id))
	}
	return strings.Join(labels, "、")
}

func buildListTitle(query ListQuery) *string {
	label := buildFilterLabel(query)
	if label == "" {
		label = i18n.T("costume.image.filter_all")
	}
	title := i18n.T("costume.image.list_title", i18n.Data{"Filter": label})
	return &title
}

func buildFilterLabel(query ListQuery) string {
	parts := make([]string, 0, 4)
	if query.PartType != "" {
		parts = append(parts, partTypeName(query.PartType))
	}
	if query.Gender != "" {
		switch query.Gender {
		case "male":
			parts = append(parts, i18n.T("costume.image.gender_male"))
		case "female":
			parts = append(parts, i18n.T("costume.image.gender_female"))
		case "secret":
			parts = append(parts, i18n.T("costume.image.gender_other"))
		}
	}
	if query.Character != "" {
		parts = append(parts, query.Character)
	}
	if query.Character3DID > 0 {
		parts = append(parts, i18n.T("common.fallback.character", i18n.Data{"ID": query.Character3DID}))
	}
	if len(query.AccessoryIDs) > 0 {
		parts = append(parts, i18n.T("costume.image.filter_ids", i18n.Data{"IDs": joinCostumeIDs(query.AccessoryIDs)}))
	}
	if query.Keyword != "" {
		parts = append(parts, query.Keyword)
	}
	return strings.Join(parts, " / ")
}
