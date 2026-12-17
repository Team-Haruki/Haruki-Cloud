package costume

import (
	"strings"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/pjsk/filteralias"
	rendercard "haruki-cloud/internal/pjsk/render/card"
	"haruki-cloud/utils/usererror"
)

var costumeUnitAliases = buildCostumeUnitAliases()

var mikuCharacter3DIDsByUnit = map[string]int{
	"piapro":         21,
	"idol":           22,
	"light_sound":    23,
	"street":         24,
	"theme_park":     25,
	"school_refusal": 26,
}

func characterIDFor3DRole(character3DID int) (int, bool) {
	switch {
	case character3DID >= 1 && character3DID <= 20:
		return character3DID, true
	case character3DID >= 21 && character3DID <= 26:
		return 21, true
	case character3DID >= 27 && character3DID <= 31:
		return character3DID - 5, true
	default:
		return 0, false
	}
}

func character3DIDsForCharacter(characterID int) []int {
	switch {
	case characterID >= 1 && characterID <= 20:
		return []int{characterID}
	case characterID == 21:
		return []int{21, 22, 23, 24, 25, 26}
	case characterID >= 22 && characterID <= 26:
		return []int{characterID + 5}
	default:
		return nil
	}
}

type character3DAliasSelection struct {
	characterID     int
	unit            string
	conflictingUnit bool
}

func (selection *character3DAliasSelection) setCharacter(characterID int) error {
	if selection.characterID != 0 {
		return usererror.Invalid(i18n.M("costume.query.duplicate_character"))
	}
	selection.characterID = characterID
	return nil
}

func (selection *character3DAliasSelection) setUnit(unit string) {
	if selection.unit != "" && selection.unit != unit {
		selection.conflictingUnit = true
		return
	}
	selection.unit = unit
}

func (selection character3DAliasSelection) apply(character3DID *int) error {
	resolved, ok, err := selection.resolve()
	if err != nil || !ok {
		return err
	}
	if *character3DID != 0 {
		return usererror.Invalid(i18n.M("costume.query.duplicate_character"))
	}
	*character3DID = resolved
	return nil
}

func (selection character3DAliasSelection) resolve() (int, bool, error) {
	switch {
	case selection.characterID == 0:
		return 0, false, nil
	case selection.characterID >= 1 && selection.characterID <= 20:
		return selection.characterID, true, nil
	case selection.characterID == 21:
		if selection.conflictingUnit {
			return 0, true, usererror.Invalid(i18n.M("costume.query.miku_one_unit"))
		}
		character3DID, ok := mikuCharacter3DIDsByUnit[selection.unit]
		if !ok {
			return 0, true, usererror.Misuse(i18n.M("costume.query.miku_unit_required"))
		}
		return character3DID, true, nil
	case selection.characterID >= 22 && selection.characterID <= 26:
		return selection.characterID + 5, true, nil
	default:
		return 0, true, usererror.Invalid(i18n.M("costume.query.character_unmapped"))
	}
}

func buildCostumeUnitAliases() map[string]string {
	aliases := filteralias.UnitMap()
	aliases["n25"] = "school_refusal"
	aliases["leo_need"] = "light_sound"
	aliases["wonderlands_showtime"] = "theme_park"
	aliases["virtual_singer"] = "piapro"
	return aliases
}

func parseCostumeUnitAlias(token string) (string, bool) {
	token = strings.TrimSpace(strings.ToLower(token))
	for _, prefix := range []string{"unit=", "unit:", "team=", "team:", "团队=", "团队:", "组合="} { //copylint:ignore 解析关键字
		if strings.HasPrefix(token, prefix) {
			token = strings.TrimSpace(strings.TrimPrefix(token, prefix))
			break
		}
	}
	unit, ok := costumeUnitAliases[token]
	return unit, ok
}

func parseCharacter3DAliasToken(token string) (int, bool) {
	token = strings.TrimSpace(strings.ToLower(token))
	if characterID, ok := rendercard.ResolveDefaultCharacterNickname(token); ok {
		return characterID, true
	}
	for _, prefix := range []string{"character3d", "character", "角色模型", "角色id", "角色"} { //copylint:ignore 解析关键字
		if !strings.HasPrefix(token, prefix) {
			continue
		}
		alias := strings.TrimSpace(strings.TrimPrefix(token, prefix))
		if alias == "" {
			return 0, false
		}
		return rendercard.ResolveDefaultCharacterNickname(alias)
	}
	return 0, false
}
