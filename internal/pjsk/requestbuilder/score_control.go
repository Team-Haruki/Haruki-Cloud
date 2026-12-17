package requestbuilder

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"haruki-cloud/internal/i18n"
	json "haruki-cloud/internal/jsonutil"
	"haruki-cloud/internal/pjsk/drawing"
	rendermusic "haruki-cloud/internal/pjsk/render/music"
	"haruki-cloud/utils/usererror"
)

const (
	scoreControlDefaultMusicID    = 74
	scoreControlMaxScore          = 2840000
	scoreControlMaxEventBonus     = 435
	scoreControlMaxWLEventBonus   = 600
	scoreControlMaxShownSolutions = 150
)

var scoreControlBoostBonus = map[int]int{
	0:  1,
	1:  5,
	2:  10,
	3:  15,
	4:  20,
	5:  25,
	6:  27,
	7:  29,
	8:  31,
	9:  33,
	10: 35,
}

type scoreControlSelection struct {
	TargetPoint int    `json:"target_point"`
	Query       string `json:"query,omitempty"`
	WL          bool   `json:"wl,omitempty"`
}

// BuildScoreControlRequest builds the score control request; music is the
// music controller, bound to ctx here.
func BuildScoreControlRequest(ctx context.Context, r *CommandInput, music *rendermusic.Controller) (*drawing.ScoreControlRequest, error) {
	if music == nil {
		return nil, usererror.Misconfigured(errors.New("score music service unavailable: music controller is not configured"))
	}
	if ctx == nil {
		ctx = context.Background()
	}
	musicCtrl := music.WithContext(ctx)

	params, err := resolveScoreControlSelection(r)
	if err != nil {
		return nil, err
	}
	if params.TargetPoint <= 0 {
		return nil, usererror.Misuse(i18n.M("score.control.invalid"))
	}

	query := strings.TrimSpace(params.Query)
	if query == "" {
		query = strconv.Itoa(scoreControlDefaultMusicID)
	}

	requests, err := musicCtrl.ResolveMusicMetaRequests(r.Region, []string{query})
	if err != nil {
		return nil, err
	}
	if len(requests) == 0 {
		return nil, usererror.Misuse(i18n.M("score.control.invalid"))
	}

	metaReq := requests[0]
	basicPoint := selectScoreControlBasicPoint(metaReq.Metas)
	if basicPoint <= 0 {
		return nil, usererror.Wrap(usererror.CodeNotFound, i18n.M("score.music_basic_point_missing"), fmt.Errorf("music %d has no basic point data", metaReq.MusicID))
	}

	validScores := findValidScoreRanges(params.TargetPoint, basicPoint, params.WL, scoreControlMaxShownSolutions)
	if len(validScores) == 0 {
		return nil, usererror.New(usererror.CodeNotFound, i18n.M("score.control.no_range"))
	}

	return &drawing.ScoreControlRequest{
		MusicCoverPath:  metaReq.MusicCoverPath,
		MusicID:         metaReq.MusicID,
		MusicTitle:      metaReq.MusicTitle,
		MusicBasicPoint: basicPoint,
		TargetPoint:     params.TargetPoint,
		ValidScores:     validScores,
	}, nil
}

func resolveScoreControlSelection(r *CommandInput) (scoreControlSelection, error) {
	params := scoreControlSelection{}
	if r != nil && r.Params != nil {
		if err := json.Unmarshal(r.Params, &params); err != nil {
			return scoreControlSelection{}, fmt.Errorf("bridge: unmarshal score-control params: %w", err)
		}
	}
	if params.TargetPoint > 0 {
		return params, nil
	}

	if r == nil {
		return scoreControlSelection{}, usererror.Misuse(i18n.M("score.control.invalid"))
	}

	parts := strings.SplitN(strings.TrimSpace(r.Query), " ", 2)
	if len(parts) == 0 {
		return scoreControlSelection{}, usererror.Misuse(i18n.M("score.control.invalid"))
	}

	target, err := strconv.Atoi(strings.TrimSpace(parts[0]))
	if err != nil || target <= 0 {
		return scoreControlSelection{}, usererror.Misuse(i18n.M("score.control.invalid"))
	}
	params.TargetPoint = target
	if len(parts) > 1 {
		params.Query = strings.TrimSpace(parts[1])
	}
	return params, nil
}

func selectScoreControlBasicPoint(metas []drawing.MusicMetaInfo) int {
	if len(metas) == 0 {
		return 0
	}

	best := metas[0]
	for _, item := range metas[1:] {
		if item.Difficulty == "master" && best.Difficulty != "master" {
			best = item
			continue
		}
		if best.Difficulty != "master" && item.EventRate > best.EventRate {
			best = item
		}
	}
	return int(best.EventRate)
}

func findValidScoreRanges(targetPoint, basicPoint int, wl bool, limit int) []drawing.ScoreData {
	maxEventBonus := scoreControlMaxEventBonus
	if wl {
		maxEventBonus = scoreControlMaxWLEventBonus
	}

	result := make([]drawing.ScoreData, 0, 32)
	for eventBonus := 0; eventBonus <= maxEventBonus; eventBonus++ {
		for boost := 0; boost <= 10; boost++ {
			if !scoreControlBoostCanMatch(targetPoint, boost) {
				continue
			}
			data, ok := scoreControlRange(targetPoint, basicPoint, eventBonus, boost)
			if !ok {
				continue
			}
			result = append(result, data)
			if limit > 0 && len(result) >= limit {
				return result
			}
		}
	}
	return result
}

func scoreControlBoostCanMatch(targetPoint, boost int) bool {
	boostBonus := scoreControlBoostBonus[boost]
	return boostBonus > 0 && targetPoint%boostBonus == 0
}

func scoreControlRange(targetPoint, basicPoint, eventBonus, boost int) (drawing.ScoreData, bool) {
	scoreMax, found := scoreControlMaximumScore(targetPoint, basicPoint, eventBonus, boost)
	if !found {
		return drawing.ScoreData{}, false
	}
	return drawing.ScoreData{
		EventBonus: eventBonus,
		Boost:      boost,
		ScoreMin:   scoreControlMinimumScore(targetPoint, basicPoint, eventBonus, boost),
		ScoreMax:   scoreMax,
	}, true
}

func scoreControlMaximumScore(targetPoint, basicPoint, eventBonus, boost int) (int, bool) {
	left, right := 0, scoreControlMaxScore
	found := false
	for left <= right {
		mid := (left + right) / 2
		points := calcScoreControlPoints(mid, eventBonus, basicPoint, boost)
		if points <= targetPoint {
			left = mid + 1
			found = found || points == targetPoint
		} else {
			right = mid - 1
		}
	}
	return right, found
}

func scoreControlMinimumScore(targetPoint, basicPoint, eventBonus, boost int) int {
	left, right := 0, scoreControlMaxScore
	for left <= right {
		mid := (left + right) / 2
		if calcScoreControlPoints(mid, eventBonus, basicPoint, boost) >= targetPoint {
			right = mid - 1
		} else {
			left = mid + 1
		}
	}
	return left
}

func calcScoreControlPoints(score, eventBonus, basicPoint, boost int) int {
	scoreBonus := score / 20000
	base := (100 + scoreBonus) * (100 + eventBonus) * basicPoint / 10000
	return base * scoreControlBoostBonus[boost]
}
