package costume

import (
	"strconv"
	"strings"

	"haruki-cloud/internal/i18n"
	rendercard "haruki-cloud/internal/pjsk/render/card"
	"haruki-cloud/utils/usererror"
)

func ParseNamedLookupQuery(raw string, partType string) (Query, bool, error) {
	partType, ok := normalizePartType(partType)
	if !ok {
		return Query{}, false, usererror.Invalid(i18n.M("costume.query.type_invalid"))
	}
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) == 0 {
		return Query{}, false, nil
	}
	state := namedLookupParseState{nameFields: make([]string, 0, len(fields))}
	for index := 0; index < len(fields); index++ {
		consumed, err := state.apply(fields, index)
		if err != nil {
			return Query{}, true, err
		}
		index += consumed
	}
	return state.finish(partType)
}

type namedLookupParseState struct {
	nameFields []string
	roleID     int
	roleSet    bool
	roleAlias  character3DAliasSelection
}

func (s *namedLookupParseState) apply(fields []string, index int) (int, error) {
	token := fields[index]
	lower := strings.ToLower(strings.TrimSpace(token))
	if label, id, ok := parseComboLabeledID(lower); ok && label == "role" {
		return 0, s.setRole(id)
	}
	if label, ok := normalizeComboLabel(lower); ok && label == "role" {
		if index+1 >= len(fields) {
			return 0, usererror.Invalid(i18n.M("costume.query.character_id_required"))
		}
		return 1, s.setRoleToken(fields[index+1])
	}
	s.nameFields = append(s.nameFields, token)
	return 0, nil
}

func (s *namedLookupParseState) setRole(id int) error {
	if s.roleSet {
		return usererror.Invalid(i18n.M("costume.query.duplicate_character_id"))
	}
	s.roleID = id
	s.roleSet = true
	return nil
}

func (s *namedLookupParseState) setRoleToken(token string) error {
	if id, ok := ParseExplicitCostumeID(token); ok {
		return s.setRole(id)
	}
	if characterID, ok := parseCharacter3DAliasToken(token); ok {
		return s.roleAlias.setCharacter(characterID)
	}
	return usererror.Invalid(i18n.M("costume.query.character_required"))
}

func (s *namedLookupParseState) finish(partType string) (Query, bool, error) {
	s.applyMikuUnitSuffix()
	s.applyTrailingRole()
	if s.roleAlias.characterID != 0 {
		if err := s.roleAlias.apply(&s.roleID); err != nil {
			return Query{}, true, err
		}
		s.roleSet = true
	}
	if !s.roleSet {
		return Query{}, false, nil
	}
	if s.roleID < 1 || s.roleID > 31 {
		return Query{}, true, characterIDRangeError()
	}
	name := strings.TrimSpace(strings.Join(s.nameFields, " "))
	if name == "" {
		return Query{}, true, usererror.Misuse(i18n.M("costume.query.part_name_required"))
	}
	return Query{Query: name, ExpectedPartType: partType, Character3DID: s.roleID, ColorID: 1}, true, nil
}

func (s *namedLookupParseState) applyMikuUnitSuffix() {
	if s.roleAlias.characterID != 21 || len(s.nameFields) == 0 {
		return
	}
	last := len(s.nameFields) - 1
	if unit, ok := parseCostumeUnitAlias(s.nameFields[last]); ok {
		s.roleAlias.setUnit(unit)
		s.nameFields = s.nameFields[:last]
	}
}

func (s *namedLookupParseState) applyTrailingRole() {
	if s.roleSet || s.roleAlias.characterID != 0 || len(s.nameFields) == 0 {
		return
	}
	last := len(s.nameFields) - 1
	if characterID, ok := parseCharacter3DAliasToken(s.nameFields[last]); ok {
		_ = s.roleAlias.setCharacter(characterID)
		s.nameFields = s.nameFields[:last]
		return
	}
	s.applyTrailingMikuUnit(last)
}

func (s *namedLookupParseState) applyTrailingMikuUnit(last int) {
	if last <= 0 {
		return
	}
	unit, ok := parseCostumeUnitAlias(s.nameFields[last])
	if !ok {
		return
	}
	characterID, ok := parseCharacter3DAliasToken(s.nameFields[last-1])
	if !ok || characterID != 21 {
		return
	}
	_ = s.roleAlias.setCharacter(characterID)
	s.roleAlias.setUnit(unit)
	s.nameFields = s.nameFields[:last-1]
}

func ParseExplicitCostumeID(query string) (int, bool) {
	text := strings.TrimSpace(strings.ToLower(query))
	if text == "" {
		return 0, false
	}
	text = strings.TrimPrefix(text, "id")
	text = strings.TrimPrefix(text, "#")
	value, err := strconv.Atoi(strings.TrimSpace(text))
	if err != nil || value <= 0 {
		return 0, false
	}
	return value, true
}

func ParseLookupQuery(raw string, partType string) (Query, bool, error) {
	partType, ok := normalizePartType(partType)
	if !ok {
		return Query{}, false, usererror.Invalid(i18n.M("costume.query.type_invalid"))
	}
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) == 0 {
		return Query{}, false, nil
	}
	if !lookupQueryContainsComponentID(fields) {
		return Query{}, false, nil
	}
	state := lookupQueryParseState{
		query:    Query{Query: raw, ExpectedPartType: partType, ColorID: 1},
		partType: partType,
	}
	for _, token := range fields {
		handled, err := state.apply(token)
		if err != nil {
			return Query{}, true, err
		}
		if !handled && !state.recognized {
			return Query{}, false, nil
		}
		if !handled {
			return Query{}, true, usererror.BadParam(token, i18n.M("costume.query.unknown_param"))
		}
	}
	query, err := state.finish()
	return query, true, err
}

type lookupQueryParseState struct {
	query       Query
	partType    string
	recognized  bool
	colorSet    bool
	pendingRole bool
	roleAlias   character3DAliasSelection
}

func (s *lookupQueryParseState) apply(token string) (bool, error) {
	lower := strings.ToLower(strings.TrimSpace(token))
	if s.pendingRole {
		return true, s.applyPendingRole(lower)
	}
	if label, id, ok := parseComboLabeledID(lower); ok {
		s.recognized = true
		return true, s.applyLabeledID(label, id, token)
	}
	if label, ok := normalizeComboLabel(lower); ok && label == "role" {
		s.recognized = true
		s.pendingRole = true
		return true, nil
	}
	if characterID, ok := parseCharacter3DAliasToken(lower); ok {
		return true, s.roleAlias.setCharacter(characterID)
	}
	if id, ok := ParseExplicitCostumeID(lower); ok {
		s.recognized = true
		return true, s.applyNumericID(id)
	}
	if unit, ok := parseCostumeUnitAlias(lower); ok {
		s.roleAlias.setUnit(unit)
		return true, nil
	}
	return false, nil
}

func (s *lookupQueryParseState) applyPendingRole(token string) error {
	if characterID, ok := parseCharacter3DAliasToken(token); ok {
		s.pendingRole = false
		return s.roleAlias.setCharacter(characterID)
	}
	id, ok := ParseExplicitCostumeID(token)
	if !ok {
		return usererror.Invalid(i18n.M("costume.query.character_required"))
	}
	if s.query.Character3DID != 0 {
		return usererror.Invalid(i18n.M("costume.query.duplicate_character_id"))
	}
	s.query.Character3DID = id
	s.pendingRole = false
	return nil
}

func (s *lookupQueryParseState) applyLabeledID(label string, id int, original string) error {
	switch label {
	case "outfit":
		if s.partType != "body" || s.query.OutfitID != 0 {
			return usererror.Invalid(i18n.M("costume.query.part_param_conflict", i18n.Data{"Part": i18n.M("costume.part.outfit")}))
		}
		s.query.OutfitID = id
	case "accessory":
		if s.partType != "head" || s.query.AccessoryID != 0 {
			return usererror.Invalid(i18n.M("costume.query.part_param_conflict", i18n.Data{"Part": i18n.M("costume.part.accessory")}))
		}
		s.query.AccessoryID = id
	case "hair":
		if s.partType != "hair" || s.query.HairID != 0 {
			return usererror.Invalid(i18n.M("costume.query.part_param_conflict", i18n.Data{"Part": i18n.M("costume.part.hair")}))
		}
		s.query.HairID = id
	case "role":
		if s.query.Character3DID != 0 {
			return usererror.Invalid(i18n.M("costume.query.duplicate_character_id"))
		}
		s.query.Character3DID = id
	case "color", "outfit_color", "accessory_color":
		if s.colorSet {
			return usererror.Invalid(i18n.M("costume.query.duplicate_color_id"))
		}
		s.query.ColorID = id
		s.colorSet = true
	default:
		return usererror.BadParam(original, i18n.M("costume.query.param_not_accepted"))
	}
	return nil
}

func (s *lookupQueryParseState) applyNumericID(id int) error {
	if s.shortID() == 0 {
		s.setShortID(id)
		return nil
	}
	if s.query.Character3DID == 0 && s.roleAlias.characterID == 0 {
		s.query.Character3DID = id
		return nil
	}
	if !s.colorSet {
		s.query.ColorID = id
		s.colorSet = true
		return nil
	}
	return usererror.Invalid(i18n.M("costume.query.too_many_params"))
}

func (s *lookupQueryParseState) shortID() int {
	switch s.partType {
	case "head":
		return s.query.AccessoryID
	case "hair":
		return s.query.HairID
	default:
		return s.query.OutfitID
	}
}

func (s *lookupQueryParseState) setShortID(id int) {
	switch s.partType {
	case "head":
		s.query.AccessoryID = id
	case "hair":
		s.query.HairID = id
	default:
		s.query.OutfitID = id
	}
}

func (s *lookupQueryParseState) finish() (Query, error) {
	if s.pendingRole {
		return Query{}, usererror.Invalid(i18n.M("costume.query.character_required"))
	}
	if s.shortID() <= 0 {
		return Query{}, usererror.Misuse(i18n.M("costume.query.part_id_required", i18n.Data{"Part": partTypeLabel(s.partType)}))
	}
	if err := s.roleAlias.apply(&s.query.Character3DID); err != nil {
		return Query{}, err
	}
	if s.query.Character3DID < 1 || s.query.Character3DID > 31 {
		return Query{}, usererror.Misuse(i18n.M("costume.query.character_required"))
	}
	if s.query.ColorID < 1 || s.query.ColorID > 4 {
		return Query{}, usererror.Invalid(i18n.M("costume.query.color_id_range"))
	}
	return s.query, nil
}

func lookupQueryContainsComponentID(fields []string) bool {
	for _, token := range fields {
		token = strings.ToLower(strings.TrimSpace(token))
		if _, ok := ParseExplicitCostumeID(token); ok {
			return true
		}
		label, _, ok := parseComboLabeledID(token)
		if ok && (label == "outfit" || label == "accessory" || label == "hair") {
			return true
		}
	}
	return false
}

func parseComboLabeledID(token string) (string, int, bool) {
	labels := []string{
		"outfit_color", "costume_color", "服装颜色", "衣装颜色", //copylint:ignore 解析关键字
		"accessory_color", "饰品颜色", "头饰颜色", "配饰颜色", //copylint:ignore 解析关键字
		"character3d", "character", "角色模型", "角色", "角色id", //copylint:ignore 解析关键字
		"color", "颜色", "颜色id", //copylint:ignore 解析关键字
		"head_optional", "headoptional", "追加饰品", "可选饰品", //copylint:ignore 解析关键字
		"accessory", "accessories", "饰品", "头饰", "配饰", //copylint:ignore 解析关键字
		"hairstyle", "hair", "发型", "头发", //copylint:ignore 解析关键字
		"costume", "body", "衣装", "服装", "衣服", //copylint:ignore 解析关键字
	}
	for _, prefix := range labels {
		if !strings.HasPrefix(token, prefix) {
			continue
		}
		id, ok := ParseExplicitCostumeID(strings.TrimSpace(strings.TrimPrefix(token, prefix)))
		if !ok {
			continue
		}
		label, _ := normalizeComboLabel(prefix)
		return label, id, true
	}
	return "", 0, false
}

func normalizeComboLabel(token string) (string, bool) {
	switch strings.TrimSpace(strings.ToLower(token)) {
	case "character3d", "character", "角色模型", "角色", "角色id": //copylint:ignore 解析关键字
		return "role", true
	case "outfit_color", "costume_color", "服装颜色", "衣装颜色": //copylint:ignore 解析关键字
		return "outfit_color", true
	case "accessory_color", "饰品颜色", "头饰颜色", "配饰颜色": //copylint:ignore 解析关键字
		return "accessory_color", true
	case "color", "颜色", "颜色id": //copylint:ignore 解析关键字
		return "color", true
	case "body", "costume", "服装", "衣装", "衣服": //copylint:ignore 解析关键字
		return "outfit", true
	case "hair", "hairstyle", "发型", "头发": //copylint:ignore 解析关键字
		return "hair", true
	case "head", "accessory", "accessories", "饰品", "头饰", "配饰": //copylint:ignore 解析关键字
		return "accessory", true
	case "head_optional", "headoptional", "追加饰品", "可选饰品": //copylint:ignore 解析关键字
		return "accessory", true
	default:
		return "", false
	}
}

func normalizeListQuery(query ListQuery) (ListQuery, error) {
	fields := strings.Fields(query.Query)
	state := listQueryParseState{parsed: query, hasMikuAlias: listQueryHasMikuAlias(fields)}
	for _, token := range fields {
		if err := state.apply(token); err != nil {
			return ListQuery{}, err
		}
	}
	return state.finish(query)
}

type listQueryParseState struct {
	parsed       ListQuery
	keywords     []string
	partLocked   bool
	pendingRole  bool
	hasMikuAlias bool
	roleAlias    character3DAliasSelection
}

func listQueryHasMikuAlias(fields []string) bool {
	for _, token := range fields {
		if characterID, ok := parseCharacter3DAliasToken(token); ok && characterID == 21 {
			return true
		}
	}
	return false
}

func (s *listQueryParseState) apply(token string) error {
	lower := strings.ToLower(strings.TrimSpace(token))
	if lower == "" {
		return nil
	}
	if s.pendingRole {
		return s.applyPendingRole(lower)
	}
	if s.applyGenderPart(lower) || s.applyPage(lower) || s.applyPageSize(lower) || s.applyPart(lower) || s.applyGender(lower) {
		return nil
	}
	if handled, err := s.applyRole(lower); handled {
		return err
	}
	if value, err := strconv.Atoi(lower); err == nil && value > 0 && value <= 31 {
		s.parsed.Character = lower
		return nil
	}
	if unit, ok := parseCostumeUnitAlias(lower); ok && s.hasMikuAlias {
		s.roleAlias.setUnit(unit)
		return nil
	}
	s.keywords = append(s.keywords, token)
	return nil
}

func (s *listQueryParseState) applyPendingRole(token string) error {
	if characterID, ok := parseCharacter3DAliasToken(token); ok {
		s.pendingRole = false
		return s.roleAlias.setCharacter(characterID)
	}
	id, ok := ParseExplicitCostumeID(token)
	if !ok {
		return usererror.Invalid(i18n.M("costume.query.character_required"))
	}
	if s.parsed.Character3DID != 0 {
		return usererror.Invalid(i18n.M("costume.query.duplicate_character_id"))
	}
	s.parsed.Character3DID = id
	s.pendingRole = false
	return nil
}

func (s *listQueryParseState) applyGenderPart(token string) bool {
	gender, partType, ok := normalizeGenderPart(token)
	if !ok {
		return false
	}
	s.parsed.Gender = gender
	s.parsed.PartType = partType
	s.partLocked = true
	return true
}

func (s *listQueryParseState) applyPage(token string) bool {
	page, ok := parsePageToken(token)
	if ok {
		s.parsed.Page = page
	}
	return ok
}

func (s *listQueryParseState) applyPageSize(token string) bool {
	pageSize, ok := parsePageSizeToken(token)
	if ok {
		s.parsed.PageSize = pageSize
	}
	return ok
}

func (s *listQueryParseState) applyPart(token string) bool {
	partType, ok := normalizePartType(token)
	if !ok {
		return false
	}
	if !s.partLocked {
		s.parsed.PartType = partType
	}
	return true
}

func (s *listQueryParseState) applyGender(token string) bool {
	gender, ok := normalizeGender(token)
	if ok {
		s.parsed.Gender = gender
	}
	return ok
}

func (s *listQueryParseState) applyRole(token string) (bool, error) {
	if label, id, ok := parseComboLabeledID(token); ok && label == "role" {
		if s.parsed.Character3DID != 0 {
			return true, usererror.Invalid(i18n.M("costume.query.duplicate_character_id"))
		}
		s.parsed.Character3DID = id
		return true, nil
	}
	if label, ok := normalizeComboLabel(token); ok && label == "role" {
		s.pendingRole = true
		return true, nil
	}
	characterID, ok := parseCharacter3DAliasToken(token)
	if !ok {
		return false, nil
	}
	return true, s.roleAlias.setCharacter(characterID)
}

func (s *listQueryParseState) finish(query ListQuery) (ListQuery, error) {
	if s.pendingRole {
		return ListQuery{}, usererror.Invalid(i18n.M("costume.query.character_required"))
	}
	if s.roleAlias.characterID != 0 {
		if err := s.roleAlias.apply(&s.parsed.Character3DID); err != nil {
			return ListQuery{}, err
		}
	}
	s.applyExplicitFilters(query)
	if strings.TrimSpace(query.Keyword) != "" {
		s.keywords = append(s.keywords, query.Keyword)
	}
	s.parsed.Keyword = strings.TrimSpace(strings.Join(s.keywords, " "))
	return s.parsed, nil
}

func (s *listQueryParseState) applyExplicitFilters(query ListQuery) {
	if explicitPart, ok := normalizePartType(query.PartType); ok {
		s.parsed.PartType = explicitPart
	}
	if explicitGender, explicitPart, ok := normalizeGenderPart(query.Gender); ok {
		s.parsed.Gender = explicitGender
		if s.parsed.PartType == "" {
			s.parsed.PartType = explicitPart
		}
	} else if explicitGender, ok := normalizeGender(query.Gender); ok {
		s.parsed.Gender = explicitGender
	}
}

func parsePageToken(token string) (int, bool) {
	token = strings.TrimPrefix(token, "page")
	token = strings.TrimPrefix(token, "p")
	token = strings.TrimPrefix(token, "第") //copylint:ignore 解析关键字
	token = strings.TrimSuffix(token, "页") //copylint:ignore 解析关键字
	page, err := strconv.Atoi(token)
	if err != nil || page <= 0 {
		return 0, false
	}
	return page, true
}

func parsePageSizeToken(token string) (int, bool) {
	switch token {
	case "all", "full", "全部", "拉满": //copylint:ignore 解析关键字
		return MaxPageSize, true
	}
	for _, prefix := range []string{"pagesize", "size", "ps", "limit", "每页", "页大小"} { //copylint:ignore 解析关键字
		if strings.HasPrefix(token, prefix) {
			return parsePositiveBoundedInt(strings.TrimPrefix(token, prefix), MaxPageSize)
		}
	}
	for _, suffix := range []string{"条/页", "个/页", "项/页"} { //copylint:ignore 解析关键字
		if strings.HasSuffix(token, suffix) {
			return parsePositiveBoundedInt(strings.TrimSuffix(token, suffix), MaxPageSize)
		}
	}
	return 0, false
}

func parsePositiveBoundedInt(token string, maxValue int) (int, bool) {
	value, err := strconv.Atoi(strings.TrimSpace(token))
	if err != nil || value <= 0 {
		return 0, false
	}
	if maxValue > 0 && value > maxValue {
		value = maxValue
	}
	return value, true
}

func normalizePartType(token string) (string, bool) {
	switch token {
	case "body", "costume", "costumes", "衣装", "服装", "衣服", "服饰": //copylint:ignore 解析关键字
		return "body", true
	case "head", "accessory", "accessories", "饰品", "头饰", "配饰": //copylint:ignore 解析关键字
		return "head", true
	case "hair", "hairstyle", "发型", "头发": //copylint:ignore 解析关键字
		return "hair", true
	default:
		return "", false
	}
}

func normalizeGenderPart(token string) (string, string, bool) {
	switch token {
	case "男装", "男服装", "男衣装", "男衣服", "男性服装", "男性衣装": //copylint:ignore 解析关键字
		return "male", "body", true
	case "女装", "女服装", "女衣装", "女衣服", "女性服装", "女性衣装": //copylint:ignore 解析关键字
		return "female", "body", true
	case "男饰品", "男头饰", "男配饰", "男性饰品", "男性头饰": //copylint:ignore 解析关键字
		return "male", "head", true
	case "女饰品", "女头饰", "女配饰", "女性饰品", "女性头饰": //copylint:ignore 解析关键字
		return "female", "head", true
	case "男发型", "男头发", "男性发型": //copylint:ignore 解析关键字
		return "male", "hair", true
	case "女发型", "女头发", "女性发型": //copylint:ignore 解析关键字
		return "female", "hair", true
	default:
		return "", "", false
	}
}

func normalizeGender(token string) (string, bool) {
	switch token {
	case "male", "boy", "boys", "男", "男性": //copylint:ignore 解析关键字
		return "male", true
	case "female", "girl", "girls", "女", "女性": //copylint:ignore 解析关键字
		return "female", true
	case "secret", "其他": //copylint:ignore 解析关键字
		return "secret", true
	default:
		return "", false
	}
}

func characterIDsForGender(gender string) []int {
	switch strings.TrimSpace(gender) {
	case "male":
		return []int{11, 12, 13, 16, 23, 26}
	case "female":
		return []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 14, 15, 17, 18, 19, 20, 21, 22, 24, 25}
	case "secret":
		return []int{20}
	default:
		return nil
	}
}

func resolveCharacterID(query string) (int, bool) {
	text := strings.TrimSpace(query)
	if text == "" {
		return 0, false
	}
	if value, err := strconv.Atoi(text); err == nil && value > 0 && value <= 31 {
		return value, true
	}
	return rendercard.ResolveDefaultCharacterNickname(text)
}
