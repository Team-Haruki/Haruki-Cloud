package provider

import (
	"slices"
	"strings"

	renderregion "haruki-cloud/internal/pjsk/region"
)

// RegionSet is the per-region master-data provider lookup: the providers
// registered by region, the legacy single provider and the configured default
// region. It is a value built once by the composition root; the map is shared,
// not copied.
//
// The zero RegionSet has nothing configured and every method returns nil.
type RegionSet struct {
	byRegion      map[renderregion.Value]MasterDataProvider
	legacy        MasterDataProvider
	defaultRegion renderregion.Value
	configured    bool
}

// NewRegionSet returns the lookup over byRegion, the legacy provider and the
// default region (resolved through renderregion.WithDefault).
func NewRegionSet(byRegion map[renderregion.Value]MasterDataProvider, legacy MasterDataProvider, defaultRegion renderregion.Value) RegionSet {
	return RegionSet{
		byRegion:      byRegion,
		legacy:        legacy,
		defaultRegion: defaultRegion,
		configured:    true,
	}
}

// ForRegion returns the provider for region (the default region when region
// is unset). When that region has no provider it substitutes the default
// region's provider, then any configured provider, then the legacy provider
// when it serves the resolved region.
func (s RegionSet) ForRegion(region renderregion.Value) MasterDataProvider {
	if !s.configured {
		return nil
	}
	resolved := s.resolve(region)
	if src := firstConfiguredProvider(s.byRegion, resolved, renderregion.WithDefault(s.defaultRegion)); src != nil {
		return src
	}
	return s.legacyForRegion(resolved)
}

// Region returns the provider registered for region (the default region when
// region is unset), or nil. Unlike ForRegion it never substitutes another
// region's provider.
func (s RegionSet) Region(region renderregion.Value) MasterDataProvider {
	if !s.configured {
		return nil
	}
	resolved := s.resolve(region)
	if src := s.byRegion[resolved]; src != nil {
		return src
	}
	return s.legacyForRegion(resolved)
}

// Ordered returns the per-region providers in the fixed region order JP, CN,
// TW, EN, KR, then any other registered region by name. With no per-region
// provider it returns the legacy provider alone.
func (s RegionSet) Ordered() []MasterDataProvider {
	if !s.configured {
		return nil
	}
	ordered := []renderregion.Value{renderregion.JP, renderregion.CN, renderregion.TW, renderregion.EN, renderregion.KR}
	rest := make([]renderregion.Value, 0, len(s.byRegion))
	for region := range s.byRegion {
		if !slices.Contains(ordered, region) {
			rest = append(rest, region)
		}
	}
	slices.SortFunc(rest, func(x, y renderregion.Value) int { return strings.Compare(x.String(), y.String()) })
	result := make([]MasterDataProvider, 0, len(s.byRegion))
	for _, region := range append(ordered, rest...) {
		if src := s.byRegion[region]; src != nil {
			result = append(result, src)
		}
	}
	if len(result) == 0 && s.legacy != nil {
		result = append(result, s.legacy)
	}
	return result
}

func (s RegionSet) resolve(region renderregion.Value) renderregion.Value {
	resolved := renderregion.Normalize(region.String())
	if resolved.IsZero() {
		return renderregion.WithDefault(s.defaultRegion)
	}
	return resolved
}

func (s RegionSet) legacyForRegion(resolved renderregion.Value) MasterDataProvider {
	if s.legacy == nil {
		return nil
	}
	if resolved.IsZero() {
		return s.legacy
	}
	if renderregion.WithDefault(s.legacy.Region()) == resolved {
		return s.legacy
	}
	return nil
}

func firstConfiguredProvider(providers map[renderregion.Value]MasterDataProvider, preferred ...renderregion.Value) MasterDataProvider {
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
