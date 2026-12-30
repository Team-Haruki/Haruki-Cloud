package handler

import (
	"slices"
	"strings"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/utils/usererror"
)

// extractDeckChartScoring reads the opt-in to scoring from the song's chart and
// to micro-timing, which needs the chart. Without either word args is returned
// as it came, so a song whose name contains one of them still resolves.
func extractDeckChartScoring(args string, params *deckAutoQueryParams) string {
	fields := strings.Fields(args)
	micro := slices.ContainsFunc(fields, func(field string) bool { return slices.Contains(deckMicroTimingKeywords, field) })
	if !micro && !slices.ContainsFunc(fields, func(field string) bool { return slices.Contains(deckChartScoringKeywords, field) }) {
		return args
	}
	params.ChartScoring = true
	params.MicroTiming = micro
	remaining := make([]string, 0, len(fields))
	for _, field := range fields {
		switch {
		case slices.Contains(deckChartScoringKeywords, field), slices.Contains(deckMicroTimingKeywords, field):
			continue
		case micro && slices.Contains(deckRoomOwnerKeywords, field):
			params.RoomOwner = true
			continue
		}
		remaining = append(remaining, field)
	}
	return strings.Join(remaining, " ")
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
