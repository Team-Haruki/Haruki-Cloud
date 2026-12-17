package handler

import (
	"context"
	"fmt"
	"strings"
	"time"

	renderregion "haruki-cloud/internal/pjsk/region"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	renderprovider "haruki-cloud/internal/pjsk/render/provider"
	"haruki-cloud/internal/pjsk/render/snapshot"

	"haruki-cloud/internal/pjsk/accountdata"
	"haruki-cloud/utils/logger"
)

var snapshotDebugLogger = logger.NewLoggerFromGlobal("PJSKSnapshot")

func resolveSnapshotBySelectorWithError(ctx context.Context, app *renderapp.App, selector snapshot.Selector, opts snapshot.ResolveOptions) (snapshot.Snapshot, error) {
	providerApp := app
	if app != nil {
		contextualApp := *app
		contextualApp.Assets = app.Assets.WithContext(ctx)
		providerApp = &contextualApp
	}
	provider := snapshotProviderFactory(providerApp)
	if provider == nil {
		snapshotDebugLogger.DebugContext(ctx, "snapshot resolve skipped",
			"reason", "provider_unavailable",
			"region", selector.Region.String(),
			"need_mysekai", opts.NeedMySekai,
			"prefer_global_default", opts.PreferGlobalDefault,
		)
		return nil, nil
	}
	tProvider := time.Now()
	snap, err := provider.Resolve(ctx, selector, opts)
	recordCommandStage(ctx, "snapshot.provider", time.Since(tProvider))
	if err != nil {
		snapshotDebugLogger.WarnContext(ctx, "snapshot resolve failed",
			"region", selector.Region.String(),
			"need_mysekai", opts.NeedMySekai,
			"prefer_global_default", opts.PreferGlobalDefault,
			"error_type", fmt.Sprintf("%T", err),
		)
		return nil, err
	}
	snapshotDebugLogger.DebugContext(ctx, "snapshot resolve succeeded",
		"region", selector.Region.String(),
		"need_mysekai", opts.NeedMySekai,
		"prefer_global_default", opts.PreferGlobalDefault,
	)
	if service, ok := snap.(*snapshot.Service); ok && app != nil {
		var frames renderprovider.PlayerFrameProvider
		if master := app.ProviderForRegion(selector.Region); master != nil {
			frames = master.PlayerFrames()
		}
		snap = service.WithPlayerFrames(ctx, frames, app.FrameOverrides, app.FramePreferences)
	}
	return snap, nil
}

var snapshotProviderFactory = defaultSnapshotProviderFactory

func defaultSnapshotProviderFactory(app *renderapp.App) snapshot.HarukiSnapshotProvider {
	if app == nil {
		return nil
	}

	providers := make([]snapshot.HarukiSnapshotProvider, 0, 2)
	if primary := liveSnapshotProvider(app); primary != nil {
		providers = append(providers, primary)
	}
	if app.Config.UserSnapshot.AllowFallback && app.Snapshots != nil {
		providers = append(providers, app.Snapshots)
	}
	switch len(providers) {
	case 0:
		return nil
	case 1:
		return providers[0]
	default:
		return snapshot.NewFallbackSnapshotProvider(app.Config.UserSnapshot.AllowFallback, providers...)
	}
}

func liveSnapshotProvider(app *renderapp.App) snapshot.HarukiSnapshotProvider {
	if app == nil || app.Bindings == nil {
		return nil
	}

	switch strings.ToLower(strings.TrimSpace(app.Config.UserSnapshot.Provider)) {
	case "toolbox", "internal_cloud":
	default:
		return nil
	}

	if app.Toolbox == nil {
		return nil
	}
	provider := snapshot.NewToolboxSnapshotProvider(app.Bindings, app.Toolbox, app.Sekai, app.Assets)
	provider = provider.WithPrivateDataCache(app.PrivateDataCache).WithBuiltSnapshotCache(app.BuiltSnapshotCache)
	if app.MetaLoader != nil {
		provider = provider.WithMusicMetaSource(app.MetaLoader)
	}
	return provider
}

func resolveTargetSnapshot(
	ctx context.Context,
	app *renderapp.App,
	regionStr string,
	platform string,
	platformUserID string,
	pjskUserID string,
	needMySekai bool,
) snapshot.Snapshot {
	snap, _ := resolveTargetSnapshotWithError(ctx, app, regionStr, platform, platformUserID, pjskUserID, needMySekai)
	return snap
}

func resolveTargetSnapshotWithError(
	ctx context.Context,
	app *renderapp.App,
	regionStr string,
	platform string,
	platformUserID string,
	pjskUserID string,
	needMySekai bool,
) (snapshot.Snapshot, error) {
	return resolveTargetSnapshotWithSuiteFields(ctx, app, regionStr, platform, platformUserID, pjskUserID, needMySekai, nil)
}

func resolveTargetSnapshotWithSuiteFields(
	ctx context.Context,
	app *renderapp.App,
	regionStr, platform, platformUserID, pjskUserID string,
	needMySekai bool,
	suiteFields []string,
) (snapshot.Snapshot, error) {
	return resolveSnapshotBySelectorWithError(ctx, app, snapshot.Selector{
		IMPlatform: strings.TrimSpace(platform),
		IMUserID:   strings.TrimSpace(platformUserID),
		Region:     renderregion.Normalize(regionStr),
		PJSKUserID: strings.TrimSpace(pjskUserID),
	}, snapshot.ResolveOptions{
		PreferGlobalDefault: false,
		NeedMySekai:         needMySekai,
		SuiteFields:         suiteFields,
	})
}

func hasUsableSuiteData(binding *accountdata.ResolvedBinding) bool {
	return binding != nil && binding.SuiteVisible
}

// MySekai availability is governed by a dedicated binding flag rather than
// reusing SuiteVisible. This matches the split semantics we want in Cloud and
// keeps suite/mysekai private-data visibility independently configurable.
func hasUsableMySekaiData(binding *accountdata.ResolvedBinding) bool {
	return binding != nil && binding.MySekaiVisible
}

// platformCredentials returns the (platform, platformUserID) pair for toolbox
// key queries. Returns empty strings for "uid" mode (no credentials available).
func platformCredentials(p userQueryParams) (string, string) {
	switch p.Mode {
	case "self":
		return p.Platform, p.PlatformUserID
	case "at_user":
		return p.Platform, p.AtUserID
	default:
		return "", ""
	}
}
