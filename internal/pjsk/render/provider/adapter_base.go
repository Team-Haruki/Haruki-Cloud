package provider

import (
	"context"

	renderregion "haruki-cloud/internal/pjsk/region"
)

// PjskProviderAdapterBase provides common adapter scaffolding embedded by each
// render module's ProviderAdapter. It exposes DefaultRegion and a
// CloneWithContext helper so individual adapters only need a thin
// WithContext wrapper that returns their module-specific DataSource.
type PjskProviderAdapterBase struct {
	P MasterDataProvider
	// Ctx is the request context a per-request clone is bound to. It is nil
	// on the shared adapter a controller is built with.
	Ctx context.Context
}

// NewProviderAdapterBase returns an unbound base: no request context is
// attached until a controller's WithContext clones it with
// CloneWithContext.
func NewProviderAdapterBase(p MasterDataProvider) PjskProviderAdapterBase {
	return PjskProviderAdapterBase{P: p}
}

func (b *PjskProviderAdapterBase) DefaultRegion() renderregion.Value {
	return b.P.Region()
}

// Context returns the request context bound to this adapter. An unbound
// adapter is only used outside a request (startup, warmups, tests), so its
// work runs detached under context.Background().
func (b *PjskProviderAdapterBase) Context() context.Context {
	if b == nil || b.Ctx == nil {
		return context.Background()
	}
	return b.Ctx
}

// CloneWithContext returns a new base bound to ctx; a nil ctx leaves the
// clone unbound. All sub-provider interfaces accept ctx directly, so no
// provider wrapping is needed.
func (b *PjskProviderAdapterBase) CloneWithContext(ctx context.Context) PjskProviderAdapterBase {
	return PjskProviderAdapterBase{P: b.P, Ctx: ctx}
}
