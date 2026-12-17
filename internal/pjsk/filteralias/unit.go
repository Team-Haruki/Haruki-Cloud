package filteralias

import "strings"

// gameUnitNames maps the game's long unit identifiers, as masterdata spells
// them (gameCharacterUnits.unit, cards.supportUnit, area item targets), to
// the canonical unit keys Cloud uses everywhere else.
var gameUnitNames = map[string]string{
	"light_sound_club":       "light_sound",
	"more_more_jump":         "idol",
	"vivid_bad_squad":        "street",
	"wonderlands_x_showtime": "theme_park",
	"25_ji_night_cord_de":    "school_refusal",
}

var canonicalUnits = func() map[string]struct{} {
	keys := make(map[string]struct{}, len(unitGroups))
	for _, group := range unitGroups {
		keys[group.key] = struct{}{}
	}
	return keys
}()

// NormalizeUnit trims and lower-cases raw and maps a long game unit name to
// its canonical key ("more_more_jump" -> "idol"). Any other value, canonical
// or not, comes back trimmed and lower-cased. It does not resolve user
// aliases such as "mmj"; UnitMap holds those.
func NormalizeUnit(raw string) string {
	value := strings.ToLower(strings.TrimSpace(raw))
	if canonical, ok := gameUnitNames[value]; ok {
		return canonical
	}
	return value
}

// IsUnit reports whether key is one of the canonical unit keys
// (light_sound, idol, street, theme_park, school_refusal, piapro).
func IsUnit(key string) bool {
	_, ok := canonicalUnits[key]
	return ok
}
