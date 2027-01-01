package config

import (
	"testing"
	"time"
)

func TestThirdPartySourceEnvOverrides(t *testing.T) {
	t.Setenv("HARUKI_PJSK_RENDER_SK_FORECAST_THIRTY_THREE_KIT_URL", "https://kit.invalid/predict.json")
	t.Setenv("HARUKI_PJSK_RENDER_SK_FORECAST_THIRTY_THREE_KIT_CHEERFUL_URL", "https://kit.invalid/cheerful_predict.json")
	t.Setenv("HARUKI_PJSK_RENDER_SK_FORECAST_MOESEKAI_BASE_URL", "https://moe.invalid")
	t.Setenv("HARUKI_PJSK_RENDER_SK_FORECAST_SNOWY_LEGACY_BASE_URL", "https://snowy.invalid")
	t.Setenv("HARUKI_PJSK_RENDER_SK_FORECAST_SEKARUN_BASE_URL", "https://seka.invalid")
	t.Setenv("HARUKI_PJSK_RENDER_MYSEKAI_FIXTURE_FRIENDCODES_DISABLED", "true")
	t.Setenv("HARUKI_PJSK_RENDER_MYSEKAI_FIXTURE_FRIENDCODES_URL", "https://fixtures.invalid/api/")
	t.Setenv("HARUKI_PJSK_RENDER_MYSEKAI_FIXTURE_FRIENDCODES_LABEL", "mirror")
	t.Setenv("HARUKI_PJSK_RENDER_MYSEKAI_FIXTURE_FRIENDCODES_TTL", "1h")
	t.Setenv("HARUKI_PJSK_RENDER_MYSEKAI_FIXTURE_FRIENDCODES_FAILURE_TTL", "2m")
	t.Setenv("HARUKI_PJSK_RENDER_MYSEKAI_FIXTURE_FRIENDCODES_TIMEOUT", "3s")

	var cfg Config
	if err := ApplyEnvOverrides(&cfg); err != nil {
		t.Fatal(err)
	}
	forecast := cfg.PJSKRender.SKForecast
	if forecast.ThirtyThreeKitCheerfulURL != "https://kit.invalid/cheerful_predict.json" ||
		forecast.ThirtyThreeKitURL != "https://kit.invalid/predict.json" || forecast.MoesekaiBaseURL != "https://moe.invalid" ||
		forecast.SnowyLegacyBaseURL != "https://snowy.invalid" || forecast.SekaRunBaseURL != "https://seka.invalid" {
		t.Fatalf("forecast sources = %+v", forecast)
	}
	fixtures := cfg.PJSKRender.MySekaiFixtureFriendcodes
	if !fixtures.Disabled || fixtures.URL != "https://fixtures.invalid/api/" || fixtures.Label != "mirror" ||
		fixtures.TTL != time.Hour || fixtures.FailureTTL != 2*time.Minute || fixtures.Timeout != 3*time.Second {
		t.Fatalf("fixture friendcodes = %+v", fixtures)
	}
}
