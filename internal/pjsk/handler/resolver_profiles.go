package handler

import (
	"errors"
	"strings"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/pjsk/accountdata"
	"haruki-cloud/internal/pjsk/drawing"
	"haruki-cloud/internal/pjsk/render/snapshot"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/utils/usererror"
)

func resolveCardBoxDetailedProfile(rc *RequestContext) *drawing.DetailedProfileCardRequest {
	if rc == nil || !rc.svc().snapshots.isConfigured() {
		return nil
	}
	if snap := rc.ResolveSnapshot(false); snap != nil {
		if detail := snap.DetailedProfile(rc.Region); detail != nil && len(detail.UserCards) > 0 {
			return cloneDetailedProfileForCurrentTarget(rc, detail)
		}
	}
	return nil
}

func resolveCardCatalogTitle(rc *RequestContext) *string {
	if rc == nil || !rc.svc().snapshots.isConfigured() {
		return nil
	}
	if rc.Platform == "" || rc.PlatformUserID == "" {
		return nil
	}

	binding, _ := rc.GetBinding()
	if binding == nil {
		if rc.bindingErr == nil || errors.Is(rc.bindingErr, accountdata.ErrNoBinding) {
			return stringPtr(i18n.T("card.catalog_notice.no_binding"))
		}
		return nil
	}
	if !binding.SuiteVisible {
		return stringPtr(i18n.T("card.catalog_notice.no_suite"))
	}

	snap := rc.ResolveSnapshot(false)
	if snap == nil {
		if snapshotErr := rc.SnapshotError(false); snapshotErr != nil {
			return stringPtr(cardCatalogSnapshotErrorTitle(snapshotErr, binding, rc.tempBindingNotice(), rc.Platform, rc.svc().connectionsOpen))
		}
		return stringPtr(i18n.T("card.catalog_notice.no_suite"))
	}
	detail := snap.DetailedProfile(rc.Region)
	if detail == nil || len(detail.UserCards) == 0 {
		return stringPtr(i18n.T("card.catalog_notice.no_suite"))
	}
	return nil
}

func cardCatalogSnapshotErrorTitle(err error, binding *accountdata.ResolvedBinding, tempNotice bool, platform string, connectionsOpen bool) string {
	if errors.Is(err, sekaiapi.ErrGameDataNotFound) || errors.Is(err, sekaiapi.ErrAccountBindingNotFound) {
		return i18n.T("card.catalog_notice.no_suite")
	}
	typed, ok := usererror.As(withPlatformWording(platform, connectionsOpen, normalizeToolboxDataFetchError(err, privateDataSuite, binding, tempNotice)))
	if !ok || typed.Code != usererror.CodeSetup && typed.Code != usererror.CodeForbidden {
		return i18n.T("card.catalog_notice.suite_unavailable")
	}
	reason := strings.TrimSpace(strings.SplitN(typed.Error(), "\n", 2)[0])
	return i18n.T("card.catalog_notice.with_reason", i18n.Data{"Reason": reason})
}

// buildPublicMusicProfiles builds the requester's profile cards from the
// public SekaiAPI profile; see publicProfiles.musicProfiles.
func buildPublicMusicProfiles(rc *RequestContext) (*drawing.DetailedProfileCardRequest, *drawing.ProfileCardRequest) {
	if rc == nil {
		return nil, nil
	}
	profiles := rc.svc().publicProfiles
	if !profiles.ready() || rc.Platform == "" || rc.PlatformUserID == "" {
		return nil, nil
	}
	return profiles.musicProfiles(rc.Ctx, rc.Assets(), rc.requestScopedSelfQuery(), rc.RegionStr, rc.Cmd.RegionExplicit, rc.Platform, rc.PlatformUserID)
}

func resolveCurrentTargetPublicProfiles(rc *RequestContext) (*drawing.DetailedProfileCardRequest, *drawing.ProfileCardRequest) {
	if rc == nil {
		return nil, nil
	}
	target := rc.GetSelfTarget()
	if target == nil {
		return nil, nil
	}
	resp := rc.GetPublicProfileResponse()
	if resp == nil {
		return nil, nil
	}
	region := resolvedTargetRegion(rc.RegionStr, *target)
	return rc.svc().publicProfiles.fromResolvedTarget(rc.Ctx, rc.Assets(), *target, region, rc.Platform, rc.PlatformUserID, resp)
}

func resolveCommandDisplayProfiles(rc *RequestContext, snap snapshot.Snapshot) (*drawing.DetailedProfileCardRequest, *drawing.ProfileCardRequest) {
	detail, card := resolveCurrentTargetPublicProfiles(rc)
	target := rc.GetSelfTarget()

	if target != nil && snap != nil {
		if detail == nil {
			detail = cloneDetailedProfileForTarget(snap.DetailedProfile(rc.Region), *target, rc.RegionStr)
		}
		if card == nil {
			card = cloneProfileCardForTarget(snap.ProfileCard(rc.Region), *target, rc.RegionStr)
		}
	}

	if detail == nil {
		detail = rc.GetDetailedProfile()
	}
	if card == nil {
		card = rc.GetProfileCard()
	}
	return detail, card
}
