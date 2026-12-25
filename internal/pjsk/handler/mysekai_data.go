package handler

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"

	"haruki-cloud/internal/core/upstreamerr"
	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/pjsk/accountdata"
	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/assets"
	"haruki-cloud/internal/pjsk/render/snapshot"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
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
	// suiteProfile looks up the profile card in the target's suite data; like
	// profilePrefetch it is set internally.
	suiteProfile *suiteProfileLookup
}

// suiteProfileLookup reads a profile card from suite data at most once, when
// it is first needed.
type suiteProfileLookup struct {
	load   func() *drawing.ProfileCardRequest
	cancel context.CancelFunc
	once   sync.Once
	done   chan struct{}
	card   *drawing.ProfileCardRequest
}

// newSuiteProfileLookup prepares a lookup by load, whose context release
// cancels. The caller must release it.
func newSuiteProfileLookup(ctx context.Context, load func(context.Context) *drawing.ProfileCardRequest) *suiteProfileLookup {
	ctx, cancel := context.WithCancel(ctx)
	return &suiteProfileLookup{
		load:   func() *drawing.ProfileCardRequest { return load(ctx) },
		cancel: cancel,
		done:   make(chan struct{}),
	}
}

// start runs the lookup in the background unless it already ran. card may be
// read once the returned channel is closed; nil means no suite data to use.
func (l *suiteProfileLookup) start() <-chan struct{} {
	l.once.Do(func() {
		go func() {
			defer close(l.done)
			l.card = l.load()
		}()
	})
	return l.done
}

// release cancels the lookup and returns once its goroutine is done. A
// lookup that never started stays unstarted.
func (l *suiteProfileLookup) release() {
	l.cancel()
	l.once.Do(func() { close(l.done) })
	<-l.done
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
		defer opts.profilePrefetch.release()
	}

	platform, platformUserID := platformCredentials(params)
	opts.suiteProfile = newSuiteProfileLookup(ctx, func(ctx context.Context) *drawing.ProfileCardRequest {
		if !hasUsableSuiteData(target.Binding) {
			return nil
		}
		snap, err := svc.snapshots.resolveTargetWithSuiteFields(ctx, requestAssets, regionStr, platform, platformUserID, target.PJSKUserID, false, suiteProfileFields())
		if err != nil || snap == nil {
			return nil
		}
		return snap.ProfileCard(renderregion.Normalize(regionStr))
	})
	defer opts.suiteProfile.release()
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

// resolveMySekaiProfile sets the profile card of result. The card is only the
// image's header, so a public profile that is slow (past the soft deadline)
// or cannot be reached is replaced by one built from the suite data, with a
// notice on the card. Without usable suite data it waits for the public
// profile as long as the fetch takes and reports its failure.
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
	useSuite := func(cause error) bool {
		card := mySekaiSuiteProfile(target, regionStr, snap, opts, cause)
		if card == nil {
			return false
		}
		result.Profile = card
		commandtrace.RecordOperation(ctx, "mysekai.profile_from_suite", 0)
		return true
	}
	if !opts.profilePrefetch.doneWithin(svc.sekaiProfiles.softDeadline()) {
		if snap == nil {
			// Whichever comes first: the public profile is still the better card.
			select {
			case <-opts.suiteProfile.start():
			case <-opts.profilePrefetch.done:
			}
		}
		if !opts.profilePrefetch.finished() && useSuite(sekaiapi.ErrProfileSoftTimeout) {
			return nil
		}
	}
	profile, err := svc.publicProfiles.profileCardForTargetWithPrefetch(ctx, target, regionStr, snap, opts.profilePrefetch)
	if err != nil {
		if useSuite(err) {
			return nil
		}
		return normalizeSekaiAPIFetchError(err)
	}
	result.Profile = forceMySekaiProfileBindingID(profile, target, regionStr)
	if result.Profile == nil && snap != nil {
		result.Profile = forceMySekaiProfileBindingID(snap.ProfileCard(renderregion.Normalize(regionStr)), target, regionStr)
	}
	return nil
}

// mySekaiSuiteProfile is the profile card built from the target's suite data
// (snap when it is already loaded), with a notice saying why the public
// profile is missing. It is nil when cause is not an outage of the game data
// service, or when there is no suite data to use.
func mySekaiSuiteProfile(
	target ResolvedGameTarget,
	regionStr string,
	snap snapshot.Snapshot,
	opts mySekaiRenderContextOptions,
	cause error,
) *drawing.ProfileCardRequest {
	var notice i18n.Message
	switch {
	case upstreamerr.Is(cause, upstreamerr.KindTimeout), errors.Is(cause, context.DeadlineExceeded):
		notice = i18n.M("profile.image.suite_after_timeout")
	case upstreamerr.Is(cause, upstreamerr.KindUnavailable):
		notice = i18n.M("profile.image.suite_after_unavailable")
	default:
		return nil
	}
	if !hasUsableSuiteData(target.Binding) {
		return nil
	}
	var card *drawing.ProfileCardRequest
	if snap != nil {
		card = snap.ProfileCard(renderregion.Normalize(regionStr))
	} else if opts.suiteProfile != nil {
		<-opts.suiteProfile.start()
		card = opts.suiteProfile.card
	}
	card = forceMySekaiProfileBindingID(card, target, regionStr)
	if card == nil {
		return nil
	}
	card.ErrorMessage = new(notice.String())
	return card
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
