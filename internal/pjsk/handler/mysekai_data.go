package handler

import (
	"context"
	"errors"
	"slices"
	"strings"

	"haruki-cloud/internal/pjsk/accountdata"
	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/assets"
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

func (d *mysekaiData) resolvePayloadBySelector(ctx context.Context, selector snapshot.Selector, preferGlobalDefault bool) ([]byte, error) {
	if !d.hasPayloads {
		return nil, nil
	}
	payload, err := d.payloads.Resolve(ctx, selector, preferGlobalDefault)
	if err != nil {
		return nil, err
	}
	if len(payload) == 0 {
		return nil, nil
	}
	return payload, nil
}

func (d *mysekaiData) resolveRenderContext(
	ctx context.Context,
	svc *requestServices,
	requestAssets *assets.AssetHelper,
	params userQueryParams,
	regionStr string,
	regionExplicit bool,
) (mySekaiRenderContext, error) {
	return d.resolveRenderContextWithOptions(ctx, svc, requestAssets, params, regionStr, regionExplicit, mySekaiRenderContextOptions{
		NeedProfile: true,
	})
}

func (d *mysekaiData) resolveRenderContextWithOptions(
	ctx context.Context,
	svc *requestServices,
	requestAssets *assets.AssetHelper,
	params userQueryParams,
	regionStr string,
	regionExplicit bool,
	opts mySekaiRenderContextOptions,
) (mySekaiRenderContext, error) {
	if d == nil || d.mysekai == nil {
		return mySekaiRenderContext{}, usererror.Misconfigured(errors.New("mysekai service unavailable: mysekai controller is not configured"))
	}

	if svc == nil {
		svc = unconfiguredRequestServices()
	}
	result := mySekaiRenderContext{Controller: d.mysekai.WithContext(ctx), Region: regionWithDefault(regionStr)}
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
	if opts.NeedProfile && d.profiles != nil {
		// The profile does not depend on the snapshot or payload, only its
		// card build does, so fetch it alongside them. Errors still surface in
		// the old order because the result is consumed where it was fetched.
		opts.profilePrefetch = svc.sekaiProfiles.prefetch(ctx, resolvedTargetRegion(regionStr, target), target.PJSKUserID)
		defer opts.profilePrefetch.wait()
	}

	platform, platformUserID := platformCredentials(params)
	if handled, preferredResult, preferredErr := d.tryPreferredPayload(ctx, svc, result, target, platform, platformUserID, regionStr, opts); handled {
		return preferredResult, preferredErr
	}

	snap, snapshotErr := svc.snapshots.resolveTargetWithSuiteFields(ctx, requestAssets, regionStr, platform, platformUserID, target.PJSKUserID, !opts.SuiteOnlySnapshot, opts.SuiteFields)
	if snapshotErr != nil {
		return mySekaiRenderContext{}, normalizeToolboxDataFetchError(snapshotErr, mySekaiSnapshotLabel(opts), target.Binding, svc.targets.tempBindingNotice())
	}
	if snap != nil {
		result.Controller = result.Controller.WithSnapshot(snap)
		if err := resolveMySekaiProfile(ctx, svc, &result, target, regionStr, snap, opts); err != nil {
			return mySekaiRenderContext{}, err
		}
		return result, nil
	}
	return d.resolveContextWithoutSnapshot(ctx, svc, result, target, platform, platformUserID, regionStr, opts)
}

func (d *mysekaiData) resolveContextWithoutSnapshot(
	ctx context.Context,
	svc *requestServices,
	result mySekaiRenderContext,
	target ResolvedGameTarget,
	platform string,
	platformUserID string,
	regionStr string,
	opts mySekaiRenderContextOptions,
) (mySekaiRenderContext, error) {
	if err := resolveMySekaiProfile(ctx, svc, &result, target, regionStr, nil, opts); err != nil {
		return mySekaiRenderContext{}, err
	}
	if !opts.PreferMySekaiPayload {
		resolved, payloadErr := d.attachPayload(ctx, svc, &result, target, platform, platformUserID, regionStr)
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

func (d *mysekaiData) tryPreferredPayload(
	ctx context.Context,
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
	resolved, err := d.attachPayload(ctx, svc, &result, target, platform, platformUserID, regionStr)
	if err != nil {
		return true, mySekaiRenderContext{}, err
	}
	if resolved {
		err = resolveMySekaiProfile(ctx, svc, &result, target, regionStr, nil, opts)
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

func (d *mysekaiData) attachPayload(
	ctx context.Context,
	svc *requestServices,
	result *mySekaiRenderContext,
	target ResolvedGameTarget,
	platform string,
	platformUserID string,
	regionStr string,
) (bool, error) {
	data, err := d.resolvePayloadBySelector(ctx, snapshot.Selector{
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
	profile, err := svc.publicProfiles.profileCardForTargetWithPrefetch(ctx, target, regionStr, snap, opts.profilePrefetch)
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
