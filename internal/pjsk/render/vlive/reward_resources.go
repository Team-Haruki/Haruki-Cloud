package vlive

import (
	"path/filepath"
	"strings"

	"haruki-cloud/internal/pjsk/render/assets"
	"haruki-cloud/internal/pjsk/render/provider"
)

// masterRowDataSource is the optional DataSource extension serving generic
// master rows (honorBackgrounds, honorWords, virtualItems).
type masterRowDataSource interface {
	MasterRows(filename string) (map[int]map[string]any, bool)
}

// MasterRows implements masterRowDataSource.
func (a *ProviderAdapter) MasterRows(filename string) (map[int]map[string]any, bool) {
	if a == nil {
		return nil, false
	}
	return provider.LoadMasterRows(a.Context(), a.P, filename)
}

// masterRewardImagePath resolves rewards that need an asset bundle name from masterdata.
func (c *Controller) masterRewardImagePath(source DataSource, resourceType string, resourceID int) string {
	if strings.EqualFold(strings.TrimSpace(resourceType), "stamp") {
		return c.stampRewardImagePath(source, resourceID)
	}
	rowSource, ok := source.(masterRowDataSource)
	if !ok {
		return ""
	}
	rows := func(filename string) map[int]map[string]any {
		items, _ := rowSource.MasterRows(filename)
		return items
	}
	rel := provider.NewResourceIconRelPath(resourceType, resourceID, rows)
	if rel == "" {
		return ""
	}
	return assets.ResolveRegionAssetPath(c.assets, "jp", rel)
}

type stampRewardDataSource interface {
	GetStampAssetBundleName(id int) string
}

func (a *ProviderAdapter) GetStampAssetBundleName(id int) string {
	if id <= 0 {
		return ""
	}
	stamps := a.P.Stamps()
	if stamps == nil {
		return ""
	}
	items, err := stamps.GetAll(a.Context())
	if err != nil {
		return ""
	}
	for _, item := range items {
		if item.ID == id {
			return strings.TrimSpace(item.AssetBundleName)
		}
	}
	return ""
}

func (c *Controller) stampRewardImagePath(source DataSource, resourceID int) string {
	stamps, ok := source.(stampRewardDataSource)
	if !ok {
		return ""
	}
	bundle := stamps.GetStampAssetBundleName(resourceID)
	if bundle == "" {
		return ""
	}
	region := c.resolveRegion(source.DefaultRegion().String())
	return assets.ResolveRegionAssetPath(c.assets, region.String(), filepath.Join("stamp", bundle, bundle+".png"))
}
