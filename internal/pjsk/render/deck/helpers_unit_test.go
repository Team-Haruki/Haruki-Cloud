package deck

import "testing"

func TestNormalizeRecommendUnitAcceptsOnlyCanonicalKeys(t *testing.T) {
	for raw, want := range map[string]string{
		" Idol ":           "idol",
		"school_refusal":   "school_refusal",
		"piapro":           "piapro",
		"light_sound_club": "",
		"mmj":              "",
		"":                 "",
	} {
		if got := normalizeRecommendUnit(raw); got != want {
			t.Errorf("normalizeRecommendUnit(%q) = %q, want %q", raw, got, want)
		}
	}
}
