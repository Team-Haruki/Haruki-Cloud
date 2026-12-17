package handler

import (
	"context"
	"errors"
	"haruki-cloud/internal/pjsk/accountdata"
	"slices"
	"strings"

	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	"haruki-cloud/internal/pjsk/render/snapshot"
	"haruki-cloud/utils/usererror"
)

type mySekaiRenderContextOptions struct {
	NeedProfile          bool
	PreferMySekaiPayload bool
	MySekaiPayloadOnly   bool
	SuiteOnlySnapshot    bool
	SuiteFields          []string

	// profilePrefetch carries the SekaiAPI profile fetch started next to the
	// snapshot or payload fetch; it is set internally, never by callers.
	profilePrefetch *sekaiProfilePrefetch
}

func resolveMySekaiPayloadBySelector(ctx context.Context, app *renderapp.App, selector snapshot.Selector, preferGlobalDefault bool) ([]byte, error) {
	if app == nil || app.MySekaiPayloads == nil {
		return nil, nil
	}
	payload, err := app.MySekaiPayloads.Resolve(ctx, selector, preferGlobalDefault)
	if err != nil {
		return nil, err
	}
	if len(payload) == 0 {
		return nil, nil
	}
	return payload, nil
}

func resolveMySekaiRenderContext(
	ctx context.Context,
	app *renderapp.App,
	svc *requestServices,
	params userQueryParams,
	regionStr string,
	regionExplicit bool,
) (mySekaiRenderContext, error) {
	return resolveMySekaiRenderContextWithOptions(ctx, app, svc, params, regionStr, regionExplicit, mySekaiRenderContextOptions{
		NeedProfile: true,
	})
}

func resolveMySekaiRenderContextWithOptions(
	ctx context.Context,
	app *renderapp.App,
	svc *requestServices,
	params userQueryParams,
	regionStr string,
	regionExplicit bool,
	opts mySekaiRenderContextOptions,
) (mySekaiRenderContext, error) {
	if app == nil || app.MySekai == nil {
		return mySekaiRenderContext{}, usererror.Misconfigured(errors.New("mysekai service unavailable: mysekai controller is not configured"))
	}

	if svc == nil {
		svc = unconfiguredRequestServices()
	}
	result := mySekaiRenderContext{Controller: app.MySekai.WithContext(ctx), Region: regionWithDefault(regionStr)}
	if !svc.targets.configured() || strings.TrimSpace(params.Platform) == "" || strings.TrimSpace(params.PlatformUserID) == "" {
		return result, nil
	}

	target, err := svc.targets.gameTarget(ctx, params, regionStr, regionExplicit, accountdata.ExposureProfile)
	if err != nil {
		return mySekaiRenderContext{}, err
	}
	regionStr = resolvedTargetRegion(regionStr, target)
	result.Region = regionStr
	result.HarukiUserID = target.HarukiUserID
	result.Binding = target.Binding
	if opts.NeedProfile && app.Profiles != nil {
		// The profile does not depend on the snapshot or payload, only its
		// card build does, so fetch it alongside them. Errors still surface in
		// the old order because the result is consumed where it was fetched.
		opts.profilePrefetch = svc.sekaiProfiles.prefetch(ctx, resolvedTargetRegion(regionStr, target), target.PJSKUserID)
		defer opts.profilePrefetch.wait()
	}

	platform, platformUserID := platformCredentials(params)
	if handled, preferredResult, preferredErr := tryPreferredMySekaiPayload(ctx, app, svc, result, target, platform, platformUserID, regionStr, opts); handled {
		return preferredResult, preferredErr
	}

	snap, snapshotErr := resolveTargetSnapshotWithSuiteFields(ctx, app, regionStr, platform, platformUserID, target.PJSKUserID, !opts.SuiteOnlySnapshot, opts.SuiteFields)
	if snapshotErr != nil {
		return mySekaiRenderContext{}, normalizeToolboxDataFetchError(snapshotErr, mySekaiSnapshotLabel(opts), target.Binding, svc.targets.tempBindingNotice())
	}
	if snap != nil {
		result.Controller = result.Controller.WithSnapshot(snap)
		if err := resolveMySekaiProfile(ctx, app, svc, &result, target, regionStr, snap, opts); err != nil {
			return mySekaiRenderContext{}, err
		}
		return result, nil
	}
	return resolveMySekaiContextWithoutSnapshot(ctx, app, svc, result, target, platform, platformUserID, regionStr, opts)
}

func resolveMySekaiContextWithoutSnapshot(
	ctx context.Context,
	app *renderapp.App,
	svc *requestServices,
	result mySekaiRenderContext,
	target ResolvedGameTarget,
	platform string,
	platformUserID string,
	regionStr string,
	opts mySekaiRenderContextOptions,
) (mySekaiRenderContext, error) {
	if err := resolveMySekaiProfile(ctx, app, svc, &result, target, regionStr, nil, opts); err != nil {
		return mySekaiRenderContext{}, err
	}
	if !opts.PreferMySekaiPayload {
		resolved, payloadErr := attachMySekaiPayload(ctx, app, svc, &result, target, platform, platformUserID, regionStr)
		if payloadErr != nil {
			return mySekaiRenderContext{}, payloadErr
		}
		if resolved {
			return result, nil
		}
	}
	if target.Binding != nil {
		return mySekaiRenderContext{}, mysekaiDataNotFoundError(target.Binding)
	}
	return result, nil
}

func tryPreferredMySekaiPayload(
	ctx context.Context,
	app *renderapp.App,
	svc *requestServices,
	result mySekaiRenderContext,
	target ResolvedGameTarget,
	platform string,
	platformUserID string,
	regionStr string,
	opts mySekaiRenderContextOptions,
) (bool, mySekaiRenderContext, error) {
	if !opts.PreferMySekaiPayload {
		return false, result, nil
	}
	resolved, err := attachMySekaiPayload(ctx, app, svc, &result, target, platform, platformUserID, regionStr)
	if err != nil {
		return true, mySekaiRenderContext{}, err
	}
	if resolved {
		err = resolveMySekaiProfile(ctx, app, svc, &result, target, regionStr, nil, opts)
		if err != nil {
			return true, mySekaiRenderContext{}, err
		}
		return true, result, nil
	}
	if !opts.MySekaiPayloadOnly {
		return false, result, nil
	}
	if target.Binding != nil {
		return true, mySekaiRenderContext{}, mysekaiDataNotFoundError(target.Binding)
	}
	return true, result, nil
}

func attachMySekaiPayload(
	ctx context.Context,
	app *renderapp.App,
	svc *requestServices,
	result *mySekaiRenderContext,
	target ResolvedGameTarget,
	platform string,
	platformUserID string,
	regionStr string,
) (bool, error) {
	data, err := resolveMySekaiPayloadBySelector(ctx, app, snapshot.Selector{
		IMPlatform: strings.TrimSpace(platform),
		IMUserID:   strings.TrimSpace(platformUserID),
		Region:     renderregion.Normalize(regionStr),
		PJSKUserID: strings.TrimSpace(target.PJSKUserID),
	}, false)
	if err != nil {
		return false, normalizeToolboxDataFetchError(err, "mysekai", target.Binding, svc.targets.tempBindingNotice())
	}
	if len(data) == 0 {
		return false, nil
	}
	result.Controller = result.Controller.WithMySekaiData(data)
	return result.Controller != nil, nil
}

func resolveMySekaiProfile(
	ctx context.Context,
	app *renderapp.App,
	svc *requestServices,
	result *mySekaiRenderContext,
	target ResolvedGameTarget,
	regionStr string,
	snap snapshot.Snapshot,
	opts mySekaiRenderContextOptions,
) error {
	if !opts.NeedProfile {
		return nil
	}
	profile, err := buildPublicProfileCardForTargetWithPrefetch(ctx, target, regionStr, app, svc.sekaiProfiles, snap, opts.profilePrefetch)
	if err != nil {
		return normalizeSekaiAPIFetchError(err)
	}
	result.Profile = forceMySekaiProfileBindingID(profile, target, regionStr)
	if result.Profile == nil && snap != nil {
		result.Profile = forceMySekaiProfileBindingID(snap.ProfileCard(renderregion.Normalize(regionStr)), target, regionStr)
	}
	return nil
}

func mySekaiSnapshotLabel(opts mySekaiRenderContextOptions) string {
	if opts.SuiteOnlySnapshot {
		return "suite"
	}
	return "mysekai"
}

func forceMySekaiProfileBindingID(profile *drawing.ProfileCardRequest, target ResolvedGameTarget, regionStr string) *drawing.ProfileCardRequest {
	if profile == nil {
		return nil
	}

	cloned := cloneProfileCardForTarget(profile, target, regionStr)
	if cloned == nil {
		return nil
	}

	uid := strings.TrimSpace(target.PJSKUserID)
	normalizedRegion := renderregion.Normalize(regionStr)
	if profile.Profile == nil {
		if uid == "" && normalizedRegion.IsZero() {
			return cloned
		}
		cloned.Profile = &drawing.BasicProfile{}
	}

	if uid != "" {
		cloned.Profile.ID = uid
	}
	if !normalizedRegion.IsZero() {
		cloned.Profile.Region = strings.ToUpper(normalizedRegion.String())
	}
	if len(profile.DataSources) > 0 {
		cloned.DataSources = slices.Clone(profile.DataSources)
	}
	return cloned
}
