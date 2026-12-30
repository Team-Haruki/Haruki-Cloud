package deck

import (
	"context"
	"fmt"
	"strings"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/pjsk/drawing"
	"haruki-cloud/utils/logger"
)

const (
	// musicChartsKey is the batch request's chart table and musicChartRefKey the
	// option field naming an entry of it, so the options of one song share a
	// single copy. A single /recommend carries its chart in musicChartKey.
	musicChartsKey   = "music_charts"
	musicChartRefKey = "music_chart_ref"
	musicChartKey    = "music_chart"
	microOptionsKey  = "micro_options"

	// omakaseMusicID is the stand-in for a random song: it has no chart.
	omakaseMusicID = 10000

	scoreSourceChart = "chart"

	// Assumptions of micro-timing for whatever MicroOptions leaves out: the
	// frame rate of the game and the random scatter and constant offset of the
	// player's hits.
	microTimingFPS        = 120.0
	microTimingHitSigmaMs = 13.0
	microTimingHitBiasMs  = 0.0
)

// MicroOptions are the micro-timing assumptions the user wrote; nil keeps the
// default. A negative HitBiasMs is early. SuccessPercent is one rate for every
// point and replaces the other three.
type MicroOptions struct {
	FPS            *int `json:"fps,omitempty"`
	HitSigmaMs     *int `json:"hit_sigma_ms,omitempty"`
	HitBiasMs      *int `json:"hit_bias_ms,omitempty"`
	SuccessPercent *int `json:"success_percent,omitempty"`
}

// timing is what the calculation uses and the picture shows.
func (o *MicroOptions) timing() drawing.DeckMicroTiming {
	timing := drawing.DeckMicroTiming{
		FPS: microTimingFPS, HitSigmaMs: microTimingHitSigmaMs, HitBiasMs: microTimingHitBiasMs,
	}
	if o == nil {
		return timing
	}
	if o.FPS != nil {
		timing.FPS = float64(*o.FPS)
	}
	if o.HitSigmaMs != nil {
		timing.HitSigmaMs = float64(*o.HitSigmaMs)
	}
	if o.HitBiasMs != nil {
		timing.HitBiasMs = float64(*o.HitBiasMs)
	}
	if o.SuccessPercent != nil {
		rate := float64(*o.SuccessPercent) / 100
		timing.SuccessRate = &rate
	}
	return timing
}

func microRequestOptions(timing drawing.DeckMicroTiming) map[string]any {
	options := map[string]any{
		"enabled": true, "fps": timing.FPS, "hit_sigma_ms": timing.HitSigmaMs, "hit_bias_ms": timing.HitBiasMs,
	}
	if timing.SuccessRate != nil {
		options["success_rate"] = *timing.SuccessRate
	}
	return options
}

// MusicChartSource returns official charts byte for byte. found is false when
// the region has no chart for that difficulty.
type MusicChartSource interface {
	ChartText(ctx context.Context, region string, musicID int, difficulty string) (text string, found bool, err error)
}

// SetMusicChartSource enables AutoQuery.ChartScoring. Without a source every
// recommendation is scored from the music metas.
func (c *Controller) SetMusicChartSource(source MusicChartSource) {
	if c == nil {
		return
	}
	c.musicCharts = source
}

// attachMusicChart adds the chart of option's song to req. A song without a
// readable chart leaves both unchanged: deck-service then uses the music metas,
// as it does for every request without a chart.
func (c *Controller) attachMusicChart(ctx context.Context, req *RecommendRequest, option map[string]any) {
	if c == nil || c.musicCharts == nil || option == nil || !scoresFromMusicChart(req.RecommendType) {
		return
	}
	musicID, difficulty := optionInt(option, "music_id"), optionString(option, "music_diff")
	if musicID <= 0 || musicID == omakaseMusicID || difficulty == "" {
		return
	}
	text, found, err := c.musicCharts.ChartText(ctx, req.Region, musicID, difficulty)
	if err != nil {
		if ctx.Err() == nil {
			c.deckLogger().WarnContext(ctx, "deck chart unavailable; scoring from music metas",
				"region", req.Region, "music_id", musicID, "difficulty", difficulty, "error_type", fmt.Sprintf("%T", err))
		}
		return
	}
	if !found || text == "" {
		return
	}
	ref := fmt.Sprintf("%d-%s", musicID, difficulty)
	req.MusicCharts = map[string]string{ref: text}
	option[musicChartRefKey] = ref
}

// scoresFromMusicChart reports whether recType shows a value that depends on
// the song's score.
func scoresFromMusicChart(recType string) bool {
	switch strings.ToLower(strings.TrimSpace(recType)) {
	case "mysekai", "bonus":
		return false
	default:
		return true
	}
}

func (c *Controller) deckLogger() *logger.Logger {
	if c.logger != nil {
		return c.logger
	}
	return logger.NewLoggerFromGlobal("Deck")
}

// inlineMusicChart replaces a chart reference in payload with the chart itself
// for the single /recommend request, which has no chart table.
func inlineMusicChart(payload map[string]any, charts map[string]string) {
	ref, ok := payload[musicChartRefKey].(string)
	if !ok {
		return
	}
	delete(payload, musicChartRefKey)
	if text, ok := charts[ref]; ok {
		payload[musicChartKey] = text
	}
}

// logMusicChartErrors reports a chart deck-service refused. One batch carries
// the chart of one song, so the first refusal stands for all.
func (r *RemoteDeckRecommender) logMusicChartErrors(ctx context.Context, req RecommendRequest, results []remoteBatchRecommendResult) {
	if r.logger == nil || len(req.MusicCharts) == 0 {
		return
	}
	for index, item := range results {
		if item.Result == nil || item.Result.ChartErrorCode == "" {
			continue
		}
		ref := ""
		if index < len(req.BatchOption) {
			ref = optionString(req.BatchOption[index], musicChartRefKey)
		}
		r.logger.WarnContext(ctx, "deck-service could not use the chart; scored from music metas",
			"region", req.Region, "chart", ref, "code", item.Result.ChartErrorCode)
		return
	}
}

// ChartScore is the live score of a deck computed from the chart: every note
// Perfect, for the requested, the worst and the best skill order. The micro
// scores add the deliberate timing of notes at the edge of a skill window and
// are nil without it.
type ChartScore struct {
	Score         int  `json:"score"`
	ScoreMin      int  `json:"score_min"`
	ScoreMax      int  `json:"score_max"`
	MicroScore    *int `json:"micro_score"`
	MicroScoreMax *int `json:"micro_score_max"`
}

// MicroPoint is a note that can be hit early or late to be settled inside a
// skill window. Offsets are in milliseconds from the note; negative is early.
type MicroPoint struct {
	Time        float64 `json:"time"`
	NoteType    string  `json:"note_type"`
	Critical    bool    `json:"critical"`
	SkillIndex  int     `json:"skill_index"`
	AimMs       float64 `json:"aim_ms"`
	EarliestMs  float64 `json:"earliest_ms"`
	LatestMs    float64 `json:"latest_ms"`
	SuccessRate float64 `json:"success_rate"`
	SkillScore  float64 `json:"skill_score"`
}

// applyChartScoring describes the chart scoring the user asked for. A request
// without it is left as it is, so the picture stays the same.
func applyChartScoring(request *drawing.DeckRequest, option map[string]any, query AutoQuery, result *RecommendResult) {
	if !query.ChartScoring {
		return
	}
	used := false
	for index, deck := range result.Decks {
		if deck.ScoreSource != scoreSourceChart || deck.ChartScore == nil || index >= len(request.DeckData) {
			continue
		}
		used = true
		request.DeckData[index].ChartScore = &drawing.DeckChartScore{
			Score: deck.ChartScore.Score, ScoreMin: deck.ChartScore.ScoreMin, ScoreMax: deck.ChartScore.ScoreMax,
			MicroScore: deck.ChartScore.MicroScore, MicroScoreMax: deck.ChartScore.MicroScoreMax,
		}
	}
	liveType := optionString(option, "live_type")
	scoring := &drawing.DeckChartScoring{Exact: liveType == "solo" || liveType == "challenge"}
	request.ChartScoring = scoring
	if !used {
		scoring.Notice = drawing.StringPtr(i18n.T("deck.chart.unavailable"))
		return
	}
	if !query.MicroTiming {
		return
	}
	scoring.RoomOwner = liveType == "multi"
	timing := query.MicroOptions.timing()
	scoring.Micro = &timing
	if query.MusicCompare {
		// Every compared song has its own points.
		return
	}
	scoring.MicroPoints = make([]drawing.DeckMicroPoint, 0, len(result.MicroPoints))
	for _, point := range result.MicroPoints {
		scoring.MicroPoints = append(scoring.MicroPoints, drawing.DeckMicroPoint(point))
	}
}
