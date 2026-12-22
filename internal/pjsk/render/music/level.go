package music

import (
	"cmp"
	"math"
	"strconv"
	"strings"

	"haruki-cloud/internal/pjsk/drawing"
)

// ChartLevel keeps the game's integer playLevel intact. The plus only
// distinguishes charts for display, filtering and grouping.
type ChartLevel struct {
	Number int
	IsPlus bool
}

func (l ChartLevel) Compare(other ChartLevel) int {
	if l.Number != other.Number {
		return cmp.Compare(l.Number, other.Number)
	}
	if l.IsPlus == other.IsPlus {
		return 0
	}
	if l.IsPlus {
		return 1
	}
	return -1
}

func ParseChartLevel(text string) (ChartLevel, bool) {
	text = strings.TrimSpace(text)
	number, plus := strings.CutSuffix(text, "+")
	if !plus {
		number, plus = strings.CutSuffix(text, "＋")
	}
	if number == "" || number[0] < '0' || number[0] > '9' {
		return ChartLevel{}, false
	}
	n, err := strconv.Atoi(number)
	if err != nil || n <= 0 {
		return ChartLevel{}, false
	}
	return ChartLevel{Number: n, IsPlus: plus}, true
}

// The chart renderer accepts integer levels, text such as "29+", and "?".
func (l ChartLevel) chartValue() any {
	if l.Number <= 0 {
		return "?"
	}
	if l.IsPlus {
		return strconv.Itoa(l.Number) + "+"
	}
	return l.Number
}

func (l ChartLevel) difficultyInfo(diff string, notes int) drawing.DifficultyInfo {
	info := drawing.DifficultyInfo{
		Level:     []int{l.Number},
		NoteCount: []int{notes},
		HasAppend: diff == "append",
		Order:     []string{diff},
	}
	if l.IsPlus {
		info.IsPlus = []bool{true}
	}
	return info
}

// LevelRange uses inclusive bounds. A zero bound is open.
type LevelRange struct {
	Min, Max ChartLevel
	// Empty distinguishes a valid comparison like <1 from an omitted filter.
	Empty bool
}

func NewLevelRange(minimum, maximum ChartLevel) LevelRange {
	if minimum.Number > 0 && maximum.Number > 0 && minimum.Compare(maximum) > 0 {
		minimum, maximum = maximum, minimum
	}
	return LevelRange{Min: minimum, Max: maximum}
}

func (r LevelRange) Contains(level ChartLevel) bool {
	return !r.Empty && level.Number > 0 && (r.Min.Number == 0 || level.Compare(r.Min) >= 0) &&
		(r.Max.Number == 0 || level.Compare(r.Max) <= 0)
}

// ParseLevelComparison converts strict comparisons to adjacent inclusive
// bounds: >29 starts at 29+, while >29+ starts at 30.
func ParseLevelComparison(token string) (LevelRange, bool) {
	token = strings.TrimSpace(token)
	for _, op := range []string{"<=", ">=", "==", "<", ">", "="} {
		value, found := strings.CutPrefix(token, op)
		if !found {
			continue
		}
		value = strings.TrimSpace(value)
		if value != "" && strings.Trim(value, "0") == "" {
			// The leaderboard has always accepted zero as a comparison operand.
			if op == ">" || op == ">=" {
				return LevelRange{Min: ChartLevel{Number: 1}}, true
			}
			return LevelRange{Empty: true}, true
		}
		level, ok := ParseChartLevel(value)
		if !ok {
			return LevelRange{}, false
		}
		switch op {
		case "=", "==":
			return LevelRange{Min: level, Max: level}, true
		case "<=":
			return LevelRange{Max: level}, true
		case ">=":
			return LevelRange{Min: level}, true
		case "<":
			if level.Number == 1 && !level.IsPlus {
				return LevelRange{Empty: true}, true
			}
			if !level.IsPlus {
				level.Number--
			}
			level.IsPlus = !level.IsPlus
			return LevelRange{Max: level}, true
		case ">":
			if level.IsPlus {
				if level.Number == math.MaxInt {
					return LevelRange{Empty: true}, true
				}
				level.Number++
			}
			level.IsPlus = !level.IsPlus
			return LevelRange{Min: level}, true
		}
	}
	return LevelRange{}, false
}
