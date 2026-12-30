package handler

import (
	"testing"

	"haruki-cloud/internal/testutil"
	"haruki-cloud/utils/usererror"
)

func TestExtractDeckChartScoring(t *testing.T) {
	for name, test := range map[string]struct {
		args, rest          string
		scoring, micro, own bool
	}{
		"default":               {args: "单人  龙ma", rest: "单人  龙ma"},
		"owner alone is a song": {args: "房主 龙ma", rest: "房主 龙ma"},
		"scoring":               {args: "单人 精算 龙ma", rest: "单人 龙ma", scoring: true},
		"scoring, long form":    {args: "谱面精算 龙ma", rest: "龙ma", scoring: true},
		"micro needs the chart": {args: "单人 微操 龙ma", rest: "单人 龙ma", scoring: true, micro: true},
		"micro as room owner":   {args: "微操 房主 精算 龙ma", rest: "龙ma", scoring: true, micro: true, own: true},
		"word inside a name":    {args: "精算师 龙ma", rest: "精算师 龙ma"},
	} {
		t.Run(name, func(t *testing.T) {
			var params deckAutoQueryParams
			rest := extractDeckChartScoring(test.args, &params)
			if rest != test.rest || params.ChartScoring != test.scoring || params.MicroTiming != test.micro || params.RoomOwner != test.own {
				t.Fatalf("rest %q, scoring %v, micro %v, owner %v", rest, params.ChartScoring, params.MicroTiming, params.RoomOwner)
			}
		})
	}
}

func TestValidateDeckChartScoring(t *testing.T) {
	for name, test := range map[string]struct {
		mode   string
		params deckAutoQueryParams
		want   string
	}{
		"off":                      {mode: deckEventCommand},
		"song":                     {mode: deckEventCommand, params: deckAutoQueryParams{ChartScoring: true, MusicQuery: "龙"}},
		"no song":                  {mode: deckEventCommand, params: deckAutoQueryParams{ChartScoring: true}, want: "deck.chart.needs_song"},
		"comparison without songs": {mode: deckEventCommand, params: deckAutoQueryParams{ChartScoring: true, MusicCompare: true}},
		"micro, solo":              {mode: deckEventCommand, params: deckAutoQueryParams{ChartScoring: true, MicroTiming: true, LiveType: "solo", MusicQuery: "龙"}},
		"micro, default multi":     {mode: deckEventCommand, params: deckAutoQueryParams{ChartScoring: true, MicroTiming: true, MusicQuery: "龙"}, want: "deck.chart.micro_multi"},
		"micro, room owner":        {mode: deckEventCommand, params: deckAutoQueryParams{ChartScoring: true, MicroTiming: true, RoomOwner: true, MusicQuery: "龙"}},
		"micro, auto":              {mode: deckEventCommand, params: deckAutoQueryParams{ChartScoring: true, MicroTiming: true, LiveType: "auto", MusicQuery: "龙"}, want: "deck.chart.micro_auto"},
		"challenge":                {mode: deckChallengeCommand, params: deckAutoQueryParams{ChartScoring: true, MicroTiming: true}},
		"challenge, auto":          {mode: deckChallengeCommand, params: deckAutoQueryParams{ChartScoring: true, MicroTiming: true, LiveType: "auto"}, want: "deck.chart.micro_auto"},
	} {
		t.Run(name, func(t *testing.T) {
			err := validateDeckChartScoring(&test.params, test.mode)
			if test.want == "" {
				if err != nil {
					t.Fatalf("error = %v, want none", err)
				}
				return
			}
			testutil.RequireUserError(t, err, usererror.CodeUsage, test.want)
		})
	}
}

func TestEventPlannerRefusesChartScoring(t *testing.T) {
	var params deckAutoQueryParams
	err := parseEventPlannerDeckParams("精算 龙ma", &params, "/活动规划")
	testutil.RequireUserError(t, err, usererror.CodeUsage, "deck.chart.not_in_planner")
}
