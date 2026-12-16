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
