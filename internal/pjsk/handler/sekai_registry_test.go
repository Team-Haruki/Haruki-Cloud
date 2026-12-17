package handler

import (
	"context"
	"testing"

	json "haruki-cloud/internal/jsonutil"
	renderregion "haruki-cloud/internal/pjsk/region"
)

func TestResolveSekaiTriggerStripsRegionPrefixInAnyCase(t *testing.T) {
	cases := []struct {
		trigger      string
		regions      []renderregion.Value
		wantTrigger  string
		wantRegion   renderregion.Value
		wantExplicit bool
	}{
		{trigger: "/jpsk", regions: AllRegions, wantTrigger: "/sk", wantRegion: renderregion.JP, wantExplicit: true},
		{trigger: "/JPsk", regions: AllRegions, wantTrigger: "/sk", wantRegion: renderregion.JP, wantExplicit: true},
		{trigger: "/Cn查卡", regions: AllRegions, wantTrigger: "/查卡", wantRegion: renderregion.CN, wantExplicit: true},
		{trigger: "/sk", regions: AllRegions, wantTrigger: "/sk", wantRegion: renderregion.JP},
		// A region the handler does not serve is not a prefix; the first
		// served region is the default.
		{trigger: "/CNsk", regions: []renderregion.Value{renderregion.TW, renderregion.JP}, wantTrigger: "/CNsk", wantRegion: renderregion.TW},
	}
	for _, tc := range cases {
		input := resolveSekaiTrigger(tc.regions, []string{""}, tc.trigger)
		if input.trigger != tc.wantTrigger || input.region != tc.wantRegion || input.explicitRegion != tc.wantExplicit {
			t.Errorf("resolveSekaiTrigger(%q) = trigger %q region %q explicit %v; want %q %q %v",
				tc.trigger, input.trigger, input.region, input.explicitRegion, tc.wantTrigger, tc.wantRegion, tc.wantExplicit)
		}
	}
}

// TestSekaiHandlerSeesUpperCaseRegionPrefixAsTheBareCommand covers a handler
// that branches on its trigger: "/JP技能预览" must reach it as "/技能预览",
// the same as "/jp技能预览".
func TestSekaiHandlerSeesUpperCaseRegionPrefixAsTheBareCommand(t *testing.T) {
	matched, ok := Commands().Lookup("/jp技能预览")
	if !ok {
		t.Fatal("/jp技能预览 is not registered")
	}
	executable, ok := matched.Handler.(CommandHandler)
	if !ok {
		t.Fatalf("registered handler %T is not a PJSK command handler", matched.Handler)
	}
	for _, trigger := range []string{"/jp技能预览", "/JP技能预览"} {
		resolved, err := executable.Handle(&PjskHandlerContext{
			Context:    context.Background(),
			TriggerCmd: trigger,
			ArgText:    "tyw",
		})
		if err != nil || resolved == nil {
			t.Fatalf("%s: Handle() = %v, %v", trigger, resolved, err)
		}
		if resolved.Region != "jp" || !resolved.RegionExplicit {
			t.Errorf("%s: region = %q explicit %v, want jp explicit", trigger, resolved.Region, resolved.RegionExplicit)
		}
		var params map[string]bool
		if err := json.Unmarshal(resolved.Params, &params); err != nil || !params["skill"] {
			t.Errorf("%s: params = %s (%v), want skill preview", trigger, resolved.Params, err)
		}
	}
}

func TestNewCommandRegistryIsIndependentOfCommands(t *testing.T) {
	registry := NewCommandRegistry()
	if registry == Commands() {
		t.Fatal("NewCommandRegistry returned the shared registry")
	}
	if got, want := len(registry.ListBotRoutes()), len(Commands().ListBotRoutes()); got != want || got == 0 {
		t.Fatalf("NewCommandRegistry has %d routes, Commands has %d", got, want)
	}
	if registry.Match("/jpsk 100").Handler == nil {
		t.Fatal("NewCommandRegistry does not match /jpsk")
	}
}
