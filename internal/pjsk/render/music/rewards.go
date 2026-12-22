package music

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/snapshot"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/utils/usererror"
)

type userMusicAchievement struct {
	MusicID            int `json:"musicId"`
	MusicAchievementID int `json:"musicAchievementId"`
}

type musicAchievementReward struct {
	Coin  int
	Jewel int
	Shard int
}

var musicRankRewards = map[int]musicAchievementReward{
	1: {Jewel: 10},
	2: {Jewel: 20},
	3: {Jewel: 30},
	4: {Jewel: 50},
}

var musicComboRewards = map[string]map[int]musicAchievementReward{
	"easy": {
		5: {Coin: 500},
		6: {Coin: 1000},
		7: {Coin: 2000},
		8: {Coin: 5000},
	},
	"normal": {
		9:  {Coin: 1000},
		10: {Coin: 2000},
		11: {Coin: 4000},
		12: {Coin: 10000},
	},
	"hard": {
		13: {Coin: 1500},
		14: {Coin: 3000},
		15: {Coin: 6000},
		16: {Jewel: 50},
	},
	"expert": {
		17: {Coin: 2000},
		18: {Coin: 4000},
		19: {Jewel: 20},
		20: {Jewel: 50},
	},
	"master": {
		21: {Coin: 3000},
		22: {Coin: 6000},
		23: {Jewel: 20},
		24: {Jewel: 50},
	},
	"append": {
		25: {Coin: 3000},
		26: {Coin: 6000},
		27: {Shard: 5},
		28: {Shard: 10},
	},
}

func (c *Controller) BuildMusicRewardsDetailRequestFromAchievements(query RewardsDetailQuery, achievementsJSON []byte) (*drawing.DetailMusicRewardsRequest, error) {
	region, source, builder, err := c.resolveBuilder(query.Region)
	if err != nil {
		return nil, err
	}

	finishDecode := commandtrace.MeasureOperation(c.contextOrBackground(), "music.achievement_decode")
	achievements, err := decodeUserMusicAchievements(achievementsJSON)
	finishDecode()
	if err != nil {
		return nil, fmt.Errorf("decode userMusicAchievements: %w", err)
	}

	validMusicIDs := c.validRewardMusicIDs(region, source, builder)
	if len(validMusicIDs) == 0 {
		return nil, usererror.New(usererror.CodeNotFound, i18n.M("music.no_match"))
	}

	achievementsByMusic := groupEligibleMusicAchievements(achievements, validMusicIDs)
	rankRewards, comboRewards := calculateMissingMusicRewards(validMusicIDs, achievementsByMusic, builder)

	return &drawing.DetailMusicRewardsRequest{
		RankRewards:   rankRewards,
		ComboRewards:  ensureDetailComboRewards(formatDetailComboRewards(comboRewards)),
		Profile:       c.profileCardWithMessage(query.Profile, region, nil),
		JewelIconPath: c.resolveStaticIcon(query.JewelIconPath, "jewel.png"),
		ShardIconPath: c.resolveStaticIcon(query.ShardIconPath, "shard.png"),
	}, nil
}

func groupEligibleMusicAchievements(achievements []userMusicAchievement, validMusicIDs map[int]struct{}) map[int]map[int]struct{} {
	grouped := make(map[int]map[int]struct{}, len(validMusicIDs))
	for _, item := range achievements {
		if _, ok := validMusicIDs[item.MusicID]; !ok {
			continue
		}
		if grouped[item.MusicID] == nil {
			grouped[item.MusicID] = make(map[int]struct{})
		}
		grouped[item.MusicID][item.MusicAchievementID] = struct{}{}
	}
	return grouped
}

func calculateMissingMusicRewards(validMusicIDs map[int]struct{}, achievementsByMusic map[int]map[int]struct{}, builder *Builder) (int, map[string]map[ChartLevel]int) {
	rankRewards := 0
	comboRewards := emptyDetailComboRewardTotals()
	for musicID := range validMusicIDs {
		rankRewards += missingRankRewardTotal(achievementsByMusic[musicID])
		diffInfo, err := builder.buildDifficultyInfo(musicID)
		if err == nil && diffInfo != nil {
			addMissingComboRewards(comboRewards, diffInfo, achievementsByMusic[musicID])
		}
	}
	return rankRewards, comboRewards
}

func emptyDetailComboRewardTotals() map[string]map[ChartLevel]int {
	return map[string]map[ChartLevel]int{
		"hard":   {},
		"expert": {},
		"master": {},
		"append": {},
	}
}

func missingRankRewardTotal(achievements map[int]struct{}) int {
	total := 0
	for achievementID, reward := range musicRankRewards {
		if _, ok := achievements[achievementID]; !ok {
			total += reward.Jewel
		}
	}
	return total
}

func addMissingComboRewards(totals map[string]map[ChartLevel]int, diffInfo *drawing.DifficultyInfo, achievements map[int]struct{}) {
	for _, diff := range []string{"hard", "expert", "master", "append"} {
		level := chartLevelFromInfo(diffInfo, diff)
		if level.Number > 0 {
			totals[diff][level] += missingComboRewardTotal(diff, achievements)
		}
	}
}

func formatDetailComboRewards(totals map[string]map[ChartLevel]int) map[string][]drawing.MusicComboReward {
	out := make(map[string][]drawing.MusicComboReward, len(totals))
	for _, diff := range []string{"hard", "expert", "master", "append"} {
		levels := sortedRewardLevels(totals[diff])
		items := make([]drawing.MusicComboReward, 0, len(levels))
		for _, level := range levels {
			items = append(items, drawing.MusicComboReward{Level: level.Number, IsPlus: level.IsPlus, Reward: totals[diff][level]})
		}
		out[diff] = items
	}
	return out
}

func (c *Controller) BuildMusicRewardsDetailRequestFromSnapshot(query RewardsDetailQuery, snapshot snapshot.Snapshot) (*drawing.DetailMusicRewardsRequest, error) {
	if snapshot == nil {
		return nil, fmt.Errorf("user snapshot is required for music rewards detail")
	}
	if err := snapshot.Require(); err != nil {
		return nil, err
	}
	finishLookup := commandtrace.MeasureOperation(c.contextOrBackground(), "music.achievement_lookup")
	achievementsJSON, err := resolveSnapshotAchievementsJSON(snapshot)
	finishLookup()
	if err != nil {
		return nil, err
	}
	return c.BuildMusicRewardsDetailRequestFromAchievements(query, achievementsJSON)
}

func (c *Controller) BuildMusicRewardsBasicEstimateRequest(query RewardsBasicQuery, clearCounts []sekaiapi.AnotherUserMusicDifficultyClearCount, reason string) (*drawing.BasicMusicRewardsRequest, error) {
	region, source, builder, err := c.resolveBuilder(query.Region)
	if err != nil {
		return nil, err
	}

	validMusicIDs := c.validRewardMusicIDs(region, source, builder)
	if len(validMusicIDs) == 0 {
		return nil, usererror.New(usererror.CodeNotFound, i18n.M("music.no_match"))
	}

	clearByDiff, fcByDiff := musicClearCountsByDifficulty(clearCounts)
	musicNum := len(validMusicIDs)
	appendMusicNum := countAppendRewardMusics(validMusicIDs, builder)
	rankSNum := maxClearCount(clearByDiff, musicNum)
	comboRewards := estimatedComboRewards(fcByDiff, musicNum, appendMusicNum)
	message := musicRewardEstimateMessage(reason)

	return &drawing.BasicMusicRewardsRequest{
		RankRewards:   formatEstimatedReward(totalMusicRankReward(), musicNum-rankSNum),
		ComboRewards:  comboRewards,
		Profile:       c.profileCardWithMessage(query.Profile, region, &message),
		JewelIconPath: c.resolveStaticIcon(query.JewelIconPath, "jewel.png"),
		ShardIconPath: c.resolveStaticIcon(query.ShardIconPath, "shard.png"),
	}, nil
}

func musicClearCountsByDifficulty(clearCounts []sekaiapi.AnotherUserMusicDifficultyClearCount) (map[string]int, map[string]int) {
	clearByDiff := make(map[string]int)
	fcByDiff := make(map[string]int)
	for _, item := range clearCounts {
		diff := strings.ToLower(strings.TrimSpace(string(item.MusicDifficultyType)))
		if diff != "" {
			clearByDiff[diff] = item.LiveClear
			fcByDiff[diff] = item.FullCombo
		}
	}
	return clearByDiff, fcByDiff
}

func countAppendRewardMusics(validMusicIDs map[int]struct{}, builder *Builder) int {
	count := 0
	for musicID := range validMusicIDs {
		diffInfo, err := builder.buildDifficultyInfo(musicID)
		if err == nil && difficultyLevelFromInfo(diffInfo, "append") > 0 {
			count++
		}
	}
	return count
}

func maxClearCount(clearByDiff map[string]int, musicNum int) int {
	maximum := 0
	for _, count := range clearByDiff {
		if count > maximum {
			maximum = count
		}
	}
	return min(maximum, musicNum)
}

func totalMusicRankReward() int {
	total := 0
	for _, reward := range musicRankRewards {
		total += reward.Jewel
	}
	return total
}

func estimatedComboRewards(fcByDiff map[string]int, musicNum int, appendMusicNum int) map[string]string {
	comboRewards := make(map[string]string, 4)
	for _, diff := range []string{"hard", "expert", "master", "append"} {
		targetMusicCount := musicNum
		if diff == "append" {
			targetMusicCount = appendMusicNum
		}
		missingCount := max(targetMusicCount-fcByDiff[diff], 0)
		comboRewards[diff] = formatEstimatedReward(totalComboRewardForDifficulty(diff), missingCount)
	}
	return comboRewards
}

func totalComboRewardForDifficulty(diff string) int {
	total := 0
	for _, reward := range musicComboRewards[diff] {
		if diff == "append" {
			total += reward.Shard
		} else {
			total += reward.Jewel
		}
	}
	return total
}

func musicRewardEstimateMessage(reason string) string {
	if reason == "" {
		return i18n.T("music.image.rewards.estimate")
	}
	return reason + "\n" + i18n.T("music.image.rewards.estimate_note")
}

func (c *Controller) validRewardMusicIDs(region renderregion.Value, source DataSource, builder *Builder) map[int]struct{} {
	now := time.Now().UnixMilli()
	result := make(map[int]struct{})
	musics := source.GetMusics()
	candidates := make([]int, 0, len(musics))
	for _, musicInfo := range musics {
		if musicInfo == nil {
			continue
		}
		if _, blocked := hiddenMusicIDs[musicInfo.ID]; blocked {
			continue
		}
		if musicInfo.PublishedAt > now {
			continue
		}
		if !musicRewardAvailableNow(source, musicInfo.ID, now, region) {
			continue
		}
		candidates = append(candidates, musicInfo.ID)
	}
	if len(candidates) > 1 {
		preloadMusicDifficulties(source)
	}
	for _, musicID := range candidates {
		diffInfo, err := builder.buildDifficultyInfo(musicID)
		if err != nil || diffInfo == nil {
			continue
		}
		if difficultyLevelFromInfo(diffInfo, "easy") == 0 &&
			difficultyLevelFromInfo(diffInfo, "normal") == 0 &&
			difficultyLevelFromInfo(diffInfo, "hard") == 0 &&
			difficultyLevelFromInfo(diffInfo, "expert") == 0 &&
			difficultyLevelFromInfo(diffInfo, "master") == 0 &&
			difficultyLevelFromInfo(diffInfo, "append") == 0 {
			continue
		}
		result[musicID] = struct{}{}
	}
	return result
}

func musicRewardAvailableNow(source DataSource, musicID int, now int64, region renderregion.Value) bool {
	limited := source.GetLimitedTimeMusics(musicID)
	if len(limited) == 0 {
		return true
	}
	for _, item := range limited {
		if item == nil {
			continue
		}
		if item.StartAt <= now && now < item.EndAt {
			return true
		}
	}
	return false
}

func difficultyLevelFromInfo(info *drawing.DifficultyInfo, diff string) int {
	return chartLevelFromInfo(info, diff).Number
}

func chartLevelFromInfo(info *drawing.DifficultyInfo, diff string) ChartLevel {
	if info != nil {
		for idx, name := range info.Order {
			if strings.EqualFold(strings.TrimSpace(name), diff) && idx < len(info.Level) {
				return levelAt(info, idx)
			}
		}
	}
	return ChartLevel{}
}

func missingComboRewardTotal(diff string, achievements map[int]struct{}) int {
	total := 0
	for achievementID, reward := range musicComboRewards[diff] {
		if _, ok := achievements[achievementID]; ok {
			continue
		}
		if diff == "append" {
			total += reward.Shard
		} else {
			total += reward.Jewel
		}
	}
	return total
}

func sortedRewardLevels(levelRewards map[ChartLevel]int) []ChartLevel {
	levels := make([]ChartLevel, 0, len(levelRewards))
	for level, reward := range levelRewards {
		if reward <= 0 {
			continue
		}
		levels = append(levels, level)
	}
	slices.SortFunc(levels, ChartLevel.Compare)
	return levels
}

func formatEstimatedReward(single int, count int) string {
	if count < 0 {
		count = 0
	}
	total := single * count
	return fmt.Sprintf("%d (%d×%d)", total, single, count)
}
