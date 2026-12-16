package region

import (
	"errors"
	"strings"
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
