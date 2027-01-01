package app

import (
	"testing"
	"time"

	"haruki-cloud/internal/core/upstream"
	"haruki-cloud/internal/core/urlhost"
	"haruki-cloud/internal/pjsk/drawing"
	"haruki-cloud/internal/storage"
	"haruki-cloud/internal/storage/storagetest"
)

func TestOverseasChainSharesNoPlaceWithChina(t *testing.T) {
	china, overseas := storagetest.NewMemory(), storagetest.NewMemory()
	chinaHosts, overseasHosts := urlhost.Single("https://cn.example"), urlhost.Single("https://jp.example")
	shared := &upstream.SharedResources{}
	cfg := Config{
		DrawingBaseURL:          "http://cn-legacy",
		DrawingTargets:          []upstream.TargetConfig{{Name: "cn", BaseURL: "http://cn"}},
		DrawingTimeout:          time.Minute,
		DrawingRetryCount:       2,
		DrawingMaxConcurrency:   7,
		SharedUpstreamResources: shared,
		ImageCachePGURL:         "postgres://cn",
		ImageCacheLocalRoot:     "/cn",
		ImageHosts:              chinaHosts,
		Stores:                  storage.Set{ImageCache: china},
		DrawingArtifact: drawing.ArtifactConfig{
			Endpoints: []string{"*"}, Objects: china, Hosts: chinaHosts, StoreRefBucket: "cn-bucket", StoreRefPaths: []string{"api/pjsk/sk"},
		},
		Overseas: &OverseasConfig{
			DrawingTargets: []upstream.TargetConfig{{Name: "jp", BaseURL: "http://jp"}},
			PGURL:          "postgres://jp", PGMaxOpen: 3,
			Objects: overseas, Bucket: "jp-bucket", Hosts: overseasHosts,
		},
	}
	got := overseasChainConfig(cfg)
	if got.Overseas != nil || got.DrawingBaseURL != "" || got.DrawingTargets[0].Name != "jp" || got.SharedUpstreamResources == shared ||
		got.ImageCachePGURL != "postgres://jp" || got.ImageCachePGMaxOpen != 3 || got.ImageCacheLocalRoot != "" ||
		got.ImageHosts != overseasHosts || got.Stores.ImageCache != overseas || got.DrawingRetryCount != 0 ||
		got.DrawingTimeout != defaultOverseasDrawingTimeout {
		t.Fatalf("overseas chain = %+v", got)
	}
	// What is drawn and how it is delivered stays the same.
	if got.DrawingMaxConcurrency != 7 || got.DrawingArtifact.Endpoints[0] != "*" || got.DrawingArtifact.StoreRefPaths[0] != "api/pjsk/sk" {
		t.Fatalf("render settings changed: %+v", got)
	}
	artifact := appArtifactConfig(t.Context(), got, nil)
	if artifact.Objects != overseas || artifact.Hosts != overseasHosts || artifact.StoreRefBucket != "jp-bucket" {
		t.Fatalf("artifact = %+v", artifact)
	}
	// The chain in China is untouched.
	if cfg.Stores.ImageCache != china || cfg.ImageHosts != chinaHosts || cfg.DrawingArtifact.StoreRefBucket != "cn-bucket" {
		t.Fatalf("chain in China changed: %+v", cfg)
	}
}

func TestIncompleteOverseasChainIsNotUsed(t *testing.T) {
	complete := func() *OverseasConfig {
		return &OverseasConfig{
			DrawingTargets: []upstream.TargetConfig{{Name: "jp", BaseURL: "http://jp"}},
			Objects:        storagetest.NewMemory(), Bucket: "jp", Hosts: urlhost.Single("https://jp.example"),
		}
	}
	client := drawing.NewHarukiDrawingClient("http://cn")
	for name, pgURL := range map[string]string{"no index": "", "broken index": "://invalid"} {
		overseas := complete()
		overseas.PGURL = pgURL
		if chain := attachOverseasChain(t.Context(), client, Config{Overseas: overseas}, nil); chain != (overseasChain{}) {
			t.Errorf("%s: the chain is in use", name)
		}
	}
	if attachOverseasChain(t.Context(), client, Config{}, nil) != (overseasChain{}) ||
		attachOverseasChain(t.Context(), nil, Config{Overseas: complete()}, nil) != (overseasChain{}) {
		t.Error("a chain without settings or without China is in use")
	}
}
