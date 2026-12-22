package handler

import (
	"context"

	pjskschema "haruki-cloud/ent/pjsk/schema"
	"haruki-cloud/internal/pjsk/accountdata"
	"haruki-cloud/internal/pjsk/chartstyle"
	"haruki-cloud/internal/pjsk/displaytime"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/internal/pjsk/sklayout"
)

// preferenceBindings resolves a requester's Haruki user for the display
// preferences (the binding service).
type preferenceBindings interface {
	ResolveUserBinding(ctx context.Context, platform, platformUserID, server string) (int, *accountdata.ResolvedBinding, error)
	IsReady() bool
}

// userSettingsReader reads a Haruki user's stored settings (the user
// settings store).
type userSettingsReader interface {
	Get(ctx context.Context, harukiUserID int) (*pjskschema.UserSettings, error)
}

// userPreferences are a user's display preferences: time zone, chart style,
// SK layout and the enabled difficulties. Every read degrades to the
// default when the user, the binding or the settings store is unavailable.
// A nil *userPreferences behaves like an unconfigured one.
type userPreferences struct {
	bindings    preferenceBindings
	hasBindings bool
	settings    userSettingsReader
	hasSettings bool
}

// userSettings is the stored settings of harukiUserID, nil when the store is
// not configured, the user is unknown or the read fails.
func (p *userPreferences) userSettings(ctx context.Context, harukiUserID int) *pjskschema.UserSettings {
	if p == nil || !p.hasSettings || harukiUserID <= 0 {
		return nil
	}
	settings, err := p.settings.Get(ctx, harukiUserID)
	if err != nil {
		return nil
	}
	return settings
}

// requesterHarukiUserID is the Haruki user of the requester's global default
// binding, 0 when it cannot be resolved.
func (p *userPreferences) requesterHarukiUserID(ctx context.Context, platform, platformUserID string) int {
	if p == nil || !p.hasBindings {
		return 0
	}
	harukiUserID, _, err := p.bindings.ResolveUserBinding(ctx, platform, platformUserID, accountdata.GlobalDefaultBindingScope)
	if harukiUserID <= 0 {
		return 0
	}
	if err != nil && harukiUserID == 0 {
		return 0
	}
	return harukiUserID
}

// timeZone is the display time zone of harukiUserID
// (displaytime.DefaultTimeZone when none is stored).
func (p *userPreferences) timeZone(ctx context.Context, harukiUserID int) string {
	settings := p.userSettings(ctx, harukiUserID)
	if settings == nil {
		return displaytime.DefaultTimeZone
	}
	return displaytime.NormalizeTimeZone(settings.TimeZone)
}

// requesterTimeZone is the display time zone of the requester.
func (p *userPreferences) requesterTimeZone(ctx context.Context, platform, platformUserID string) string {
	harukiUserID := p.requesterHarukiUserID(ctx, platform, platformUserID)
	if harukiUserID <= 0 {
		return displaytime.DefaultTimeZone
	}
	return p.timeZone(ctx, harukiUserID)
}

// chartStyle is the chart style of harukiUserID ("" when none is stored).
func (p *userPreferences) chartStyle(ctx context.Context, harukiUserID int) string {
	settings := p.userSettings(ctx, harukiUserID)
	if settings == nil {
		return ""
	}
	return chartstyle.Normalize(settings.ChartStyle)
}

// requesterChartStyle is the chart style of the requester.
func (p *userPreferences) requesterChartStyle(ctx context.Context, platform, platformUserID string) string {
	harukiUserID := p.requesterHarukiUserID(ctx, platform, platformUserID)
	if harukiUserID <= 0 {
		return ""
	}
	return p.chartStyle(ctx, harukiUserID)
}

// skLayout is the SK layout of harukiUserID ("" when none is stored).
func (p *userPreferences) skLayout(ctx context.Context, harukiUserID int) string {
	settings := p.userSettings(ctx, harukiUserID)
	if settings == nil {
		return ""
	}
	return sklayout.Normalize(settings.SKLayout)
}

// requesterSKLayout is the layout the requester chose for the player-centred
// SK images (ranking query, check room, check water meter, player trace);
// "" means none chosen (sklayout.Default applies).
func (p *userPreferences) requesterSKLayout(ctx context.Context, platform, platformUserID string) string {
	// Every ranking query passes through here, so a deployment without a
	// binding store must read as "no preference", not fail the query.
	if p == nil || !p.hasBindings || !p.bindings.IsReady() {
		return ""
	}
	harukiUserID, _, _ := p.bindings.ResolveUserBinding(ctx, platform, platformUserID, accountdata.GlobalDefaultBindingScope)
	if harukiUserID <= 0 {
		return ""
	}
	return p.skLayout(ctx, harukiUserID)
}

// enabledDifficulties is the difficulties harukiUserID enabled for the
// arrest summary, nil when none are stored.
func (p *userPreferences) enabledDifficulties(ctx context.Context, harukiUserID int) []sekaiapi.MusicDifficultyType {
	settings := p.userSettings(ctx, harukiUserID)
	if settings == nil {
		return nil
	}
	return accountdata.EnabledDifficulties(settings)
}
