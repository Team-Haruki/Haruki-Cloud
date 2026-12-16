package app

import (
	"slices"
	"strings"

	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/provider"
)

func (a *App) ProviderForRegion(region renderregion.Value) provider.MasterDataProvider {
	if a == nil {
		return nil
	}

	resolved := a.resolveProviderRegion(region)
	if src := firstConfiguredProvider(a.Providers, resolved, renderregion.WithDefault(a.Config.DefaultRegion)); src != nil {
		return src
	}
	return a.legacyProviderForRegion(resolved)
}

func (a *App) resolveProviderRegion(region renderregion.Value) renderregion.Value {
	resolved := renderregion.Normalize(region.String())
	if resolved.IsZero() {
		return renderregion.WithDefault(a.Config.DefaultRegion)
	}
	return resolved
}

func firstConfiguredProvider(providers map[renderregion.Value]provider.MasterDataProvider, preferred ...renderregion.Value) provider.MasterDataProvider {
	for _, region := range preferred {
		if !region.IsZero() && providers[region] != nil {
			return providers[region]
		}
	}
	for _, src := range providers {
		if src != nil {
			return src
		}
	}
	return nil
}

func (a *App) legacyProviderForRegion(resolved renderregion.Value) provider.MasterDataProvider {
	if a.Provider == nil {
		return nil
	}
	if resolved.IsZero() {
		return a.Provider
	}
	if renderregion.WithDefault(a.Provider.Region()) == resolved {
		return a.Provider
	}
	return nil
}

// RegionProvider returns the provider registered for region (the default
// region when region is unset), or nil. Unlike ProviderForRegion it never
// substitutes another region's provider.
func (a *App) RegionProvider(region renderregion.Value) provider.MasterDataProvider {
	if a == nil {
		return nil
	}
	resolved := a.resolveProviderRegion(region)
	if src := a.Providers[resolved]; src != nil {
		return src
	}
	return a.legacyProviderForRegion(resolved)
}

// OrderedProviders returns the per-region providers in the fixed region
// order JP, CN, TW, EN, KR, then any other registered region by name. With no
// per-region provider it returns the legacy default provider alone.
func (a *App) OrderedProviders() []provider.MasterDataProvider {
	if a == nil {
		return nil
	}
	ordered := []renderregion.Value{renderregion.JP, renderregion.CN, renderregion.TW, renderregion.EN, renderregion.KR}
	rest := make([]renderregion.Value, 0, len(a.Providers))
	for region := range a.Providers {
		if !slices.Contains(ordered, region) {
			rest = append(rest, region)
		}
	}
	slices.SortFunc(rest, func(x, y renderregion.Value) int { return strings.Compare(x.String(), y.String()) })
	result := make([]provider.MasterDataProvider, 0, len(a.Providers))
	for _, region := range append(ordered, rest...) {
		if src := a.Providers[region]; src != nil {
			result = append(result, src)
		}
	}
	if len(result) == 0 && a.Provider != nil {
		result = append(result, a.Provider)
	}
	return result
}
