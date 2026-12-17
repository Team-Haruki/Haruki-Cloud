package costume

import (
	"context"
	"fmt"
	"slices"
	"sort"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/masterdata"
	"haruki-cloud/utils/usererror"
)

func (c *Controller) BuildCostumeDetailRequest(query Query) (*drawing.CostumeDetailRequest, error) {
	region, source, err := c.resolveSource(query.Region)
	if err != nil {
		return nil, err
	}
	costumeInfo, err := c.resolveCostumeInfo(region, source, query)
	if err != nil {
		return nil, err
	}
	return c.buildResolvedCostumeDetailRequest(region, source, costumeInfo, query)
}

func (c *Controller) buildResolvedCostumeDetailRequest(region renderregion.Value, source DataSource, costumeInfo *masterdata.Costume3d, query Query) (*drawing.CostumeDetailRequest, error) {
	if expectedPart, ok := normalizePartType(query.ExpectedPartType); ok && costumeInfo.PartType != expectedPart {
		return nil, fmt.Errorf("costume %d is %s, not %s", costumeInfo.ID, costumeInfo.PartType, expectedPart)
	}
	variants, err := source.GetCostumeVariants(costumeInfo.GroupID, costumeInfo.PartType, costumeInfo.CharacterID)
	if err != nil || len(variants) == 0 {
		variants = []*masterdata.Costume3d{costumeInfo}
	}
	sort.Slice(variants, func(i, j int) bool {
		if variants[i].ColorID == variants[j].ColorID {
			return variants[i].ID < variants[j].ID
		}
		return variants[i].ColorID < variants[j].ColorID
	})
	sourceCards, err := c.sourceCardsForCostumes(source, variants)
	if err != nil {
		return nil, err
	}
	costumeBasic := c.buildCostumeBasic(region, source, costumeInfo, variants, sourceCards)
	displayCharacterID, err := c.applyCostumeDetailRole(region, source, costumeInfo, query, &costumeBasic)
	if err != nil {
		return nil, err
	}
	character, _ := source.GetCharacterByID(displayCharacterID)
	return &drawing.CostumeDetailRequest{
		Region:            region.String(),
		Costume:           costumeBasic,
		CharacterIconPath: c.buildCharacterIconPath(displayCharacterID, characterUnit(character)),
		UnitLogoPath:      c.buildUnitLogoPath(characterUnit(character)),
	}, nil
}

func (c *Controller) applyCostumeDetailRole(region renderregion.Value, source DataSource, costumeInfo *masterdata.Costume3d, query Query, basic *drawing.CostumeBasic) (int, error) {
	if query.Character3DID <= 0 {
		return costumeInfo.CharacterID, nil
	}
	basic.Character3DID = query.Character3DID
	basic.Character3DIDs = []int{query.Character3DID}
	c.apply3DRoleToCostumeBasic(source, basic, query.Character3DID)
	err := c.applyCostumeDetailPartRole(region, costumeInfo, query, basic)
	return basic.CharacterID, err
}

func (c *Controller) applyCostumeDetailPartRole(region renderregion.Value, costumeInfo *masterdata.Costume3d, query Query, basic *drawing.CostumeBasic) error {
	switch costumeInfo.PartType {
	case "body":
		return c.applyCostumeDetailBodyRole(region, costumeInfo, query, basic)
	case "head":
		return c.applyCostumeDetailAccessoryRole(region, costumeInfo, query, basic)
	case "hair":
		return c.applyCostumeDetailHairRole(region, costumeInfo, query, basic)
	default:
		return nil
	}
}

func (c *Controller) applyCostumeDetailBodyRole(region renderregion.Value, costumeInfo *masterdata.Costume3d, query Query, basic *drawing.CostumeBasic) error {
	if c.preview3D == nil {
		return nil
	}
	outfitIDs, err := c.preview3D.OutfitIDsForRole(c.contextOrBackground(), region.String(), query.Character3DID)
	if err != nil {
		return err
	}
	outfitID := outfitIDs[costumeInfo.ID]
	if outfitID <= 0 {
		return usererror.Invalid(i18n.M("costume.not_for_character", i18n.Data{"Part": i18n.M("costume.part.outfit"), "UserID": i18n.UserNumber(costumeInfo.ID), "UserCharacter": i18n.UserNumber(query.Character3DID)}))
	}
	if query.OutfitID > 0 && query.OutfitID != outfitID {
		return usererror.Invalid(i18n.M("costume.not_for_character", i18n.Data{"Part": i18n.M("costume.part.outfit"), "UserID": i18n.UserNumber(query.OutfitID), "UserCharacter": i18n.UserNumber(query.Character3DID)}))
	}
	basic.OutfitID = outfitID
	return nil
}

func (c *Controller) applyCostumeDetailAccessoryRole(region renderregion.Value, costumeInfo *masterdata.Costume3d, query Query, basic *drawing.CostumeBasic) error {
	if c.preview3D == nil {
		return errPreview3DDisabled
	}
	accessoryIDs, err := c.preview3D.AccessoryIDsForRole(c.contextOrBackground(), region.String(), query.Character3DID)
	if err != nil {
		return err
	}
	resolvedIDs := accessoryIDs[costumeInfo.ID]
	if len(resolvedIDs) == 0 {
		return usererror.Invalid(i18n.M("costume.not_for_character", i18n.Data{"Part": i18n.M("costume.part.accessory"), "UserID": i18n.UserNumber(costumeInfo.ID), "UserCharacter": i18n.UserNumber(query.Character3DID)}))
	}
	return selectCostumeDetailAccessory(resolvedIDs, costumeInfo.ID, query, basic)
}

func selectCostumeDetailAccessory(resolvedIDs []int, costumeID int, query Query, basic *drawing.CostumeBasic) error {
	if query.AccessoryID > 0 {
		if !slices.Contains(resolvedIDs, query.AccessoryID) {
			return usererror.Invalid(i18n.M("costume.not_for_character", i18n.Data{"Part": i18n.M("costume.part.accessory"), "UserID": i18n.UserNumber(query.AccessoryID), "UserCharacter": i18n.UserNumber(query.Character3DID)}))
		}
		basic.AccessoryID = query.AccessoryID
		return nil
	}
	if len(resolvedIDs) > 1 {
		return usererror.New(usererror.CodeAmbiguous, i18n.M("costume.accessory_raw_ambiguous", i18n.Data{"UserRawID": i18n.UserNumber(costumeID), "UserCharacter": i18n.UserNumber(query.Character3DID), "IDs": joinCostumeIDs(resolvedIDs)}))
	}
	basic.AccessoryID = resolvedIDs[0]
	return nil
}

func (c *Controller) applyCostumeDetailHairRole(region renderregion.Value, costumeInfo *masterdata.Costume3d, query Query, basic *drawing.CostumeBasic) error {
	if c.preview3D == nil {
		return errPreview3DDisabled
	}
	hairIDs, err := c.preview3D.HairIDsForRole(c.contextOrBackground(), region.String(), query.Character3DID)
	if err != nil {
		return err
	}
	basic.HairID = hairIDs[costumeInfo.ID]
	if basic.HairID <= 0 {
		return usererror.Invalid(i18n.M("costume.not_for_character", i18n.Data{"Part": i18n.M("costume.part.hair"), "UserID": i18n.UserNumber(costumeInfo.ID), "UserCharacter": i18n.UserNumber(query.Character3DID)}))
	}
	return nil
}

func (c *Controller) resolve3DPreviewPath(ctx context.Context, region renderregion.Value, costumeInfo *masterdata.Costume3d, query Query) (string, error) {
	if c == nil || c.preview3D == nil || costumeInfo == nil {
		return "", nil
	}
	if ctx == nil {
		ctx = c.contextOrBackground()
	}
	return c.preview3D.ResolveQueryPreviewPath(ctx, region.String(), costumeInfo.ID, query)
}

func (c *Controller) ensure3DPreviewCapture(ctx context.Context, region renderregion.Value, costumeInfo *masterdata.Costume3d, query Query) error {
	if c == nil || c.preview3D == nil || costumeInfo == nil {
		return nil
	}
	if ctx == nil {
		ctx = c.contextOrBackground()
	}
	return c.preview3D.EnsureQueryPreviewCapture(ctx, region.String(), costumeInfo.ID, query)
}

func (c *Controller) RenderCostumeDetailImage(query Query) (drawing.ImageResult, error) {
	if c == nil || c.drawing == nil {
		return drawing.ImageResult{}, drawing.ErrNotConfigured
	}
	finishBuild := commandtrace.MeasureOperation(c.contextOrBackground(), payloadBuildStage)
	region, source, err := c.resolveSource(query.Region)
	if err != nil {
		finishBuild()
		return drawing.ImageResult{}, err
	}
	costumeInfo, err := c.resolveCostumeInfo(region, source, query)
	if err != nil {
		finishBuild()
		return drawing.ImageResult{}, err
	}
	if expectedPart, ok := normalizePartType(query.ExpectedPartType); ok && costumeInfo.PartType != expectedPart {
		finishBuild()
		return drawing.ImageResult{}, fmt.Errorf("costume %d is %s, not %s", costumeInfo.ID, costumeInfo.PartType, expectedPart)
	}
	payload, err := c.buildResolvedCostumeDetailRequest(region, source, costumeInfo, query)
	if err != nil {
		finishBuild()
		return drawing.ImageResult{}, err
	}
	cachePayload := c.costumeDetailCacheRequest(payload)
	finishBuild()
	return c.drawing.GenerateCostumeDetailWithContextPrepareImage(cachePayload, payload, func(renderCtx context.Context, prepared any) error {
		previewPath, err := c.resolve3DPreviewPath(renderCtx, region, costumeInfo, query)
		if err != nil {
			costumePreview3DLogger.WarnContext(renderCtx, "3d preview skipped",
				"region", region.String(),
				"costume_id", costumeInfo.ID,
				"error_type", fmt.Sprintf("%T", err),
			)
			return nil
		}
		if previewPath == "" {
			return nil
		}
		setCostumeDetailPreviewPath(prepared, previewPath)
		return c.ensure3DPreviewCapture(renderCtx, region, costumeInfo, query)
	})
}

func (c *Controller) resolveCostumeInfo(region renderregion.Value, source DataSource, query Query) (*masterdata.Costume3d, error) {
	if query.CardID > 0 {
		return resolveCardCostume(source, query)
	}
	if query.OutfitID > 0 || query.AccessoryID > 0 || query.HairID > 0 {
		return c.resolveNormalizedCostume(region, source, query)
	}
	costumeID := query.ID
	if costumeID <= 0 {
		costumeID, _ = ParseExplicitCostumeID(query.Query)
	}
	if costumeID > 0 {
		return source.GetCostumeByID(costumeID)
	}
	return c.resolveSingleCostumeByQuery(region, source, query)
}

func resolveCardCostume(source DataSource, query Query) (*masterdata.Costume3d, error) {
	if query.ColorPosition < 0 {
		return nil, usererror.Invalid(i18n.M("costume.color_index_min"))
	}
	items, err := source.FilterCostumes(Filter{CardID: query.CardID, PartType: "body"})
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, usererror.New(usererror.CodeNotFound, i18n.M("costume.card_has_no_costume"))
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].ColorID == items[j].ColorID {
			return items[i].ID < items[j].ID
		}
		return items[i].ColorID < items[j].ColorID
	})
	base := items[0]
	if query.ColorPosition == 0 {
		return base, nil
	}
	variants, err := source.GetCostumeVariants(base.GroupID, base.PartType, base.CharacterID)
	if err != nil {
		return nil, err
	}
	if len(variants) == 0 {
		variants = []*masterdata.Costume3d{base}
	}
	sort.Slice(variants, func(i, j int) bool {
		if variants[i].ColorID == variants[j].ColorID {
			return variants[i].ID < variants[j].ID
		}
		return variants[i].ColorID < variants[j].ColorID
	})
	if query.ColorPosition > len(variants) {
		return nil, usererror.OutOfRange(i18n.M("costume.param_name.color_index"), 1, len(variants))
	}
	return variants[query.ColorPosition-1], nil
}

func (c *Controller) resolveNormalizedCostume(region renderregion.Value, source DataSource, query Query) (*masterdata.Costume3d, error) {
	characterID, ok := characterIDFor3DRole(query.Character3DID)
	if !ok {
		return nil, characterIDRangeError()
	}
	colorID := normalizedCostumeColorID(query.ColorID)
	switch {
	case query.HairID > 0:
		return c.resolveNormalizedHair(region, source, query)
	case query.AccessoryID > 0:
		return c.resolveNormalizedAccessory(region, source, query, colorID)
	default:
		return c.resolveNormalizedOutfit(region, source, query, characterID, colorID)
	}
}

func normalizedCostumeColorID(colorID int) int {
	if colorID <= 0 {
		return 1
	}
	return colorID
}

func (c *Controller) resolveNormalizedHair(region renderregion.Value, source DataSource, query Query) (*masterdata.Costume3d, error) {
	if c.preview3D == nil {
		return nil, errPreview3DDisabled
	}
	rawID, err := c.preview3D.HairCostume3DIDForRole(c.contextOrBackground(), region.String(), query.HairID, query.Character3DID)
	if err != nil {
		return nil, err
	}
	return source.GetCostumeByID(rawID)
}

func (c *Controller) resolveNormalizedAccessory(region renderregion.Value, source DataSource, query Query, colorID int) (*masterdata.Costume3d, error) {
	if c.preview3D == nil {
		return nil, errPreview3DDisabled
	}
	rawID, err := c.preview3D.AccessoryCostume3DIDForRole(c.contextOrBackground(), region.String(), query.AccessoryID, colorID, query.Character3DID)
	if err != nil {
		return nil, err
	}
	return source.GetCostumeByID(rawID)
}

func (c *Controller) resolveNormalizedOutfit(region renderregion.Value, source DataSource, query Query, characterID int, colorID int) (*masterdata.Costume3d, error) {
	if c.preview3D != nil {
		rawID, err := c.preview3D.OutfitCostume3DIDForRole(c.contextOrBackground(), region.String(), query.OutfitID, colorID, query.Character3DID)
		if err != nil {
			return nil, err
		}
		return source.GetCostumeByID(rawID)
	}
	items, err := source.FilterCostumes(Filter{
		PartType:    "body",
		CharacterID: characterID,
		ColorID:     colorID,
	})
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		if normalizedOutfitID(item) == query.OutfitID {
			return item, nil
		}
	}
	return nil, usererror.New(usererror.CodeNotFound, i18n.M("costume.combo_not_found", i18n.Data{"UserOutfit": i18n.UserNumber(query.OutfitID), "UserCharacter": i18n.UserNumber(query.Character3DID), "UserColor": i18n.UserNumber(colorID)}))
}

func setCostumeDetailPreviewPath(prepared any, previewPath string) {
	root, ok := prepared.(map[string]any)
	if !ok {
		return
	}
	costume, ok := root["costume"].(map[string]any)
	if !ok {
		return
	}
	costume["preview_image_path"] = previewPath
}

type costumeDetailCacheRequest struct {
	Region                  string               `json:"region"`
	Costume                 drawing.CostumeBasic `json:"costume"`
	CharacterIconPath       string               `json:"character_icon_path,omitempty"`
	UnitLogoPath            string               `json:"unit_logo_path,omitempty"`
	Preview3DCacheSignature string               `json:"preview_3d_cache_signature,omitempty"`
}

func (c *Controller) costumeDetailCacheRequest(req *drawing.CostumeDetailRequest) any {
	if req == nil {
		return req
	}
	return costumeDetailCacheRequest{
		Region:                  req.Region,
		Costume:                 req.Costume,
		CharacterIconPath:       req.CharacterIconPath,
		UnitLogoPath:            req.UnitLogoPath,
		Preview3DCacheSignature: c.preview3D.CacheSignature(),
	}
}

func normalizedOutfitID(costumeInfo *masterdata.Costume3d) int {
	if costumeInfo == nil || costumeInfo.PartType != "body" || costumeInfo.GroupID < 1000 {
		return 0
	}
	return costumeInfo.GroupID / 1000
}
