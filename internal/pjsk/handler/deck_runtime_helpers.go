package handler

import (
	"errors"
	"haruki-cloud/internal/pjsk/accountdata"
	"strings"

	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/deck"
	"haruki-cloud/internal/pjsk/render/profile"
	rendersnapshot "haruki-cloud/internal/pjsk/render/snapshot"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"

	"golang.org/x/sync/errgroup"
	"haruki-cloud/internal/core/upstreamerr"
	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/pjsk/notfound"
	"haruki-cloud/utils/usererror"
)

// formatDeckQuerySummary is the " / "-separated summary of a deck query
// shown above the deck image, e.g. "日服(JP) / 活动组卡 / 活动 123 / EXPERT".
func formatDeckQuerySummary(q deck.AutoQuery) string {
	parts := make([]string, 0, 8)
	if region := strings.TrimSpace(q.Region); region != "" {
		parts = append(parts, i18n.RegionLabel(region).String())
	}
	parts = append(parts, deckRecommendTypeLabel(q.RecommendType).String())
	if q.EventMEUnit != "" {
		parts = append(parts, deck.MemoryEventLabel(q.EventMEUnit))
	}
	if q.EventID != nil && *q.EventID > 0 {
		parts = append(parts, i18n.T("deck.summary.event", i18n.Data{"ID": *q.EventID}))
	}
	parts = appendNonEmpty(parts, firstNonEmpty(q.MusicTitle, q.MusicQuery))
	if q.MusicDiff != "" {
		parts = append(parts, i18n.DifficultyLabel(q.MusicDiff).String())
	}
	if character, ok := deckCharacterSummary(q.WorldBloomCharacterQuery, q.WorldBloomCharacterID); ok {
		parts = append(parts, i18n.T("deck.summary.wl_character", i18n.Data{"Character": character}))
	}
	if character, ok := deckCharacterSummary(q.ForcedLeaderCharacterQuery, q.ForcedLeaderCharacterID); ok {
		parts = append(parts, i18n.T("deck.summary.leader", i18n.Data{"Character": character}))
	}
	if character, ok := deckCharacterSummary(q.ChallengeLiveCharacterQuery, q.ChallengeLiveCharacterID); ok {
		parts = append(parts, i18n.T("deck.summary.challenge_character", i18n.Data{"Character": character}))
	}
	return strings.Join(parts, " / ")
}

func deckRecommendTypeLabel(recommendType string) i18n.Message {
	switch strings.ToLower(strings.TrimSpace(recommendType)) {
	case "event":
		return i18n.M("deck.mode.event")
	case "challenge":
		return i18n.M("deck.mode.challenge")
	case "no_event":
		return i18n.M("deck.mode.no_event")
	case "bonus":
		return i18n.M("deck.mode.bonus")
	case "mysekai":
		return i18n.M("deck.mode.mysekai")
	default:
		return i18n.M("deck.mode.generic")
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func appendNonEmpty(values []string, value string) []string {
	if value == "" {
		return values
	}
	return append(values, value)
}

// deckCharacterSummary is the character a deck query names: the user's own
// words, or the character ID when only that is known.
func deckCharacterSummary(query string, id *int) (i18n.Message, bool) {
	if query != "" {
		return i18n.Verbatim(query), true
	}
	if id == nil || *id <= 0 {
		return i18n.Message{}, false
	}
	return i18n.M("common.fallback.character", i18n.Data{"ID": *id}), true
}

func applyDefaultChallengeDeckAutoQueryMusic(q *deck.AutoQuery) {
	if q == nil ||
		!strings.EqualFold(strings.TrimSpace(q.RecommendType), "challenge") ||
		q.MusicCompare ||
		q.MusicID != nil ||
		strings.TrimSpace(q.MusicQuery) != "" {
		return
	}
	q.MusicQuery = defaultChallengeDeckMusicQuery
	if strings.TrimSpace(q.MusicDiff) == "" {
		q.MusicDiff = defaultChallengeDeckMusicDiff
	}
}

func (f *deckFamily) resolveRenderProfileAndSnapshot(rc *RequestContext, selector string) (*drawing.DetailedProfileCardRequest, rendersnapshot.Snapshot, string, error) {
	detail, snapshot, region, _, err := f.resolveRenderProfileSnapshotAndPublic(rc, selector, false)
	return detail, snapshot, region, err
}

// resolveRenderProfileSnapshotAndPublic resolves the deck target's suite
// snapshot and public profile concurrently. The profile normally waits no
// longer than the soft deadline or the snapshot plus a short grace;
// currentDeck makes it wait for the fetch, because the public profile is
// the only live source of the player's current deck (use_current_deck) and
// the snapshot's deck may be stale.
func (f *deckFamily) resolveRenderProfileSnapshotAndPublic(rc *RequestContext, selector string, currentDeck bool) (*drawing.DetailedProfileCardRequest, rendersnapshot.Snapshot, string, *sekaiapi.GetAnotherProfileResponse, error) {
	if rc == nil {
		return nil, nil, "", nil, nil
	}

	if isTheoreticalDeckRequest(rc) {
		return nil, nil, regionWithDefault(rc.RegionStr), nil, nil
	}

	selector = strings.TrimSpace(selector)
	if selector == "" {
		// Resolve the binding first, single-threaded. GetBinding is the only path
		// that creates the user identity on first contact, and both warmers below
		// funnel through it (ResolveSnapshot->GetBinding and
		// GetPublicProfileResponse->GetSelfTarget->GetBinding). Pre-resolving it
		// here means the concurrent warmers only read the already-created identity
		// instead of racing first-time creation for an unbound user.
		rc.GetBinding()
		// The suite snapshot (Toolbox) and the public profile (SekaiAPI) are
		// both required here and are independent once the binding is known, so
		// warm them concurrently. Both accessors memoize via sync.Once, so the
		// serial logic below consumes the already-resolved results.
		snapshotDone := make(chan struct{})
		var warm errgroup.Group
		warm.Go(func() error {
			defer close(snapshotDone)
			rc.ResolveSnapshot(false)
			return nil
		})
		warm.Go(func() error {
			rc.publicProfileResponse(profileWait{full: currentDeck, sibling: snapshotDone})
			return nil
		})
		_ = warm.Wait()

		binding, snapshot, err := rc.requireVisibleSuiteSnapshot()
		if err != nil {
			return nil, nil, "", nil, err
		}
		region := rc.RegionStr
		if binding != nil {
			region = resolvedTargetRegion(region, ResolvedGameTarget{Binding: binding})
			if snapshot == nil {
				return nil, nil, region, nil, suiteDataNotFoundError(binding)
			}
		}
		detail := rc.GetDetailedProfile()
		if detail == nil && snapshot != nil {
			detail = snapshot.DetailedProfile(renderregion.Normalize(region))
		}
		return detail, snapshot, region, rc.GetPublicProfileResponse(), nil
	}

	target, err := rc.resolveGameTarget(userQueryParams{
		Mode:           "self",
		Platform:       rc.Platform,
		PlatformUserID: rc.PlatformUserID,
		Selector:       selector,
	}, rc.RegionStr, rc.Cmd.RegionExplicit, accountdata.ExposureProfile)
	if err != nil {
		return nil, nil, "", nil, err
	}
	region := resolvedTargetRegion(rc.RegionStr, target)

	// The target snapshot (Toolbox) and public profile (SekaiAPI) both depend
	// only on the resolved target, so fetch them concurrently.
	var (
		snapshot    rendersnapshot.Snapshot
		snapshotErr error
		resp        *sekaiapi.GetAnotherProfileResponse
	)
	snapshotDone := make(chan struct{})
	var group errgroup.Group
	group.Go(func() error {
		defer close(snapshotDone)
		snapshot, snapshotErr = rc.svc().snapshots.resolveTargetWithError(rc.Ctx, rc.Assets(), region, rc.Platform, rc.PlatformUserID, target.PJSKUserID, false)
		return nil
	})
	group.Go(func() error {
		resp = resolveDeckPublicProfileForTarget(rc, target, region, profileWait{full: currentDeck, sibling: snapshotDone})
		return nil
	})
	_ = group.Wait()
	if snapshotErr != nil {
		return nil, nil, region, nil, normalizeToolboxDataFetchError(snapshotErr, "suite", target.Binding, rc.tempBindingNotice())
	}

	if target.Binding != nil && snapshot == nil {
		return nil, nil, region, nil, suiteDataNotFoundError(target.Binding)
	}
	detail := f.buildDetailedProfileForTarget(rc, target, region, snapshot, resp)
	if detail == nil && snapshot != nil {
		detail = snapshot.DetailedProfile(renderregion.Normalize(region))
	}
	return detail, snapshot, region, resp, nil
}

func isTheoreticalDeckRequest(rc *RequestContext) bool {
	if rc == nil || rc.Cmd == nil || len(rc.Cmd.Params) == 0 {
		return false
	}
	switch rc.Cmd.Mode {
	case deckEventCommand, "deck-challenge", "deck-no-event", "deck-bonus":
	default:
		return false
	}

	var q deck.AutoQuery
	mergeParams(rc.Cmd.Params, &q)
	return isTheoreticalDeckQuery(q)
}

// resolveDeckPublicProfileForTarget reads the target's public profile,
// waiting as wait picks; nil when it is missing.
func resolveDeckPublicProfileForTarget(rc *RequestContext, target ResolvedGameTarget, region string, wait profileWait) *sekaiapi.GetAnotherProfileResponse {
	if rc == nil {
		return nil
	}
	region = resolvedTargetRegion(region, target)
	// Deck building works from the snapshot without the public profile,
	// except for the current deck (wait.full).
	resp, err := rc.fetchSekaiProfileWait(region, target.PJSKUserID, wait)
	if err != nil {
		return nil
	}
	return resp
}

func (f *deckFamily) buildDetailedProfileForTarget(rc *RequestContext, target ResolvedGameTarget, region string, snapshot rendersnapshot.Snapshot, resp *sekaiapi.GetAnotherProfileResponse) *drawing.DetailedProfileCardRequest {
	if rc == nil || f.profiles == nil {
		return nil
	}
	region = resolvedTargetRegion(region, target)
	if resp == nil {
		return nil
	}

	q := profile.Query{
		Region:     region,
		Visible:    target.UIDVisible,
		BgSettings: target.BgSettings,
	}
	finishBuild := measurePayloadBuild(rc.Ctx)
	detail, err := f.profiles.WithContext(rc.Ctx).BuildDetailedProfileCardFromAPIWithSnapshot(q, resp, snapshot)
	finishBuild()
	if err != nil {
		return nil
	}
	return detail
}

func normalizeDeckUserFacingError(err error) error {
	return normalizeDeckUserFacingErrorForCommand(err, DefaultRegionStr, "", false)
}

func normalizeDeckUserFacingErrorForCommand(err error, region string, mode string, tempNotice bool) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, deck.ErrUserDataRequired) || errors.Is(err, rendersnapshot.ErrNotConfigured) {
		return withCause(suiteDataNotFoundError(nil), err)
	}
	if isUserFacingError(err) {
		return notfound.InRegion(err, regionWithDefault(region), "")
	}
	if mode == deckEventCommand && upstreamerr.Is(err, upstreamerr.KindDataNotSynced) {
		return usererror.Wrap(usererror.CodeUnavailable, i18n.M("deck.event.data_not_synced"), err)
	}
	if wrapped := WrapDomainError(err, tempNotice); wrapped != err {
		return wrapped
	}
	return normalizeDeckServiceUserFacingError(err)
}

func validateDeckCharacterIDs(values []int) error {
	if len(values) == 0 {
		return nil
	}
	if len(values) > 5 {
		return usererror.Invalid(i18n.M("deck.fixed.too_many_characters"))
	}
	seen := make(map[int]struct{}, len(values))
	for _, value := range values {
		if value <= 0 {
			return usererror.Invalid(i18n.M("deck.fixed.character_id_positive"))
		}
		if _, ok := seen[value]; ok {
			return usererror.Invalid(i18n.M("deck.fixed.duplicate_characters"))
		}
		seen[value] = struct{}{}
	}
	return nil
}

// isCharacterNotFoundError reports the typed "no character matches" error of
// resolveGameCharacterIDByQuery (by message ID).
func isCharacterNotFoundError(err error) bool {
	typed, ok := usererror.As(err)
	return ok && typed.Message.ID == "character.not_found"
}

func resolveDeckCharacterUnit(charID int) string {
	return deck.CharacterUnit(charID)
}

func normalizeDeckUnit(raw string) string {
	return deck.NormalizeUnit(raw)
}
