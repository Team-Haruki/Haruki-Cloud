package music

import (
	"fmt"
	"path/filepath"
	"strings"

	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/assets"
)

func NewBuilder(source DataSource, fallback DataSource, assetHelper *assets.AssetHelper) *Builder {
	if assetHelper == nil {
		assetHelper = assets.NewAssetHelper("", nil)
	}
	return &Builder{
		source:   source,
		fallback: fallback,
		assets:   assetHelper,
	}
}

func (b *Builder) GetDifficultyLevel(musicID int, difficulty string) ChartLevel {
	difficulties, err := b.source.GetMusicDifficulties(musicID)
	if err != nil {
		return ChartLevel{}
	}
	for _, diff := range difficulties {
		if diff != nil && strings.EqualFold(strings.TrimSpace(diff.MusicDifficulty), difficulty) {
			return ChartLevel{Number: diff.PlayLevel, IsPlus: diff.IsPlus}
		}
	}
	return ChartLevel{}
}

func (b *Builder) BuildMusicJacketPath(assetName string, region renderregion.Value) string {
	if strings.TrimSpace(assetName) == "" {
		return ""
	}
	return assets.ResolveRegionAssetPath(b.assets, region.String(), filepath.Join("music", "jacket", assetName, assetName+".png"))
}

func (b *Builder) BuildCharacterIconPath(characterID int, _ renderregion.Value) string {
	if nickname, ok := assets.CharacterIDToNickname[characterID]; ok {
		return assets.ResolveAssetPath(b.assets, assets.StaticImagesDir, filepath.Join("chara_icon", nickname+".png"))
	}
	return assets.ResolveAssetPath(b.assets, assets.StaticImagesDir, filepath.Join("chara_icon", fmt.Sprintf("chr_icon_%d.png", characterID)))
}

func preloadMusicDifficulties(source DataSource) {
	if loader, ok := source.(interface{ PreloadMusicDifficulties() error }); ok {
		// A failed prefetch preserves the existing per-music error handling.
		_ = loader.PreloadMusicDifficulties()
	}
}
