package costume

import (
	"fmt"
	"sort"
	"strings"

	"haruki-cloud/internal/i18n"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/masterdata"
	"haruki-cloud/utils/usererror"
)

func (c *Controller) resolveSingleCostumeByQuery(region renderregion.Value, source DataSource, query Query) (*masterdata.Costume3d, error) {
	lookup := singleCostumeLookup{controller: c, region: region, source: source, query: query}
	if err := lookup.prepare(); err != nil {
		return nil, err
	}
	if err := lookup.loadItems(); err != nil {
		return nil, err
	}
	if err := lookup.loadLogicalIDs(); err != nil {
		return nil, err
	}
	lookup.keepUsableItems()
	lookup.keepNameMatches()
	return lookup.resolve()
}

type singleCostumeLookup struct {
	controller *Controller
	region     renderregion.Value
	source     DataSource
	query      Query
	partType   string
	named      bool
	filter     Filter
	items      []*masterdata.Costume3d
	logicalIDs map[int][]int
}

func (s *singleCostumeLookup) prepare() error {
	lookup := ListQuery{Query: s.query.Query}
	s.partType, s.named = normalizePartType(s.query.ExpectedPartType)
	s.named = s.named && s.query.Character3DID > 0
	if s.named {
		lookup = ListQuery{PartType: s.partType, Character3DID: s.query.Character3DID, Keyword: strings.TrimSpace(s.query.Query)}
	}
	parsed, err := normalizeListQuery(lookup)
	if err != nil {
		return err
	}
	s.filter, err = s.controller.buildFilter(parsed)
	if err != nil {
		return err
	}
	s.adjustFilter()
	return nil
}

func (s *singleCostumeLookup) adjustFilter() {
	if s.named && (s.controller.preview3D != nil || s.partType == "head" || s.partType == "hair") {
		s.filter.CharacterID = 0
		s.filter.CharacterIDs = nil
	}
	s.filter.ColorID = normalizedCostumeColorID(s.query.ColorID)
	if !s.named {
		s.filter.Limit = 2
	}
}

func (s *singleCostumeLookup) loadItems() error {
	items, err := s.source.FilterCostumes(s.filter)
	s.items = items
	return err
}

func (s *singleCostumeLookup) loadLogicalIDs() error {
	s.logicalIDs = make(map[int][]int)
	if !s.named {
		return nil
	}
	if (s.partType == "head" || s.partType == "hair") && s.controller.preview3D == nil {
		return errPreview3DDisabled
	}
	if s.controller.preview3D == nil {
		return nil
	}
	return s.fetchLogicalIDs()
}

func (s *singleCostumeLookup) fetchLogicalIDs() error {
	switch s.partType {
	case "body":
		ids, err := s.controller.preview3D.OutfitIDsForRole(s.controller.contextOrBackground(), s.region.String(), s.query.Character3DID)
		s.logicalIDs = wrapCostumeLogicalIDs(ids)
		return err
	case "head":
		ids, err := s.controller.preview3D.AccessoryIDsForRole(s.controller.contextOrBackground(), s.region.String(), s.query.Character3DID)
		s.logicalIDs = ids
		return err
	case "hair":
		ids, err := s.controller.preview3D.HairIDsForRole(s.controller.contextOrBackground(), s.region.String(), s.query.Character3DID)
		s.logicalIDs = wrapCostumeLogicalIDs(ids)
		return err
	default:
		return nil
	}
}

func wrapCostumeLogicalIDs(ids map[int]int) map[int][]int {
	wrapped := make(map[int][]int, len(ids))
	for rawID, logicalID := range ids {
		wrapped[rawID] = []int{logicalID}
	}
	return wrapped
}

func (s *singleCostumeLookup) keepUsableItems() {
	if !s.named || len(s.logicalIDs) == 0 {
		return
	}
	usable := s.items[:0]
	for _, item := range s.items {
		if item != nil && len(s.logicalIDs[item.ID]) > 0 {
			usable = append(usable, item)
		}
	}
	s.items = usable
}

func (s *singleCostumeLookup) keepNameMatches() {
	if !s.named {
		return
	}
	needle := strings.TrimSpace(s.query.Query)
	nameMatches, exactMatches := matchCostumeNames(s.items, needle)
	s.items = nameMatches
	if len(exactMatches) > 0 {
		s.items = exactMatches
	}
}

func matchCostumeNames(items []*masterdata.Costume3d, needle string) ([]*masterdata.Costume3d, []*masterdata.Costume3d) {
	foldedNeedle := strings.ToLower(needle)
	nameMatches := items[:0]
	exactMatches := make([]*masterdata.Costume3d, 0, len(items))
	for _, item := range items {
		if item == nil || !strings.Contains(strings.ToLower(item.Name), foldedNeedle) {
			continue
		}
		nameMatches = append(nameMatches, item)
		if strings.EqualFold(strings.TrimSpace(item.Name), needle) {
			exactMatches = append(exactMatches, item)
		}
	}
	return nameMatches, exactMatches
}

func (s *singleCostumeLookup) resolve() (*masterdata.Costume3d, error) {
	if len(s.items) == 0 {
		return nil, s.noMatchError()
	}
	if s.named {
		return s.resolveNamed()
	}
	if len(s.items) > 1 {
		return nil, ambiguousCostumeError()
	}
	return s.items[0], nil
}

func (s *singleCostumeLookup) noMatchError() error {
	needle := strings.TrimSpace(s.query.Query)
	if s.named {
		return usererror.New(usererror.CodeNotFound, i18n.M("costume.part_name_not_found", i18n.Data{"UserCharacter": i18n.UserNumber(s.query.Character3DID), "Part": partTypeLabel(s.partType), "UserName": i18n.EchoQuery(needle)}))
	}
	return fmt.Errorf("no costume matched %q", needle)
}

func (s *singleCostumeLookup) resolveNamed() (*masterdata.Costume3d, error) {
	ids := s.uniqueLogicalIDs()
	if len(ids) == 1 && s.controller.preview3D != nil {
		return s.resolveLogicalID(ids[0])
	}
	if len(ids) > 1 {
		return nil, usererror.New(usererror.CodeAmbiguous, i18n.M("costume.part_name_ambiguous", i18n.Data{"UserCharacter": i18n.UserNumber(s.query.Character3DID), "Part": partTypeLabel(s.partType), "UserName": i18n.EchoQuery(s.query.Query), "IDs": joinCostumeIDs(ids)}))
	}
	if len(s.items) > 1 && len(ids) == 1 {
		sort.Slice(s.items, func(i, j int) bool { return s.items[i].ID < s.items[j].ID })
		return s.items[0], nil
	}
	if len(s.items) > 1 {
		return nil, ambiguousCostumeError()
	}
	return s.items[0], nil
}

func (s *singleCostumeLookup) uniqueLogicalIDs() []int {
	unique := make(map[int]struct{})
	for _, item := range s.items {
		for _, logicalID := range s.logicalIDsForItem(item) {
			if logicalID > 0 {
				unique[logicalID] = struct{}{}
			}
		}
	}
	ids := make([]int, 0, len(unique))
	for id := range unique {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	return ids
}

func (s *singleCostumeLookup) logicalIDsForItem(item *masterdata.Costume3d) []int {
	if s.partType == "body" && len(s.logicalIDs) == 0 {
		return []int{normalizedOutfitID(item)}
	}
	return s.logicalIDs[item.ID]
}

func (s *singleCostumeLookup) resolveLogicalID(logicalID int) (*masterdata.Costume3d, error) {
	rawID, err := s.rawCostumeID(logicalID)
	if err != nil {
		return nil, err
	}
	return s.source.GetCostumeByID(rawID)
}

func (s *singleCostumeLookup) rawCostumeID(logicalID int) (int, error) {
	switch s.partType {
	case "body":
		return s.controller.preview3D.OutfitCostume3DIDForRole(s.controller.contextOrBackground(), s.region.String(), logicalID, s.filter.ColorID, s.query.Character3DID)
	case "head":
		return s.controller.preview3D.AccessoryCostume3DIDForRole(s.controller.contextOrBackground(), s.region.String(), logicalID, s.filter.ColorID, s.query.Character3DID)
	case "hair":
		return s.controller.preview3D.HairCostume3DIDForRole(s.controller.contextOrBackground(), s.region.String(), logicalID, s.query.Character3DID)
	default:
		return 0, fmt.Errorf("unsupported costume part type %q", s.partType)
	}
}

func ambiguousCostumeError() error {
	return fmt.Errorf("matched multiple costumes; use costume list first and query by costume id")
}
