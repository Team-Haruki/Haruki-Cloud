package music

import (
	"slices"
	"sort"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/masterdata"
	"haruki-cloud/utils/usererror"
)

func (c *Controller) buildMusicBoardRows(region renderregion.Value, source DataSource, builder *Builder, query musicBoardResolvedQuery) ([]musicBoardRow, error) {
	metaMap := c.loadMusicBoardMetaMap(region.String())
	if len(metaMap) == 0 {
		return nil, usererror.New(usererror.CodeNotFound, i18n.M("music.no_match"))
	}

	sortedSkills := resolveMusicBoardSkills(query)
	rows := make([]musicBoardRow, 0, 256)
	for musicID, metas := range metaMap {
		musicInfo, err := source.GetMusicByID(musicID)
		if err != nil || musicInfo == nil {
			continue
		}
		for _, meta := range metas {
			if row, ok := buildMusicBoardMetaRow(builder, musicInfo, musicID, meta, query, sortedSkills); ok {
				rows = append(rows, row)
			}
		}
	}

	sortMusicBoardRows(rows, query.Target, query.LiveType, query.Ascend, query.Target == "time")
	if query.Target == "time" {
		rows = rankedMusicBoardRows(rows)
	}
	return rows, nil
}

func resolveMusicBoardSkills(query musicBoardResolvedQuery) []float64 {
	sortedSkills := slices.Clone(query.Skills)
	switch query.SkillStrategy {
	case "max":
		sort.Slice(sortedSkills, func(i, j int) bool { return sortedSkills[i] > sortedSkills[j] })
	case "min":
		sort.Slice(sortedSkills, func(i, j int) bool { return sortedSkills[i] < sortedSkills[j] })
	case "avg":
		avg := 0.0
		for _, skill := range sortedSkills {
			avg += skill
		}
		if len(sortedSkills) > 0 {
			avg /= float64(len(sortedSkills))
		}
		for i := range sortedSkills {
			sortedSkills[i] = avg
		}
	}
	return sortedSkills
}

func buildMusicBoardMetaRow(builder *Builder, musicInfo *masterdata.Music, musicID int, meta drawing.MusicMetaInfo, query musicBoardResolvedQuery, sortedSkills []float64) (musicBoardRow, bool) {
	level := builder.GetDifficultyLevel(musicID, meta.Difficulty)
	if level.Number <= 0 {
		return musicBoardRow{}, false
	}
	tps := 0.0
	if meta.MusicTime > 0 {
		tps = float64(meta.TapCount) / meta.MusicTime
	}

	soloSkill := weightedMusicBoardSkill(meta.SkillScoreSolo, sortedSkills, query.Skills[0])
	autoSkill := weightedMusicBoardSkill(meta.SkillScoreAuto, sortedSkills, query.Skills[0])
	multiSkill := weightedMusicBoardSkill(meta.SkillScoreMulti, sortedSkills, query.Skills[0])
	soloScore := meta.BaseScore + soloSkill
	autoScore := meta.BaseScoreAuto + autoSkill
	multiScore := meta.BaseScore + multiSkill + meta.FeverScore*0.5 + 0.01875

	row := musicBoardRow{
		MusicID:    musicID,
		Difficulty: normalizeDifficulty(meta.Difficulty),
		Level:      level.Number,
		IsPlus:     level.IsPlus,
		music:      musicInfo,
		EventRate:  meta.EventRate,
		MusicTime:  meta.MusicTime,
		Tps:        tps,
	}
	populateMusicBoardLiveMetrics(&row, "solo", soloScore, musicBoardSkillAccount(soloSkill, soloScore), query.Power, query.DeckBonus, query.PlayInterval)
	populateMusicBoardLiveMetrics(&row, "auto", autoScore, musicBoardSkillAccount(autoSkill, autoScore), query.Power, query.DeckBonus, query.PlayInterval)
	populateMusicBoardLiveMetrics(&row, "multi", multiScore, musicBoardSkillAccount(multiSkill, multiScore), query.Power, query.DeckBonus, query.PlayInterval)
	return row, true
}

func rankedMusicBoardRows(rows []musicBoardRow) []musicBoardRow {
	filtered := make([]musicBoardRow, 0, len(rows))
	for _, row := range rows {
		if row.Rank > 0 {
			filtered = append(filtered, row)
		}
	}
	return filtered
}

func populateMusicBoardDisplay(rows []musicBoardRow, builder *Builder, region renderregion.Value) {
	type display struct {
		title string
		cover string
	}
	byMusic := make(map[int]display, len(rows))
	for index := range rows {
		row := &rows[index]
		item, ok := byMusic[row.MusicID]
		if !ok {
			item = display{
				title: builder.buildDisplayMusicTitle(row.music, region),
				cover: builder.BuildMusicJacketPath(row.music.AssetBundleName, region),
			}
			byMusic[row.MusicID] = item
		}
		row.MusicTitle = item.title
		row.MusicCoverPath = item.cover
	}
}
