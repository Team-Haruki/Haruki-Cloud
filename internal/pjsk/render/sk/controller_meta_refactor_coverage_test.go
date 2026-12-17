package sk

import (
	"testing"
	"time"

	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/masterdata"
)

func TestPickCurrentOrNextEventIDUsesCurrentWindow(t *testing.T) {
	now := time.Now().UnixMilli()
	events := &testEventSource{region: renderregion.JP, events: []*masterdata.Event{
		nil,
		// Ranking aggregated but the event has not closed: sk still treats
		// it as current (deck would move on to event 3).
		{ID: 1, StartAt: now - 5_000, AggregateAt: now - 1_000, ClosedAt: now + 5_000},
		{ID: 3, StartAt: now + 3_000, AggregateAt: now + 9_000},
		{ID: 4, StartAt: now + 4_000, AggregateAt: now + 9_000},
	}}
	controller := NewController(nil)
	controller.RegisterEventSource(events)
	if got := controller.pickCurrentOrNextEventID("jp"); got != 1 {
		t.Fatalf("current event = %d, want 1", got)
	}
	events.events[1].ClosedAt = now - 500
	if got := controller.pickCurrentOrNextEventID("jp"); got != 3 {
		t.Fatalf("next event = %d, want 3", got)
	}
	events.events = events.events[:2]
	if got := controller.pickCurrentOrNextEventID("jp"); got != 1 {
		t.Fatalf("latest event = %d, want 1", got)
	}
	if got := (&Controller{}).pickCurrentOrNextEventID("jp"); got != 0 {
		t.Fatalf("missing source event = %d", got)
	}
}

func TestTrackerMetaResidualBranches(t *testing.T) {
	name := "  Event Name  "
	startAt := int64(100)
	aggregateAt := int64(200)
	banner := " banner.png "
	meta := eventMeta{}
	meta.applyOverrides(TrackerRankQuery{
		EventName:        &name,
		EventStartAt:     &startAt,
		EventAggregateAt: &aggregateAt,
		BannerImgPath:    &banner,
	})
	if meta.name != "Event Name" || meta.startAt != startAt || meta.aggregateAt != aggregateAt || meta.bannerPath != "banner.png" {
		t.Fatalf("overridden tracker meta = %+v", meta)
	}
	if got := formatTrackerTimestamp(1_700_000_000_000); got != 1_700_000_000_000 {
		t.Fatalf("millisecond timestamp = %d", got)
	}
	if got := formatTrackerTimestamp(1_700_000_000); got != 1_700_000_000_000 {
		t.Fatalf("second timestamp = %d", got)
	}
	if got := formatTrackerTimestamp(0); got <= 0 {
		t.Fatalf("fallback timestamp = %d", got)
	}
}
