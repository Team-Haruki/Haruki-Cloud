package handler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/pjsk/eventutil"
	renderregion "haruki-cloud/internal/pjsk/region"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	renderevent "haruki-cloud/internal/pjsk/render/event"
	"haruki-cloud/internal/pjsk/render/masterdata"
	"haruki-cloud/utils/usererror"
)

// resolveTrackerWorldBloomEvent returns the World Link event a tracker query
// targets (the given event, else the one running now) with its chapters. An
// explicit future event is refused with deck's EventLockedError until it is
// released.
func resolveTrackerWorldBloomEvent(ctx context.Context, app *renderapp.App, region renderregion.Value, eventID int) (*masterdata.Event, []*masterdata.WorldBloom, error) {
	events := deckEventSelector(app, region)
	if events.Source == nil {
		return nil, nil, usererror.Misconfigured(errors.New("sk service unavailable: event master data not configured"))
	}

	if eventID > 0 {
		eventInfo, err := events.EventByID(ctx, eventID)
		if err != nil {
			if isEventNotFoundError(err) {
				return nil, nil, eventNotFoundInRegionError(region, eventID)
			}
			return nil, nil, fmt.Errorf("query sk event %d failed: %w", eventID, err)
		}
		if !renderevent.IsWorldBloom(eventInfo) {
			return nil, nil, usererror.Invalid(i18n.M("sk.wl.not_wl_event", i18n.Data{"Event": eventLabel(region.String(), eventID)}))
		}
		// The event source falls back to leaked local master data, so an
		// unreleased World Link must stay hidden here as it is for /deck.
		if err := events.EnsureUnlocked(ctx, eventInfo); err != nil {
			return nil, nil, err
		}
		chapters, err := events.WorldBloomChapters(ctx, eventID)
		if err != nil {
			return nil, nil, err
		}
		return eventInfo, chapters, nil
	}

	all, err := events.Events(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("query World Link events failed: %w", err)
	}
	eventInfo := currentWorldBloomEvent(all, time.Now().UnixMilli())
	if eventInfo == nil {
		return nil, nil, currentWorldBloomUnavailableError(region)
	}
	chapters, err := events.WorldBloomChapters(ctx, eventInfo.ID)
	if err != nil {
		return nil, nil, err
	}
	return eventInfo, chapters, nil
}

// currentWorldBloomEvent is the earliest-starting World Link event running
// at now.
func currentWorldBloomEvent(events []*masterdata.Event, now int64) *masterdata.Event {
	for _, eventInfo := range events {
		if renderevent.IsWorldBloom(eventInfo) && eventutil.IsCurrent(eventInfo.StartAt, eventInfo.AggregateAt, eventInfo.ClosedAt, now) {
			return eventInfo
		}
	}
	return nil
}

func currentWorldBloomUnavailableError(region renderregion.Value) error {
	return usererror.New(usererror.CodeNotFound, i18n.M("sk.wl.no_current", i18n.Data{
		"Region":  i18n.RegionLabel(region.String()),
		"Command": "/" + strings.ToLower(region.String()) + "sk",
	}))
}

// isEventNotFoundError reports the typed "no event matches" error of the
// event providers (by message ID).
func isEventNotFoundError(err error) bool {
	typed, ok := usererror.As(err)
	return ok && typed.Message.ID == "event.not_found"
}

func eventNotFoundInRegionError(region renderregion.Value, eventID int) error {
	return usererror.New(usererror.CodeNotFound, i18n.M("event.not_found_in_region", i18n.Data{"Region": i18n.RegionLabel(region.String()), "UserID": i18n.UserNumber(eventID)}))
}

func resolveTrackerWorldBloomChapterSelection(
	ctx context.Context,
	app *renderapp.App,
	region renderregion.Value,
	eventInfo *masterdata.Event,
	chapters []*masterdata.WorldBloom,
	query string,
) (*masterdata.WorldBloom, error) {
	query = strings.TrimSpace(query)
	eventID := eventInfo.ID

	if strings.EqualFold(query, "wl") {
		chapter := renderevent.LatestStartedChapter(chapters, time.Now().UnixMilli())
		if chapter == nil {
			return nil, usererror.New(usererror.CodeNotFound, i18n.M("sk.wl.no_started_chapter", i18n.Data{"Event": eventLabel(region.String(), eventID)}))
		}
		return chapter, nil
	}

	if chapterNo, ok := renderevent.ParseChapterNo(query); ok {
		chapter := renderevent.FindChapterByNo(chapters, chapterNo)
		if chapter == nil {
			return nil, usererror.Invalid(i18n.M("sk.wl.no_chapter_no", i18n.Data{"Event": eventLabel(region.String(), eventID), "UserChapter": i18n.UserNumber(chapterNo)}))
		}
		return chapter, nil
	}

	charQuery := query
	if strings.HasPrefix(strings.ToLower(charQuery), "wl") {
		charQuery = strings.TrimSpace(charQuery[2:])
	}
	if charQuery == "" {
		return nil, usererror.Misuse(i18n.M("sk.wl.chapter_required"))
	}

	charID, err := resolveGameCharacterIDByQuery(ctx, app, region, charQuery, "sk")
	if err != nil {
		return nil, err
	}

	chapter := renderevent.FindChapterByCharacter(chapters, charID)
	if chapter == nil {
		return nil, usererror.Invalid(i18n.M("sk.wl.no_character_chapter", i18n.Data{"Event": eventLabel(region.String(), eventID), "Character": characterLabel(ctx, app, charID)}))
	}
	return chapter, nil
}
