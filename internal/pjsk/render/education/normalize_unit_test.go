package education

import "testing"

func TestNormalizeUnitMapsGameNamesAndAny(t *testing.T) {
	for raw, want := range map[string]string{
		"any":                 "",
		" ANY ":               "",
		"":                    "",
		"more_more_jump":      "idol",
		"25_ji_night_cord_de": "school_refusal",
		"Piapro":              "piapro",
	} {
		if got := normalizeUnit(raw); got != want {
			t.Errorf("normalizeUnit(%q) = %q, want %q", raw, got, want)
		}
	}
}
