package assets

import "haruki-cloud/internal/pjsk/filteralias"

// UnitIconFilename returns the static icon name ("icon_idol") for a unit
// key or long game unit name, or "" when unit names no unit.
func UnitIconFilename(unit string) string {
	key := filteralias.NormalizeUnit(unit)
	if !filteralias.IsUnit(key) {
		return ""
	}
	return "icon_" + key
}
