package assets

import "testing"

func TestUnitIconFilename(t *testing.T) {
	for unit, want := range map[string]string{
		"light_sound":            "icon_light_sound",
		"light_sound_club":       "icon_light_sound",
		"more_more_jump":         "icon_idol",
		"street":                 "icon_street",
		"wonderlands_x_showtime": "icon_theme_park",
		"25_ji_night_cord_de":    "icon_school_refusal",
		"piapro":                 "icon_piapro",
		"":                       "",
		"none":                   "",
		"mmj":                    "",
	} {
		if got := UnitIconFilename(unit); got != want {
			t.Errorf("UnitIconFilename(%q) = %q, want %q", unit, got, want)
		}
	}
}
