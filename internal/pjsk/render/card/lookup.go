package card

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"haruki-cloud/internal/i18n"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/assets"
	"haruki-cloud/internal/pjsk/render/common"
	"haruki-cloud/internal/pjsk/render/masterdata"
	"haruki-cloud/utils/usererror"
)

func (c *Controller) ResolveCardImages(query Query) (*ImageResult, error) {
	if c == nil {
		return nil, usererror.Misconfigured(errors.New("card controller is not configured"))
	}

	region, source, _, err := c.resolveBuilder(query.Region)
	if err != nil {
		return nil, err
	}
	searcher := NewSearchService(source, NewParser(c.nicknameMap())).WithAllowUnreleased(query.AllowUnreleased)
	cardInfo, err := searcher.Search(query.Query)
	if err != nil {
		return nil, fmt.Errorf("failed to search card: %w", err)
	}

	paths := resolveCardOriginalImagePaths(c.assets, region, cardInfo)
	if len(paths) == 0 {
		return nil, usererror.New(usererror.CodeNotFound, i18n.M("card.no_original_image"))
	}

	cp := *cardInfo
	if cardInfo.CardParameters != nil {
		cp.CardParameters = slices.Clone(cardInfo.CardParameters)
	}
	return &ImageResult{
		Card:  &cp,
		Paths: paths,
	}, nil
}

// resolveCardOriginalImagePaths returns the Drawing-relative original image
// paths. It no longer probes existence to swap in an absolute local path (C1,
// T15): the handler resolves each path through AssetReader.ReadFirst or
// assets.PublicAssetURL, which both accept the relative form.
func resolveCardOriginalImagePaths(helper *assets.AssetHelper, region renderregion.Value, card *masterdata.Card) []string {
	if card == nil || strings.TrimSpace(card.AssetBundleName) == "" {
		return nil
	}

	type candidate struct {
		fileName string
	}
	var candidates []candidate

	if !onlyHasAfterTrainingCard(card) {
		candidates = append(candidates, candidate{
			fileName: "card_normal.png",
		})
	}
	if card.CardRarityType == "rarity_3" || card.CardRarityType == "rarity_4" {
		candidates = append(candidates, candidate{
			fileName: "card_after_training.png",
		})
	}

	seen := make(map[string]struct{}, len(candidates))
	paths := make([]string, 0, len(candidates))
	for _, item := range candidates {
		path := common.ResolveCardMemberImagePath(helper, region, card.AssetBundleName, item.fileName)
		if strings.TrimSpace(path) == "" {
			continue
		}
		if _, ok := seen[path]; ok {
			continue
		}
		seen[path] = struct{}{}
		paths = append(paths, path)
	}
	return paths
}
