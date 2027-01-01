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
	var cfg Config
	if err := ApplyEnvOverrides(&cfg); err != nil {
		t.Fatal(err)
	}
	if !cfg.PJSKRender.Overseas.Enabled || cfg.PJSKRender.Overseas.PGURL != "postgres://jp" {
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
	}
	if err := complete.Validate(china); err != nil {
		t.Fatalf("complete chain refused: %v", err)
	}
	if err := (OverseasRenderConfig{}).Validate(""); err != nil {
		t.Fatalf("absent chain refused: %v", err)
	}
	for want, change := range map[string]func(*OverseasRenderConfig){
		"drawing_targets is empty":                func(c *OverseasRenderConfig) { c.DrawingTargets = nil },
		"pg_url is empty":                         func(c *OverseasRenderConfig) { c.PGURL = " " },
		"must not be the database of image_cache": func(c *OverseasRenderConfig) { c.PGURL = china + " " },
		"storage is empty":                        func(c *OverseasRenderConfig) { c.Storage = storage.ProviderConfig{} },
		"hosts is empty":                          func(c *OverseasRenderConfig) { c.Hosts = nil },
	} {
		cfg := complete
		change(&cfg)
		if err := (PJSKRenderConfig{Overseas: cfg, ImageCache: ImageCacheConfig{PGURL: china}}).Validate(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("error = %v, want %q", err, want)
		}
		cfg.Enabled = false
		if err := cfg.Validate(china); err != nil {
			t.Errorf("disabled chain refused: %v", err)
		}
	}
}
