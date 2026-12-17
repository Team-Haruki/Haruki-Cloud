package app

import (
	"testing"

	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/provider"
)

func TestRegionProviderNeverSubstitutesAnotherRegion(t *testing.T) {
	if (*App)(nil).RegionProvider(renderregion.JP) != nil || (*App)(nil).OrderedProviders() != nil {
		t.Fatal("nil app returned providers")
	}
	jp := provider.NewLocalProvider(t.TempDir(), renderregion.JP)
	en := provider.NewLocalProvider(t.TempDir(), renderregion.EN)
	app := &App{
		Config:    Config{DefaultRegion: renderregion.JP},
		Providers: map[renderregion.Value]provider.MasterDataProvider{renderregion.EN: en, renderregion.JP: jp},
	}
	if got := app.RegionProvider(renderregion.EN); got != en {
		t.Fatalf("exact region returned %T", got)
	}
	if got := app.RegionProvider(renderregion.Unknown); got != jp {
		t.Fatalf("unset region returned %T, want the default region's provider", got)
	}
	if got := app.RegionProvider(renderregion.CN); got != nil {
		t.Fatalf("missing region returned %T, want nil", got)
	}
	ordered := app.OrderedProviders()
	if len(ordered) != 2 || ordered[0] != jp || ordered[1] != en {
		t.Fatalf("ordered providers = %v", ordered)
	}

	legacy := &App{Provider: en}
	if got := legacy.RegionProvider(renderregion.EN); got != en {
		t.Fatalf("legacy provider for its own region returned %T", got)
	}
	if got := legacy.RegionProvider(renderregion.JP); got != nil {
		t.Fatalf("legacy provider served another region: %T", got)
	}
	if ordered := legacy.OrderedProviders(); len(ordered) != 1 || ordered[0] != en {
		t.Fatalf("legacy ordered providers = %v", ordered)
	}
	if ordered := (&App{}).OrderedProviders(); len(ordered) != 0 {
		t.Fatalf("empty app ordered providers = %v", ordered)
	}
}
