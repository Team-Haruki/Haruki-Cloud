package handler

import (
	"context"

	"haruki-cloud/internal/pjsk/accountdata"
	"haruki-cloud/internal/pjsk/chartstyle"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	"haruki-cloud/internal/pjsk/sklayout"
)

func resolveHarukiUserChartStyle(ctx context.Context, app *renderapp.App, harukiUserID int) string {
	if app == nil || app.PJSK == nil || harukiUserID <= 0 {
		return ""
	}

	settings, err := accountdata.GetUserSettings(ctx, app.PJSK, harukiUserID)
	if err != nil || settings == nil {
		return ""
	}
	return chartstyle.Normalize(settings.ChartStyle)
}

func resolveRequesterHarukiUserChartStyle(ctx context.Context, app *renderapp.App, platform, platformUserID string) string {
	if app == nil || app.Bindings == nil {
		return ""
	}

	harukiUserID, _, err := app.Bindings.ResolveUserBinding(
		ctx,
		platform,
		platformUserID,
		accountdata.GlobalDefaultBindingScope,
	)
	if harukiUserID <= 0 {
		return ""
	}
	if err != nil && harukiUserID == 0 {
		return ""
	}
	return resolveHarukiUserChartStyle(ctx, app, harukiUserID)
}

func resolveHarukiUserSKLayout(ctx context.Context, app *renderapp.App, harukiUserID int) string {
	if app == nil || app.PJSK == nil || harukiUserID <= 0 {
		return ""
	}

	settings, err := accountdata.GetUserSettings(ctx, app.PJSK, harukiUserID)
	if err != nil || settings == nil {
		return ""
	}
	return sklayout.Normalize(settings.SKLayout)
}

// resolveRequesterHarukiUserSKLayout is the layout the requester chose for the
// player-centred SK images (ranking query, check room, check water meter,
// player trace); "" means none chosen (sklayout.Default applies).
func resolveRequesterHarukiUserSKLayout(ctx context.Context, app *renderapp.App, platform, platformUserID string) string {
	// Every ranking query passes through here, so a deployment without a
	// binding store must read as "no preference", not fail the query.
	if app == nil || app.Bindings == nil || !app.Bindings.IsReady() {
		return ""
	}

	harukiUserID, _, _ := app.Bindings.ResolveUserBinding(
		ctx,
		platform,
		platformUserID,
		accountdata.GlobalDefaultBindingScope,
	)
	if harukiUserID <= 0 {
		return ""
	}
	return resolveHarukiUserSKLayout(ctx, app, harukiUserID)
}
