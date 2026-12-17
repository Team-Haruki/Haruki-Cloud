package pjsk

import (
	"context"
	"testing"

	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/subscription"
)

// TestRegionPrefixIsParsedTheSameEverywhere checks that the bot API, the
// command handlers and the birthday-monitor parser agree on which "/<region>"
// prefixes name a region, whatever their case.
func TestRegionPrefixIsParsedTheSameEverywhere(t *testing.T) {
	cases := []struct {
		command    string
		wantRegion string
	}{
		{command: "/烤森生日监听", wantRegion: ""},
		{command: "/jp烤森生日监听", wantRegion: "jp"},
		{command: "/JP烤森生日监听", wantRegion: "jp"},
		{command: "/Cn烤森生日监听", wantRegion: "cn"},
		{command: "/tW 烤森生日监听", wantRegion: "tw"},
	}
	for _, tc := range cases {
		apiRegion, apiOK := explicitRegionFromCommandText(tc.command)
		if apiRegion != tc.wantRegion || apiOK != (tc.wantRegion != "") {
			t.Errorf("%s: API region = %q, %v; want %q", tc.command, apiRegion, apiOK, tc.wantRegion)
		}
		parsed, err := subscription.ParseBirthdayMonitorCommand(tc.command)
		if err != nil {
			t.Fatalf("%s: ParseBirthdayMonitorCommand() error = %v", tc.command, err)
		}
		if parsed.Region != tc.wantRegion || parsed.RegionExplicit != (tc.wantRegion != "") {
			t.Errorf("%s: birthday region = %q, %v; want %q", tc.command, parsed.Region, parsed.RegionExplicit, tc.wantRegion)
		}
	}

	for _, tc := range []struct {
		message    string
		wantRegion string
	}{
		{message: "/JP技能预览 tyw", wantRegion: "jp"},
		{message: "/cN技能预览 tyw", wantRegion: "cn"},
		{message: "/技能预览 tyw", wantRegion: ""},
	} {
		req := BotCommandRequest{
			Platform:       "qq",
			PlatformUserID: "12345",
			MatchedCommand: "/技能预览",
			Message:        onebot11.Message{onebot11.Text(tc.message)},
		}
		resolved, err := resolveBotCommand(context.Background(), req.Message, "music/chart", req, testBotID)
		if err != nil {
			t.Fatalf("%s: resolveBotCommand() error = %v", tc.message, err)
		}
		if tc.wantRegion != "" && (resolved.Region != tc.wantRegion || !resolved.RegionExplicit) {
			t.Errorf("%s: handler region = %q explicit %v; want %q explicit", tc.message, resolved.Region, resolved.RegionExplicit, tc.wantRegion)
		}
		if tc.wantRegion == "" && resolved.RegionExplicit {
			t.Errorf("%s: handler region %q is explicit; want the default", tc.message, resolved.Region)
		}
		apiRegion, apiOK := explicitRegionFromBotRequest(req)
		if apiOK != (tc.wantRegion != "") || apiRegion != tc.wantRegion {
			t.Errorf("%s: API region = %q, %v; want %q", tc.message, apiRegion, apiOK, tc.wantRegion)
		}
	}
}
