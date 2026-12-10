package sklayout

import "testing"

func TestNormalizeAcceptsCodesAndAliases(t *testing.T) {
	for input, want := range map[string]string{
		"classic":   Classic,
		" Classic ": Classic,
		"old":       Classic,
		"旧":         Classic,
		"旧版":        Classic,
		"经典":        Classic,
		"rich":      Rich,
		"RICH":      Rich,
		"New":       Rich,
		"新":         Rich,
		"新版":        Rich,
		"":          "",
		"card":      "",
		"black":     "",
	} {
		if got := Normalize(input); got != want {
			t.Fatalf("Normalize(%q) = %q, want %q", input, got, want)
		}
	}
	if Default != Rich {
		t.Fatalf("users who chose no layout get the rich one, got %q", Default)
	}
}
