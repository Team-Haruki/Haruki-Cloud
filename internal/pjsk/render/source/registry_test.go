package source

import (
	"testing"

	renderregion "haruki-cloud/internal/pjsk/region"
)

type fakeSource struct {
	region renderregion.Value
	name   string
}

func (s *fakeSource) DefaultRegion() renderregion.Value {
	return s.region
}

func TestRegistryUsesDefaultAndRegionSpecificSource(t *testing.T) {
	registry := NewRegistry[*fakeSource](renderregion.Unknown)
	jp := &fakeSource{region: renderregion.Value("JP"), name: "jp"}
	cn := &fakeSource{region: renderregion.CN, name: "cn"}

	registry.RegisterSource(jp)
	registry.RegisterSource(cn)

	if got := registry.ResolveRegion(renderregion.Unknown); got != renderregion.JP {
		t.Fatalf("expected default region jp, got %q", got)
	}

	src, ok := registry.SourceForRegion("CN")
	if !ok {
		t.Fatal("expected source for cn")
	}
	if src.name != "cn" {
		t.Fatalf("expected cn source, got %q", src.name)
	}
}

func TestRegistryFallsBackToFirstRegisteredSource(t *testing.T) {
	registry := NewRegistry[*fakeSource](renderregion.JP)
	jp := &fakeSource{region: renderregion.JP, name: "jp"}

	registry.RegisterSource(jp)

	src, ok := registry.SourceForRegion(renderregion.Unknown)
	if !ok {
		t.Fatal("expected fallback source")
	}
	if src.name != "jp" {
		t.Fatalf("expected jp fallback, got %q", src.name)
	}
}

func TestRegistryDoesNotFallbackForExplicitRegion(t *testing.T) {
	registry := NewRegistry[*fakeSource](renderregion.JP)
	registry.RegisterSource(&fakeSource{region: renderregion.JP, name: "jp"})

	if _, ok := registry.SourceForRegion(renderregion.TW); ok {
		t.Fatal("expected explicit tw lookup without a tw source to fail")
	}
}

func TestRegistryReplacingRegionUpdatesOrderedSources(t *testing.T) {
	registry := NewRegistry[*fakeSource](renderregion.JP)
	registry.RegisterSource(&fakeSource{region: renderregion.JP, name: "jp-old"})
	registry.RegisterSource(&fakeSource{region: renderregion.CN, name: "cn"})
	registry.RegisterSource(&fakeSource{region: renderregion.JP, name: "jp-new"})

	ordered := registry.OrderedSources()
	if len(ordered) != 2 {
		t.Fatalf("expected 2 ordered sources after replacement, got %d", len(ordered))
	}
	if ordered[0].name != "jp-new" || ordered[1].name != "cn" {
		t.Fatalf("expected [jp-new cn] in original position order, got [%s %s]", ordered[0].name, ordered[1].name)
	}

	src, ok := registry.SourceForRegion(renderregion.JP)
	if !ok || src.name != "jp-new" {
		t.Fatalf("expected jp-new for explicit jp lookup, got %+v ok=%v", src, ok)
	}
}

func TestRegistryFallbackUsesReplacedSource(t *testing.T) {
	registry := NewRegistry[*fakeSource](renderregion.Unknown)
	registry.RegisterSource(&fakeSource{region: renderregion.TW, name: "tw-old"})
	registry.RegisterSource(&fakeSource{region: renderregion.TW, name: "tw-new"})

	// Unknown resolves to default region tw (first registered); the replaced
	// source must win both the map lookup and the ordered fallback.
	src, ok := registry.SourceForRegion(renderregion.Unknown)
	if !ok || src.name != "tw-new" {
		t.Fatalf("expected tw-new fallback, got %+v ok=%v", src, ok)
	}
}
