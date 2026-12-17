package handler

import (
	"errors"
	"fmt"
	"strings"

	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	renderevent "haruki-cloud/internal/pjsk/render/event"
	rendersnapshot "haruki-cloud/internal/pjsk/render/snapshot"
	"haruki-cloud/utils/usererror"
)

// buildEventRecordFromSnapshot constructs an EventRecordRequest from live
// Toolbox suite data, cross-referencing with master data for event metadata.
// The history rows are built by render/event; this wrapper resolves the
// snapshot, the region's master data provider and the profile header.
func buildEventRecordFromSnapshot(rc *RequestContext, region renderregion.Value) (*drawing.EventRecordRequest, error) {
	if rc == nil || rc.App == nil {
		return nil, fmt.Errorf("event record runtime is unavailable")
	}
	snapshot, err := loadEventRecordSnapshot(rc)
	if err != nil {
		return nil, err
	}
	source := rc.App.ProviderForRegion(region)
	if source == nil {
		return nil, usererror.Misconfigured(errors.New("event record unavailable: master data provider not configured"))
	}
	histories, err := renderevent.BuildRecordHistories(rc.Ctx, renderevent.RecordSource{
		Events:    source.Events(),
		Education: source.Education(),
	}, region, snapshot.RawData(), rc.App.Assets.WithContext(rc.Ctx))
	if err != nil {
		return nil, err
	}
	profile, _ := resolveCommandDisplayProfiles(rc, snapshot)
	if profile == nil {
		return nil, fmt.Errorf("event record requires user profile data")
	}
	return &drawing.EventRecordRequest{
		EventInfo: histories.Events, WlEventInfo: histories.WorldBlooms, UserInfo: *profile, RankNote: histories.RankNote,
	}, nil
}

func loadEventRecordSnapshot(rc *RequestContext) (rendersnapshot.Snapshot, error) {
	var snapshot rendersnapshot.Snapshot
	if rc.svc().targets.configured() && strings.TrimSpace(rc.Platform) != "" && strings.TrimSpace(rc.PlatformUserID) != "" {
		rc.warmSuiteAndPublicProfile(false)
		binding, resolved, err := rc.requireVisibleSuiteSnapshot()
		if err != nil {
			return nil, err
		}
		if resolved == nil {
			return nil, suiteDataNotFoundError(binding)
		}
		snapshot = resolved
	} else {
		snapshot = rc.ResolveSnapshot(false)
		if snapshot == nil {
			return nil, fmt.Errorf("event record requires user data (suite snapshot unavailable)")
		}
	}
	if !renderevent.HasRecordHistorySource(snapshot.RawData()) {
		return nil, fmt.Errorf("event record requires at least one history entry")
	}
	return snapshot, nil
}
