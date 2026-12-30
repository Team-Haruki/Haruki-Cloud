package deck

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"

	"haruki-cloud/internal/i18n"
	json "haruki-cloud/internal/jsonutil"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/utils/usererror"
)

func (c *Controller) prepareMusicCompareSelections(region renderregion.Value, recType string, query AutoQuery, option map[string]any, musicMeta []byte, musicMetaPath string) ([]MusicCompareSelection, int, error) {
	if !query.MusicCompare {
		return nil, 0, nil
	}
	if option != nil {
		option["best_skill_as_leader"] = false
	}

	if len(query.MusicCompareSelections) > 0 {
		return cloneMusicCompareSelections(query.MusicCompareSelections), len(query.MusicCompareSelections), nil
	}
	if len(query.MusicCompareQueries) > 0 {
		return nil, 0, errors.New("deck music compare queries are not resolved")
	}
	if !hasCompleteFixedDeckOption(option) {
		return nil, 0, usererror.Misuse(i18n.M("deck.compare.needs_fixed_deck"))
	}

	payload, err := resolveMusicCompareMetaPayload(musicMeta, musicMetaPath)
	if err != nil {
		return nil, 0, err
	}
	selections, err := c.buildMusicCompareCandidateSelections(region, recType, option, payload)
	if err != nil {
		return nil, 0, err
	}
	return selections, musicCompareDefaultShowNum, nil
}

func resolveMusicCompareMetaPayload(payload []byte, path string) ([]byte, error) {
	if len(payload) > 0 {
		return payload, nil
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, usererror.Unavailable(i18n.FeatureDeck, errors.New("deck music compare requires music meta data"))
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func hasCompleteFixedDeckOption(option map[string]any) bool {
	if option == nil {
		return false
	}
	if fixedCards, ok := option["fixed_cards"].([]int); ok && len(fixedCards) == 5 {
		return true
	}
	if useCurrentDeck, _ := option["use_current_deck"].(bool); useCurrentDeck {
		return true
	}
	return false
}

func cloneMusicCompareSelections(items []MusicCompareSelection) []MusicCompareSelection {
	if len(items) == 0 {
		return nil
	}
	out := make([]MusicCompareSelection, len(items))
	copy(out, items)
	return out
}

func (c *Controller) buildMusicCompareCandidateSelections(region renderregion.Value, recType string, option map[string]any, payload []byte) ([]MusicCompareSelection, error) {
	var items []map[string]any
	if err := json.Unmarshal(payload, &items); err != nil {
		return nil, err
	}

	liveType := strings.ToLower(strings.TrimSpace(optionString(option, "live_type")))
	target := strings.ToLower(strings.TrimSpace(optionString(option, "target")))
	useEventRate := recType == "event" && target == "score"

	type candidate struct {
		value     float64
		musicID   int
		musicDiff string
	}
	values := make([]candidate, 0, len(items))
	for _, item := range items {
		musicID := compareMetaInt(item["music_id"])
		if musicID <= 0 {
			continue
		}
		diff := normalizeMusicCompareDifficulty(compareMetaString(item["difficulty"]))
		value := compareMusicCandidateValue(item, liveType, useEventRate)
		if value <= 0 {
			continue
		}
		values = append(values, candidate{
			value:     value,
			musicID:   musicID,
			musicDiff: diff,
		})
	}
	if len(values) == 0 {
		return nil, usererror.New(usererror.CodeNotFound, i18n.M("deck.compare.no_data"))
	}

	sort.SliceStable(values, func(i, j int) bool {
		if values[i].value != values[j].value {
			return values[i].value > values[j].value
		}
		if values[i].musicID != values[j].musicID {
			return values[i].musicID < values[j].musicID
		}
		return values[i].musicDiff < values[j].musicDiff
	})
	if len(values) > musicCompareCandidateNum {
		values = values[:musicCompareCandidateNum]
	}

	result := make([]MusicCompareSelection, 0, len(values))
	for _, item := range values {
		title, coverPath := c.resolveCompareMusicMetadata(region, item.musicID)
		result = append(result, MusicCompareSelection{
			MusicID:        item.musicID,
			MusicDiff:      item.musicDiff,
			MusicTitle:     title,
			MusicCoverPath: coverPath,
		})
	}
	return result, nil
}

func compareMusicCandidateValue(item map[string]any, liveType string, useEventRate bool) float64 {
	isMulti := liveType == "multi" || liveType == "cheerful"
	isAuto := liveType == "auto" || liveType == "challenge_auto"

	value := compareMetaFloat(item["base_score"])
	if isAuto {
		value = compareMetaFloat(item["base_score_auto"])
	}

	scoreKey := "skill_score_solo"
	switch {
	case isAuto:
		scoreKey = "skill_score_auto"
	case isMulti:
		scoreKey = "skill_score_multi"
	}
	for _, score := range compareMetaFloatSlice(item[scoreKey]) {
		if isMulti {
			value += score * 1.8
			continue
		}
		value += score
	}
	if isMulti {
		value += compareMetaFloat(item["fever_score"]) * 0.5
	}
	if useEventRate {
		value *= compareMetaFloat(item["event_rate"]) / 100.0
	}
	return value
}

func (c *Controller) recommendMusicCompare(ctx context.Context, recommender PjskDeckRecommender, req RecommendRequest, option map[string]any, selections []MusicCompareSelection, showNum int, recType string, chartScoring bool) (*RecommendResult, []MusicCompareSelection, error) {
	if recommender == nil {
		return nil, nil, usererror.Misconfigured(errors.New("deck recommender is not configured"))
	}
	if len(selections) == 0 {
		return nil, nil, usererror.Misuse(i18n.M("deck.compare.no_music"))
	}

	accumulator := newMusicCompareAccumulator(len(selections))
	challengeCharID := optionInt(option, "challenge_live_character_id")

	for _, selection := range selections {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		result, err := c.recommendMusicCompareSelection(ctx, recommender, req, option, selection, recType, chartScoring)
		if err != nil {
			return nil, nil, err
		}
		if recType == "challenge" {
			applyChallengeScoreDelta(result, challengeCharID, c.snapshot.RawData())
		}
		if result == nil || len(result.Decks) == 0 {
			continue
		}
		accumulator.add(selection, result)
	}
	return accumulator.finish(recType, optionString(option, "target"), showNum)
}

func (c *Controller) recommendMusicCompareSelection(ctx context.Context, recommender PjskDeckRecommender, req RecommendRequest, option map[string]any, selection MusicCompareSelection, recType string, chartScoring bool) (*RecommendResult, error) {
	compareOption := cloneRecommendOption(option)
	compareOption["limit"] = 1
	compareOption["music_id"] = selection.MusicID
	compareOption["music_diff"] = normalizeMusicCompareDifficulty(selection.MusicDiff)
	if chartScoring {
		c.attachMusicChart(ctx, &req, compareOption)
	}
	req.BatchOption = expandRecommendBatchOptions(recommender, recType, compareOption)
	return recommendWithContext(ctx, recommender, req)
}

type musicCompareAccumulator struct {
	items       []musicCompareResultItem
	costSamples map[string][]float64
	waitSamples map[string][]float64
}

func newMusicCompareAccumulator(capacity int) *musicCompareAccumulator {
	return &musicCompareAccumulator{
		items:       make([]musicCompareResultItem, 0, capacity),
		costSamples: make(map[string][]float64),
		waitSamples: make(map[string][]float64),
	}
}

func (a *musicCompareAccumulator) add(selection MusicCompareSelection, result *RecommendResult) {
	for alg, cost := range result.CostTimes {
		a.costSamples[alg] = append(a.costSamples[alg], cost)
	}
	for alg, wait := range result.WaitTimes {
		a.waitSamples[alg] = append(a.waitSamples[alg], wait)
	}
	alg := ""
	if len(result.DeckAlgs) > 0 {
		alg = result.DeckAlgs[0]
	}
	a.items = append(a.items, musicCompareResultItem{selection: selection, deck: result.Decks[0], alg: alg})
}

func (a *musicCompareAccumulator) finish(recType, target string, showNum int) (*RecommendResult, []MusicCompareSelection, error) {
	if len(a.items) == 0 {
		return nil, nil, fmt.Errorf("deck recommend service returned no deck results")
	}
	sort.SliceStable(a.items, func(i, j int) bool {
		return compareRecommendDecks(recType, target, a.items[i].deck, a.items[j].deck)
	})
	if showNum <= 0 || showNum > len(a.items) {
		showNum = len(a.items)
	}
	return buildMusicCompareResult(a.items[:showNum], a.costSamples, a.waitSamples)
}

func buildMusicCompareResult(items []musicCompareResultItem, costSamples, waitSamples map[string][]float64) (*RecommendResult, []MusicCompareSelection, error) {
	result := &RecommendResult{
		Decks: make([]RecommendDeck, 0, len(items)), DeckAlgs: make([]string, 0, len(items)),
		CostTimes: make(map[string]float64), WaitTimes: make(map[string]float64),
	}
	selections := make([]MusicCompareSelection, 0, len(items))
	for _, item := range items {
		result.Decks = append(result.Decks, item.deck)
		result.DeckAlgs = append(result.DeckAlgs, item.alg)
		selections = append(selections, item.selection)
	}
	for alg, values := range costSamples {
		result.CostTimes[alg] = averageChallengeSamples(values)
	}
	for alg, values := range waitSamples {
		result.WaitTimes[alg] = averageChallengeSamples(values)
	}
	return result, selections, nil
}

func normalizeMusicCompareDifficulty(diff string) string {
	diff = strings.ToLower(strings.TrimSpace(diff))
	if diff == "" {
		return "master"
	}
	return diff
}

func compareMetaString(value any) string {
	text, _ := value.(string)
	return strings.TrimSpace(text)
}

func compareMetaFloat(value any) float64 {
	switch item := value.(type) {
	case float64:
		return item
	case float32:
		return float64(item)
	case int:
		return float64(item)
	case int64:
		return float64(item)
	default:
		return 0
	}
}

func compareMetaInt(value any) int {
	return int(compareMetaFloat(value))
}

func compareMetaFloatSlice(value any) []float64 {
	switch items := value.(type) {
	case []float64:
		return slices.Clone(items)
	case []any:
		result := make([]float64, 0, len(items))
		for _, item := range items {
			result = append(result, compareMetaFloat(item))
		}
		return result
	default:
		return nil
	}
}
