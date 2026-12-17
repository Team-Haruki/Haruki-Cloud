package common

import "testing"

func TestDefaultNicknameKeysAreNormalized(t *testing.T) {
	// LookupDefaultNickname indexes the table directly, which is only
	// equivalent to normalizing every key if the keys are stored normalized.
	for key, characterID := range defaultNicknames {
		if NormalizeNicknameQuery(key) != key {
			t.Errorf("nickname key %q is not normalized", key)
		}
		if characterID <= 0 {
			t.Errorf("nickname %q maps to %d", key, characterID)
		}
	}
}

func TestDefaultNicknamesReturnsACopy(t *testing.T) {
	first := DefaultNicknames()
	if len(first) != len(defaultNicknames) {
		t.Fatalf("copy has %d entries, table has %d", len(first), len(defaultNicknames))
	}
	first["miku"] = 99
	delete(first, "ick")
	if id, ok := LookupDefaultNickname("miku"); !ok || id != 21 {
		t.Fatalf("mutating the copy changed the table: miku = %d, %v", id, ok)
	}
	if _, ok := DefaultNicknames()["ick"]; !ok {
		t.Fatal("deleting from the copy changed the table")
	}
}

func TestLookupDefaultNickname(t *testing.T) {
	for query, want := range map[string]int{
		"MIKU":     21,
		" mi ku ":  21,
		"初音ミク":     21,
		"天馬咲希":     2,
		"":         0,
		"   ":      0,
		"nobodyxx": 0,
	} {
		got, ok := LookupDefaultNickname(query)
		if got != want || ok != (want > 0) {
			t.Errorf("LookupDefaultNickname(%q) = %d, %v; want %d", query, got, ok, want)
		}
	}
}
