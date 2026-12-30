package handler

import (
	"strings"
	"testing"

	"haruki-cloud/internal/i18n"
	json "haruki-cloud/internal/jsonutil"
	renderdeck "haruki-cloud/internal/pjsk/render/deck"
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
		"numbers alone":         {args: "单人 60帧 误差20 龙ma", rest: "单人 60帧 误差20 龙ma"},
		"word without a number": {args: "微操 关键帧 龙ma", rest: "关键帧 龙ma", scoring: true, micro: true},
	} {
		t.Run(name, func(t *testing.T) {
			var params deckAutoQueryParams
			rest, err := extractDeckChartScoring(test.args, &params)
			if err != nil || params.MicroOptions != nil {
				t.Fatalf("error = %v, micro options = %+v, want neither", err, params.MicroOptions)
			}
			if rest != test.rest || params.ChartScoring != test.scoring || params.MicroTiming != test.micro || params.RoomOwner != test.own {
				t.Fatalf("rest %q, scoring %v, micro %v, owner %v", rest, params.ChartScoring, params.MicroTiming, params.RoomOwner)
			}
		})
	}
}

func TestExtractDeckMicroOptions(t *testing.T) {
	for args, want := range map[string]string{
		"微操 60帧 误差20 龙ma":        `{"fps":60,"hit_sigma_ms":20}`,
		"60帧 误差20 偏早5 微操 龙ma":    `{"fps":60,"hit_sigma_ms":20,"hit_bias_ms":-5}`,
		"微操 60 帧 误差 20 偏晚 5 龙ma": `{"fps":60,"hit_sigma_ms":20,"hit_bias_ms":5}`,
		"微操 60FPS 误差20ms 龙ma":    `{"fps":60,"hit_sigma_ms":20}`,
		"微操 帧率60 偏晚5毫秒 龙ma":      `{"fps":60,"hit_bias_ms":5}`,
		"微操 帧率 60帧 龙ma":          `{"fps":60}`,
		"微操 20帧 误差0 偏早0 龙ma":     `{"fps":20,"hit_sigma_ms":0,"hit_bias_ms":0}`,
		"微操 1000帧 误差1000 龙ma":    `{"fps":1000,"hit_sigma_ms":1000}`,
		"微操 成功率80 龙ma":           `{"success_percent":80}`,
		"微操 成功率 100% 龙ma":        `{"success_percent":100}`,
		"成功率0 龙ma 微操":            `{"success_percent":0}`,
	} {
		t.Run(args, func(t *testing.T) {
			var params deckAutoQueryParams
			rest, err := extractDeckChartScoring(args, &params)
			if err != nil || rest != "龙ma" || !params.MicroTiming {
				t.Fatalf("rest %q, micro %v, error %v", rest, params.MicroTiming, err)
			}
			got, err := json.Marshal(params.MicroOptions)
			if err != nil || string(got) != want {
				t.Fatalf("options = %s (%v), want %s", got, err, want)
			}
		})
	}
}

func TestExtractDeckMicroOptionsRefusesWhatItCannotUse(t *testing.T) {
	for args, reason := range map[string]string{
		"微操 19帧 龙ma":       "deck.chart.micro_fps",
		"微操 1001帧 龙ma":     "deck.chart.micro_fps",
		"微操 59.94帧 龙ma":    "deck.chart.micro_fps",
		"微操 -60帧 龙ma":      "deck.chart.micro_fps",
		"微操 误差1001 龙ma":    "deck.chart.micro_sigma",
		"微操 误差-1 龙ma":      "deck.chart.micro_sigma",
		"微操 误差 龙ma":        "deck.chart.micro_sigma",
		"微操 误差大 龙ma":       "deck.chart.micro_sigma",
		"微操 龙ma 偏早":        "deck.chart.micro_bias",
		"微操 偏晚1001 龙ma":    "deck.chart.micro_bias",
		"微操 成功率101 龙ma":    "deck.chart.micro_success_rate",
		"微操 成功率0.8 龙ma":    "deck.chart.micro_success_rate",
		"微操 60帧 120帧 龙ma":  "deck.chart.micro_repeated",
		"微操 偏早5 偏晚5 龙ma":   "deck.chart.micro_repeated",
		"微操 误差20 误差20 龙ma": "deck.chart.micro_repeated",
	} {
		t.Run(args, func(t *testing.T) {
			_, err := extractDeckChartScoring(args, &deckAutoQueryParams{})
			testutil.RequireUserError(t, err, usererror.CodeBadParam, "common.bad_param")
			if want := i18n.T(reason); !strings.Contains(err.Error(), want) {
				t.Fatalf("error = %q, want the reason %q", err, want)
			}
		})
	}
	for args, want := range map[string]string{
		"微操 成功率80 60帧 龙ma":  "deck.chart.micro_rate_conflict",
		"微操 误差20 成功率80 龙ma": "deck.chart.micro_rate_conflict",
		"微操 成功率80 偏早5 龙ma":  "deck.chart.micro_rate_conflict",
		"精算 60帧 龙ma":        "deck.chart.micro_options_need_micro",
	} {
		t.Run(args, func(t *testing.T) {
			_, err := extractDeckChartScoring(args, &deckAutoQueryParams{})
			testutil.RequireUserError(t, err, usererror.CodeUsage, want)
		})
	}
}

// The numbers have to survive every other parser of a command and the way from
// the parsed command to the recommendation query.
func TestDeckCommandsCarryMicroOptions(t *testing.T) {
	for name, build := range map[string]func(*deckAutoQueryParams) (string, error){
		"event": func(p *deckAutoQueryParams) (string, error) {
			return buildEventDeckParams("单人 微操 60帧 误差20 偏早5 10火 15级 龙ma", p, "/组卡")
		},
		"no event": func(p *deckAutoQueryParams) (string, error) {
			return buildNoEventDeckParams("单人 微操 60帧 误差20 偏早5 10火 15级 龙ma", p, "/长草组卡")
		},
		"challenge": func(p *deckAutoQueryParams) (string, error) {
			return buildChallengeDeckParams("miku 微操 60帧 误差20 偏早5 10火 15级 龙ma", p)
		},
		"comparison": func(p *deckAutoQueryParams) (string, error) {
			return buildNoEventDeckParams("单人 微操 歌曲比较 虾ex 60帧 误差20 偏早5 龙ma", p, "/长草组卡")
		},
	} {
		t.Run(name, func(t *testing.T) {
			var params deckAutoQueryParams
			if rest, err := build(&params); err != nil || rest != "" {
				t.Fatalf("rest %q, error %v", rest, err)
			}
			if params.MusicCompare {
				if got := strings.Join(params.MusicCompareQueries, " "); got != "虾ex 龙ma" {
					t.Fatalf("compared songs = %q", got)
				}
			} else if params.MusicQuery != "龙" || params.MusicDiff != "master" || *params.Boost != 10 || *params.AreaItemLevel != 15 {
				t.Fatalf("song %q %q, boost %v, area items %v", params.MusicQuery, params.MusicDiff, params.Boost, params.AreaItemLevel)
			}
			encoded, err := json.Marshal(params)
			if err != nil {
				t.Fatal(err)
			}
			var query renderdeck.AutoQuery
			mergeParams(encoded, &query)
			got, err := json.Marshal(query.MicroOptions)
			if err != nil || string(got) != `{"fps":60,"hit_sigma_ms":20,"hit_bias_ms":-5}` {
				t.Fatalf("query options = %s (%v)", got, err)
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
