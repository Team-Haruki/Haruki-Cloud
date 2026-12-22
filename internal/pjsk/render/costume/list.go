package costume

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/masterdata"
)

func (c *Controller) BuildCostumeListRequest(query ListQuery) (*drawing.CostumeListRequest, error) {
	region, source, err := c.resolveSource(query.Region)
	if err != nil {
		return nil, err
	}
	parsed, err := normalizeListQuery(query)
	if err != nil {
		return nil, err
	}
	filter, err := c.buildFilter(parsed)
	if err != nil {
		return nil, err
	}
	if parsed.Character3DID > 0 && (parsed.PartType == "head" || parsed.PartType == "hair") {
		filter.CharacterID = 0
		filter.CharacterIDs = nil
	}
	filter.ColorID = 1
	items, err := source.FilterCostumes(filter)
	if err != nil {
		return nil, err
	}
	build := &costumeListBuild{
		controller:        c,
		region:            region,
		source:            source,
		query:             parsed,
		filter:            filter,
		items:             items,
		accessoryListMode: parsed.PartType == "head",
		mixedListMode:     parsed.PartType == "" && c.preview3D != nil,
	}
	if err := build.prepareItems(); err != nil {
		return nil, err
	}
	if err := build.applyAccessoryIDFilter(); err != nil {
		return nil, err
	}
	page := build.paginate()
	costumes, err := build.costumes(page)
	if err != nil {
		return nil, err
	}
	return &drawing.CostumeListRequest{
		Region:      region.String(),
		Title:       buildListTitle(parsed),
		Page:        page.number,
		PageSize:    page.size,
		Total:       page.total,
		TotalPages:  page.totalPages,
		FilterLabel: buildFilterLabel(parsed),
		Costumes:    costumes,
	}, nil
}

type costumeListBuild struct {
	controller        *Controller
	region            renderregion.Value
	source            DataSource
	query             ListQuery
	filter            Filter
	items             []*masterdata.Costume3d
	hairIDs           map[int]int
	accessoryItems    []costumeAccessoryListItem
	accessoryListMode bool
	mixedListMode     bool
}

type costumeListPage struct {
	number         int
	size           int
	total          int
	totalPages     int
	items          []*masterdata.Costume3d
	accessoryItems []costumeAccessoryListItem
}

func (b *costumeListBuild) prepareItems() error {
	switch {
	case b.query.PartType == "hair" && b.query.Character3DID > 0:
		return b.prepareHairItems()
	case b.query.PartType == "head":
		return b.prepareAccessoryItems()
	case b.mixedListMode:
		return b.prepareMixedItems()
	default:
		sortCostumesForDisplay(b.items)
		return nil
	}
}

func (b *costumeListBuild) prepareHairItems() error {
	if b.controller.preview3D == nil {
		return errPreview3DDisabled
	}
	hairIDs, err := b.controller.preview3D.HairIDsForRole(b.controller.contextOrBackground(), b.region.String(), b.query.Character3DID)
	if err != nil {
		return err
	}
	b.hairIDs = hairIDs
	filtered := b.items[:0]
	for _, item := range b.items {
		if item != nil && hairIDs[item.ID] > 0 {
			filtered = append(filtered, item)
		}
	}
	b.items = filtered
	sort.Slice(b.items, func(i, j int) bool { return hairIDs[b.items[i].ID] < hairIDs[b.items[j].ID] })
	return nil
}

func (b *costumeListBuild) prepareAccessoryItems() error {
	if b.controller.preview3D == nil {
		return errPreview3DDisabled
	}
	catalog, err := b.controller.preview3D.AccessoryCatalog(b.controller.contextOrBackground(), b.region.String(), b.query.Character3DID)
	if err != nil {
		return err
	}
	b.accessoryItems = buildCostumeAccessoryListItems(b.source, b.items, catalog, b.query.Character3DID > 0)
	return nil
}

func (b *costumeListBuild) prepareMixedItems() error {
	baseItems, headItems, hairItems := splitCostumeListItems(b.items)
	if b.query.Character3DID > 0 {
		var err error
		headItems, hairItems, b.hairIDs, err = b.roleComponentItems()
		if err != nil {
			return err
		}
	}
	catalog, err := b.controller.preview3D.AccessoryCatalog(b.controller.contextOrBackground(), b.region.String(), b.query.Character3DID)
	if err != nil {
		return err
	}
	b.accessoryItems = b.composeMixedItems(baseItems, headItems, hairItems, catalog)
	sortCostumeLogicalListItems(b.accessoryItems)
	return nil
}

func splitCostumeListItems(items []*masterdata.Costume3d) (base, head, hair []*masterdata.Costume3d) {
	base = make([]*masterdata.Costume3d, 0, len(items))
	for _, item := range items {
		if item == nil {
			continue
		}
		switch item.PartType {
		case "head":
			head = append(head, item)
		case "hair":
			hair = append(hair, item)
		default:
			base = append(base, item)
		}
	}
	return base, head, hair
}

func (b *costumeListBuild) roleComponentItems() ([]*masterdata.Costume3d, []*masterdata.Costume3d, map[int]int, error) {
	filter := b.filter
	filter.CharacterID = 0
	filter.CharacterIDs = nil
	filter.PartType = "head"
	headItems, err := b.source.FilterCostumes(filter)
	if err != nil {
		return nil, nil, nil, err
	}
	filter.PartType = "hair"
	hairItems, err := b.source.FilterCostumes(filter)
	if err != nil {
		return nil, nil, nil, err
	}
	hairIDs, err := b.controller.preview3D.HairIDsForRole(b.controller.contextOrBackground(), b.region.String(), b.query.Character3DID)
	return headItems, hairItems, hairIDs, err
}

func (b *costumeListBuild) composeMixedItems(baseItems, headItems, hairItems []*masterdata.Costume3d, catalog []preview3DAccessoryCatalogEntry) []costumeAccessoryListItem {
	items := make([]costumeAccessoryListItem, 0, len(baseItems)+len(hairItems)+len(catalog))
	for _, item := range baseItems {
		items = append(items, costumeAccessoryListItem{costume: item})
	}
	for _, item := range hairItems {
		if b.query.Character3DID == 0 || b.hairIDs[item.ID] > 0 {
			items = append(items, costumeAccessoryListItem{costume: item})
		}
	}
	return append(items, buildCostumeAccessoryListItems(b.source, headItems, catalog, b.query.Character3DID > 0)...)
}

func (b *costumeListBuild) applyAccessoryIDFilter() error {
	if len(b.query.AccessoryIDs) == 0 {
		return nil
	}
	if !b.accessoryListMode {
		return fmt.Errorf("accessory id filter requires an accessory list")
	}
	allowed := positiveIntSet(b.query.AccessoryIDs)
	filtered := b.accessoryItems[:0]
	for _, item := range b.accessoryItems {
		if _, ok := allowed[item.accessoryID]; ok {
			filtered = append(filtered, item)
		}
	}
	b.accessoryItems = filtered
	return nil
}

func positiveIntSet(values []int) map[int]struct{} {
	result := make(map[int]struct{}, len(values))
	for _, value := range values {
		if value > 0 {
			result[value] = struct{}{}
		}
	}
	return result
}

func (b *costumeListBuild) paginate() costumeListPage {
	pageSize := boundedCostumePageSize(b.query.PageSize)
	pageNumber := b.query.Page
	if pageNumber <= 0 {
		pageNumber = 1
	}
	page := costumeListPage{number: pageNumber, size: pageSize, total: len(b.items)}
	switch {
	case b.accessoryListMode:
		page.total = len(b.accessoryItems)
		page.accessoryItems, page.totalPages = paginateCostumeAccessoryListItems(b.accessoryItems, pageSize, pageNumber)
		page.items = costumeItemsFromAccessoryItems(page.accessoryItems)
	case b.mixedListMode:
		page.total = len(b.accessoryItems)
		page.accessoryItems, page.totalPages = paginateCostumeLogicalListItems(b.accessoryItems, b.query, pageSize, pageNumber)
		page.items = costumeItemsFromAccessoryItems(page.accessoryItems)
	default:
		page.items, page.totalPages = paginateCostumeListItems(b.items, b.query, pageSize, pageNumber)
	}
	if page.number > page.totalPages {
		page.number = page.totalPages
	}
	return page
}

func boundedCostumePageSize(pageSize int) int {
	if pageSize <= 0 {
		return DefaultPageSize
	}
	if pageSize > MaxPageSize {
		return MaxPageSize
	}
	return pageSize
}

func costumeItemsFromAccessoryItems(items []costumeAccessoryListItem) []*masterdata.Costume3d {
	result := make([]*masterdata.Costume3d, 0, len(items))
	for _, item := range items {
		result = append(result, item.costume)
	}
	return result
}

func (b *costumeListBuild) costumes(page costumeListPage) ([]drawing.CostumeBasic, error) {
	sourceCards, err := b.controller.sourceCardsForCostumes(b.source, page.items)
	if err != nil {
		return nil, err
	}
	costumes := make([]drawing.CostumeBasic, 0, len(page.items))
	for index, item := range page.items {
		costumes = append(costumes, b.costumeBasic(item, pageAccessoryItem(page.accessoryItems, index), sourceCards))
	}
	return costumes, nil
}

func pageAccessoryItem(items []costumeAccessoryListItem, index int) *costumeAccessoryListItem {
	if index < 0 || index >= len(items) {
		return nil
	}
	return &items[index]
}

func (b *costumeListBuild) costumeBasic(item *masterdata.Costume3d, accessoryItem *costumeAccessoryListItem, sourceCards map[int][]int) drawing.CostumeBasic {
	basic := b.controller.buildCostumeBasic(b.region, b.source, item, nil, sourceCards)
	if b.hairIDs[item.ID] > 0 {
		basic.HairID = b.hairIDs[item.ID]
		b.applyRole(&basic)
	}
	if accessoryItem != nil {
		if accessoryItem.accessoryID > 0 {
			basic.AccessoryID = accessoryItem.accessoryID
			basic.Character3DIDs = append([]int(nil), accessoryItem.character3DIDs...)
		}
		if b.query.Character3DID > 0 {
			b.applyRole(&basic)
		}
	}
	return basic
}

func (b *costumeListBuild) applyRole(basic *drawing.CostumeBasic) {
	basic.Character3DID = b.query.Character3DID
	basic.Character3DIDs = []int{b.query.Character3DID}
	b.controller.apply3DRoleToCostumeBasic(b.source, basic, b.query.Character3DID)
}

func paginateCostumeListItems(items []*masterdata.Costume3d, query ListQuery, pageSize int, page int) ([]*masterdata.Costume3d, int) {
	totalPages := 1
	if len(items) > 0 {
		totalPages = (len(items) + pageSize - 1) / pageSize
	}
	if page > totalPages {
		page = totalPages
	}
	if page <= 0 {
		page = 1
	}
	if shouldBalanceCostumeListByPart(query) {
		return paginateCostumeListItemsByPart(items, pageSize, page), totalPages
	}
	start := (page - 1) * pageSize
	if start > len(items) {
		start = len(items)
	}
	end := start + pageSize
	if end > len(items) {
		end = len(items)
	}
	return items[start:end], totalPages
}

type costumeAccessoryListItem struct {
	costume        *masterdata.Costume3d
	accessoryID    int
	character3DIDs []int
}

func buildCostumeAccessoryListItems(source DataSource, items []*masterdata.Costume3d, catalog []preview3DAccessoryCatalogEntry, useRegistryRepresentative bool) []costumeAccessoryListItem {
	byRawID := costumeItemsByID(items)
	result := make([]costumeAccessoryListItem, 0, len(catalog))
	for _, entry := range catalog {
		matched := firstCostumeItemByID(byRawID, entry.Costume3DIDs)
		if matched == nil {
			continue
		}
		result = append(result, costumeAccessoryListItem{
			costume:        resolveCostumeAccessoryRepresentative(source, byRawID, entry.RepresentativeCostume3DID, matched, useRegistryRepresentative),
			accessoryID:    entry.AccessoryID,
			character3DIDs: append([]int(nil), entry.Character3DIDs...),
		})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].accessoryID < result[j].accessoryID })
	return result
}

func costumeItemsByID(items []*masterdata.Costume3d) map[int]*masterdata.Costume3d {
	byID := make(map[int]*masterdata.Costume3d, len(items))
	for _, item := range items {
		if item != nil {
			byID[item.ID] = item
		}
	}
	return byID
}

func firstCostumeItemByID(items map[int]*masterdata.Costume3d, ids []int) *masterdata.Costume3d {
	for _, id := range ids {
		if item := items[id]; item != nil {
			return item
		}
	}
	return nil
}

func resolveCostumeAccessoryRepresentative(source DataSource, items map[int]*masterdata.Costume3d, representativeID int, fallback *masterdata.Costume3d, useRegistry bool) *masterdata.Costume3d {
	if representative := items[representativeID]; representative != nil {
		return representative
	}
	if useRegistry && source != nil {
		if representative, _ := source.GetCostumeByID(representativeID); representative != nil {
			return representative
		}
	}
	return fallback
}

func paginateCostumeAccessoryListItems(items []costumeAccessoryListItem, pageSize int, page int) ([]costumeAccessoryListItem, int) {
	totalPages := 1
	if len(items) > 0 {
		totalPages = (len(items) + pageSize - 1) / pageSize
	}
	if page > totalPages {
		page = totalPages
	}
	if page <= 0 {
		page = 1
	}
	start := (page - 1) * pageSize
	end := min(start+pageSize, len(items))
	return items[start:end], totalPages
}

func sortCostumeLogicalListItems(items []costumeAccessoryListItem) {
	sort.SliceStable(items, func(i, j int) bool {
		left := items[i]
		right := items[j]
		leftTime := costumeSortTime(left.costume)
		rightTime := costumeSortTime(right.costume)
		if leftTime != rightTime {
			return leftTime > rightTime
		}
		if left.costume.Seq != right.costume.Seq {
			return left.costume.Seq > right.costume.Seq
		}
		if left.costume.ID != right.costume.ID {
			return left.costume.ID > right.costume.ID
		}
		return left.accessoryID < right.accessoryID
	})
}

func paginateCostumeLogicalListItems(items []costumeAccessoryListItem, query ListQuery, pageSize int, page int) ([]costumeAccessoryListItem, int) {
	totalPages := 1
	if len(items) > 0 {
		totalPages = (len(items) + pageSize - 1) / pageSize
	}
	if page > totalPages {
		page = totalPages
	}
	if page <= 0 {
		page = 1
	}
	if shouldBalanceCostumeListByPart(query) {
		return paginateCostumeLogicalListItemsByPart(items, pageSize, page), totalPages
	}
	start := (page - 1) * pageSize
	end := min(start+pageSize, len(items))
	return items[start:end], totalPages
}

func paginateCostumeLogicalListItemsByPart(items []costumeAccessoryListItem, pageSize int, page int) []costumeAccessoryListItem {
	return paginateCostumeItemsByPart(items, pageSize, page, func(item costumeAccessoryListItem) (string, bool) {
		if item.costume == nil {
			return "", false
		}
		return item.costume.PartType, true
	})
}

func shouldBalanceCostumeListByPart(query ListQuery) bool {
	return strings.TrimSpace(query.PartType) == "" && (strings.TrimSpace(query.Character) != "" || query.Character3DID > 0)
}

func paginateCostumeListItemsByPart(items []*masterdata.Costume3d, pageSize int, page int) []*masterdata.Costume3d {
	return paginateCostumeItemsByPart(items, pageSize, page, func(item *masterdata.Costume3d) (string, bool) {
		if item == nil {
			return "", false
		}
		return item.PartType, true
	})
}

func paginateCostumeItemsByPart[T any](items []T, pageSize int, page int, partFor func(T) (string, bool)) []T {
	groups, encountered := groupCostumeItemsByPart(items, partFor)
	ordered := orderedCostumePartTypes(groups, encountered)
	offsets := make(map[string]int, len(groups))
	var current []T
	for currentPage := 1; currentPage <= page; currentPage++ {
		current = buildBalancedCostumePage(groups, ordered, offsets, pageSize)
	}
	return current
}

func groupCostumeItemsByPart[T any](items []T, partFor func(T) (string, bool)) (map[string][]T, []string) {
	groups := make(map[string][]T)
	encountered := make([]string, 0, len(costumePartOrder))
	seen := make(map[string]struct{})
	for _, item := range items {
		partType, ok := partFor(item)
		if !ok {
			continue
		}
		partType = strings.TrimSpace(partType)
		groups[partType] = append(groups[partType], item)
		if _, known := seen[partType]; !known {
			seen[partType] = struct{}{}
			encountered = append(encountered, partType)
		}
	}
	return groups, encountered
}

func orderedCostumePartTypes[T any](groups map[string][]T, encountered []string) []string {
	ordered := make([]string, 0, len(encountered))
	for _, partType := range costumePartOrder {
		if len(groups[partType]) > 0 {
			ordered = append(ordered, partType)
		}
	}
	for _, partType := range encountered {
		if !slices.Contains(ordered, partType) {
			ordered = append(ordered, partType)
		}
	}
	return ordered
}

func buildBalancedCostumePage[T any](groups map[string][]T, ordered []string, offsets map[string]int, pageSize int) []T {
	current := make([]T, 0, pageSize)
	for len(current) < pageSize {
		previousLength := len(current)
		current = appendCostumePartRound(current, groups, ordered, offsets, pageSize)
		if len(current) == previousLength {
			break
		}
	}
	return current
}

func appendCostumePartRound[T any](current []T, groups map[string][]T, ordered []string, offsets map[string]int, pageSize int) []T {
	for _, partType := range ordered {
		if len(current) >= pageSize {
			break
		}
		group := groups[partType]
		index := offsets[partType]
		if index >= len(group) {
			continue
		}
		current = append(current, group[index])
		offsets[partType] = index + 1
	}
	return current
}
