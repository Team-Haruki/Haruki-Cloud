package provider

import (
	"testing"

	renderregion "haruki-cloud/internal/pjsk/region"
)

func TestZeroRegionSetReturnsNothing(t *testing.T) {
	var set RegionSet
	if set.ForRegion(renderregion.JP) != nil || set.Region(renderregion.JP) != nil || set.Ordered() != nil {
		t.Fatal("zero region set returned providers")
	}
	if ordered := NewRegionSet(nil, nil, renderregion.Unknown).Ordered(); ordered == nil || len(ordered) != 0 {
		t.Fatalf("empty configured set ordered = %#v, want empty non-nil", ordered)
	}
}

func TestRegionSetRegionNeverSubstitutesAnotherRegion(t *testing.T) {
	jp := NewLocalProvider(t.TempDir(), renderregion.JP)
	en := NewLocalProvider(t.TempDir(), renderregion.EN)
	set := NewRegionSet(map[renderregion.Value]MasterDataProvider{renderregion.EN: en, renderregion.JP: jp}, nil, renderregion.JP)
	if got := set.Region(renderregion.EN); got != en {
		t.Fatalf("exact region returned %T", got)
	}
	if got := set.Region(renderregion.Unknown); got != jp {
		t.Fatalf("unset region returned %T, want the default region's provider", got)
	}
	if got := set.Region(" EN "); got != en {
		t.Fatalf("unnormalized region returned %T", got)
	}
	if got := set.Region(renderregion.CN); got != nil {
		t.Fatalf("missing region returned %T, want nil", got)
	}
	ordered := set.Ordered()
	if len(ordered) != 2 || ordered[0] != jp || ordered[1] != en {
		t.Fatalf("ordered providers = %v", ordered)
	}

	legacy := NewRegionSet(nil, en, renderregion.Unknown)
	if got := legacy.Region(renderregion.EN); got != en {
		t.Fatalf("legacy provider for its own region returned %T", got)
	}
	if got := legacy.Region(renderregion.JP); got != nil {
		t.Fatalf("legacy provider served another region: %T", got)
	}
	if ordered := legacy.Ordered(); len(ordered) != 1 || ordered[0] != en {
		t.Fatalf("legacy ordered providers = %v", ordered)
	}
}

func TestRegionSetForRegionFallbackChain(t *testing.T) {
	jp := NewLocalProvider(t.TempDir(), renderregion.JP)
	en := NewLocalProvider(t.TempDir(), renderregion.EN)
	tw := NewLocalProvider(t.TempDir(), renderregion.TW)

	set := NewRegionSet(map[renderregion.Value]MasterDataProvider{renderregion.EN: en, renderregion.JP: jp}, nil, renderregion.EN)
	if got := set.ForRegion(renderregion.JP); got != jp {
		t.Fatalf("exact region returned %T", got)
	}
	if got := set.ForRegion(renderregion.Unknown); got != en {
		t.Fatalf("unset region returned %T, want configured default EN", got)
	}
	if got := set.ForRegion(renderregion.CN); got != en {
		t.Fatalf("missing region returned %T, want default region's provider", got)
	}

	// Default region (JP when unset) is missing: any configured provider wins
	// before the legacy provider.
	onlyTW := NewRegionSet(map[renderregion.Value]MasterDataProvider{renderregion.TW: tw}, en, renderregion.Unknown)
	if got := onlyTW.ForRegion(renderregion.EN); got != tw {
		t.Fatalf("missing region with no default returned %T, want the only configured provider", got)
	}

	// Nil map entries are skipped.
	nilEntries := NewRegionSet(map[renderregion.Value]MasterDataProvider{renderregion.JP: nil}, en, renderregion.Unknown)
	if got := nilEntries.ForRegion(renderregion.EN); got != en {
		t.Fatalf("legacy for own region returned %T", got)
	}
	if got := nilEntries.ForRegion(renderregion.JP); got != nil {
		t.Fatalf("legacy served another region: %T", got)
	}
	if got := nilEntries.ForRegion(renderregion.Unknown); got != nil {
		t.Fatalf("unset region resolves to default JP, legacy EN must not serve it: %T", got)
	}
	if ordered := nilEntries.Ordered(); len(ordered) != 1 || ordered[0] != en {
		t.Fatalf("nil-entry ordered providers = %v", ordered)
	}

	legacyJP := NewRegionSet(nil, jp, renderregion.Unknown)
	if got := legacyJP.ForRegion(renderregion.Unknown); got != jp {
		t.Fatalf("unset region returned %T, want legacy JP", got)
	}
}

func TestRegionSetOrderedPutsKnownRegionsFirstThenByName(t *testing.T) {
	jp := NewLocalProvider(t.TempDir(), renderregion.JP)
	cn := NewLocalProvider(t.TempDir(), renderregion.CN)
	tw := NewLocalProvider(t.TempDir(), renderregion.TW)
	en := NewLocalProvider(t.TempDir(), renderregion.EN)
	kr := NewLocalProvider(t.TempDir(), renderregion.KR)
	zz := NewLocalProvider(t.TempDir(), "zz")
	aa := NewLocalProvider(t.TempDir(), "aa")
	legacy := NewLocalProvider(t.TempDir(), renderregion.JP)
	set := NewRegionSet(map[renderregion.Value]MasterDataProvider{
		"zz": zz, renderregion.KR: kr, renderregion.EN: en, "aa": aa,
		renderregion.TW: tw, renderregion.CN: cn, renderregion.JP: jp,
	}, legacy, renderregion.JP)
	want := []MasterDataProvider{jp, cn, tw, en, kr, aa, zz}
	got := set.Ordered()
	if len(got) != len(want) {
		t.Fatalf("ordered = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ordered[%d] = %v, want %v", i, got[i].Region(), want[i].Region())
		}
	}
}
