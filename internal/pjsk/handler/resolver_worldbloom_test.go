package handler

import (
	"context"
	"errors"
	"testing"
	"time"

	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	renderdeck "haruki-cloud/internal/pjsk/render/deck"
	"haruki-cloud/internal/pjsk/render/masterdata"
	renderprovider "haruki-cloud/internal/pjsk/render/provider"
	"haruki-cloud/internal/testutil"
	"haruki-cloud/utils/usererror"
)

// TestResolveTrackerWorldBloomEventRefusesUnreleasedEvent keeps /sk wl in
// line with /deck: a future JP World Link known only from leaked local master
// data (no released event card) is refused, a released one resolves.
func TestResolveTrackerWorldBloomEventRefusesUnreleasedEvent(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UnixMilli()
	hour := int64(time.Hour / time.Millisecond)

	worldBloom := func(id int, startAt int64) *masterdata.Event {
		return &masterdata.Event{ID: id, EventType: "world_bloom", StartAt: startAt, AggregateAt: startAt + 24*hour}
	}
	chapter := func(eventID int, startAt int64) []*masterdata.WorldBloom {
		return []*masterdata.WorldBloom{{EventID: eventID, ChapterNo: 1, GameCharacterID: drawing.IntPtr(21), ChapterStartAt: startAt, AggregateAt: startAt + 12*hour}}
	}
	events := &bridgeDeckTestEventProvider{
		events: []*masterdata.Event{
			worldBloom(801, now-48*hour),
			worldBloom(802, now+72*hour),
			worldBloom(803, now+72*hour),
		},
		cardsByEvent: map[int][]*masterdata.Card{
			803: {{ID: 9001, ReleaseAt: now - hour}},
		},
		worldBloomByEvent: map[int][]*masterdata.WorldBloom{
			801: chapter(801, now-48*hour),
			802: chapter(802, now+72*hour),
			803: chapter(803, now+72*hour),
		},
	}
	app := &renderapp.App{Providers: map[renderregion.Value]renderprovider.MasterDataProvider{
		renderregion.JP: bridgeDeckTestMasterProvider{region: renderregion.JP, events: events},
	}}

	_, chapters, err := appCharacters(app).resolveTrackerWorldBloomEvent(ctx, renderregion.JP, 802)
	var locked *renderdeck.EventLockedError
	testutil.Require(t, errors.As(err, &locked) && locked.EventID == 802, "unreleased WL error = %v", err)
	testutil.RequireUserError(t, err, usererror.CodeForbidden, "deck.event.locked")
	testutil.Require(t, chapters == nil, "unreleased WL leaked chapters: %+v", chapters)

	for _, eventID := range []int{801, 803} {
		eventInfo, chapters, err := appCharacters(app).resolveTrackerWorldBloomEvent(ctx, renderregion.JP, eventID)
		testutil.Require(t, err == nil && eventInfo != nil && eventInfo.ID == eventID && len(chapters) == 1,
			"released WL %d = %+v, %+v, %v", eventID, eventInfo, chapters, err)
	}
}
