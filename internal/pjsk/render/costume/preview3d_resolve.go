package costume

import (
	"fmt"
	"strings"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/utils/usererror"
)

func (r *preview3DRegistry) resolve(region string, costume3DID int) (preview3DSelection, error) {
	return r.resolveWithCacheSignature(region, costume3DID, "")
}

func (r *preview3DRegistry) resolveWithCacheSignature(region string, costume3DID int, cacheSignature string) (preview3DSelection, error) {
	state := preview3DResolveState{registry: r, region: region, costume3DID: costume3DID, cacheSignature: cacheSignature}
	if err := state.selectPart(); err != nil {
		return preview3DSelection{}, err
	}
	if err := state.initializeTuple(); err != nil {
		return preview3DSelection{}, err
	}
	if err := state.applySelection(); err != nil {
		return preview3DSelection{}, err
	}
	return state.selection(), nil
}

type preview3DResolveState struct {
	registry        *preview3DRegistry
	region          string
	costume3DID     int
	cacheSignature  string
	accessoryID     int
	selected        preview3DPartEntry
	role            preview3DCharacterEntry
	bodyID          int
	headID          int
	hairID          int
	headPackagePath string
	headOptionalID  *int
}

func (s *preview3DResolveState) selectPart() error {
	r := s.registry
	costume3DID := s.costume3DID
	accessoryIDs := r.accessoryIDsForRaw(costume3DID)
	if len(accessoryIDs) > 1 {
		return usererror.Wrap(usererror.CodeAmbiguous, i18n.M("costume.preview3d.accessory_raw_ambiguous"), fmt.Errorf("3d preview accessory raw id is ambiguous: raw=%d ids=%v", costume3DID, accessoryIDs))
	}
	if len(accessoryIDs) == 1 {
		s.accessoryID = accessoryIDs[0]
	}
	var ok bool
	if s.accessoryID > 0 {
		s.selected, ok = r.accessoryPartByRawID(costume3DID, s.accessoryID)
	} else {
		s.selected, ok = r.partByID(costume3DID)
	}
	if ok {
		return nil
	}
	if missing, found := r.anyPartByID(costume3DID); found {
		return usererror.Wrap(usererror.CodeUnavailable, i18n.M("costume.preview3d.part_not_exported"), fmt.Errorf("3d preview part is missing runtime package: %s", preview3DPartDiagnostic(missing)))
	}
	return usererror.Wrap(usererror.CodeNotFound, i18n.M("costume.preview3d.part_not_found"), fmt.Errorf("3d preview part not found: %d", costume3DID))
}

func (s *preview3DResolveState) initializeTuple() error {
	s.role = s.registry.defaultRoleForPart(s.selected)
	if s.role.CharacterID == 0 {
		return usererror.Wrap(usererror.CodeNotFound, i18n.M("costume.preview3d.default_role_missing"), fmt.Errorf("3d preview default role not found for character %d", s.selected.CharacterID))
	}
	s.bodyID = s.role.BodyCostume3DID
	s.headID = s.role.HeadCostume3DID
	s.hairID = s.role.HairCostume3DID
	candidate, ok, err := s.registry.strictHeadPartForRole(s.headID, s.role)
	if err != nil {
		return err
	} else if ok {
		s.headPackagePath = candidate.PackagePath
	}
	return nil
}

func (s *preview3DResolveState) applySelection() error {
	s.applyGroupParts()
	if err := s.applyGroupHead(); err != nil {
		return err
	}
	s.applySelectedPart()
	if s.bodyID <= 0 || s.headID <= 0 || s.hairID <= 0 {
		return usererror.Wrap(usererror.CodeUnavailable, i18n.M("costume.preview3d.tuple_incomplete"), fmt.Errorf("3d preview tuple incomplete for costume %d", s.costume3DID))
	}
	if err := s.applyFallback(); err != nil {
		return err
	}
	if s.accessoryID > 0 && strings.TrimSpace(s.headPackagePath) == "" {
		return fmt.Errorf("3d preview accessory source has no packagePath: accessory=%d raw=%d", s.accessoryID, s.headID)
	}
	return nil
}

func (s *preview3DResolveState) applyGroupParts() {
	if candidate, ok := s.registry.groupPart(s.selected, s.role.Unit, "body"); ok {
		s.bodyID = candidate.Costume3DID
	}
	if candidate, ok := s.registry.groupPart(s.selected, s.role.Unit, "hair"); ok {
		s.hairID = candidate.Costume3DID
	}
}

func (s *preview3DResolveState) applyGroupHead() error {
	selectedSlot := preview3DPartSlot(s.selected)
	if accessorySlot(selectedSlot) {
		return nil
	}
	candidate, ok, err := s.registry.strictGroupHeadPart(s.selected, s.role)
	if err != nil {
		return err
	}
	if ok {
		s.headID = candidate.Costume3DID
		s.headPackagePath = candidate.PackagePath
		s.headOptionalID = nil
	}
	return nil
}

func (s *preview3DResolveState) applySelectedPart() {
	switch preview3DPartSlot(s.selected) {
	case "body":
		s.bodyID = s.selected.Costume3DID
	case "head":
		s.headID = s.selected.Costume3DID
		s.headPackagePath = s.selected.PackagePath
	case "hair":
		s.hairID = s.selected.Costume3DID
	case "head_optional":
		s.headID = s.selected.Costume3DID
		s.headPackagePath = s.selected.PackagePath
		s.headOptionalID = nil
	}
}

func (s *preview3DResolveState) applyFallback() error {
	previousHeadID := s.headID
	var err error
	s.headID, s.hairID, err = s.registry.applyHeadHairFallback(s.role, preview3DPartSlot(s.selected), s.headID, s.hairID, "3d preview")
	if err != nil {
		return err
	}
	if s.headID != previousHeadID {
		s.headPackagePath = ""
		if candidate, found := s.registry.defaultHeadOptionalPartForRole(s.role); found && candidate.Costume3DID == s.headID {
			s.headPackagePath = candidate.PackagePath
		}
	}
	return nil
}

func (s *preview3DResolveState) selection() preview3DSelection {
	optionalID := 0
	if s.headOptionalID != nil {
		optionalID = *s.headOptionalID
	}
	imageID := s.imageID(optionalID)
	return preview3DSelection{
		ImageID:                 imageID,
		RoleID:                  fmt.Sprintf("%d:%s", s.role.CharacterID, s.role.Unit),
		BodyCostume3DID:         s.bodyID,
		HeadCostume3DID:         s.headID,
		HeadPackagePath:         s.headPackagePath,
		HairCostume3DID:         s.hairID,
		HeadOptionalCostume3DID: s.headOptionalID,
		AccessoryID:             s.accessoryID,
		CharacterID:             s.role.CharacterID,
		Unit:                    s.role.Unit,
		Costume3DGroupID:        s.selected.Costume3DGroupID,
		ColorID:                 s.selected.ColorID,
	}
}

func (s *preview3DResolveState) imageID(optionalID int) string {
	region := normalizePreview3DRegion(s.region)
	unit := sanitizePreview3DImagePart(s.role.Unit)
	imageID := fmt.Sprintf("pjsk3d_%s_c%d_%s_i%d_b%d_h%d_r%d_o%d",
		region, s.role.CharacterID, unit, s.costume3DID, s.bodyID, s.headID, s.hairID, optionalID)
	if s.cacheSignature != "" {
		imageID = fmt.Sprintf("pjsk3d_%s_%s_c%d_%s_i%d_b%d_h%d_r%d_o%d",
			region, sanitizePreview3DImagePart(s.cacheSignature), s.role.CharacterID, unit, s.costume3DID, s.bodyID, s.headID, s.hairID, optionalID)
	}
	return appendPreview3DHeadIdentity(imageID, s.accessoryID, s.headPackagePath)
}

func (r *preview3DRegistry) resolveQuery(region string, costume3DID int, query Query, cacheSignature string) (preview3DSelection, error) {
	if query.Character3DID > 0 && (query.OutfitID > 0 || query.AccessoryID > 0 || query.HairID > 0) {
		return r.resolveCombo(region, ComboQuery{
			Region:           region,
			OutfitID:         query.OutfitID,
			OutfitColorID:    query.ColorID,
			AccessoryID:      query.AccessoryID,
			AccessoryColorID: query.ColorID,
			HairID:           query.HairID,
			Character3DID:    query.Character3DID,
		}, cacheSignature)
	}
	if query.Character3DID > 0 {
		combo := ComboQuery{Region: region, Character3DID: query.Character3DID}
		switch partType, _ := normalizePartType(query.ExpectedPartType); partType {
		case "body":
			combo.BodyCostume3DID = costume3DID
		case "head":
			combo.AccessoryCostume3DID = costume3DID
		case "hair":
			combo.HairCostume3DID = costume3DID
		}
		if combo.BodyCostume3DID > 0 || combo.AccessoryCostume3DID > 0 || combo.HairCostume3DID > 0 {
			return r.resolveCombo(region, combo, cacheSignature)
		}
	}
	return r.resolveWithCacheSignature(region, costume3DID, cacheSignature)
}

func (r *preview3DRegistry) resolveCombo(region string, query ComboQuery, cacheSignature string) (preview3DSelection, error) {
	state, err := r.newComboState(query)
	if err != nil {
		return preview3DSelection{}, err
	}
	if err := state.applyBody(); err != nil {
		return preview3DSelection{}, err
	}
	if err := state.applyHair(); err != nil {
		return preview3DSelection{}, err
	}
	if err := state.applyExplicitHead(); err != nil {
		return preview3DSelection{}, err
	}
	if err := state.applyImplicitHead(); err != nil {
		return preview3DSelection{}, err
	}
	if err := state.applyFallback(); err != nil {
		return preview3DSelection{}, err
	}
	return state.selection(region, cacheSignature), nil
}

type preview3DComboState struct {
	registry            *preview3DRegistry
	query               ComboQuery
	role                preview3DCharacterEntry
	anchor              preview3DPartEntry
	resolvedAccessoryID int
	explicitBody        bool
	explicitHair        bool
	explicitHead        bool
	useAnchorGroup      bool
	bodyID              int
	headID              int
	headPackagePath     string
	hairID              int
	headOptionalID      *int
}

func (r *preview3DRegistry) newComboState(query ComboQuery) (*preview3DComboState, error) {
	if query.AccessoryID > 0 && query.AccessoryCostume3DID > 0 {
		return nil, fmt.Errorf("3d combo accessory id and raw id cannot be used together")
	}
	role, err := r.comboRole(query)
	if err != nil {
		return nil, err
	}
	resolvedAccessoryID, err := r.comboAccessoryID(query, role)
	if err != nil {
		return nil, err
	}
	anchor, err := r.comboAnchor(query, role)
	if err != nil {
		return nil, err
	}
	headPackagePath, err := r.comboDefaultHeadPackagePath(role)
	if err != nil {
		return nil, err
	}
	explicitBody := query.OutfitID > 0 || query.BodyCostume3DID > 0
	explicitHair := query.HairID > 0 || query.HairCostume3DID > 0
	explicitHead := query.AccessoryID > 0 || query.AccessoryCostume3DID > 0
	return &preview3DComboState{
		registry:            r,
		query:               query,
		role:                role,
		anchor:              anchor,
		resolvedAccessoryID: resolvedAccessoryID,
		explicitBody:        explicitBody,
		explicitHair:        explicitHair,
		explicitHead:        explicitHead,
		useAnchorGroup:      (explicitBody || explicitHair || explicitHead) && anchor.Costume3DGroupID > 0,
		bodyID:              role.BodyCostume3DID,
		headID:              role.HeadCostume3DID,
		headPackagePath:     headPackagePath,
		hairID:              role.HairCostume3DID,
	}, nil
}

func (r *preview3DRegistry) comboRole(query ComboQuery) (preview3DCharacterEntry, error) {
	roles := r.comboRoleCandidates(query)
	if len(roles) == 0 {
		return preview3DCharacterEntry{}, usererror.Wrap(usererror.CodeInput, i18n.M("costume.preview3d.role_mismatch"), fmt.Errorf("3d combo role not found: character3d=%d", query.Character3DID))
	}
	if len(roles) > 1 {
		return preview3DCharacterEntry{}, usererror.Wrap(usererror.CodeUnavailable, i18n.M("costume.preview3d.duplicate_role"), fmt.Errorf("3d combo character3d id is duplicated: %d", query.Character3DID))
	}
	return roles[0], nil
}

func (r *preview3DRegistry) comboAccessoryID(query ComboQuery, role preview3DCharacterEntry) (int, error) {
	if query.AccessoryCostume3DID <= 0 {
		return query.AccessoryID, nil
	}
	accessoryIDs := r.accessoryIDsForRole(role)[query.AccessoryCostume3DID]
	if len(accessoryIDs) > 1 {
		return 0, usererror.Wrap(usererror.CodeAmbiguous, i18n.M("costume.preview3d.accessory_raw_ambiguous"), fmt.Errorf("3d combo accessory raw id is ambiguous: raw=%d ids=%v", query.AccessoryCostume3DID, accessoryIDs))
	}
	if len(accessoryIDs) == 1 {
		return accessoryIDs[0], nil
	}
	return query.AccessoryID, nil
}

func (r *preview3DRegistry) comboAnchor(query ComboQuery, role preview3DCharacterEntry) (preview3DPartEntry, error) {
	anchor, ok, err := r.comboAnchorPart(query, role)
	if err != nil {
		return preview3DPartEntry{}, err
	}
	if ok {
		return anchor, nil
	}
	if query.OutfitID > 0 {
		return preview3DPartEntry{}, usererror.Wrap(usererror.CodeInput, i18n.M("costume.preview3d.outfit_unusable"), fmt.Errorf("3d combo outfit not usable: outfit=%d character3d=%d color=%d", query.OutfitID, query.Character3DID, query.OutfitColorID))
	}
	if query.AccessoryID > 0 {
		return preview3DPartEntry{}, r.accessoryNotUsableError(query.AccessoryID, query.AccessoryColorID, query.Character3DID, role)
	}
	return preview3DPartEntry{}, usererror.Wrap(usererror.CodeInput, i18n.M("costume.preview3d.anchor_missing"), fmt.Errorf("3d combo anchor part not found"))
}

func (r *preview3DRegistry) comboDefaultHeadPackagePath(role preview3DCharacterEntry) (string, error) {
	candidate, ok, err := r.strictHeadPartForRole(role.HeadCostume3DID, role)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", nil
	}
	return candidate.PackagePath, nil
}

func (s *preview3DComboState) applyBody() error {
	if s.query.OutfitID > 0 {
		part, ok := s.registry.outfitPartForRole(s.query.OutfitID, s.query.OutfitColorID, s.role)
		if !ok {
			return usererror.Wrap(usererror.CodeInput, i18n.M("costume.preview3d.outfit_unusable"), fmt.Errorf("3d combo outfit not usable: outfit=%d character3d=%d color=%d", s.query.OutfitID, s.query.Character3DID, s.query.OutfitColorID))
		}
		s.bodyID = part.Costume3DID
	}
	if s.query.BodyCostume3DID > 0 {
		part, ok := s.registry.partForRole(s.query.BodyCostume3DID, s.role, "body")
		if !ok {
			return usererror.Wrap(usererror.CodeInput, i18n.M("costume.preview3d.part_unusable", i18n.Data{"Part": i18n.M("costume.part.outfit"), "UserID": i18n.UserNumber(s.query.BodyCostume3DID)}), fmt.Errorf("3d combo body part not usable for unit=%s: %d", s.role.Unit, s.query.BodyCostume3DID))
		}
		s.bodyID = part.Costume3DID
	}
	if !s.explicitBody && s.useAnchorGroup {
		if part, ok := s.anchorBodyPart(); ok {
			s.bodyID = part.Costume3DID
		}
	}
	return nil
}

func (s *preview3DComboState) anchorBodyPart() (preview3DPartEntry, bool) {
	if part, ok := s.registry.groupPart(s.anchor, s.role.Unit, "body"); ok {
		return part, true
	}
	if s.anchor.Costume3DGroupID < 1000 {
		return preview3DPartEntry{}, false
	}
	return s.registry.outfitPartForRole(s.anchor.Costume3DGroupID/1000, s.anchor.ColorID, s.role)
}

func (s *preview3DComboState) applyHair() error {
	if !s.explicitHair && s.useAnchorGroup {
		if part, ok := s.registry.groupPart(s.anchor, s.role.Unit, "hair"); ok {
			s.hairID = part.Costume3DID
		}
	}
	if s.query.HairID > 0 {
		part, ok := s.registry.hairPartForRole(s.query.HairID, s.role)
		if !ok {
			return usererror.Wrap(usererror.CodeInput, i18n.M("costume.preview3d.hair_unusable"), fmt.Errorf("3d combo hair not usable: hair=%d character3d=%d", s.query.HairID, s.query.Character3DID))
		}
		s.hairID = part.Costume3DID
		return nil
	}
	if s.query.HairCostume3DID > 0 {
		part, ok := s.registry.partForRole(s.query.HairCostume3DID, s.role, "hair")
		if !ok {
			return usererror.Wrap(usererror.CodeInput, i18n.M("costume.preview3d.part_unusable", i18n.Data{"Part": i18n.M("costume.part.hair"), "UserID": i18n.UserNumber(s.query.HairCostume3DID)}), fmt.Errorf("3d combo hair part not usable for unit=%s: %d", s.role.Unit, s.query.HairCostume3DID))
		}
		s.hairID = part.Costume3DID
	}
	return nil
}

func (s *preview3DComboState) applyExplicitHead() error {
	if s.query.AccessoryID > 0 {
		return s.applyAccessoryHead()
	}
	if s.query.AccessoryCostume3DID > 0 {
		return s.applyRawAccessoryHead()
	}
	return nil
}

func (s *preview3DComboState) applyAccessoryHead() error {
	part, ok := s.registry.accessoryPartForRole(s.query.AccessoryID, s.query.AccessoryColorID, s.role)
	if !ok {
		return s.registry.accessoryNotUsableError(s.query.AccessoryID, s.query.AccessoryColorID, s.query.Character3DID, s.role)
	}
	if strings.TrimSpace(part.PackagePath) == "" {
		return fmt.Errorf("3d combo accessory source has no packagePath: accessory=%d raw=%d", s.query.AccessoryID, part.Costume3DID)
	}
	s.setHeadPart(part)
	return nil
}

func (s *preview3DComboState) applyRawAccessoryHead() error {
	part, ok, err := s.rawAccessoryHeadPart()
	if err != nil {
		return err
	}
	if !ok {
		return usererror.Wrap(usererror.CodeInput, i18n.M("costume.preview3d.part_unusable", i18n.Data{"Part": i18n.M("costume.part.accessory"), "UserID": i18n.UserNumber(s.query.AccessoryCostume3DID)}), fmt.Errorf("3d combo head/accessory part not usable for unit=%s: %d", s.role.Unit, s.query.AccessoryCostume3DID))
	}
	if s.resolvedAccessoryID > 0 && strings.TrimSpace(part.PackagePath) == "" {
		return fmt.Errorf("3d combo accessory source has no packagePath: accessory=%d raw=%d", s.resolvedAccessoryID, part.Costume3DID)
	}
	s.setHeadPart(part)
	return nil
}

func (s *preview3DComboState) rawAccessoryHeadPart() (preview3DPartEntry, bool, error) {
	if s.resolvedAccessoryID > 0 {
		part, ok := s.registry.accessoryPartByRawIDForRole(s.query.AccessoryCostume3DID, s.resolvedAccessoryID, s.role)
		return part, ok, nil
	}
	return s.registry.strictHeadPartForRole(s.query.AccessoryCostume3DID, s.role)
}

func (s *preview3DComboState) setHeadPart(part preview3DPartEntry) {
	s.headID = part.Costume3DID
	s.headPackagePath = part.PackagePath
	s.headOptionalID = nil
}

func (s *preview3DComboState) applyImplicitHead() error {
	if s.explicitHead {
		return nil
	}
	part, ok, err := s.implicitHeadPart()
	if err != nil {
		return err
	}
	if ok {
		s.setHeadPart(part)
	}
	return nil
}

func (s *preview3DComboState) implicitHeadPart() (preview3DPartEntry, bool, error) {
	if part, ok, err := s.implicitGroupHeadPart(); err != nil || ok {
		return part, ok, err
	}
	if s.explicitHair {
		if part, ok, err := s.registry.defaultHeadForHair(s.role, s.hairID); err != nil || ok {
			return part, ok, err
		}
	}
	part, ok := s.registry.defaultHeadOptionalPartForRole(s.role)
	return part, ok, nil
}

func (s *preview3DComboState) implicitGroupHeadPart() (preview3DPartEntry, bool, error) {
	anchor := s.anchor
	if s.explicitHair {
		if hair, ok := s.registry.partForRole(s.hairID, s.role, "hair"); ok {
			anchor = hair
		}
	}
	if anchor.Costume3DGroupID <= 0 {
		return preview3DPartEntry{}, false, nil
	}
	return s.registry.strictGroupHeadPart(anchor, s.role)
}

func (s *preview3DComboState) applyFallback() error {
	if s.bodyID <= 0 || s.headID <= 0 || s.hairID <= 0 {
		return fmt.Errorf("3d combo tuple incomplete")
	}
	previousHeadID := s.headID
	headID, hairID, err := s.registry.applyHeadHairFallback(s.role, comboFallbackMode(s.explicitHair, s.explicitHead), s.headID, s.hairID, "3d combo")
	if err != nil {
		return err
	}
	s.headID = headID
	s.hairID = hairID
	if headID != previousHeadID {
		s.refreshFallbackHeadPackagePath()
	}
	return nil
}

func comboFallbackMode(explicitHair, explicitHead bool) string {
	switch {
	case explicitHair && explicitHead:
		return "none"
	case explicitHair:
		return "hair"
	case explicitHead:
		return "head"
	default:
		return "auto"
	}
}

func (s *preview3DComboState) refreshFallbackHeadPackagePath() {
	s.headPackagePath = ""
	candidate, found := s.registry.defaultHeadOptionalPartForRole(s.role)
	if found && candidate.Costume3DID == s.headID {
		s.headPackagePath = candidate.PackagePath
	}
}

func (s *preview3DComboState) selection(region, cacheSignature string) preview3DSelection {
	optionalID := 0
	if s.headOptionalID != nil {
		optionalID = *s.headOptionalID
	}
	if cacheSignature == "" {
		cacheSignature = preview3DCacheSignature("", 0, 0, 0, "", "")
	}
	unit := sanitizePreview3DImagePart(s.role.Unit)
	region = normalizePreview3DRegion(region)
	imageID := fmt.Sprintf("tmp_pjsk3d_%s_%s_combo_c%d_%s_b%d_h%d_r%d_o%d",
		region, cacheSignature, s.role.CharacterID, unit, s.bodyID, s.headID, s.hairID, optionalID)
	imageID = appendPreview3DHeadIdentity(imageID, s.resolvedAccessoryID, s.headPackagePath)
	return preview3DSelection{
		ImageID:                 imageID,
		RoleID:                  fmt.Sprintf("%d:%s", s.role.CharacterID, s.role.Unit),
		BodyCostume3DID:         s.bodyID,
		HeadCostume3DID:         s.headID,
		HeadPackagePath:         s.headPackagePath,
		HairCostume3DID:         s.hairID,
		HeadOptionalCostume3DID: s.headOptionalID,
		AccessoryID:             s.resolvedAccessoryID,
		CharacterID:             s.role.CharacterID,
		Unit:                    s.role.Unit,
		Costume3DGroupID:        s.anchor.Costume3DGroupID,
		ColorID:                 s.anchor.ColorID,
	}
}
