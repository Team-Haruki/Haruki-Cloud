package config

import (
	"strings"
	"testing"

	"haruki-cloud/internal/core/upstream"
	"haruki-cloud/internal/storage"
)

func TestOverseasRenderConfigEnv(t *testing.T) {
	t.Setenv("HARUKI_PJSK_RENDER_OVERSEAS_ENABLED", "true")
	t.Setenv("HARUKI_PJSK_RENDER_OVERSEAS_PG_URL", "postgres://jp")
	t.Setenv("HARUKI_PJSK_RENDER_OVERSEAS_CHINA_STORE_PG_URL", "postgres://short")
	var cfg Config
	if err := ApplyEnvOverrides(&cfg); err != nil {
		t.Fatal(err)
	}
	if !cfg.PJSKRender.Overseas.Enabled || cfg.PJSKRender.Overseas.PGURL != "postgres://jp" ||
		cfg.PJSKRender.Overseas.ChinaStore.PGURL != "postgres://short" {
		t.Fatalf("overseas = %+v", cfg.PJSKRender.Overseas)
	}
}

func TestOverseasRenderConfigValidate(t *testing.T) {
	const china = "postgres://cn"
	complete := OverseasRenderConfig{
		Enabled:        true,
		DrawingTargets: []upstream.TargetConfig{{Name: "jp", BaseURL: "http://jp"}},
		PGURL:          "postgres://jp",
		Storage:        storage.ProviderConfig{Scheme: "s3", Bucket: "jp"},
		Hosts:          map[string]string{"jp": "https://jp.example"},
		ChinaStore: ShortLivedStoreConfig{
			PGURL:   "postgres://short",
			Storage: storage.ProviderConfig{Scheme: "s3", Bucket: "short"},
			Hosts:   map[string]string{"cn": "https://short.example"},
		},
	}
	slots := StorageConfig{
		ImageCache: storage.ProviderConfig{Scheme: "s3", Bucket: "cn-images"},
		UserUpload: storage.ProviderConfig{Scheme: "s3", Bucket: "cn-uploads", Mirror: &storage.ProviderConfig{Scheme: "s3", Bucket: "cn-mirror"}},
	}
	if err := complete.Validate(china, StorageConfig{}); err != nil {
		t.Fatalf("complete chain refused: %v", err)
	}
	if err := (OverseasRenderConfig{}).Validate("", StorageConfig{}); err != nil {
		t.Fatalf("absent chain refused: %v", err)
	}
	for want, change := range map[string]func(*OverseasRenderConfig){
		"drawing_targets is empty":                                   func(c *OverseasRenderConfig) { c.DrawingTargets = nil },
		"pg_url is empty":                                            func(c *OverseasRenderConfig) { c.PGURL = " " },
		"must not be the database of image_cache":                    func(c *OverseasRenderConfig) { c.PGURL = china + " " },
		"storage is empty":                                           func(c *OverseasRenderConfig) { c.Storage = storage.ProviderConfig{} },
		"hosts is empty":                                             func(c *OverseasRenderConfig) { c.Hosts = nil },
		"is also the bucket of storage.image_cache":                  func(c *OverseasRenderConfig) { c.Storage.Bucket = "cn-images" },
		"is also the bucket of storage.user_upload":                  func(c *OverseasRenderConfig) { c.Storage.Bucket = "cn-mirror" },
		"overseas.storage must have neither root":                    func(c *OverseasRenderConfig) { c.Storage.Root = "images" },
		"root nor prefix":                                            func(c *OverseasRenderConfig) { c.Storage.Prefix = "/images" },
		"china_store.pg_url is empty":                                func(c *OverseasRenderConfig) { c.ChinaStore = ShortLivedStoreConfig{} },
		"china_store.pg_url must not be the database of image_cache": func(c *OverseasRenderConfig) { c.ChinaStore.PGURL = china },
		"china_store.pg_url must not be the database of overseas":    func(c *OverseasRenderConfig) { c.ChinaStore.PGURL = c.PGURL },
		"china_store.storage is empty":                               func(c *OverseasRenderConfig) { c.ChinaStore.Storage = storage.ProviderConfig{} },
		"china_store.hosts is empty":                                 func(c *OverseasRenderConfig) { c.ChinaStore.Hosts = nil },
		`china_store.storage.bucket "cn-images" is also`:             func(c *OverseasRenderConfig) { c.ChinaStore.Storage.Bucket = "cn-images" },
		"must not have the name of overseas.storage.bucket":          func(c *OverseasRenderConfig) { c.ChinaStore.Storage.Bucket = c.Storage.Bucket },
	} {
		cfg := complete
		change(&cfg)
		if err := (PJSKRenderConfig{Overseas: cfg, ImageCache: ImageCacheConfig{PGURL: china}, Storage: slots}).Validate(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("error = %v, want %q", err, want)
		}
		cfg.Enabled = false
		if err := cfg.Validate(china, slots); err != nil {
			t.Errorf("disabled chain refused: %v", err)
		}
	}
}
