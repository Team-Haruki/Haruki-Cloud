package region

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Value string

const (
	Unknown Value = ""
	JP      Value = "jp"
	CN      Value = "cn"
	TW      Value = "tw"
	EN      Value = "en"
	KR      Value = "kr"
)

// gameRegions is every region Parse accepts. The two-letter codes share no
// prefix, so the order does not change what CutCommandPrefix finds.
var gameRegions = [...]Value{JP, CN, TW, EN, KR}

// ErrInvalid is returned by Parse for a value that is not one of the game
// regions.
var ErrInvalid = errors.New("region: not a supported game region")

// Normalize lower-cases and trims value. It does not check that the result
// is a game region; use Parse for any value that comes from a request.
func Normalize(value string) Value {
	return Value(strings.ToLower(strings.TrimSpace(value)))
}

// Parse returns the game region named by value, ignoring case and
// surrounding space. Anything other than jp, en, tw, kr or cn, the empty
// string included, is ErrInvalid. A region string that arrives from outside
// Cloud (a request body, a query parameter) goes through Parse before it can
// reach an upstream URL.
func Parse(value string) (Value, error) {
	switch normalized := Normalize(value); normalized {
	case JP:
		return JP, nil
	case EN:
		return EN, nil
	case TW:
		return TW, nil
	case KR:
		return KR, nil
	case CN:
		return CN, nil
	}
	return Unknown, ErrInvalid
}

func WithDefault(value Value) Value {
	normalized := Normalize(value.String())
	if normalized.IsZero() {
		return JP
	}
	return normalized
}

func (v Value) String() string {
	return string(v)
}

func (v Value) IsZero() bool {
	return v == Unknown
}

// CutCommandPrefix is the one parser for the "/<region>" prefix a command
// trigger may start with ("/jpsk", "/CN查卡", "/kr 生日提醒"). It reports the
// region and returns the trigger with the region code removed and the slash
// kept ("/jpsk" -> "/sk"). Leading space before the slash is ignored and the
// region code is matched without regard to case, rune by rune with
// unicode.ToLower, the same comparison the command registry uses to match
// triggers. allowed limits the regions considered; when it is empty every
// game region is.
//
// The bot API, the command handlers and the birthday-monitor parser all call
// this, so a prefix that one of them treats as an explicit region is one the
// others strip.
func CutCommandPrefix(trigger string, allowed ...Value) (Value, string, bool) {
	text := strings.TrimLeftFunc(trigger, unicode.IsSpace)
	afterSlash, ok := strings.CutPrefix(text, "/")
	if !ok {
		return Unknown, trigger, false
	}
	if len(allowed) == 0 {
		allowed = gameRegions[:]
	}
	for _, candidate := range allowed {
		if rest, ok := cutFoldedPrefix(afterSlash, candidate.String()); ok && !candidate.IsZero() {
			return candidate, "/" + rest, true
		}
	}
	return Unknown, trigger, false
}

// cutFoldedPrefix removes code from the start of text when the runes of text
// lower-case to it.
func cutFoldedPrefix(text, code string) (string, bool) {
	index := 0
	for _, want := range code {
		if index >= len(text) {
			return "", false
		}
		got, size := utf8.DecodeRuneInString(text[index:])
		if unicode.ToLower(got) != want {
			return "", false
		}
		index += size
	}
	return text[index:], true
}
