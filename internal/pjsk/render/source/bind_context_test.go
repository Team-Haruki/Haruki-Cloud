package source

import (
	"context"
	"testing"

	renderregion "haruki-cloud/internal/pjsk/region"
)

type narrowSource interface {
	DefaultRegion() renderregion.Value
}

type wideSource interface {
	narrowSource
	Name() string
}

type ctxKey struct{}

// bindableSource binds to the registry's own type.
type bindableSource struct {
	region renderregion.Value
	ctx    context.Context
}

func (s *bindableSource) DefaultRegion() renderregion.Value { return s.region }
func (s *bindableSource) Name() string                      { return "bindable" }
func (s *bindableSource) WithContext(ctx context.Context) narrowSource {
	return &bindableSource{region: s.region, ctx: ctx}
}

// wideBindableSource binds to a wider interface than the registry holds.
type wideBindableSource struct {
	region renderregion.Value
	ctx    context.Context
}

func (s *wideBindableSource) DefaultRegion() renderregion.Value { return s.region }
func (s *wideBindableSource) Name() string                      { return "wide" }
func (s *wideBindableSource) WithContext(ctx context.Context) wideSource {
	return &wideBindableSource{region: s.region, ctx: ctx}
}

func boundValue(src narrowSource) any {
	switch s := src.(type) {
	case *bindableSource:
		if s.ctx != nil {
			return s.ctx.Value(ctxKey{})
		}
	case *wideBindableSource:
		if s.ctx != nil {
			return s.ctx.Value(ctxKey{})
		}
	}
	return nil
}

func TestBindContextBindsMatchingSourcesAndKeepsOrder(t *testing.T) {
	registry := NewRegistry[narrowSource](renderregion.CN)
	plain := &fakeSource{region: renderregion.TW}
	registry.RegisterSource(&bindableSource{region: renderregion.JP})
	registry.RegisterSource(plain)
	registry.RegisterSource(&wideBindableSource{region: renderregion.EN})

	ctx := context.WithValue(t.Context(), ctxKey{}, "request")
	bound := BindContext(registry, ctx)
	if bound == registry {
		t.Fatal("BindContext must return a new registry")
	}
	if got := bound.ResolveRegion(renderregion.Unknown); got != renderregion.CN {
		t.Fatalf("default region = %q, want cn", got)
	}
	ordered := bound.OrderedSources()
	if len(ordered) != 3 || ordered[0].DefaultRegion() != renderregion.JP || ordered[1] != narrowSource(plain) || ordered[2].DefaultRegion() != renderregion.EN {
		t.Fatalf("bound order = %+v", ordered)
	}
	if got := boundValue(ordered[0]); got != "request" {
		t.Fatalf("matching source context = %v", got)
	}
	// BindContext only recognizes WithContext returning the registry type.
	if got := boundValue(ordered[2]); got != nil {
		t.Fatalf("wide source bound by BindContext: %v", got)
	}
	// The original registry is untouched.
	if src, _ := registry.SourceForRegion(renderregion.JP); boundValue(src) != nil {
		t.Fatal("BindContext mutated the original source")
	}
}

func TestBindContextAsBindsWiderReturnTypes(t *testing.T) {
	registry := NewRegistry[narrowSource](renderregion.Unknown)
	registry.RegisterSource(&wideBindableSource{region: renderregion.JP})
	registry.RegisterSource(&bindableSource{region: renderregion.KR})

	ctx := context.WithValue(t.Context(), ctxKey{}, "wide")
	bound := BindContextAs[narrowSource, wideSource](registry, ctx)
	jp, _ := bound.SourceForRegion(renderregion.JP)
	if got := boundValue(jp); got != "wide" {
		t.Fatalf("wide source context = %v", got)
	}
	kr, _ := bound.SourceForRegion(renderregion.KR)
	if got := boundValue(kr); got != nil {
		t.Fatalf("narrow-binding source bound through wide type: %v", got)
	}
}

func TestRegistryMapAndNilRegistry(t *testing.T) {
	if BindContext[narrowSource](nil, t.Context()) != nil {
		t.Fatal("nil registry should bind to nil")
	}
	registry := NewRegistry[*fakeSource](renderregion.Unknown)
	registry.RegisterSource(&fakeSource{region: renderregion.JP, name: "jp"})
	registry.RegisterSource(&fakeSource{region: renderregion.CN, name: "cn"})
	mapped := registry.Map(func(src *fakeSource) *fakeSource {
		if src.name == "cn" {
			return nil
		}
		return &fakeSource{region: src.region, name: src.name + "-mapped"}
	})
	if got := mapped.ResolveRegion(renderregion.Unknown); got != renderregion.JP {
		t.Fatalf("mapped default region = %q", got)
	}
	ordered := mapped.OrderedSources()
	if len(ordered) != 1 || ordered[0].name != "jp-mapped" {
		t.Fatalf("mapped sources = %+v", ordered)
	}
}
