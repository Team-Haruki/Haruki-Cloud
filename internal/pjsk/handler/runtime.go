package handler

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"haruki-cloud/internal/pjsk/accountdata"
	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	renderassets "haruki-cloud/internal/pjsk/render/assets"
	rendermusic "haruki-cloud/internal/pjsk/render/music"
	"haruki-cloud/internal/pjsk/render/snapshot"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"

	"golang.org/x/sync/errgroup"
)

// RequestContext holds pre-resolved request-level data for a single command
// execution. It lazily resolves binding, snapshot, and profile on first access.
type RequestContext struct {
	Ctx            context.Context
	Cmd            *CommandRequest
	Region         renderregion.Value
	RegionStr      string
	Platform       string
	PlatformUserID string

	// assets and music are the request-bound asset helper and music
	// controller (see Assets and Music); services are the runtime's shared
	// request services (see svc).
	assets   *renderassets.AssetHelper
	music    *rendermusic.Controller
	services *requestServices

	// Lazy binding resolution
	bindingOnce  sync.Once
	binding      *accountdata.ResolvedBinding
	harukiUserID int
	bindingErr   error

	// Lazy snapshot resolution
	basicSnapshotOnce sync.Once
	basicSnapshot     snapshot.Snapshot
	basicSnapshotErr  error
	fullSnapshotOnce  sync.Once
	fullSnapshot      snapshot.Snapshot
	fullSnapshotErr   error

	// Lazy self target / public profile resolution
	selfTargetOnce    sync.Once
	selfTarget        *ResolvedGameTarget
	publicProfileOnce sync.Once
	publicProfileResp *sekaiapi.GetAnotherProfileResponse
	// publicProfileSoftTimeout records that publicProfileResp is nil because
	// the profile missed the soft deadline.
	publicProfileSoftTimeout atomic.Bool

	// Lazy profile resolution
	profileOnce     sync.Once
	detailedProfile *drawing.DetailedProfileCardRequest
	profileCard     *drawing.ProfileCardRequest
}

// NewRequestContext creates a RequestContext from a resolved command.
// Region is already resolved (targetResolver.regionFromDefaultBinding ran in
// prepare). It binds the asset helper and the music controller to the
// request once, under one store-probe budget.
func (rt *Runtime) NewRequestContext(ctx context.Context, r *CommandRequest) *RequestContext {
	regionStr := regionWithDefault(r.Region)
	// One store-probe budget for every asset lookup of this command.
	ctx = renderassets.WithProbeBudget(ctx)
	rc := &RequestContext{
		Ctx:            ctx,
		Cmd:            r,
		RegionStr:      regionStr,
		Region:         renderregion.Normalize(regionStr),
		Platform:       strings.TrimSpace(r.RequesterPlatform),
		PlatformUserID: strings.TrimSpace(r.RequesterUserID),
	}
	if rt == nil {
		return rc
	}
	rc.services = rt.services
	if rt.configured {
		rc.assets = rt.assets.WithContext(ctx)
		rc.music = rt.music.WithContext(ctx)
	}
	return rc
}

// Assets is the asset helper bound to this request (nil when unconfigured).
func (rc *RequestContext) Assets() *renderassets.AssetHelper {
	if rc == nil {
		return nil
	}
	return rc.assets
}

// Music is the music controller bound to this request (nil when
// unconfigured).
func (rc *RequestContext) Music() *rendermusic.Controller {
	if rc == nil {
		return nil
	}
	return rc.music
}

// svc returns the shared request services. Request code must always reach
// them through svc(), never rc.services: a RequestContext built as a literal
// (tests) has no services and then gets the unconfigured ones.
func (rc *RequestContext) svc() *requestServices {
	if rc == nil || rc.services == nil {
		return unconfiguredRequestServices()
	}
	return rc.services
}

// unconfiguredRequestServices builds, fresh on every call, the services of
// an unconfigured runtime (NewRuntime(nil)).
func unconfiguredRequestServices() *requestServices {
	return NewRuntime(nil).services
}

// resolveGameTarget resolves the account a query is about; see
// targetResolver.gameTarget.
func (rc *RequestContext) resolveGameTarget(p userQueryParams, region string, regionExplicit bool, exposure accountdata.Exposure) (ResolvedGameTarget, error) {
	return rc.svc().targets.gameTarget(rc.Ctx, p, region, regionExplicit, exposure)
}

// fetchSekaiProfile reads the public SekaiAPI profile of userID in region
// through the profile cache.
func (rc *RequestContext) fetchSekaiProfile(region, userID string) (*sekaiapi.GetAnotherProfileResponse, error) {
	return rc.svc().sekaiProfiles.fetch(rc.Ctx, region, userID)
}

// fetchSekaiProfileWait is fetchSekaiProfile for callers that fall back to
// the suite snapshot, waiting as wait picks; see
// sekaiProfileFetcher.fetchWait.
func (rc *RequestContext) fetchSekaiProfileWait(region, userID string, wait profileWait) (*sekaiapi.GetAnotherProfileResponse, error) {
	return rc.svc().sekaiProfiles.fetchWait(rc.Ctx, region, userID, wait)
}

func (rc *RequestContext) requestScopedSelfQuery() userQueryParams {
	if rc == nil {
		return userQueryParams{Mode: "self"}
	}
	params := userQueryParams{
		Mode:           "self",
		Platform:       rc.Platform,
		PlatformUserID: rc.PlatformUserID,
	}
	if rc.Cmd == nil {
		return params
	}

	var decoded userQueryParams
	mergeParams(rc.Cmd.Params, &decoded)
	switch strings.TrimSpace(decoded.Mode) {
	case "", "self":
		if strings.TrimSpace(decoded.Platform) != "" {
			params.Platform = strings.TrimSpace(decoded.Platform)
		}
		if strings.TrimSpace(decoded.PlatformUserID) != "" {
			params.PlatformUserID = strings.TrimSpace(decoded.PlatformUserID)
		}
		if strings.TrimSpace(decoded.Selector) != "" {
			params.Selector = strings.TrimSpace(decoded.Selector)
		}
	}
	return params
}

func (rc *RequestContext) snapshotSelector(needMySekai bool) (snapshot.Selector, snapshot.ResolveOptions) {
	query := rc.requestScopedSelfQuery()
	selector := snapshot.Selector{
		IMPlatform: strings.TrimSpace(query.Platform),
		IMUserID:   strings.TrimSpace(query.PlatformUserID),
		Region:     rc.Region,
	}
	opts := snapshot.ResolveOptions{
		PreferGlobalDefault: !rc.Cmd.RegionExplicit,
		NeedMySekai:         needMySekai,
	}

	if binding, _ := rc.GetBinding(); binding != nil {
		selector.PJSKUserID = strings.TrimSpace(binding.PJSKUserID)
		if normalized := renderregion.Normalize(binding.Server); !normalized.IsZero() {
			selector.Region = normalized
		}
		opts.PreferGlobalDefault = false
	}

	return selector, opts
}

// GetBinding lazily resolves the user's binding using the global-default →
// regional fallback pattern. Returns (binding, harukiUserID). Binding may be nil.
func (rc *RequestContext) GetBinding() (*accountdata.ResolvedBinding, int) {
	rc.bindingOnce.Do(func() {
		tBinding := time.Now()
		defer func() {
			recordCommandStage(rc.Ctx, "binding.resolve", time.Since(tBinding))
		}()
		targets := rc.svc().targets
		if !targets.configured() {
			return
		}
		query := rc.requestScopedSelfQuery()
		if query.Platform == "" || query.PlatformUserID == "" {
			return
		}
		rc.harukiUserID, rc.binding, rc.bindingErr = targets.bindingWithFallback(
			rc.Ctx,
			query.Platform,
			query.PlatformUserID,
			rc.RegionStr,
			rc.Cmd.RegionExplicit,
			bindingResolutionOptions{Selector: query.Selector},
		)
	})
	return rc.binding, rc.harukiUserID
}

// ResolveSnapshot resolves a request-scoped snapshot via the configured
// snapshot provider chain. In production this should be the live
// Toolbox/internal-cloud provider only; dev/test may still enable static
// snapshot fallback through allow_fallback.
// Cached per request for suite-only and full(mysekai) modes separately.
func (rc *RequestContext) ResolveSnapshot(needMySekai bool) snapshot.Snapshot {
	if needMySekai {
		rc.fullSnapshotOnce.Do(func() {
			tSnapshot := time.Now()
			defer func() {
				recordCommandStage(rc.Ctx, "snapshot.resolve_full", time.Since(tSnapshot))
			}()
			selector, opts := rc.snapshotSelector(true)
			rc.fullSnapshot, rc.fullSnapshotErr = rc.svc().snapshots.resolveBySelector(rc.Ctx, rc.Assets(), selector, opts)
		})
		return rc.fullSnapshot
	}
	rc.basicSnapshotOnce.Do(func() {
		tSnapshot := time.Now()
		defer func() {
			recordCommandStage(rc.Ctx, "snapshot.resolve_basic", time.Since(tSnapshot))
		}()
		selector, opts := rc.snapshotSelector(false)
		rc.basicSnapshot, rc.basicSnapshotErr = rc.svc().snapshots.resolveBySelector(rc.Ctx, rc.Assets(), selector, opts)
	})
	return rc.basicSnapshot
}

func (rc *RequestContext) SnapshotError(needMySekai bool) error {
	if rc == nil {
		return nil
	}
	_ = rc.ResolveSnapshot(needMySekai)
	if needMySekai {
		return rc.fullSnapshotErr
	}
	return rc.basicSnapshotErr
}

func (rc *RequestContext) GetSelfTarget() *ResolvedGameTarget {
	rc.selfTargetOnce.Do(func() {
		startedAt := time.Now()
		defer func() {
			recordCommandStage(rc.Ctx, "target.resolve", time.Since(startedAt))
		}()
		if !rc.svc().targets.configured() {
			return
		}
		// The self target resolves the same self-mode binding as GetBinding:
		// identical platform/user/selector/region inputs and the same
		// global-default → regional fallback order pick the same binding. Reuse
		// the memoized binding instead of issuing a second identity + binding
		// lookup, and keep identity ResolveOrCreate funneled through the single
		// GetBinding path so concurrent warmers cannot race first-time creation.
		binding, harukiUserID := rc.GetBinding()
		if binding == nil {
			return
		}
		rc.selfTarget = &ResolvedGameTarget{
			HarukiUserID: harukiUserID,
			PJSKUserID:   binding.PJSKUserID,
			UIDVisible:   binding.Visibility.UID,
			BgSettings:   binding.Bg,
			Binding:      binding,
		}
	})
	return rc.selfTarget
}

// GetPublicProfileResponse returns the memoized public profile of the
// requester, nil when it is missing. An uncached profile is waited for at
// most the soft deadline unless an earlier publicProfileResponse call chose
// otherwise.
func (rc *RequestContext) GetPublicProfileResponse() *sekaiapi.GetAnotherProfileResponse {
	return rc.publicProfileResponse(profileWait{})
}

// publicProfileResponse is GetPublicProfileResponse waiting as wait picks.
// The profile is fetched once per request, so only the first call's wait
// counts; callers that need a particular wait make the first call.
func (rc *RequestContext) publicProfileResponse(wait profileWait) *sekaiapi.GetAnotherProfileResponse {
	rc.publicProfileOnce.Do(func() {
		tProfile := time.Now()
		defer func() {
			recordCommandStage(rc.Ctx, "sekai.profile", time.Since(tProfile))
		}()
		target := rc.GetSelfTarget()
		if target == nil {
			return
		}
		region := resolvedTargetRegion(rc.RegionStr, *target)
		// Every consumer of the memoized profile falls back to the suite
		// snapshot without it, so by default it waits at most the soft
		// deadline.
		resp, err := rc.fetchSekaiProfileWait(region, target.PJSKUserID, wait)
		if err != nil {
			rc.publicProfileSoftTimeout.Store(errors.Is(err, sekaiapi.ErrProfileSoftTimeout))
			return
		}
		rc.publicProfileResp = resp
	})
	return rc.publicProfileResp
}

func (rc *RequestContext) resolveProfiles() {
	rc.profileOnce.Do(func() {
		startedAt := time.Now()
		defer func() {
			recordCommandStage(rc.Ctx, "profile.resolve", time.Since(startedAt))
		}()
		rc.resolveProfilesFromTarget()
		// After a soft timeout the same account's profile is still being
		// fetched; asking again would only wait another soft deadline.
		if rc.detailedProfile == nil && rc.profileCard == nil && !rc.publicProfileSoftTimeout.Load() {
			rc.detailedProfile, rc.profileCard = buildPublicMusicProfiles(rc)
		}
		// Only fall back to the full suite snapshot when the cheaper public
		// profile path left a gap. When both cards are already built, resolving
		// the snapshot here re-runs binding + factory.Build (a full suite parse)
		// whose result would just be discarded by the nil-guards below.
		if rc.detailedProfile == nil || rc.profileCard == nil {
			rc.resolveMissingProfilesFromSnapshot()
		}
	})
}

func (rc *RequestContext) resolveProfilesFromTarget() {
	target := rc.GetSelfTarget()
	if target == nil {
		return
	}
	resp := rc.GetPublicProfileResponse()
	if resp == nil {
		return
	}
	region := resolvedTargetRegion(rc.RegionStr, *target)
	rc.detailedProfile, rc.profileCard = rc.svc().publicProfiles.fromResolvedTarget(
		rc.Ctx, rc.Assets(), *target, region, rc.Platform, rc.PlatformUserID, resp,
	)
}

func (rc *RequestContext) resolveMissingProfilesFromSnapshot() {
	snap := rc.ResolveSnapshot(false)
	if snap == nil {
		return
	}
	if rc.detailedProfile == nil {
		if detail := snap.DetailedProfile(rc.Region); detail != nil {
			rc.detailedProfile = cloneDetailedProfileForCurrentTarget(rc, detail)
		}
	}
	if rc.profileCard == nil {
		if card := snap.ProfileCard(rc.Region); card != nil {
			rc.profileCard = cloneProfileCardForCurrentTarget(rc, card)
		}
	}
}

// GetDetailedProfile lazily resolves the user's detailed profile, preferring
// the public Sekai API profile and only falling back to snapshot data when the
// API profile is unavailable.
func (rc *RequestContext) GetDetailedProfile() *drawing.DetailedProfileCardRequest {
	rc.resolveProfiles()
	return rc.detailedProfile
}

// GetProfileCard returns the compact profile card (resolved along with detailed profile).
func (rc *RequestContext) GetProfileCard() *drawing.ProfileCardRequest {
	rc.resolveProfiles()
	return rc.profileCard
}

// warmSuiteAndPublicProfile fetches the suite snapshot (Toolbox) and the
// public profile (SekaiAPI) concurrently for commands that need both. The
// binding is resolved first and serially because GetBinding is the only path
// that creates the identity on first contact. Nothing is warmed unless the
// caller would go on to fetch both: no binding or a hidden suite keeps the old
// serial behaviour, including its early returns before any SekaiAPI call.
//
// The group is a plain errgroup.Group on purpose: a failed snapshot must not
// cancel the profile fetch, which is cached and singleflighted. Results are
// memoized by the sync.Once accessors, so the caller's existing serial code
// reads them back with its error precedence unchanged.
func (rc *RequestContext) warmSuiteAndPublicProfile(needMySekai bool) {
	if rc == nil || rc.Platform == "" || rc.PlatformUserID == "" || !rc.svc().targets.configured() {
		return
	}
	binding, _ := rc.GetBinding()
	if binding == nil || !binding.SuiteVisible {
		return
	}
	snapshotDone := make(chan struct{})
	var warm errgroup.Group
	warm.Go(func() error {
		defer close(snapshotDone)
		rc.ResolveSnapshot(needMySekai)
		return nil
	})
	warm.Go(func() error { rc.publicProfileResponse(profileWait{sibling: snapshotDone}); return nil })
	_ = warm.Wait()
}

// requireVisibleSuiteSnapshot is used by suite-dependent commands that should
// stop falling back to the public SekaiAPI path when the user simply has no
// suite data. If the binding exists but suite was intentionally hidden, the
// helper returns (binding, nil, nil) so callers can keep the existing
// hide-suite behavior unchanged.
func (rc *RequestContext) requireVisibleSuiteSnapshot() (*accountdata.ResolvedBinding, snapshot.Snapshot, error) {
	if rc == nil {
		return nil, nil, suiteDataNotFoundError(nil)
	}
	if rc.Platform == "" || rc.PlatformUserID == "" || !rc.svc().targets.configured() {
		return nil, nil, nil
	}

	binding, _ := rc.GetBinding()
	if binding == nil {
		if rc.bindingErr != nil {
			return nil, nil, rc.bindingErr
		}
		return nil, nil, accountdata.ErrNoBinding
	}
	if !binding.SuiteVisible {
		return binding, nil, nil
	}

	snap := rc.ResolveSnapshot(false)
	if snap == nil {
		if snapshotErr := rc.SnapshotError(false); snapshotErr != nil {
			return binding, nil, normalizeToolboxDataFetchError(snapshotErr, "suite", binding, rc.tempBindingNotice())
		}
		return binding, nil, suiteDataNotFoundError(binding)
	}
	return binding, snap, nil
}
