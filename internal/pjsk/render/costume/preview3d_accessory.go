package costume

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

type preview3DRoleAccessory struct {
	rawIDs         map[int]struct{}
	representative int
	rank           int
}

type preview3DAccessoryCatalogBuilder struct {
	rawIDs         map[int]struct{}
	roleIDs        map[int]struct{}
	representative int
}

func (r *preview3DRegistry) accessoryCatalog(roles []preview3DCharacterEntry) []preview3DAccessoryCatalogEntry {
	byIdentity := r.accessoryIDsByIdentity()
	builders := make(map[int]*preview3DAccessoryCatalogBuilder)
	for _, role := range roles {
		r.mergeRoleAccessories(builders, role, byIdentity)
	}
	return buildAccessoryCatalogEntries(builders)
}

func (r *preview3DRegistry) mergeRoleAccessories(builders map[int]*preview3DAccessoryCatalogBuilder, role preview3DCharacterEntry, byIdentity map[string]int) {
	for accessoryID, roleGroup := range r.roleAccessoryGroups(role, byIdentity) {
		builder := builders[accessoryID]
		if builder == nil {
			builder = &preview3DAccessoryCatalogBuilder{rawIDs: make(map[int]struct{}), roleIDs: make(map[int]struct{})}
			builders[accessoryID] = builder
		}
		mergeAccessoryRawIDs(builder.rawIDs, roleGroup.rawIDs)
		builder.roleIDs[role.Character3DID] = struct{}{}
		if builder.representative == 0 || roleGroup.representative < builder.representative {
			builder.representative = roleGroup.representative
		}
	}
}

func (r *preview3DRegistry) roleAccessoryGroups(role preview3DCharacterEntry, byIdentity map[string]int) map[int]*preview3DRoleAccessory {
	groups := make(map[int]*preview3DRoleAccessory)
	for _, part := range r.parts {
		if !accessoryPartMatchesRole(part, role) || part.ColorID != 1 {
			continue
		}
		accessoryID := r.accessoryID(part, byIdentity)
		if accessoryID <= 0 {
			continue
		}
		updateRoleAccessoryGroup(groups, accessoryID, part, role)
	}
	return groups
}

func updateRoleAccessoryGroup(groups map[int]*preview3DRoleAccessory, accessoryID int, part preview3DPartEntry, role preview3DCharacterEntry) {
	group := groups[accessoryID]
	if group == nil {
		group = &preview3DRoleAccessory{rawIDs: make(map[int]struct{}), rank: 2}
		groups[accessoryID] = group
	}
	group.rawIDs[part.Costume3DID] = struct{}{}
	rank := 1
	if part.Unit == role.Unit {
		rank = 0
	}
	if rank < group.rank || rank == group.rank && (group.representative == 0 || part.Costume3DID < group.representative) {
		group.rank = rank
		group.representative = part.Costume3DID
	}
}

func mergeAccessoryRawIDs(destination map[int]struct{}, source map[int]struct{}) {
	for rawID := range source {
		destination[rawID] = struct{}{}
	}
}

func buildAccessoryCatalogEntries(builders map[int]*preview3DAccessoryCatalogBuilder) []preview3DAccessoryCatalogEntry {
	entries := make([]preview3DAccessoryCatalogEntry, 0, len(builders))
	for accessoryID, builder := range builders {
		entries = append(entries, preview3DAccessoryCatalogEntry{
			AccessoryID:               accessoryID,
			RepresentativeCostume3DID: builder.representative,
			Costume3DIDs:              sortedPositiveIntSet(builder.rawIDs),
			Character3DIDs:            sortedPositiveIntSet(builder.roleIDs),
		})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].AccessoryID < entries[j].AccessoryID })
	return entries
}

func sortedPositiveIntSet(values map[int]struct{}) []int {
	result := make([]int, 0, len(values))
	for value := range values {
		result = append(result, value)
	}
	sort.Ints(result)
	return result
}

func (r *preview3DRegistry) accessoryIDsByIdentity() map[string]int {
	if r != nil && r.partRegistryVersion >= 2 {
		return nil
	}
	originalIDBySource := r.originalAccessoryIDBySource()
	sourceByFamily, err := r.accessorySourceByFamily()
	if err != nil {
		return map[string]int{}
	}
	sourceByGroupSlot := r.accessorySourceByGroupSlot()
	invalidIDs := conflictingAccessorySourceIDs(originalIDBySource)
	ids := make(map[string]int, len(sourceByFamily)+len(sourceByGroupSlot)+len(originalIDBySource))
	assignAccessorySourceIdentities(ids, originalIDBySource, invalidIDs)
	assignAccessoryDerivedIdentities(ids, sourceByFamily, originalIDBySource, invalidIDs)
	assignAccessoryDerivedIdentities(ids, sourceByGroupSlot, originalIDBySource, invalidIDs)
	return ids
}

func (r *preview3DRegistry) originalAccessoryIDBySource() map[string]int {
	ids := make(map[string]int)
	for _, part := range r.parts {
		source := strings.TrimSpace(part.BaseSourceKey)
		if !originalAccessorySourcePart(part, source) {
			continue
		}
		setMinimumPositive(ids, source, part.Costume3DGroupID)
	}
	return ids
}

func originalAccessorySourcePart(part preview3DPartEntry, source string) bool {
	slot := preview3DPartSlot(part)
	return (slot == "head" || slot == "head_optional") && part.ColorID == 1 && source != "" && part.Costume3DGroupID >= 1000
}

func conflictingAccessorySourceIDs(originalIDBySource map[string]int) map[int]struct{} {
	sourceForID := make(map[int]string)
	invalidIDs := make(map[int]struct{})
	for source, id := range originalIDBySource {
		if previous := sourceForID[id]; previous != "" && previous != source {
			invalidIDs[id] = struct{}{}
			continue
		}
		sourceForID[id] = source
	}
	return invalidIDs
}

func assignAccessorySourceIdentities(ids map[string]int, originalIDBySource map[string]int, invalidIDs map[int]struct{}) {
	for source, id := range originalIDBySource {
		if validAccessoryIdentityID(id, invalidIDs) {
			ids[preview3DAccessorySourceIdentity(source)] = id
		}
	}
}

func assignAccessoryDerivedIdentities(ids map[string]int, sourceByIdentity map[string]string, originalIDBySource map[string]int, invalidIDs map[int]struct{}) {
	for identity, source := range sourceByIdentity {
		id := originalIDBySource[source]
		if validAccessoryIdentityID(id, invalidIDs) {
			ids[identity] = id
		}
	}
}

func validAccessoryIdentityID(id int, invalidIDs map[int]struct{}) bool {
	_, invalid := invalidIDs[id]
	return id > 0 && !invalid
}

func (r *preview3DRegistry) accessorySourceByFamily() (map[string]string, error) {
	sourceByFamily := make(map[string]string)
	for _, part := range r.parts {
		slot := preview3DPartSlot(part)
		source := strings.TrimSpace(part.BaseSourceKey)
		if (slot != "head" && slot != "head_optional") || part.ColorID != 1 || source == "" || part.Costume3DGroupID < 1000 {
			continue
		}
		family := preview3DAccessoryFamily(part)
		if previous := sourceByFamily[family]; previous != "" && previous != source {
			return nil, fmt.Errorf("accessory family %s resolves to multiple base sources", family)
		}
		sourceByFamily[family] = source
	}
	return sourceByFamily, nil
}

func (r *preview3DRegistry) accessorySourceByGroupSlot() map[string]string {
	sources := make(map[string]map[string]struct{})
	for _, part := range r.parts {
		slot := preview3DPartSlot(part)
		source := strings.TrimSpace(part.BaseSourceKey)
		if (slot != "head" && slot != "head_optional") || part.ColorID != 1 || source == "" || part.Costume3DGroupID < 1000 {
			continue
		}
		key := preview3DAccessoryGroupSlot(part)
		if sources[key] == nil {
			sources[key] = make(map[string]struct{})
		}
		sources[key][source] = struct{}{}
	}
	unique := make(map[string]string)
	for key, candidates := range sources {
		if len(candidates) != 1 {
			continue
		}
		for source := range candidates {
			unique[key] = source
		}
	}
	return unique
}

func (r *preview3DRegistry) validateAccessoryIdentity() error {
	if r == nil || r.partRegistryVersion < 2 {
		return nil
	}
	sourceByFamily, err := r.accessorySourceByFamily()
	if err != nil {
		return fmt.Errorf("3d preview registry accessory identity is invalid: %w", err)
	}
	originalIDBySource := r.originalAccessoryIDBySource()
	if err := validateUniqueAccessorySourceIDs(originalIDBySource); err != nil {
		return err
	}
	validator := accessoryIdentityValidator{
		sourceByFamily:     sourceByFamily,
		sourceByGroupSlot:  r.accessorySourceByGroupSlot(),
		originalIDBySource: originalIDBySource,
	}
	for _, part := range r.parts {
		if err := validator.validatePart(part); err != nil {
			return err
		}
	}
	return nil
}

type accessoryIdentityValidator struct {
	sourceByFamily     map[string]string
	sourceByGroupSlot  map[string]string
	originalIDBySource map[string]int
}

func validateUniqueAccessorySourceIDs(originalIDBySource map[string]int) error {
	sourceByID := make(map[int]string)
	for source, id := range originalIDBySource {
		if previous := sourceByID[id]; previous != "" && previous != source {
			return fmt.Errorf("3d preview registry accessory identity is invalid: accessoryId %d maps to sources %s and %s", id, previous, source)
		}
		sourceByID[id] = source
	}
	return nil
}

func (v accessoryIdentityValidator) validatePart(part preview3DPartEntry) error {
	if !accessorySlot(preview3DPartSlot(part)) {
		return validateNonAccessoryIdentity(part)
	}
	if part.Costume3DGroupID < 1000 {
		return validateAccessoryWithoutOriginal(part)
	}
	return v.validateSourceBackedPart(part)
}

func accessorySlot(slot string) bool {
	return slot == "head" || slot == "head_optional"
}

func validateNonAccessoryIdentity(part preview3DPartEntry) error {
	if part.AccessoryID > 0 {
		return fmt.Errorf("3d preview registry accessory identity is invalid: accessoryId %d is set on non-accessory part %d", part.AccessoryID, part.Costume3DID)
	}
	return nil
}

func validateAccessoryWithoutOriginal(part preview3DPartEntry) error {
	if part.AccessoryID > 0 {
		return fmt.Errorf("3d preview registry accessory identity is invalid: accessoryId %d has no original-color source", part.AccessoryID)
	}
	return nil
}

func (v accessoryIdentityValidator) validateSourceBackedPart(part preview3DPartEntry) error {
	partSource := strings.TrimSpace(part.BaseSourceKey)
	candidateSources := v.candidateSources(part, partSource)
	if part.AccessoryID <= 0 {
		return missingAccessoryIdentityError(partSource)
	}
	if partSource == "" {
		return fmt.Errorf("3d preview registry accessory identity is invalid: accessoryId %d has no base source", part.AccessoryID)
	}
	if len(candidateSources) == 0 {
		return fmt.Errorf("3d preview registry accessory identity is invalid: accessoryId %d has no original-color source", part.AccessoryID)
	}
	if len(candidateSources) > 1 {
		return fmt.Errorf("3d preview registry accessory identity is invalid: accessory %d resolves to multiple original-color sources", part.Costume3DID)
	}
	resolvedSource := onlyAccessorySource(candidateSources)
	expectedID := v.originalIDBySource[resolvedSource]
	if part.AccessoryID != expectedID {
		return fmt.Errorf("3d preview registry accessory identity is invalid: source %s expects accessoryId %d, got %d", resolvedSource, expectedID, part.AccessoryID)
	}
	return nil
}

func (v accessoryIdentityValidator) candidateSources(part preview3DPartEntry, partSource string) map[string]struct{} {
	sources := make(map[string]struct{}, 3)
	if v.originalIDBySource[partSource] > 0 {
		sources[partSource] = struct{}{}
	}
	if source := v.sourceByFamily[preview3DAccessoryFamily(part)]; source != "" {
		sources[source] = struct{}{}
	}
	if source := v.sourceByGroupSlot[preview3DAccessoryGroupSlot(part)]; source != "" {
		sources[source] = struct{}{}
	}
	return sources
}

func missingAccessoryIdentityError(partSource string) error {
	if partSource != "" {
		return fmt.Errorf("3d preview registry accessory identity is invalid: source %s has no accessoryId", partSource)
	}
	return nil
}

func onlyAccessorySource(sources map[string]struct{}) string {
	for source := range sources {
		return source
	}
	return ""
}

func setMinimumPositive(values map[string]int, key string, candidate int) {
	if candidate <= 0 {
		return
	}
	if current := values[key]; current == 0 || candidate < current {
		values[key] = candidate
	}
}

func preview3DAccessoryFamily(part preview3DPartEntry) string {
	return fmt.Sprintf("%d|%s|%s", part.Costume3DGroupID, strings.TrimSpace(part.Unit), preview3DPartSlot(part))
}

func preview3DAccessoryGroupSlot(part preview3DPartEntry) string {
	return fmt.Sprintf("group|%d|%s", part.Costume3DGroupID, preview3DPartSlot(part))
}

func preview3DAccessorySourceIdentity(source string) string {
	return "source|" + strings.TrimSpace(source)
}

func appendPreview3DHeadIdentity(imageID string, accessoryID int, packagePath string) string {
	if accessoryID > 0 {
		imageID += fmt.Sprintf("_a%d", accessoryID)
	}
	packagePath = strings.TrimSpace(packagePath)
	if packagePath != "" {
		sum := sha256.Sum256([]byte(packagePath))
		imageID += "_s" + hex.EncodeToString(sum[:])[:10]
	}
	return imageID
}

func (r *preview3DRegistry) accessoryID(part preview3DPartEntry, byIdentity map[string]int) int {
	if r != nil && r.partRegistryVersion >= 2 {
		return part.AccessoryID
	}
	directID := byIdentity[preview3DAccessorySourceIdentity(part.BaseSourceKey)]
	familyID := byIdentity[preview3DAccessoryFamily(part)]
	groupSlotID := byIdentity[preview3DAccessoryGroupSlot(part)]
	ids := make(map[int]struct{}, 3)
	for _, id := range []int{directID, familyID, groupSlotID} {
		if id > 0 {
			ids[id] = struct{}{}
		}
	}
	if len(ids) != 1 {
		return 0
	}
	for id := range ids {
		return id
	}
	return 0
}
