package snapshot

import (
	"testing"

	"haruki-cloud/internal/pjsk/accountdata"
	"haruki-cloud/internal/pjsk/render/assets"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
)

type requestFactoryMusicMeta struct{}

func (requestFactoryMusicMeta) Get(string) []byte { return nil }

func TestRequestProviderFactoryChainShapes(t *testing.T) {
	bindings := accountdata.NewBindingService(nil, nil, nil)
	toolbox := &sekaiapi.HarukiToolboxClient{}
	fallback := NewStaticSnapshotProvider(nil)
	privateCache := NewPrivateDataCache()
	builtCache := NewBuiltSnapshotCache()
	meta := requestFactoryMusicMeta{}
	helper := &assets.AssetHelper{}

	live := func(f *RequestProviderFactory) {
		f.Bindings = bindings
		f.Toolbox = toolbox
		f.Provider = " Toolbox "
	}

	tests := []struct {
		name  string
		setup func(*RequestProviderFactory)
		// want is "nil", "live", "fallback" or "chain".
		want string
	}{
		{name: "empty", setup: func(*RequestProviderFactory) {}, want: "nil"},
		{name: "live toolbox", setup: live, want: "live"},
		{name: "live internal_cloud", setup: func(f *RequestProviderFactory) {
			live(f)
			f.Provider = "INTERNAL_CLOUD"
		}, want: "live"},
		{name: "unknown provider name", setup: func(f *RequestProviderFactory) {
			live(f)
			f.Provider = "local"
		}, want: "nil"},
		{name: "missing bindings", setup: func(f *RequestProviderFactory) {
			live(f)
			f.Bindings = nil
		}, want: "nil"},
		{name: "missing toolbox", setup: func(f *RequestProviderFactory) {
			live(f)
			f.Toolbox = nil
		}, want: "nil"},
		{name: "fallback without allow", setup: func(f *RequestProviderFactory) {
			f.Fallback = fallback
		}, want: "nil"},
		{name: "fallback only", setup: func(f *RequestProviderFactory) {
			f.Fallback = fallback
			f.AllowFallback = true
		}, want: "fallback"},
		{name: "allow without fallback", setup: func(f *RequestProviderFactory) {
			live(f)
			f.AllowFallback = true
		}, want: "live"},
		{name: "live with fallback disallowed", setup: func(f *RequestProviderFactory) {
			live(f)
			f.Fallback = fallback
		}, want: "live"},
		{name: "live then fallback", setup: func(f *RequestProviderFactory) {
			live(f)
			f.Fallback = fallback
			f.AllowFallback = true
		}, want: "chain"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := &RequestProviderFactory{PrivateData: privateCache, Built: builtCache, MusicMeta: meta}
			tc.setup(f)
			got := f.For(helper)
			switch tc.want {
			case "nil":
				if got != nil {
					t.Fatalf("For = %T, want nil", got)
				}
			case "live":
				assertLiveToolboxProvider(t, got, bindings, toolbox, privateCache, builtCache, helper, true)
			case "fallback":
				if got != HarukiSnapshotProvider(fallback) {
					t.Fatalf("For = %T, want the fallback provider", got)
				}
			case "chain":
				chain, ok := got.(*FallbackSnapshotProvider)
				if !ok || !chain.allowFallback || len(chain.providers) != 2 {
					t.Fatalf("For = %#v, want a two-provider fallback chain", got)
				}
				assertLiveToolboxProvider(t, chain.providers[0], bindings, toolbox, privateCache, builtCache, helper, true)
				if chain.providers[1] != HarukiSnapshotProvider(fallback) {
					t.Fatalf("chain[1] = %T, want the fallback provider", chain.providers[1])
				}
			}
		})
	}
}

func TestRequestProviderFactoryWithoutMusicMetaAndNilFactory(t *testing.T) {
	if got := (*RequestProviderFactory)(nil).For(nil); got != nil {
		t.Fatalf("nil factory For = %T, want nil", got)
	}
	bindings := accountdata.NewBindingService(nil, nil, nil)
	toolbox := &sekaiapi.HarukiToolboxClient{}
	f := &RequestProviderFactory{Bindings: bindings, Toolbox: toolbox, Provider: "toolbox"}
	assertLiveToolboxProvider(t, f.For(nil), bindings, toolbox, nil, nil, nil, false)
}

func assertLiveToolboxProvider(t *testing.T, got HarukiSnapshotProvider, bindings *accountdata.BindingService, toolbox *sekaiapi.HarukiToolboxClient, privateCache *PrivateDataCache, builtCache *BuiltSnapshotCache, helper *assets.AssetHelper, wantMeta bool) {
	t.Helper()
	provider, ok := got.(*ToolboxSnapshotProvider)
	if !ok {
		t.Fatalf("provider = %T, want *ToolboxSnapshotProvider", got)
	}
	if provider.bindings != bindingLookup(bindings) || provider.client != privateDataClient(toolbox) {
		t.Fatal("live provider does not use the factory's bindings and toolbox client")
	}
	if provider.privateCache != privateCache || provider.builtCache != builtCache {
		t.Fatal("live provider does not use the factory's caches")
	}
	if (provider.metas != nil) != wantMeta {
		t.Fatalf("live provider music meta set = %v, want %v", provider.metas != nil, wantMeta)
	}
	if factory, ok := provider.factory.(*DefaultSnapshotFactory); !ok || factory.assetHelper != helper {
		t.Fatalf("live provider factory = %#v, want a default factory over the request asset helper", provider.factory)
	}
}
