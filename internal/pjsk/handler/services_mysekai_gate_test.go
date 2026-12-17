package handler

import (
	"testing"

	harukiConfig "haruki-cloud/config"
	"haruki-cloud/internal/pjsk/accountdata"
	renderapp "haruki-cloud/internal/pjsk/render/app"
)

// cnMySekaiGate is a MySekai gate whose CN allowlist is entries.
func cnMySekaiGate(entries ...harukiConfig.MySekaiCNWhitelistEntry) *mysekaiGate {
	return &mysekaiGate{allowCN: entries, attempts: (*accountdata.BanService)(nil)}
}

// cnMySekaiApp is an App whose CN MySekai allowlist is entries.
func cnMySekaiApp(entries ...harukiConfig.MySekaiCNWhitelistEntry) *renderapp.App {
	return &renderapp.App{Config: renderapp.Config{AllowCNMySekai: entries}}
}

func TestIsMySekaiRegionAllowedMatchesWhitelistedBot(t *testing.T) {
	gate := cnMySekaiGate(harukiConfig.MySekaiCNWhitelistEntry{Platform: "qq", GroupID: "123456", BotID: "11451419"})

	allowed := gate.isRegionAllowed(&CommandRequest{
		RequesterPlatform: "qq",
		RequesterGroupID:  "123456",
		RequesterBotID:    "11451419",
	}, "cn")
	if !allowed {
		t.Fatal("expected whitelisted bot to be allowed")
	}
}

func TestIsMySekaiRegionAllowedRejectsDifferentBot(t *testing.T) {
	gate := cnMySekaiGate(harukiConfig.MySekaiCNWhitelistEntry{Platform: "qq", GroupID: "123456", BotID: "11451419"})

	allowed := gate.isRegionAllowed(&CommandRequest{
		RequesterPlatform: "qq",
		RequesterGroupID:  "123456",
		RequesterBotID:    "1919810",
	}, "cn")
	if allowed {
		t.Fatal("expected different bot to be rejected")
	}
}

func TestIsMySekaiRegionAllowedKeepsLegacyGroupWhitelist(t *testing.T) {
	gate := cnMySekaiGate(harukiConfig.MySekaiCNWhitelistEntry{Platform: "qq", GroupID: "123456"})

	allowed := gate.isRegionAllowed(&CommandRequest{
		RequesterPlatform: "qq",
		RequesterGroupID:  "123456",
		RequesterBotID:    "1919810",
	}, "cn")
	if !allowed {
		t.Fatal("expected legacy whitelist entry without bot id to remain valid")
	}
}

func TestIsMySekaiDeckRegionAllowedAlwaysAllowsCNDeckMode(t *testing.T) {
	allowed := cnMySekaiGate().isDeckRegionAllowed(&CommandRequest{
		Mode:              "deck-mysekai",
		RequesterPlatform: "qq",
		RequesterGroupID:  "123456",
		RequesterBotID:    "1919810",
	}, "cn")
	if !allowed {
		t.Fatal("expected deck-mysekai to bypass CN mysekai whitelist")
	}
}

func TestIsMySekaiModeRegionAllowedAllowsCNHousingSK(t *testing.T) {
	allowed := cnMySekaiGate().isModeRegionAllowed(&CommandRequest{
		Mode:              "mysekai-housing-sk",
		RequesterPlatform: "qq",
		RequesterGroupID:  "123456",
		RequesterBotID:    "1919810",
	}, "cn")
	if !allowed {
		t.Fatal("expected mysekai-housing-sk to bypass CN mysekai whitelist")
	}
}

func TestIsMySekaiModeRegionAllowedStillRejectsOtherCNMySekai(t *testing.T) {
	allowed := cnMySekaiGate().isModeRegionAllowed(&CommandRequest{
		Mode:              "mysekai-resource",
		RequesterPlatform: "qq",
		RequesterGroupID:  "123456",
		RequesterBotID:    "1919810",
	}, "cn")
	if allowed {
		t.Fatal("expected other CN mysekai modes to keep using the whitelist")
	}
}

// The birthday monitor routes call the exported policy directly, without a
// CommandRequest.
func TestMySekaiRegionAllowedAppliesTheCNAllowlist(t *testing.T) {
	app := cnMySekaiApp(harukiConfig.MySekaiCNWhitelistEntry{Platform: "qq", GroupID: "123456", BotID: "11451419"})
	rt := NewRuntime(app)
	policy := rt.MySekaiRegionPolicy()

	for _, tt := range []struct {
		platform, group, bot, region string
		want                         bool
	}{
		{"qq", "999", "1", "jp", true},
		{"qq", "999", "1", " CN ", false},
		{"QQ", "123456", "11451419", "cn", true},
		{"qq", "123456", "1919810", "cn", false},
		{"qq", "654321", "11451419", "cn", false},
	} {
		if got := rt.MySekaiRegionAllowed(tt.platform, tt.group, tt.bot, tt.region); got != tt.want {
			t.Errorf("MySekaiRegionAllowed(%q, %q, %q, %q) = %t, want %t", tt.platform, tt.group, tt.bot, tt.region, got, tt.want)
		}
		if got := policy(tt.platform, tt.group, tt.bot, tt.region); got != tt.want {
			t.Errorf("MySekaiRegionPolicy(%q, %q, %q, %q) = %t, want %t", tt.platform, tt.group, tt.bot, tt.region, got, tt.want)
		}
	}
	if gate := rt.services.mysekaiGate; gate.isRegionAllowed(nil, "cn") || !gate.isRegionAllowed(nil, "jp") {
		t.Fatal("a nil command must be refused CN only")
	}
}

// The allowlist is the App's: the process-wide config is never consulted,
// and an App without one (or no App) opens CN to nobody.
func TestMySekaiRegionAllowedReadsTheInjectedAllowlistOnly(t *testing.T) {
	original := harukiConfig.Cfg.PJSK.AllowCNMySekai
	harukiConfig.Cfg.PJSK.AllowCNMySekai = []harukiConfig.MySekaiCNWhitelistEntry{{Platform: "qq", GroupID: "123456"}}
	t.Cleanup(func() { harukiConfig.Cfg.PJSK.AllowCNMySekai = original })

	if NewRuntime(cnMySekaiApp()).MySekaiRegionAllowed("qq", "123456", "1", "cn") {
		t.Fatal("global allow_cn_mysekai leaked into an App without an allowlist")
	}
	if NewRuntime(nil).MySekaiRegionAllowed("qq", "123456", "1", "cn") || !NewRuntime(nil).MySekaiRegionAllowed("qq", "123456", "1", "jp") {
		t.Fatal("a nil App must refuse CN only")
	}
}
