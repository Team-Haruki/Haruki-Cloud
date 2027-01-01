package drawsite

import (
	"context"
	"net/http"
	"testing"

	"haruki-cloud/internal/core/chatapp"
)

func answer(value string) http.Header {
	h := http.Header{}
	if value != "" {
		h.Set("X-Haruki-Abroad-Render", value)
	}
	return h
}

func TestWishOfTheRequest(t *testing.T) {
	for _, tc := range []struct {
		platform, region string
		want             bool
	}{
		{"qq", "", false},
		{"qq", "auto", false},
		{"qq", "cn", false},
		{"qq", "overseas", true},
		{"qq", " Overseas ", true},
		{"qq", "mars", false},
		{chatapp.QQBot, "", false},
		{chatapp.QQBot, "overseas", true},
		{chatapp.Discord, "", true},
		{chatapp.Telegram, "auto", true},
		{chatapp.Telegram, "mars", true},
		{chatapp.Discord, "cn", false},
	} {
		if got := IsOverseas(WithRequest(context.Background(), tc.platform, tc.region)); got != tc.want {
			t.Errorf("%s/%q: overseas = %v, want %v", tc.platform, tc.region, got, tc.want)
		}
	}
}

func TestClosedPlatformIsTheSenderNotTheSite(t *testing.T) {
	for platform, want := range map[string]bool{"qq": false, chatapp.QQBot: false, chatapp.Discord: true, chatapp.Telegram: true} {
		for _, region := range []string{China, Overseas} {
			ctx := WithRequest(t.Context(), platform, region)
			KeepInChina(ctx)
			if IsClosedPlatform(ctx) != want {
				t.Errorf("%s/%s: closed platform = %v", platform, region, !want)
			}
		}
	}
	if IsClosedPlatform(t.Context()) {
		t.Error("work without a request belongs to a closed platform")
	}
}

func TestWorkWithoutARequestStaysInChina(t *testing.T) {
	ctx := context.Background()
	NoteCapturedRead(ctx, answer("allowed"))
	KeepInChina(ctx)
	var none context.Context // the drawing client's own work has none
	if IsOverseas(ctx) || IsOverseas(none) {
		t.Fatal("work without a request was sent overseas")
	}
}

func TestCapturedDataNeedsConsentInEveryRead(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reads []string
		want  bool
	}{
		{"no captured data", nil, true},
		{"consent", []string{"allowed"}, true},
		{"no answer", []string{""}, false},
		{"another value", []string{"denied"}, false},
		{"one of two", []string{"allowed", ""}, false},
		{"consent does not undo a refusal", []string{"", "allowed"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := WithRequest(context.Background(), "qq", Overseas)
			for _, read := range tc.reads {
				// Reads run on contexts derived from the request's.
				child, cancel := context.WithCancel(ctx)
				NoteCapturedRead(child, answer(read))
				cancel()
			}
			if got := IsOverseas(ctx); got != tc.want {
				t.Fatalf("overseas = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestConsentNeverOverridesTheWish(t *testing.T) {
	ctx := WithRequest(context.Background(), "qq", China)
	NoteCapturedRead(ctx, answer("allowed"))
	if IsOverseas(ctx) {
		t.Fatal("a request for China was sent overseas")
	}
}
