package music

import (
	"fmt"
	"slices"
	"strings"

	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/assets"
	"haruki-cloud/internal/pjsk/render/masterdata"
)

func (b *Builder) buildDifficultyInfo(musicID int) (*drawing.DifficultyInfo, error) {
	difficulties, err := b.source.GetMusicDifficulties(musicID)
	byDifficulty := make(map[string]*masterdata.MusicDifficulty, len(difficulties))
	if err == nil {
		for _, diff := range difficulties {
			if diff != nil {
				byDifficulty[strings.ToLower(strings.TrimSpace(diff.MusicDifficulty))] = diff
			}
		}
	}

	order := []string{"easy", "normal", "hard", "expert", "master"}
	hasAppend := byDifficulty["append"] != nil
	if hasAppend {
		order = append(order, "append")
	}
	info := &drawing.DifficultyInfo{
		Level:     make([]int, len(order)),
		NoteCount: make([]int, len(order)),
		HasAppend: hasAppend,
		Order:     order,
	}
	for index, name := range order {
		if diff := byDifficulty[name]; diff != nil {
			info.Level[index] = diff.PlayLevel
			info.NoteCount[index] = diff.TotalNoteCount
			if diff.IsPlus {
				if info.IsPlus == nil {
					info.IsPlus = make([]bool, len(order))
				}
				info.IsPlus[index] = true
			}
		}
	}
	return info, nil
}

func (b *Builder) buildVocalInfo(musicID int, region renderregion.Value) (*drawing.MusicVocalInfo, error) {
	vocals, err := b.source.GetMusicVocals(musicID)
	if err != nil && b.fallback != nil {
		vocals, err = b.fallback.GetMusicVocals(musicID)
	}
	if err != nil {
		return &drawing.MusicVocalInfo{
			VocalInfo:   map[string]any{},
			VocalAssets: map[string]string{},
		}, nil
	}

	info := make(map[string]any, len(vocals))
	assetsMap := make(map[string]string)
	for _, vocal := range vocals {
		if vocal == nil {
			continue
		}
		mapKey, characters := b.buildVocalEntry(vocal, region, assetsMap)
		info[mapKey] = map[string]any{
			"caption":    normalizeVocalCaption(vocal.Caption, vocal.MusicVocalType, vocal.AssetBundleName, region),
			"characters": characters,
		}
	}

	return &drawing.MusicVocalInfo{
		VocalInfo:   info,
		VocalAssets: assetsMap,
	}, nil
}

func (b *Builder) buildVocalEntry(vocal *masterdata.MusicVocal, region renderregion.Value, assetsMap map[string]string) (string, []map[string]string) {
	characters := make([]map[string]string, 0, len(vocal.Characters))
	for _, character := range vocal.Characters {
		name, useAvatar := b.lookupVocalCharacter(character)
		if name == "" {
			name = "VS"
		}
		characters = append(characters, map[string]string{"characterName": name})
		if useAvatar && character.CharacterID != 0 {
			assetsMap[name] = b.BuildCharacterIconPath(character.CharacterID, region)
		}
	}
	if region == renderregion.JP {
		return buildJPVocalOrderKey(vocal), characters
	}
	return vocal.AssetBundleName, characters
}

func (b *Builder) lookupVocalCharacter(character masterdata.MusicVocalCharacter) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(character.CharacterType)) {
	case "outside_character":
		if name, err := b.source.GetOutsideCharacterByID(character.CharacterID); err == nil && strings.TrimSpace(name) != "" {
			return strings.TrimSpace(name), false
		}
		if b.fallback != nil {
			if name, err := b.fallback.GetOutsideCharacterByID(character.CharacterID); err == nil && strings.TrimSpace(name) != "" {
				return strings.TrimSpace(name), false
			}
		}
		return "", false
	default:
		return b.lookupCharacterName(character.CharacterID), true
	}
}

func (b *Builder) lookupCharacterName(characterID int) string {
	if characterID == 0 {
		return ""
	}
	if character, err := b.source.GetCharacterByID(characterID); err == nil && character != nil {
		return strings.TrimSpace(character.FirstName + character.GivenName)
	}
	if b.fallback != nil {
		if character, err := b.fallback.GetCharacterByID(characterID); err == nil && character != nil {
			return strings.TrimSpace(character.FirstName + character.GivenName)
		}
	}
	return ""
}

func (b *Builder) buildDisplayMusicTitle(music *masterdata.Music, region renderregion.Value) string {
	if music == nil {
		return ""
	}
	base := strings.TrimSpace(music.Title)
	if base == "" {
		return music.Title
	}
	if region == renderregion.JP {
		return base
	}

	titles, err := b.source.GetMusicLocalizedTitles(music.ID)
	if err != nil || len(titles) == 0 {
		return base
	}
	alt := selectLocalizedTitle(base, region.String(), titles)
	if alt == "" {
		return base
	}
	return fmt.Sprintf("%s (%s)", base, alt)
}

func (b *Builder) buildCategories(musicID int) []string {
	if musicInfo, err := b.source.GetMusicByID(musicID); err == nil && musicInfo != nil && len(musicInfo.Categories) > 0 {
		return slices.Clone(musicInfo.Categories)
	}
	tags, err := b.source.GetMusicTags(musicID)
	if err != nil {
		return nil
	}
	return slices.Clone(tags)
}

func (b *Builder) buildLimitedTimes(musicID int, region renderregion.Value) [][]int64 {
	items := b.source.GetLimitedTimeMusics(musicID)
	if len(items) == 0 {
		return nil
	}
	result := make([][]int64, 0, len(items))
	for _, item := range items {
		if item == nil {
			continue
		}
		result = append(result, []int64{
			item.StartAt,
			item.EndAt,
		})
	}
	return result
}

func (b *Builder) buildEventBannerPath(assetBundleName string, region renderregion.Value) string {
	return assets.ResolveEventBannerPath(b.assets, region.String(), assetBundleName)
}
