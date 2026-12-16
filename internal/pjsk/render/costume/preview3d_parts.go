package costume

import (
	"fmt"
	"sort"
	"strings"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/utils/usererror"
)

func (r *preview3DRegistry) partByID(costume3DID int) (preview3DPartEntry, bool) {
	for _, part := range r.parts {
		if part.Costume3DID == costume3DID && preview3DStatusUsable(part.Status) {
			return part, true
		}
	}
	return preview3DPartEntry{}, false
}

func (r *preview3DRegistry) anyPartByID(costume3DID int) (preview3DPartEntry, bool) {
	for _, part := range r.parts {
		if part.Costume3DID == costume3DID {
			return part, true
		}
	}
	return preview3DPartEntry{}, false
}

func (r *preview3DRegistry) defaultRoleForPart(part preview3DPartEntry) preview3DCharacterEntry {
	var candidates []preview3DCharacterEntry
	for _, role := range r.characters {
		if role.CharacterID != part.CharacterID {
			continue
		}
		if part.Unit != "" && role.Unit != part.Unit {
			continue
		}
		candidates = append(candidates, role)
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].Character3DID < candidates[j].Character3DID
	})
	if len(candidates) == 0 {
		return preview3DCharacterEntry{}
	}
	return candidates[0]
}

func (r *preview3DRegistry) comboRoleCandidates(query ComboQuery) []preview3DCharacterEntry {
	var candidates []preview3DCharacterEntry
	seen := make(map[string]struct{})
	for _, role := range r.characters {
		if role.Character3DID != query.Character3DID {
			continue
		}
		key := fmt.Sprintf("%d:%s", role.CharacterID, role.Unit)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		candidates = append(candidates, role)
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].Character3DID != candidates[j].Character3DID {
			return candidates[i].Character3DID < candidates[j].Character3DID
		}
		if candidates[i].CharacterID != candidates[j].CharacterID {
			return candidates[i].CharacterID < candidates[j].CharacterID
		}
		return candidates[i].Unit < candidates[j].Unit
	})
	return candidates
}

func (r *preview3DRegistry) comboAnchorPart(query ComboQuery, role preview3DCharacterEntry) (preview3DPartEntry, bool, error) {
	if query.OutfitID > 0 {
		part, ok := r.outfitPartForRole(query.OutfitID, query.OutfitColorID, role)
		return part, ok, nil
	}
	if query.BodyCostume3DID > 0 {
		part, ok := r.partForRole(query.BodyCostume3DID, role, "body")
		return part, ok, nil
	}
	if query.HairID > 0 {
		part, ok := r.hairPartForRole(query.HairID, role)
		return part, ok, nil
	}
	if query.HairCostume3DID > 0 {
		part, ok := r.partForRole(query.HairCostume3DID, role, "hair")
		return part, ok, nil
	}
	if query.AccessoryID > 0 {
		part, ok := r.accessoryPartForRole(query.AccessoryID, query.AccessoryColorID, role)
		return part, ok, nil
	}
	if query.AccessoryCostume3DID > 0 {
		return r.strictHeadPartForRole(query.AccessoryCostume3DID, role)
	}
	part, ok := r.partForRole(role.BodyCostume3DID, role, "body")
	return part, ok, nil
}

func (r *preview3DRegistry) hairPartForRole(hairID int, role preview3DCharacterEntry) (preview3DPartEntry, bool) {
	parts := r.hairPartsForRole(role)
	if hairID < 1 || hairID > len(parts) {
		return preview3DPartEntry{}, false
	}
	return parts[hairID-1], true
}

func (r *preview3DRegistry) hairPartsForRole(role preview3DCharacterEntry) []preview3DPartEntry {
	byID := make(map[int]preview3DPartEntry)
	for _, part := range r.parts {
		if !preview3DStatusUsable(part.Status) || preview3DPartSlot(part) != "hair" {
			continue
		}
		if part.CharacterID != role.CharacterID || (part.Unit != "" && part.Unit != role.Unit) {
			continue
		}
		byID[part.Costume3DID] = part
	}
	parts := make([]preview3DPartEntry, 0, len(byID))
	for _, part := range byID {
		parts = append(parts, part)
	}
	sort.Slice(parts, func(i, j int) bool {
		leftDefault := parts[i].Costume3DID == role.HairCostume3DID
		rightDefault := parts[j].Costume3DID == role.HairCostume3DID
		if leftDefault != rightDefault {
			return leftDefault
		}
		return parts[i].Costume3DID < parts[j].Costume3DID
	})
	return parts
}

func (r *preview3DRegistry) accessoryPartForRole(accessoryID int, colorID int, role preview3DCharacterEntry) (preview3DPartEntry, bool) {
	accessoryIDs := r.accessoryIDsByIdentity()
	var candidates []preview3DPartEntry
	for _, part := range r.parts {
		if !accessoryPartMatchesRole(part, role) || part.ColorID != colorID {
			continue
		}
		if r.accessoryID(part, accessoryIDs) == accessoryID {
			candidates = append(candidates, part)
		}
	}
	if len(candidates) == 0 {
		return preview3DPartEntry{}, false
	}
	sort.Slice(candidates, func(i, j int) bool {
		leftExact := candidates[i].Unit == role.Unit
		rightExact := candidates[j].Unit == role.Unit
		if leftExact != rightExact {
			return leftExact
		}
		return candidates[i].Costume3DID < candidates[j].Costume3DID
	})
	return candidates[0], true
}

func usableAccessoryPart(part preview3DPartEntry) bool {
	slot := preview3DPartSlot(part)
	return preview3DStatusUsable(part.Status) && (slot == "head" || slot == "head_optional")
}

func accessoryPartMatchesRole(part preview3DPartEntry, role preview3DCharacterEntry) bool {
	if !usableAccessoryPart(part) || part.CharacterID != role.CharacterID {
		return false
	}
	return part.Unit == "" || part.Unit == role.Unit
}

func (r *preview3DRegistry) legacyAccessoryIDsForRole(legacyID int, role preview3DCharacterEntry) []int {
	if legacyID <= 0 {
		return nil
	}
	byIdentity := r.accessoryIDsByIdentity()
	ids := make(map[int]struct{})
	exact := false
	for _, part := range r.parts {
		if !accessoryPartMatchesRole(part, role) {
			continue
		}
		accessoryID := r.accessoryID(part, byIdentity)
		if accessoryID <= 0 {
			continue
		}
		if accessoryID == legacyID {
			exact = true
		}
		if part.Costume3DGroupID >= 1000 && part.Costume3DGroupID/1000 == legacyID {
			ids[accessoryID] = struct{}{}
		}
	}
	if exact {
		return nil
	}
	result := make([]int, 0, len(ids))
	for accessoryID := range ids {
		result = append(result, accessoryID)
	}
	sort.Ints(result)
	return result
}

func (r *preview3DRegistry) accessoryNotUsableError(accessoryID int, colorID int, character3DID int, role preview3DCharacterEntry) error {
	if candidates := r.legacyAccessoryIDsForRole(accessoryID, role); len(candidates) > 0 {
		return &LegacyAccessoryIDError{LegacyID: accessoryID, Character3DID: character3DID, AccessoryIDs: candidates}
	}
	return usererror.Wrap(usererror.CodeInput, i18n.M("costume.preview3d.accessory_unusable"), fmt.Errorf("3d combo accessory not usable: accessory=%d character3d=%d color=%d", accessoryID, character3DID, colorID))
}

func (r *preview3DRegistry) accessoryIDsForRole(role preview3DCharacterEntry) map[int][]int {
	byIdentity := r.accessoryIDsByIdentity()
	idSets := make(map[int]map[int]struct{})
	for _, part := range r.parts {
		if !accessoryPartMatchesRole(part, role) {
			continue
		}
		accessoryID := r.accessoryID(part, byIdentity)
		if accessoryID <= 0 {
			continue
		}
		if idSets[part.Costume3DID] == nil {
			idSets[part.Costume3DID] = make(map[int]struct{})
		}
		idSets[part.Costume3DID][accessoryID] = struct{}{}
	}
	ids := make(map[int][]int, len(idSets))
	for rawID, set := range idSets {
		values := make([]int, 0, len(set))
		for accessoryID := range set {
			values = append(values, accessoryID)
		}
		sort.Ints(values)
		ids[rawID] = values
	}
	return ids
}

func (r *preview3DRegistry) accessoryIDsForRaw(costume3DID int) []int {
	byIdentity := r.accessoryIDsByIdentity()
	set := make(map[int]struct{})
	for _, part := range r.parts {
		slot := preview3DPartSlot(part)
		if part.Costume3DID != costume3DID || !preview3DStatusUsable(part.Status) || (slot != "head" && slot != "head_optional") {
			continue
		}
		if accessoryID := r.accessoryID(part, byIdentity); accessoryID > 0 {
			set[accessoryID] = struct{}{}
		}
	}
	ids := make([]int, 0, len(set))
	for accessoryID := range set {
		ids = append(ids, accessoryID)
	}
	sort.Ints(ids)
	return ids
}

func (r *preview3DRegistry) accessoryPartByRawID(costume3DID int, accessoryID int) (preview3DPartEntry, bool) {
	byIdentity := r.accessoryIDsByIdentity()
	var candidates []preview3DPartEntry
	for _, part := range r.parts {
		slot := preview3DPartSlot(part)
		if part.Costume3DID != costume3DID || !preview3DStatusUsable(part.Status) || (slot != "head" && slot != "head_optional") {
			continue
		}
		if r.accessoryID(part, byIdentity) == accessoryID {
			candidates = append(candidates, part)
		}
	}
	if len(candidates) == 0 {
		return preview3DPartEntry{}, false
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].CharacterID != candidates[j].CharacterID {
			return candidates[i].CharacterID < candidates[j].CharacterID
		}
		if candidates[i].Unit != candidates[j].Unit {
			return candidates[i].Unit < candidates[j].Unit
		}
		return candidates[i].PackagePath < candidates[j].PackagePath
	})
	return candidates[0], true
}

func (r *preview3DRegistry) accessoryPartByRawIDForRole(costume3DID int, accessoryID int, role preview3DCharacterEntry) (preview3DPartEntry, bool) {
	byIdentity := r.accessoryIDsByIdentity()
	var candidates []preview3DPartEntry
	for _, part := range r.parts {
		slot := preview3DPartSlot(part)
		if part.Costume3DID != costume3DID || !preview3DStatusUsable(part.Status) || (slot != "head" && slot != "head_optional") {
			continue
		}
		if part.CharacterID != role.CharacterID || (part.Unit != "" && part.Unit != role.Unit) {
			continue
		}
		if r.accessoryID(part, byIdentity) == accessoryID {
			candidates = append(candidates, part)
		}
	}
	if len(candidates) == 0 {
		return preview3DPartEntry{}, false
	}
	sort.Slice(candidates, func(i, j int) bool {
		leftExact := candidates[i].Unit == role.Unit
		rightExact := candidates[j].Unit == role.Unit
		if leftExact != rightExact {
			return leftExact
		}
		return candidates[i].PackagePath < candidates[j].PackagePath
	})
	return candidates[0], true
}

func (r *preview3DRegistry) outfitPartForRole(outfitID int, colorID int, role preview3DCharacterEntry) (preview3DPartEntry, bool) {
	var candidates []preview3DPartEntry
	for _, part := range r.parts {
		if !bodyPartMatchesRole(part, role) || part.ColorID != colorID {
			continue
		}
		if preview3DOutfitID(part) == outfitID {
			candidates = append(candidates, part)
		}
	}
	if len(candidates) == 0 {
		return preview3DPartEntry{}, false
	}
	sort.Slice(candidates, func(i, j int) bool {
		leftExact := candidates[i].Unit == role.Unit
		rightExact := candidates[j].Unit == role.Unit
		if leftExact != rightExact {
			return leftExact
		}
		return candidates[i].Costume3DID < candidates[j].Costume3DID
	})
	return candidates[0], true
}

func bodyPartMatchesRole(part preview3DPartEntry, role preview3DCharacterEntry) bool {
	if !preview3DStatusUsable(part.Status) || preview3DPartSlot(part) != "body" || part.CharacterID != role.CharacterID {
		return false
	}
	return part.Unit == "" || part.Unit == role.Unit
}

func preview3DOutfitID(part preview3DPartEntry) int {
	if part.OutfitID > 0 {
		return part.OutfitID
	}
	if part.Costume3DGroupID >= 1000 {
		return part.Costume3DGroupID / 1000
	}
	return 0
}

func (r *preview3DRegistry) outfitIDsForRole(role preview3DCharacterEntry) map[int]int {
	ids := make(map[int]int)
	for _, part := range r.parts {
		if !bodyPartMatchesRole(part, role) {
			continue
		}
		outfitID := preview3DOutfitID(part)
		if outfitID > 0 {
			ids[part.Costume3DID] = outfitID
		}
	}
	return ids
}

func (r *preview3DRegistry) partForRole(costume3DID int, role preview3DCharacterEntry, partTypes ...string) (preview3DPartEntry, bool) {
	allowed := make(map[string]struct{}, len(partTypes))
	for _, partType := range partTypes {
		allowed[normalizePreview3DPartType(partType)] = struct{}{}
	}
	var candidates []preview3DPartEntry
	for _, part := range r.parts {
		if part.Costume3DID != costume3DID || !preview3DStatusUsable(part.Status) {
			continue
		}
		if part.CharacterID != role.CharacterID {
			continue
		}
		if part.Unit != "" && part.Unit != role.Unit {
			continue
		}
		if _, ok := allowed[preview3DPartSlot(part)]; !ok {
			continue
		}
		candidates = append(candidates, part)
	}
	if len(candidates) == 0 {
		return preview3DPartEntry{}, false
	}
	sort.Slice(candidates, func(i, j int) bool {
		leftExact := candidates[i].Unit == role.Unit
		rightExact := candidates[j].Unit == role.Unit
		if leftExact != rightExact {
			return leftExact
		}
		return preview3DPartSlot(candidates[i]) < preview3DPartSlot(candidates[j])
	})
	return candidates[0], true
}

func (r *preview3DRegistry) strictHeadPartForRole(costume3DID int, role preview3DCharacterEntry) (preview3DPartEntry, bool, error) {
	var candidates []preview3DPartEntry
	for _, part := range r.parts {
		slot := preview3DPartSlot(part)
		if part.Costume3DID != costume3DID || !preview3DStatusUsable(part.Status) || (slot != "head" && slot != "head_optional") {
			continue
		}
		if part.CharacterID != role.CharacterID || (part.Unit != "" && part.Unit != role.Unit) {
			continue
		}
		candidates = append(candidates, part)
	}
	return strictPreview3DHeadPart(candidates, role, fmt.Sprintf("3d head raw id is ambiguous: raw=%d", costume3DID))
}

func (r *preview3DRegistry) strictGroupHeadPart(selected preview3DPartEntry, role preview3DCharacterEntry) (preview3DPartEntry, bool, error) {
	matching, bestRank := r.groupHeadCandidates(selected, role)
	candidates := bestColorHeadParts(matching, bestRank, selected.ColorID)
	ambiguity := fmt.Sprintf("3d group head source is ambiguous: group=%d color=%d", selected.Costume3DGroupID, selected.ColorID)
	roleDefaults := headPartsByRawID(candidates, role.HeadCostume3DID)
	if len(roleDefaults) > 0 {
		return strictPreview3DHeadPart(roleDefaults, role, ambiguity)
	}
	return strictPreview3DHeadPart(candidates, role, ambiguity)
}

func (r *preview3DRegistry) groupHeadCandidates(selected preview3DPartEntry, role preview3DCharacterEntry) ([]preview3DPartEntry, map[string]int) {
	var matching []preview3DPartEntry
	bestRank := make(map[string]int, 2)
	for _, part := range r.parts {
		if !groupHeadPartMatches(part, selected, role) {
			continue
		}
		matching = append(matching, part)
		slot := preview3DPartSlot(part)
		rank := preview3DColorRank(part.ColorID, selected.ColorID)
		if current, found := bestRank[slot]; !found || rank < current {
			bestRank[slot] = rank
		}
	}
	return matching, bestRank
}

func groupHeadPartMatches(part preview3DPartEntry, selected preview3DPartEntry, role preview3DCharacterEntry) bool {
	if !usableAccessoryPart(part) || part.CharacterID != selected.CharacterID || part.Costume3DGroupID != selected.Costume3DGroupID {
		return false
	}
	return role.Unit == "" || part.Unit == "" || part.Unit == role.Unit
}

func bestColorHeadParts(matching []preview3DPartEntry, bestRank map[string]int, selectedColorID int) []preview3DPartEntry {
	candidates := matching[:0]
	for _, part := range matching {
		if preview3DColorRank(part.ColorID, selectedColorID) == bestRank[preview3DPartSlot(part)] {
			candidates = append(candidates, part)
		}
	}
	return candidates
}

func headPartsByRawID(candidates []preview3DPartEntry, costume3DID int) []preview3DPartEntry {
	result := make([]preview3DPartEntry, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.Costume3DID == costume3DID {
			result = append(result, candidate)
		}
	}
	return result
}

func strictPreview3DHeadPart(candidates []preview3DPartEntry, role preview3DCharacterEntry, ambiguity string) (preview3DPartEntry, bool, error) {
	bySource := make(map[string]preview3DPartEntry)
	for _, part := range candidates {
		key := preview3DHeadSourceKey(part)
		current, found := bySource[key]
		if !found || preferPreview3DHeadPart(part, current, role) {
			bySource[key] = part
		}
	}
	if len(bySource) == 0 {
		return preview3DPartEntry{}, false, nil
	}
	keys := make([]string, 0, len(bySource))
	for key := range bySource {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	if len(keys) > 1 {
		return preview3DPartEntry{}, false, fmt.Errorf(
			"%s character3d=%d character=%d unit=%s sources=%v",
			ambiguity, role.Character3DID, role.CharacterID, role.Unit, keys,
		)
	}
	return bySource[keys[0]], true, nil
}

func preview3DHeadSourceKey(part preview3DPartEntry) string {
	prefix := "slot|" + preview3DPartSlot(part) + "|"
	if packagePath := strings.TrimSpace(part.PackagePath); packagePath != "" {
		return prefix + "package|" + packagePath
	}
	if source := strings.TrimSpace(part.BaseSourceKey); source != "" {
		return prefix + "source|" + source
	}
	if part.AccessoryID > 0 {
		return fmt.Sprintf("%saccessory|%d", prefix, part.AccessoryID)
	}
	return fmt.Sprintf("%sgroup|%d|unit|%s", prefix, part.Costume3DGroupID, strings.TrimSpace(part.Unit))
}

func preferPreview3DHeadPart(candidate preview3DPartEntry, current preview3DPartEntry, role preview3DCharacterEntry) bool {
	candidateExact := candidate.Unit == role.Unit
	currentExact := current.Unit == role.Unit
	if candidateExact != currentExact {
		return candidateExact
	}
	return candidate.ColorID == 1 && current.ColorID != 1
}

func (r *preview3DRegistry) groupPart(selected preview3DPartEntry, unit string, partType string) (preview3DPartEntry, bool) {
	var candidates []preview3DPartEntry
	for _, part := range r.parts {
		if !preview3DStatusUsable(part.Status) {
			continue
		}
		if part.CharacterID != selected.CharacterID || part.Costume3DGroupID != selected.Costume3DGroupID {
			continue
		}
		if unit != "" && part.Unit != "" && part.Unit != unit {
			continue
		}
		if preview3DPartSlot(part) != partType {
			continue
		}
		candidates = append(candidates, part)
	}
	if len(candidates) == 0 {
		return preview3DPartEntry{}, false
	}
	sort.Slice(candidates, func(i, j int) bool {
		leftRank := preview3DColorRank(candidates[i].ColorID, selected.ColorID)
		rightRank := preview3DColorRank(candidates[j].ColorID, selected.ColorID)
		if leftRank == rightRank {
			return candidates[i].Costume3DID < candidates[j].Costume3DID
		}
		return leftRank < rightRank
	})
	return candidates[0], true
}

func preview3DStatusUsable(status string) bool {
	return !strings.EqualFold(strings.TrimSpace(status), "missing")
}

func preview3DPartDiagnostic(part preview3DPartEntry) string {
	details := []string{
		fmt.Sprintf("costume3dId=%d", part.Costume3DID),
		fmt.Sprintf("partType=%s", normalizePreview3DPartType(part.PartType)),
		fmt.Sprintf("unit=%s", part.Unit),
		fmt.Sprintf("status=%s", strings.TrimSpace(part.Status)),
	}
	if part.PackagePath != "" {
		details = append(details, "packagePath="+part.PackagePath)
	}
	if part.BundlePath != "" {
		details = append(details, "bundlePath="+part.BundlePath)
	}
	if part.ColorVariationBundlePath != "" {
		details = append(details, "colorVariationBundlePath="+part.ColorVariationBundlePath)
	}
	if len(part.Warnings) > 0 {
		details = append(details, "warning="+part.Warnings[0])
	}
	return strings.Join(details, " ")
}

func (r *preview3DRegistry) applyHeadHairFallback(
	role preview3DCharacterEntry,
	fallbackMode string,
	headID int,
	hairID int,
	label string,
) (int, int, error) {
	if !r.headHairBlocked(role.Unit, headID, hairID) {
		return headID, hairID, nil
	}
	if defaultHairID, ok := r.headSideFallback(role, fallbackMode, headID); ok {
		return headID, defaultHairID, nil
	}
	if emptyHeadID, ok := r.hairSideFallback(role, fallbackMode, hairID); ok {
		return emptyHeadID, hairID, nil
	}
	return headID, hairID, usererror.Wrap(usererror.CodeInput, i18n.M("costume.preview3d.head_hair_blocked"), fmt.Errorf("%s head/hair combination is blocked: unit=%s head=%d hair=%d", label, role.Unit, headID, hairID))
}

func (r *preview3DRegistry) headSideFallback(role preview3DCharacterEntry, fallbackMode string, headID int) (int, bool) {
	if !preview3DHeadSideFallbackMode(fallbackMode) && fallbackMode != "auto" {
		return 0, false
	}
	defaultHairID, ok := r.defaultHairForHead(role.Unit, headID)
	if !ok {
		return 0, false
	}
	if _, usable := r.partForRole(defaultHairID, role, "hair"); !usable {
		return 0, false
	}
	if r.headHairBlocked(role.Unit, headID, defaultHairID) {
		return 0, false
	}
	return defaultHairID, true
}

func (r *preview3DRegistry) hairSideFallback(role preview3DCharacterEntry, fallbackMode string, hairID int) (int, bool) {
	if fallbackMode != "hair" && fallbackMode != "auto" {
		return 0, false
	}
	emptyHead, ok := r.defaultHeadOptionalPartForRole(role)
	if !ok || r.headHairBlocked(role.Unit, emptyHead.Costume3DID, hairID) {
		return 0, false
	}
	return emptyHead.Costume3DID, true
}

func preview3DHeadSideFallbackMode(mode string) bool {
	return mode == "head" || mode == "head_optional" || mode == "accessory"
}

func (r *preview3DRegistry) headHairBlocked(unit string, headID int, hairID int) bool {
	for _, rule := range r.rules {
		if rule.HeadCostume3DID != headID {
			continue
		}
		if unit != "" && rule.Unit != "" && rule.Unit != unit {
			continue
		}
		if rule.HairCostume3DID == hairID && strings.EqualFold(rule.State, "not_available") {
			return true
		}
	}
	return false
}

func (r *preview3DRegistry) defaultHairForHead(unit string, headID int) (int, bool) {
	var candidates []preview3DCompatibilityRule
	for _, rule := range r.rules {
		if rule.HeadCostume3DID != headID {
			continue
		}
		if unit != "" && rule.Unit != "" && rule.Unit != unit {
			continue
		}
		if !preview3DCompatibilityRuleIsDefault(rule) {
			continue
		}
		candidates = append(candidates, rule)
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].Unit == candidates[j].Unit {
			return candidates[i].HairCostume3DID < candidates[j].HairCostume3DID
		}
		if candidates[i].Unit == unit {
			return true
		}
		if candidates[j].Unit == unit {
			return false
		}
		return candidates[i].Unit < candidates[j].Unit
	})
	if len(candidates) == 0 {
		return 0, false
	}
	return candidates[0].HairCostume3DID, true
}

func (r *preview3DRegistry) defaultHeadForHair(role preview3DCharacterEntry, hairID int) (preview3DPartEntry, bool, error) {
	var candidates []preview3DPartEntry
	for _, rule := range r.rules {
		if !defaultHeadRuleMatches(rule, role, hairID) {
			continue
		}
		part, ok, err := r.strictHeadPartForRole(rule.HeadCostume3DID, role)
		if err != nil {
			return preview3DPartEntry{}, false, err
		}
		if ok {
			candidates = append(candidates, part)
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		return defaultHeadCandidateLess(candidates[i], candidates[j], role.Unit)
	})
	if len(candidates) == 0 {
		return preview3DPartEntry{}, false, nil
	}
	return candidates[0], true, nil
}

func defaultHeadRuleMatches(rule preview3DCompatibilityRule, role preview3DCharacterEntry, hairID int) bool {
	if rule.HairCostume3DID != hairID || !preview3DCompatibilityRuleIsDefault(rule) {
		return false
	}
	return role.Unit == "" || rule.Unit == "" || rule.Unit == role.Unit
}

func defaultHeadCandidateLess(left preview3DPartEntry, right preview3DPartEntry, roleUnit string) bool {
	leftExact := left.Unit == roleUnit
	rightExact := right.Unit == roleUnit
	if leftExact != rightExact {
		return leftExact
	}
	leftOriginal := left.ColorID == 1
	rightOriginal := right.ColorID == 1
	if leftOriginal != rightOriginal {
		return leftOriginal
	}
	return left.Costume3DID < right.Costume3DID
}

func preview3DCompatibilityRuleIsDefault(rule preview3DCompatibilityRule) bool {
	return !strings.EqualFold(rule.State, "not_available") &&
		(rule.IsDefault || strings.EqualFold(rule.State, "default_hint"))
}

func (r *preview3DRegistry) defaultHeadOptionalPartForRole(role preview3DCharacterEntry) (preview3DPartEntry, bool) {
	var candidates []preview3DPartEntry
	for _, part := range r.parts {
		if !defaultHeadOptionalMatches(part, role) {
			continue
		}
		candidates = append(candidates, part)
	}
	sort.Slice(candidates, func(i, j int) bool {
		return defaultHeadOptionalLess(candidates[i], candidates[j], role.Unit)
	})
	if len(candidates) == 0 {
		return preview3DPartEntry{}, false
	}
	return candidates[0], true
}

func defaultHeadOptionalMatches(part preview3DPartEntry, role preview3DCharacterEntry) bool {
	if preview3DPartSlot(part) != "head_optional" || !strings.EqualFold(strings.TrimSpace(part.Status), "empty") {
		return false
	}
	if part.CharacterID != role.CharacterID {
		return false
	}
	return part.Unit == "" || part.Unit == role.Unit
}

func defaultHeadOptionalLess(left preview3DPartEntry, right preview3DPartEntry, roleUnit string) bool {
	if left.Unit == right.Unit {
		return left.Costume3DID < right.Costume3DID
	}
	if left.Unit == roleUnit {
		return true
	}
	if right.Unit == roleUnit {
		return false
	}
	return left.Unit < right.Unit
}

func preview3DColorRank(colorID int, selectedColorID int) int {
	switch colorID {
	case selectedColorID:
		return 0
	case 1:
		return 1
	default:
		return 1000 + colorID
	}
}

func normalizePreview3DPartType(partType string) string {
	partType = strings.TrimSpace(strings.ToLower(partType))
	switch partType {
	case "accessory", "option", "optional", "headoptional", "head_optional":
		return "head_optional"
	default:
		return partType
	}
}

func preview3DPartSlot(part preview3DPartEntry) string {
	slot := normalizePreview3DPartType(part.PartType)
	if slot == "head" || slot == "head_optional" {
		switch strings.TrimSpace(strings.ToLower(part.HeadCostume3DAssetbundleType)) {
		case "head_and_hair":
			return "head"
		case "head_only", "head_all", "head_front", "head_back":
			return "head_optional"
		}
	}
	return slot
}

func sanitizePreview3DImagePart(value string) string {
	value = strings.Trim(strings.ToLower(strings.TrimSpace(value)), "._-")
	if value == "" {
		return "unknown"
	}
	value = preview3DImageIDUnsafe.ReplaceAllString(value, "_")
	value = strings.Trim(value, "._-")
	if value == "" {
		return "unknown"
	}
	return value
}
