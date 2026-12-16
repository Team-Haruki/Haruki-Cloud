package sk

import (
	"net/http"
	"testing"
)

func TestForecastSourceURLsDefaultToCurrentHosts(t *testing.T) {
	provider := NewRemoteForecastProviderWithConfig(ForecastConfig{})
	for _, tc := range []struct{ got, want string }{
		{provider.thirtyThreeKitURL(), "https://sekai-data.3-3.dev/predict.json"},
		{provider.moesekaiURL("jp", 150), "https://rk.exmeaning.com/public/event/150/latest?region=jp"},
		{provider.snowyLegacyURL("jp/", 150), "https://sekaibangdan.exmeaning.com/api/public/v1/jp/data/150"},
		{provider.sekaRunURL("en/"), "https://jiiku831.github.io/en/data/sekarun.js"},
	} {
		if tc.got != tc.want {
			t.Fatalf("default source URL = %q, want %q", tc.got, tc.want)
		}
	}
	if _, ok := provider.http.GetClient().Transport.(*http.Transport); !ok {
		t.Fatalf("forecast client transport = %T, want the tuned upstream transport", provider.http.GetClient().Transport)
	}
}

func TestForecastSourceURLsAreConfigurable(t *testing.T) {
	provider := NewRemoteForecastProviderWithConfig(ForecastConfig{Sources: ForecastSourceURLs{
		ThirtyThreeKit: " https://mirror.invalid/predict.json ",
		Moesekai:       "https://moe.invalid/",
		SnowyLegacy:    "https://snowy.invalid",
		SekaRun:        "https://seka.invalid/mirror/",
	}})
	for _, tc := range []struct{ got, want string }{
		{provider.thirtyThreeKitURL(), "https://mirror.invalid/predict.json"},
		{provider.moesekaiURL("cn", 7), "https://moe.invalid/public/event/7/latest?region=cn"},
		{provider.snowyLegacyURL("", 7), "https://snowy.invalid/api/public/v1/data/7"},
		{provider.sekaRunURL("en/"), "https://seka.invalid/mirror/en/data/sekarun.js"},
	} {
		if tc.got != tc.want {
			t.Fatalf("configured source URL = %q, want %q", tc.got, tc.want)
		}
	}
}
