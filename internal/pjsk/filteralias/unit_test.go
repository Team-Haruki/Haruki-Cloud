package filteralias

import "testing"

func TestNormalizeUnit(t *testing.T) {
	for raw, want := range map[string]string{
		"light_sound_club":          "light_sound",
		" More_More_Jump ":          "idol",
		"vivid_bad_squad":           "street",
		"wonderlands_x_showtime":    "theme_park",
		"25_ji_night_cord_de":       "school_refusal",
		"light_sound":               "light_sound",
		"PIAPRO":                    "piapro",
		"":                          "",
		"any":                       "any",
		"mmj":                       "mmj",
		"  something_else_entirely": "something_else_entirely",
	} {
		if got := NormalizeUnit(raw); got != want {
			t.Errorf("NormalizeUnit(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestIsUnitAndGameNamesAgreeWithAliasTable(t *testing.T) {
	units := UnitMap()
	for long, canonical := range gameUnitNames {
		if !IsUnit(canonical) {
			t.Errorf("game unit %q maps to non-canonical %q", long, canonical)
		}
		if units[long] != canonical {
			t.Errorf("alias table maps %q to %q, NormalizeUnit to %q", long, units[long], canonical)
		}
	}
	for _, key := range []string{"light_sound", "idol", "street", "theme_park", "school_refusal", "piapro"} {
		if !IsUnit(key) {
			t.Errorf("IsUnit(%q) = false", key)
		}
	}
	for _, key := range []string{"", "light_sound_club", "mmj", "LIGHT_SOUND"} {
		if IsUnit(key) {
			t.Errorf("IsUnit(%q) = true", key)
		}
	}
}
