package handler

import (
	"strings"

	json "haruki-cloud/internal/jsonutil"
	"haruki-cloud/internal/pjsk/accountdata"
	renderregion "haruki-cloud/internal/pjsk/region"
)

// ApplyExplicitRegion pins the request to region as an explicitly chosen
// region (a "/<region>" command prefix or the bot request's server field).
// Profile binding and settings commands carry the region inside their params
// as well, so those are rewritten to the normalized region; a region that
// does not normalize leaves the params unchanged.
func (r *CommandRequest) ApplyExplicitRegion(region string) {
	if r == nil {
		return
	}
	r.Region = region
	r.RegionExplicit = true
	r.syncExplicitRegionToProfileParams(region)
}

func (r *CommandRequest) syncExplicitRegionToProfileParams(region string) {
	normalized := renderregion.Normalize(region)
	if normalized.IsZero() {
		return
	}
	switch r.Mode {
	case accountdata.ProfileModeBindList,
		accountdata.ProfileModeBindSwap,
		accountdata.ProfileModeUnbind,
		accountdata.ProfileModeDefaultSet,
		accountdata.ProfileModeDefaultClear,
		accountdata.ProfileModeQueryUID:
		r.syncExplicitRegionToProfileBindingParams(normalized)
	case accountdata.ProfileModeHideID,
		accountdata.ProfileModeShowID,
		accountdata.ProfileModeHideSK,
		accountdata.ProfileModeShowSK,
		accountdata.ProfileModeHideInfo,
		accountdata.ProfileModeShowInfo,
		accountdata.ProfileModeHideArrest,
		accountdata.ProfileModeShowArrest,
		accountdata.ProfileModeHideAll,
		accountdata.ProfileModeShowAll,
		accountdata.ProfileModeVisibility,
		accountdata.ProfileModeHideSuite,
		accountdata.ProfileModeShowSuite,
		accountdata.ProfileModeHideMySekai,
		accountdata.ProfileModeShowMySekai,
		accountdata.ProfileModeVerify,
		accountdata.ProfileModeVerifyList,
		accountdata.ProfileModeBGUpload,
		accountdata.ProfileModeBGClear,
		accountdata.ProfileModeBGAdjust:
		r.syncExplicitRegionToProfileSettingsParams(normalized)
	default:
		return
	}
}

func (r *CommandRequest) syncExplicitRegionToProfileBindingParams(normalized renderregion.Value) {
	params, err := accountdata.DecodeProfileBindingParams(r.Params)
	if err != nil {
		return
	}
	params.Server = normalized.String()
	switch r.Mode {
	case accountdata.ProfileModeDefaultSet, accountdata.ProfileModeDefaultClear:
		params.Scope = normalized.String()
	}
	if data, err := json.Marshal(params); err == nil {
		r.Params = data
	}
}

func (r *CommandRequest) syncExplicitRegionToProfileSettingsParams(normalized renderregion.Value) {
	params, err := accountdata.DecodeProfileSettingsParams(r.Params)
	if err != nil {
		return
	}
	params.Server = normalized.String()
	params.RegionExplicit = true
	if data, err := json.Marshal(params); err == nil {
		r.Params = data
	}
}

// ResponseDependsOnExecutor reports whether the reply depends on which bot
// executed the request, so a shared result must not be delivered by another
// bot: CN MySekai commands are gated per requesting bot. The housing ranking
// is not gated and stays shareable.
func (r *CommandRequest) ResponseDependsOnExecutor() bool {
	if r == nil || !strings.EqualFold(strings.TrimSpace(r.Region), "cn") {
		return false
	}
	mode := strings.ToLower(strings.TrimSpace(r.Mode))
	return mode == "mysekai" ||
		strings.HasPrefix(mode, "mysekai-") && mode != "mysekai-housing-sk"
}
