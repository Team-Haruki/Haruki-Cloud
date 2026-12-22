package app

import (
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/provider"
)

// ProviderSet returns the per-region provider lookup over a.Providers,
// a.Provider and a.Config.DefaultRegion. A nil App returns the zero set,
// whose methods all return nil.
func (a *App) ProviderSet() provider.RegionSet {
	if a == nil {
		return provider.RegionSet{}
	}
	return provider.NewRegionSet(a.Providers, a.Provider, a.Config.DefaultRegion)
}

// ProviderForRegion returns the provider for region; see
// provider.RegionSet.ForRegion.
func (a *App) ProviderForRegion(region renderregion.Value) provider.MasterDataProvider {
	if a == nil {
		return nil
	}
	return a.ProviderSet().ForRegion(region)
}

// RegionProvider returns the provider registered for region (the default
// region when region is unset), or nil. Unlike ProviderForRegion it never
// substitutes another region's provider.
func (a *App) RegionProvider(region renderregion.Value) provider.MasterDataProvider {
	if a == nil {
		return nil
	}
	return a.ProviderSet().Region(region)
}

// OrderedProviders returns the per-region providers in the fixed region
// order JP, CN, TW, EN, KR, then any other registered region by name. With no
// per-region provider it returns the legacy default provider alone.
func (a *App) OrderedProviders() []provider.MasterDataProvider {
	if a == nil {
		return nil
	}
	return a.ProviderSet().Ordered()
}
