package snapshot

import (
	"strings"

	sekaiDB "haruki-cloud/database/sekai"
	"haruki-cloud/internal/pjsk/accountdata"
	"haruki-cloud/internal/pjsk/render/assets"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
)

// RequestProviderFactory builds the snapshot provider chain for one request:
// the live Toolbox provider (when configured) followed by the local fallback
// provider (when AllowFallback). The composition root fills it once; For binds
// the request-scoped asset helper.
//
// Interface-typed fields must be left nil rather than set to a typed-nil
// pointer: set MusicMeta only when the meta loader is non-nil and Fallback only
// when the fallback provider is non-nil, otherwise the nil checks in For pass
// and a nil pointer joins the chain.
type RequestProviderFactory struct {
	// Bindings resolves the bound account; the live provider needs it.
	Bindings *accountdata.BindingService
	// Toolbox reads private game data; the live provider needs it.
	Toolbox *sekaiapi.HarukiToolboxClient
	// Sekai is the sekai DB the snapshot factory builds from.
	Sekai *sekaiDB.Client
	// PrivateData and Built are the process-wide payload and built-snapshot
	// caches; nil disables each cache.
	PrivateData *PrivateDataCache
	Built       *BuiltSnapshotCache
	// MusicMeta supplies music meta per region. Leave nil (not a typed-nil
	// pointer) when there is no meta loader.
	MusicMeta interface{ Get(region string) []byte }
	// Provider is the user_snapshot provider name; the live provider is built
	// only for "toolbox" or "internal_cloud" (case and space insensitive).
	Provider string
	// AllowFallback appends Fallback after the live provider and lets the
	// chain fall through to it.
	AllowFallback bool
	// Fallback is the local snapshot provider. Leave nil (not a typed-nil
	// pointer) when there is none.
	Fallback HarukiSnapshotProvider
}

// For returns the request's provider chain using assetHelper for snapshot
// building: nil when no provider is available, the only provider when there
// is one, otherwise a FallbackSnapshotProvider. A nil factory returns nil.
func (f *RequestProviderFactory) For(assetHelper *assets.AssetHelper) HarukiSnapshotProvider {
	if f == nil {
		return nil
	}
	providers := make([]HarukiSnapshotProvider, 0, 2)
	if primary := f.live(assetHelper); primary != nil {
		providers = append(providers, primary)
	}
	if f.AllowFallback && f.Fallback != nil {
		providers = append(providers, f.Fallback)
	}
	switch len(providers) {
	case 0:
		return nil
	case 1:
		return providers[0]
	default:
		return NewFallbackSnapshotProvider(f.AllowFallback, providers...)
	}
}

func (f *RequestProviderFactory) live(assetHelper *assets.AssetHelper) HarukiSnapshotProvider {
	if f.Bindings == nil {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(f.Provider)) {
	case "toolbox", "internal_cloud":
	default:
		return nil
	}
	if f.Toolbox == nil {
		return nil
	}
	provider := NewToolboxSnapshotProvider(f.Bindings, f.Toolbox, f.Sekai, assetHelper)
	provider = provider.WithPrivateDataCache(f.PrivateData).WithBuiltSnapshotCache(f.Built)
	if f.MusicMeta != nil {
		provider = provider.WithMusicMetaSource(f.MusicMeta)
	}
	return provider
}
