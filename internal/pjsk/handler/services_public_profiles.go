package handler

import (
	"context"
	"fmt"
	"strings"

	"haruki-cloud/internal/pjsk/accountdata"
	"haruki-cloud/internal/pjsk/drawing"
	renderassets "haruki-cloud/internal/pjsk/render/assets"
	"haruki-cloud/internal/pjsk/render/profile"
	"haruki-cloud/internal/pjsk/render/snapshot"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
)

// publicProfiles builds profile cards from public SekaiAPI profiles, merged
// with the target's suite snapshot when it is visible. A nil profile
// controller builds nothing. A nil *publicProfiles behaves like an
// unconfigured one.
type publicProfiles struct {
	profiles      *profile.Controller
	targets       *targetResolver
	sekaiProfiles *sekaiProfileFetcher
	snapshots     *snapshotService
}

// ready reports whether profiles can be built: the profile controller and
// the binding service are configured.
func (p *publicProfiles) ready() bool {
	return p != nil && p.profiles != nil && p.targets.configured()
}

// musicProfiles builds the detailed and compact profile cards of the
// requester's account picked by query; nil cards when the account or its
// public profile cannot be resolved.
func (p *publicProfiles) musicProfiles(
	ctx context.Context,
	assets *renderassets.AssetHelper,
	query userQueryParams,
	regionStr string,
	regionExplicit bool,
	platform string,
	platformUserID string,
) (*drawing.DetailedProfileCardRequest, *drawing.ProfileCardRequest) {
	if !p.ready() || platform == "" || platformUserID == "" {
		return nil, nil
	}

	target, err := p.targets.gameTarget(ctx, query, regionStr, regionExplicit, accountdata.ExposureProfile)
	if err != nil {
		return nil, nil
	}
	region := resolvedTargetRegion(regionStr, target)

	// The caller falls back to the suite snapshot without these cards.
	resp, err := p.sekaiProfiles.fetchWithFallback(ctx, region, target.PJSKUserID)
	if err != nil {
		return nil, nil
	}

	return p.fromResolvedTarget(ctx, assets, target, region, platform, platformUserID, resp)
}

// fromResolvedTarget builds the detailed and compact profile cards of target
// from its public profile resp.
func (p *publicProfiles) fromResolvedTarget(
	ctx context.Context,
	assets *renderassets.AssetHelper,
	target ResolvedGameTarget,
	region string,
	platform string,
	platformUserID string,
	resp *sekaiapi.GetAnotherProfileResponse,
) (*drawing.DetailedProfileCardRequest, *drawing.ProfileCardRequest) {
	if p == nil || p.profiles == nil || resp == nil {
		return nil, nil
	}
	region = resolvedTargetRegion(region, target)

	var profileSnapshot snapshot.Snapshot
	if hasUsableSuiteData(target.Binding) {
		profileSnapshot = p.snapshots.resolveTarget(ctx, assets, region, platform, platformUserID, target.PJSKUserID, false)
	}

	q := profile.Query{
		Region:     region,
		Visible:    target.UIDVisible,
		BgSettings: target.BgSettings,
	}
	profileCtrl := p.profiles.WithContext(ctx)
	finishBuild := measurePayloadBuild(ctx)
	detail, err := profileCtrl.BuildDetailedProfileCardFromAPIWithSnapshot(q, resp, profileSnapshot)
	finishBuild()
	if err != nil {
		return nil, nil
	}
	finishBuild = measurePayloadBuild(ctx)
	card, err := profileCtrl.BuildProfileCardFromAPIWithSnapshot(q, resp, profileSnapshot)
	finishBuild()
	if err != nil {
		return detail, nil
	}
	return detail, card
}

// profileCardForTarget builds a ProfileCardRequest for a resolved game
// target. Used by mysekai commands where the target is already resolved
// through userQueryParams (supporting u[i] selectors and region binding).
func (p *publicProfiles) profileCardForTarget(ctx context.Context, target ResolvedGameTarget, region string, profileSnapshot snapshot.Snapshot) (*drawing.ProfileCardRequest, error) {
	return p.profileCardForTargetWithPrefetch(ctx, target, region, profileSnapshot, nil)
}

// profileCardForTargetWithPrefetch is profileCardForTarget that consumes an
// already started profile fetch when one is given.
func (p *publicProfiles) profileCardForTargetWithPrefetch(ctx context.Context, target ResolvedGameTarget, region string, profileSnapshot snapshot.Snapshot, prefetch *sekaiProfilePrefetch) (*drawing.ProfileCardRequest, error) {
	if p == nil || p.profiles == nil {
		return nil, nil
	}
	region = resolvedTargetRegion(region, target)

	var (
		resp *sekaiapi.GetAnotherProfileResponse
		err  error
	)
	if prefetch != nil {
		resp, err = prefetch.wait()
	} else {
		resp, err = p.sekaiProfiles.fetch(ctx, region, target.PJSKUserID)
	}
	if err != nil {
		return nil, fmt.Errorf("sekaiapi profile fetch failed: %w", err)
	}
	q := profile.Query{
		Region:     region,
		Visible:    target.UIDVisible,
		BgSettings: target.BgSettings,
	}
	var (
		card     *drawing.ProfileCardRequest
		buildErr error
	)
	profileCtrl := p.profiles.WithContext(ctx)
	finishBuild := measurePayloadBuild(ctx)
	if profileSnapshot != nil {
		card, buildErr = profileCtrl.BuildProfileCardFromAPIWithSnapshot(q, resp, profileSnapshot)
	} else {
		card, buildErr = profileCtrl.BuildProfileCardFromAPI(q, resp, nil)
	}
	finishBuild()
	if buildErr != nil {
		return nil, fmt.Errorf("sekaiapi profile build failed: %w", buildErr)
	}
	return card, nil
}

func cloneDetailedProfileForTarget(detail *drawing.DetailedProfileCardRequest, target ResolvedGameTarget, region string) *drawing.DetailedProfileCardRequest {
	if detail == nil {
		return nil
	}
	cloned := *detail
	cloned.Mode = commonCloneStringPtr(detail.Mode)
	cloned.FramePath = commonCloneStringPtr(detail.FramePath)
	if detail.FramePaths != nil {
		cloned.FramePaths = new(*detail.FramePaths)
	}
	cloned.Rank = commonCloneIntPtr(detail.Rank)
	cloned.UserCards = append([]any(nil), detail.UserCards...)
	cloned.IsHideUID = !target.UIDVisible
	if resolvedRegion := strings.TrimSpace(resolvedTargetRegion(region, target)); resolvedRegion != "" {
		cloned.Region = strings.ToUpper(resolvedRegion)
	}
	return &cloned
}

func cloneDetailedProfileForCurrentTarget(rc *RequestContext, detail *drawing.DetailedProfileCardRequest) *drawing.DetailedProfileCardRequest {
	if rc == nil || detail == nil {
		return detail
	}
	target := rc.GetSelfTarget()
	if target == nil {
		return detail
	}
	return cloneDetailedProfileForTarget(detail, *target, rc.RegionStr)
}

func cloneProfileCardForCurrentTarget(rc *RequestContext, card *drawing.ProfileCardRequest) *drawing.ProfileCardRequest {
	if rc == nil || card == nil {
		return card
	}
	target := rc.GetSelfTarget()
	if target == nil {
		return card
	}
	return cloneProfileCardForTarget(card, *target, rc.RegionStr)
}

func cloneProfileCardForTarget(card *drawing.ProfileCardRequest, target ResolvedGameTarget, region string) *drawing.ProfileCardRequest {
	if card == nil {
		return nil
	}
	cloned := *card
	if card.Profile != nil {
		profile := *card.Profile
		profile.FramePath = commonCloneStringPtr(card.Profile.FramePath)
		if card.Profile.FramePaths != nil {
			profile.FramePaths = new(*card.Profile.FramePaths)
		}
		profile.IsHideUID = !target.UIDVisible
		if resolvedRegion := strings.TrimSpace(resolvedTargetRegion(region, target)); resolvedRegion != "" {
			profile.Region = strings.ToUpper(resolvedRegion)
		}
		cloned.Profile = &profile
	}
	if len(card.DataSources) > 0 {
		cloned.DataSources = make([]drawing.ProfileDataSource, 0, len(card.DataSources))
		for _, item := range card.DataSources {
			entry := item
			entry.Source = commonCloneStringPtr(item.Source)
			entry.Mode = commonCloneStringPtr(item.Mode)
			if item.UpdateTime != nil {
				entry.UpdateTime = new(int64)
				*entry.UpdateTime = *item.UpdateTime
			}
			cloned.DataSources = append(cloned.DataSources, entry)
		}
	}
	cloned.Rank = commonCloneIntPtr(card.Rank)
	cloned.MysekaiLevel = commonCloneIntPtr(card.MysekaiLevel)
	cloned.ErrorMessage = commonCloneStringPtr(card.ErrorMessage)
	return &cloned
}

func commonCloneStringPtr(value *string) *string {
	if value == nil {
		return nil
	}
	cloned := *value
	return &cloned
}

func commonCloneIntPtr(value *int) *int {
	if value == nil {
		return nil
	}
	cloned := *value
	return &cloned
}
