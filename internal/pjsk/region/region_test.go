package region

import (
	"errors"
	"testing"
)

func TestParseAcceptsGameRegions(t *testing.T) {
	cases := map[string]Value{
		"jp":   JP,
		"EN":   EN,
		" tw ": TW,
		"Kr":   KR,
		"cn\n": CN,
		"Kr":   KR, // Kelvin sign lower-cases to "k"; the canonical constant is returned.
	}
	for input, want := range cases {
		got, err := Parse(input)
		if err != nil || got != want {
			t.Errorf("Parse(%q) = %q, %v; want %q", input, got, err, want)
		}
	}
}

func TestParseRejectsEverythingElse(t *testing.T) {
	for _, input := range []string{
		"",
		"   ",
		"xx",
		"jpn",
		"jp/../x",
		"jp?x=1",
		"jp#",
		"jp/",
		"/jp",
		"j p",
		"jp%2F..",
		"..",
		"ｊｐ",
	} {
		got, err := Parse(input)
		if !errors.Is(err, ErrInvalid) || got != Unknown {
			t.Errorf("Parse(%q) = %q, %v; want ErrInvalid", input, got, err)
		}
	}
}

func TestCutCommandPrefix(t *testing.T) {
	cases := []struct {
		trigger    string
		allowed    []Value
		wantRegion Value
		wantRest   string
		wantOK     bool
	}{
		{trigger: "/jpsk", wantRegion: JP, wantRest: "/sk", wantOK: true},
		{trigger: "/JPsk", wantRegion: JP, wantRest: "/sk", wantOK: true},
		{trigger: "/Cn查卡 1", wantRegion: CN, wantRest: "/查卡 1", wantOK: true},
		{trigger: "  /tw", wantRegion: TW, wantRest: "/", wantOK: true},
		{trigger: "/EN/music", wantRegion: EN, wantRest: "//music", wantOK: true},
		{trigger: "/Kr生日", wantRegion: KR, wantRest: "/生日", wantOK: true}, // Kelvin sign, as the registry trie folds it.
		{trigger: "/kr 生日提醒", wantRegion: KR, wantRest: "/ 生日提醒", wantOK: true},
		{trigger: "/cnsk", allowed: []Value{JP, TW}, wantRest: "/cnsk"},
		{trigger: "/twsk", allowed: []Value{JP, TW}, wantRegion: TW, wantRest: "/sk", wantOK: true},
		{trigger: "/sk", wantRest: "/sk"},
		{trigger: "/j", wantRest: "/j"},
		{trigger: "jpsk", wantRest: "jpsk"},
		{trigger: "", wantRest: ""},
		{trigger: "/ｊｐsk", wantRest: "/ｊｐsk"},
	}
	for _, tc := range cases {
		region, rest, ok := CutCommandPrefix(tc.trigger, tc.allowed...)
		if region != tc.wantRegion || rest != tc.wantRest || ok != tc.wantOK {
			t.Errorf("CutCommandPrefix(%q, %v) = %q, %q, %v; want %q, %q, %v",
				tc.trigger, tc.allowed, region, rest, ok, tc.wantRegion, tc.wantRest, tc.wantOK)
		}
	}
}
