package handler

import (
	"errors"
	"fmt"
	"strings"

	"haruki-cloud/internal/pjsk/render/deck"
	"haruki-cloud/internal/pjsk/render/music"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/pjsk/drawing"
	"haruki-cloud/internal/pjsk/notfound"
	"haruki-cloud/utils/usererror"
)

const deckOmakaseMusicID = deck.OmakaseMusicID

func resolveDeckMusicSelection(q *deck.AutoQuery, musicCtrl *music.Controller) error {
	if q == nil {
		return nil
	}
	if q.MusicID != nil && *q.MusicID == deckOmakaseMusicID {
		return nil
	}
	if musicCtrl == nil {
		return usererror.Misconfigured(errors.New("deck music resolve requires music controller"))
	}
	if q.MusicCompare {
		return resolveAndApplyDeckMusicCompare(q, musicCtrl)
	}
	result, err := resolveDeckMusicCover(q, musicCtrl)
	if err != nil {
		return err
	}
	if result == nil && (q.MusicID == nil || *q.MusicID <= 0) && strings.TrimSpace(q.MusicQuery) == "" {
		return nil
	}
	if result == nil || result.Music == nil || result.Music.ID <= 0 {
		return notfound.Music(q.MusicQuery)
	}

	q.MusicID = drawing.IntPtr(result.Music.ID)
	q.MusicTitle = result.Music.Title
	q.MusicCoverPath = result.JacketPath
	return nil
}

func resolveAndApplyDeckMusicCompare(q *deck.AutoQuery, musicCtrl *music.Controller) error {
	selections, err := resolveDeckMusicCompareSelections(q.Region, q.MusicCompareQueries, musicCtrl)
	if err != nil {
		return err
	}
	q.MusicCompareSelections = selections
	return nil
}

func resolveDeckMusicCover(q *deck.AutoQuery, musicCtrl *music.Controller) (*music.CoverResult, error) {
	if q.MusicID != nil && *q.MusicID > 0 {
		return musicCtrl.ResolveMusicCover(music.Query{Query: fmt.Sprintf("music%d", *q.MusicID), Region: q.Region})
	}
	query := strings.TrimSpace(q.MusicQuery)
	if query == "" {
		return nil, nil
	}
	return musicCtrl.ResolveMusicCoverByTitleOrAlias(music.Query{Query: query, Region: q.Region})
}

func resolveDeckMusicCompareSelections(region string, queries []string, musicCtrl *music.Controller) ([]deck.MusicCompareSelection, error) {
	if len(queries) == 0 {
		return nil, nil
	}
	if musicCtrl == nil {
		return nil, usererror.Misconfigured(errors.New("deck music resolve requires music controller"))
	}

	result := make([]deck.MusicCompareSelection, 0, len(queries))
	for _, raw := range queries {
		query := strings.TrimSpace(raw)
		if query == "" {
			continue
		}
		selection, err := resolveDeckMusicCompareSelection(region, query, musicCtrl)
		if err != nil {
			return nil, err
		}
		result = append(result, selection)
	}
	if len(result) == 0 {
		return nil, nil
	}
	return result, nil
}

func resolveDeckMusicCompareSelection(region, query string, musicCtrl *music.Controller) (deck.MusicCompareSelection, error) {
	diff, cleaned := extractCompactMusicDifficulty(query)
	if diff == "" {
		diff = "master"
	}
	if cleaned == "" {
		return deck.MusicCompareSelection{}, usererror.BadParam(query, i18n.M("deck.compare.music_invalid"))
	}
	coverResult, err := musicCtrl.ResolveMusicCoverByTitleOrAlias(music.Query{Query: cleaned, Region: region})
	if err != nil {
		return deck.MusicCompareSelection{}, err
	}
	if coverResult == nil || coverResult.Music == nil || coverResult.Music.ID <= 0 {
		return deck.MusicCompareSelection{}, notfound.Music(query)
	}
	return deck.MusicCompareSelection{
		MusicID: coverResult.Music.ID, MusicDiff: diff, MusicTitle: coverResult.Music.Title,
		MusicCoverPath: coverResult.JacketPath, MusicQuery: query,
	}, nil
}

func assignDeckFallbackMusicQuery(q *deck.AutoQuery, raw string) {
	if q == nil {
		return
	}

	query := strings.TrimSpace(raw)
	if query == "" {
		return
	}
	if strings.TrimSpace(q.MusicDiff) == "" {
		if diff, cleaned := extractCompactMusicDifficulty(query); diff != "" && strings.TrimSpace(cleaned) != "" {
			q.MusicDiff = diff
			query = cleaned
		}
	}
	q.MusicQuery = strings.TrimSpace(query)
}
