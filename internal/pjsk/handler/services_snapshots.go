package handler

import (
	"context"
	"fmt"
	"strings"
	"time"

	"haruki-cloud/internal/pjsk/accountdata"
	renderregion "haruki-cloud/internal/pjsk/region"
	renderassets "haruki-cloud/internal/pjsk/render/assets"
	"haruki-cloud/internal/pjsk/render/playerframe"
	renderprovider "haruki-cloud/internal/pjsk/render/provider"
	"haruki-cloud/internal/pjsk/render/snapshot"
	"haruki-cloud/utils/logger"
)

var snapshotDebugLogger = logger.NewLoggerFromGlobal("PJSKSnapshot")

// snapshotProviderSource builds the snapshot provider chain of one request
// around its asset helper (snapshot.RequestProviderFactory). For returns nil
// when no provider is available.
type snapshotProviderSource interface {
	For(assetHelper *renderassets.AssetHelper) snapshot.HarukiSnapshotProvider
}

// snapshotService resolves request snapshots through the configured provider
// chain and decorates built suite snapshots with the account's player frames.
// configured is false for an unconfigured runtime, which resolves nothing
// and never decorates. A nil *snapshotService behaves like an unconfigured
// one.
type snapshotService struct {
	configured       bool
	providers        snapshotProviderSource
	masterdata       renderprovider.RegionSet
	frameOverrides   playerframe.Overrides
	framePreferences playerframe.Preferences
}

// isConfigured reports whether s belongs to a configured runtime.
func (s *snapshotService) isConfigured() bool {
	return s != nil && s.configured
}

// resolveBySelector resolves the snapshot selector picks. The provider chain
// is built around assets rebound to ctx.
func (s *snapshotService) resolveBySelector(ctx context.Context, assets *renderassets.AssetHelper, selector snapshot.Selector, opts snapshot.ResolveOptions) (snapshot.Snapshot, error) {
	var provider snapshot.HarukiSnapshotProvider
	if s != nil && s.providers != nil {
		provider = s.providers.For(assets.WithContext(ctx))
	}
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
	if service, ok := snap.(*snapshot.Service); ok && s.configured {
		var frames renderprovider.PlayerFrameProvider
		if master := s.masterdata.ForRegion(selector.Region); master != nil {
			frames = master.PlayerFrames()
		}
		snap = service.WithPlayerFrames(ctx, frames, s.frameOverrides, s.framePreferences)
	}
	return snap, nil
}

// resolveTarget is resolveTargetWithError without the error.
func (s *snapshotService) resolveTarget(
	ctx context.Context,
	assets *renderassets.AssetHelper,
	regionStr string,
	platform string,
	platformUserID string,
	pjskUserID string,
	needMySekai bool,
) snapshot.Snapshot {
	snap, _ := s.resolveTargetWithError(ctx, assets, regionStr, platform, platformUserID, pjskUserID, needMySekai)
	return snap
}

// resolveTargetWithError resolves the snapshot of the bound account
// pjskUserID of (platform, platformUserID) in regionStr.
func (s *snapshotService) resolveTargetWithError(
	ctx context.Context,
	assets *renderassets.AssetHelper,
	regionStr string,
	platform string,
	platformUserID string,
	pjskUserID string,
	needMySekai bool,
) (snapshot.Snapshot, error) {
	return s.resolveTargetWithSuiteFields(ctx, assets, regionStr, platform, platformUserID, pjskUserID, needMySekai, nil)
}

// resolveTargetWithSuiteFields is resolveTargetWithError limited to
// suiteFields (all fields when empty).
func (s *snapshotService) resolveTargetWithSuiteFields(
	ctx context.Context,
	assets *renderassets.AssetHelper,
	regionStr, platform, platformUserID, pjskUserID string,
	needMySekai bool,
	suiteFields []string,
) (snapshot.Snapshot, error) {
	return s.resolveBySelector(ctx, assets, snapshot.Selector{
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
