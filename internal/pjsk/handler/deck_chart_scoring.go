package handler

import (
	"slices"
	"strconv"
	"strings"

	"haruki-cloud/internal/i18n"
	renderdeck "haruki-cloud/internal/pjsk/render/deck"
	"haruki-cloud/utils/usererror"
)

// extractDeckChartScoring reads the opt-in to scoring from the song's chart and
// to micro-timing, which needs the chart. Without either word args is returned
// as it came, so a song whose name contains one of them still resolves.
func extractDeckChartScoring(args string, params *deckAutoQueryParams) (string, error) {
	fields := strings.Fields(args)
	micro := slices.ContainsFunc(fields, func(field string) bool { return slices.Contains(deckMicroTimingKeywords, field) })
	if !micro && !slices.ContainsFunc(fields, func(field string) bool { return slices.Contains(deckChartScoringKeywords, field) }) {
		return args, nil
	}
	params.ChartScoring = true
	params.MicroTiming = micro
	fields = slices.DeleteFunc(fields, func(field string) bool {
		if micro && slices.Contains(deckRoomOwnerKeywords, field) {
			params.RoomOwner = true
			return true
		}
		return slices.Contains(deckChartScoringKeywords, field) || slices.Contains(deckMicroTimingKeywords, field)
	})
	fields, options, err := extractDeckMicroOptions(fields)
	if err != nil {
		return "", err
	}
	if options != (renderdeck.MicroOptions{}) {
		if !micro {
			return "", usererror.Misuse(i18n.M("deck.chart.micro_options_need_micro"))
		}
		params.MicroOptions = &options
	}
	return strings.Join(fields, " "), nil
}

// deckMicroOption is one number of the micro-timing assumptions, written
// directly at its word or as the next field.
type deckMicroOption struct {
	words []string
	// suffix is set when the number comes before the word.
	suffix   bool
	units    []string
	min, max int
	reason   i18n.Message
	target   func(*renderdeck.MicroOptions) **int
	sign     int
}

//copylint:ignore-block 解析关键字
var deckMicroOptions = []deckMicroOption{
	{
		words: []string{"帧", "fps"}, suffix: true, min: 20, max: 1000, reason: i18n.M("deck.chart.micro_fps"),
		target: func(o *renderdeck.MicroOptions) **int { return &o.FPS }, sign: 1,
	},
	{
		words: []string{"帧率"}, units: []string{"帧", "fps"}, min: 20, max: 1000, reason: i18n.M("deck.chart.micro_fps"),
		target: func(o *renderdeck.MicroOptions) **int { return &o.FPS }, sign: 1,
	},
	{
		words: []string{"误差"}, units: []string{"ms", "毫秒"}, max: 1000, reason: i18n.M("deck.chart.micro_sigma"),
		target: func(o *renderdeck.MicroOptions) **int { return &o.HitSigmaMs }, sign: 1,
	},
	{
		words: []string{"偏早"}, units: []string{"ms", "毫秒"}, max: 1000, reason: i18n.M("deck.chart.micro_bias"),
		target: func(o *renderdeck.MicroOptions) **int { return &o.HitBiasMs }, sign: -1,
	},
	{
		words: []string{"偏晚"}, units: []string{"ms", "毫秒"}, max: 1000, reason: i18n.M("deck.chart.micro_bias"),
		target: func(o *renderdeck.MicroOptions) **int { return &o.HitBiasMs }, sign: 1,
	},
	{
		words: []string{"成功率"}, units: []string{"%", "％"}, max: 100, reason: i18n.M("deck.chart.micro_success_rate"),
		target: func(o *renderdeck.MicroOptions) **int { return &o.SuccessPercent }, sign: 1,
	},
}

// extractDeckMicroOptions takes the micro-timing numbers out of fields. A
// number that cannot be used is refused, never dropped.
func extractDeckMicroOptions(fields []string) ([]string, renderdeck.MicroOptions, error) {
	var options renderdeck.MicroOptions
	remaining := make([]string, 0, len(fields))
	for index := 0; index < len(fields); index++ {
		option, raw, consumed := matchDeckMicroOption(fields[index:])
		if consumed == 0 {
			remaining = append(remaining, fields[index])
			continue
		}
		written := strings.Join(fields[index:index+consumed], " ")
		value, err := strconv.Atoi(raw)
		if err != nil || value < option.min || value > option.max {
			return nil, options, usererror.BadParam(written, option.reason)
		}
		target := option.target(&options)
		if *target != nil {
			return nil, options, usererror.BadParam(written, i18n.M("deck.chart.micro_repeated"))
		}
		value *= option.sign
		*target = &value
		index += consumed - 1
	}
	if options.SuccessPercent != nil && (options.FPS != nil || options.HitSigmaMs != nil || options.HitBiasMs != nil) {
		return nil, options, usererror.Misuse(i18n.M("deck.chart.micro_rate_conflict"))
	}
	return remaining, options, nil
}

// matchDeckMicroOption reports the option the first of fields starts, its
// number as written and how many fields it takes, or 0 when it is none.
func matchDeckMicroOption(fields []string) (deckMicroOption, string, int) {
	field := strings.ToLower(fields[0])
	next := ""
	if len(fields) > 1 {
		next = strings.ToLower(fields[1])
	}
	for _, option := range deckMicroOptions {
		for _, word := range option.words {
			if option.suffix {
				if raw, ok := strings.CutSuffix(field, word); ok && startsLikeNumber(raw) {
					return option, raw, 1
				}
				if next == word && startsLikeNumber(field) {
					return option, field, 2
				}
				continue
			}
			raw, ok := strings.CutPrefix(field, word)
			switch {
			case !ok:
			case raw != "":
				return option, trimDeckUnit(raw, option.units), 1
			case startsLikeNumber(next):
				return option, trimDeckUnit(next, option.units), 2
			default:
				return option, "", 1
			}
		}
	}
	return deckMicroOption{}, "", 0
}

func startsLikeNumber(raw string) bool {
	return raw != "" && strings.ContainsRune("0123456789+-.", rune(raw[0]))
}

func trimDeckUnit(raw string, units []string) string {
	for _, unit := range units {
		if number, ok := strings.CutSuffix(raw, unit); ok {
			return number
		}
	}
	return raw
}

func validateDeckChartScoring(params *deckAutoQueryParams, mode string) error {
	if params == nil || !params.ChartScoring {
		return nil
	}
	if params.MicroTiming && params.LiveType == "auto" {
		return usererror.Misuse(i18n.M("deck.chart.micro_auto"))
	}
	if mode == deckChallengeCommand {
		// Challenge live has a default song and is always played alone.
		return nil
	}
	if params.MicroTiming && params.LiveType != "solo" && !params.RoomOwner {
		return usererror.Misuse(i18n.M("deck.chart.micro_multi"))
	}
	if !params.MusicCompare && params.MusicID == nil && strings.TrimSpace(params.MusicQuery) == "" {
		return usererror.Misuse(i18n.M("deck.chart.needs_song"))
	}
	return nil
}
