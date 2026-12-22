package handler

import (
	"context"
	"testing"

	pjskalias "haruki-cloud/internal/pjsk/alias"
	"haruki-cloud/internal/pjsk/meta"
	renderregion "haruki-cloud/internal/pjsk/region"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	renderassets "haruki-cloud/internal/pjsk/render/assets"
	renderprofile "haruki-cloud/internal/pjsk/render/profile"
	renderprovider "haruki-cloud/internal/pjsk/render/provider"
	rendersnapshot "haruki-cloud/internal/pjsk/render/snapshot"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/utils/logger"
)

// A populated App wires the snapshot chain, the public profile builder and
// the character resolver from its snapshot, profile, alias and master-data
// fields.
func TestNewRuntimeWiresDataServices(t *testing.T) {
	bindings := newHandlerTestBindingService(t)
	toolbox := sekaiapi.NewToolboxClient(nil)
	privateData := rendersnapshot.NewPrivateDataCache()
	built := rendersnapshot.NewBuiltSnapshotCache()
	loader := meta.NewLoader(logger.NewLogger("test", "ERROR", nil))
	fallback := rendersnapshot.NewStaticSnapshotProvider(&runtimeSnapshotStub{})
	profiles := renderprofile.NewController(runtimeProfileDataSourceStub{region: renderregion.JP}, nil, nil, nil)
	aliasService := &pjskalias.Service{}
	jp := renderprovider.NewLocalProvider(t.TempDir(), renderregion.JP)
	app := &renderapp.App{
		Bindings:           bindings,
		Toolbox:            toolbox,
		PrivateDataCache:   privateData,
		BuiltSnapshotCache: built,
		MetaLoader:         loader,
		Snapshots:          fallback,
		Profiles:           profiles,
		Aliases:            aliasService,
		Providers:          map[renderregion.Value]renderprovider.MasterDataProvider{renderregion.JP: jp},
		Config: renderapp.Config{UserSnapshot: renderapp.UserSnapshotConfig{
			Provider:      "toolbox",
			AllowFallback: true,
		}},
	}
	rt := NewRuntime(app)
	requireRuntimeWiring(t, "data app", rt, map[string]bool{
		"Runtime.services.prefs.hasBindings":     true,
		"Runtime.services.targets.hasBindings":   true,
		"Runtime.services.characters.hasAliases": true,
	})
	services := rt.services

	snapshots := services.snapshots
	factory, ok := snapshots.providers.(*rendersnapshot.RequestProviderFactory)
	if !ok || factory == nil || !snapshots.configured {
		t.Fatalf("snapshot providers = %T, configured = %t", snapshots.providers, snapshots.configured)
	}
	if factory.Bindings != bindings || factory.Toolbox != toolbox || factory.PrivateData != privateData || factory.Built != built ||
		factory.MusicMeta != loader || factory.Fallback != fallback || factory.Provider != "toolbox" || !factory.AllowFallback {
		t.Fatalf("snapshot factory = %+v", factory)
	}
	if snapshots.masterdata.Region(renderregion.JP) != jp {
		t.Fatal("snapshot frames must read the App's master data")
	}

	public := services.publicProfiles
	if public.profiles != profiles || public.targets != services.targets || public.sekaiProfiles != services.sekaiProfiles || public.snapshots != snapshots {
		t.Fatalf("public profiles = %+v", public)
	}

	characters := services.characters
	if !characters.isConfigured() || characters.aliases != characterAliasResolver(aliasService) || characters.regions().Region(renderregion.JP) != jp {
		t.Fatalf("characters = %+v", characters)
	}
	if events := characters.eventSelector(renderregion.JP); events.Region != renderregion.JP {
		t.Fatalf("event selector = %+v", events)
	}
}

// Without the App fields the factory leaves its interface fields nil (not
// typed-nil pointers), and an unconfigured runtime has no provider chain.
func TestNewRuntimeSnapshotFactoryNilFields(t *testing.T) {
	empty := NewRuntime(&renderapp.App{}).services.snapshots
	factory := empty.providers.(*rendersnapshot.RequestProviderFactory)
	if factory.MusicMeta != nil || factory.Fallback != nil {
		t.Fatalf("empty factory interface fields = %#v, %#v", factory.MusicMeta, factory.Fallback)
	}
	if !empty.configured || empty.providers.For(nil) != nil {
		t.Fatal("an empty App has no snapshot provider")
	}

	unconfigured := NewRuntime(nil).services
	if unconfigured.snapshots.configured || unconfigured.snapshots.providers.For(nil) != nil {
		t.Fatal("an unconfigured runtime has no snapshot provider")
	}
	if unconfigured.characters.isConfigured() || unconfigured.publicProfiles.ready() {
		t.Fatal("an unconfigured runtime resolves no characters or profiles")
	}
}

// The provider chain is built around the request assets rebound to the call
// context; only a configured service decorates suite snapshots.
func TestSnapshotServiceRebindsAssetsAndDecoratesWhenConfigured(t *testing.T) {
	assets := &renderassets.AssetHelper{}
	suite := buildFrameSnapshot(t, renderregion.JP, "1111", false)
	var got *renderassets.AssetHelper
	providers := snapshotProvidersFunc(func(helper *renderassets.AssetHelper) rendersnapshot.HarukiSnapshotProvider {
		got = helper
		return &runtimeSnapshotProviderStub{snapshot: suite}
	})

	unconfigured := &snapshotService{providers: providers}
	snap, err := unconfigured.resolveBySelector(context.Background(), assets, rendersnapshot.Selector{Region: renderregion.JP}, rendersnapshot.ResolveOptions{})
	if err != nil || snap != rendersnapshot.Snapshot(suite) {
		t.Fatalf("unconfigured resolve = %T, %v; want the undecorated snapshot", snap, err)
	}
	if got == nil || got == assets {
		t.Fatal("the provider chain must get the assets rebound to the call context")
	}

	configured := &snapshotService{configured: true, providers: providers}
	snap, err = configured.resolveBySelector(context.Background(), assets, rendersnapshot.Selector{Region: renderregion.JP}, rendersnapshot.ResolveOptions{})
	if err != nil || snap == nil || snap == rendersnapshot.Snapshot(suite) {
		t.Fatalf("configured resolve = %v, %v; want a decorated copy", snap, err)
	}

	var nilService *snapshotService
	if snap, err := nilService.resolveBySelector(context.Background(), assets, rendersnapshot.Selector{}, rendersnapshot.ResolveOptions{}); snap != nil || err != nil {
		t.Fatalf("nil service = %v, %v", snap, err)
	}
}

// A nil character resolver behaves like an unconfigured one.
func TestNilCharacterResolverIsUnconfigured(t *testing.T) {
	var chars *characterResolver
	ctx := context.Background()
	if chars.isConfigured() || chars.regions().Ordered() != nil || chars.characterName(ctx, 21) != "" {
		t.Fatal("nil resolver must be unconfigured")
	}
	if _, err := chars.resolveGameCharacterIDByQuery(ctx, renderregion.JP, "miku", "test"); err == nil {
		t.Fatal("nil resolver must not resolve characters")
	}
	if id, ok, err := chars.resolveKnownGameCharacterID(ctx, "miku"); err != nil || !ok || id != 21 {
		t.Fatalf("default nickname = %d, %t, %v", id, ok, err)
	}
	if label := chars.characterLabel(ctx, 21); label.ID != "common.fallback.character" {
		t.Fatalf("label = %+v", label)
	}
	if chars.eventSelector(renderregion.JP).Source != nil {
		t.Fatal("nil resolver has no event source")
	}
}
