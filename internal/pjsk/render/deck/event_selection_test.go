package deck

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/masterdata"
	"haruki-cloud/internal/pjsk/render/provider"
	"haruki-cloud/internal/testutil"
	"haruki-cloud/utils/usererror"
)

func writeEventSelectionJSON(t *testing.T, path string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	testutil.Require(t, err == nil, "marshal %s: %v", path, err)
	testutil.Require(t, os.MkdirAll(filepath.Dir(path), 0o755) == nil, "mkdir %s", path)
	testutil.Require(t, os.WriteFile(path, data, 0o644) == nil, "write %s", path)
}

func newLocalEventSelector(t *testing.T) EventSelector {
	t.Helper()
	root := t.TempDir()
	now := time.Now().UnixMilli()
	writeEventSelectionJSON(t, filepath.Join(root, "events.json"), []map[string]any{
		{"id": 90, "eventType": "marathon", "unit": "idol", "name": "old", "startAt": now - 30_000, "aggregateAt": now - 20_000, "closedAt": now - 10_000},
		{"id": 100, "eventType": "world_bloom", "unit": "", "name": "current-wl", "startAt": now - 5_000, "aggregateAt": now + 50_000, "closedAt": now + 60_000},
		{"id": 101, "eventType": "world_bloom", "unit": "piapro", "name": "future-wl", "startAt": now + 100_000, "aggregateAt": now + 150_000, "closedAt": now + 160_000},
		{"id": 102, "eventType": "marathon", "unit": "idol", "name": "future-regular", "startAt": now + 200_000, "aggregateAt": now + 250_000, "closedAt": now + 260_000},
	})
	writeEventSelectionJSON(t, filepath.Join(root, "worldBlooms.json"), []map[string]any{
		{"id": 1, "eventId": 100, "gameCharacterId": 21, "worldBloomChapterType": "normal", "chapterNo": 1, "chapterStartAt": now - 5_000, "aggregateAt": now + 40_000},
		{"id": 2, "eventId": 100, "gameCharacterId": 5, "worldBloomChapterType": "normal", "chapterNo": 2, "chapterStartAt": now + 40_001, "aggregateAt": now + 49_000},
		{"id": 3, "eventId": 101, "gameCharacterId": 21, "worldBloomChapterType": "finale", "chapterNo": 1, "chapterStartAt": now + 100_000, "aggregateAt": now + 140_000},
	})
	return NewEventSelector(provider.NewLocalProvider(root, renderregion.JP).Events(), renderregion.JP)
}

func TestEventSelectorLocalProviderResolution(t *testing.T) {
	ctx := context.Background()
	selector := newLocalEventSelector(t)

	events, err := selector.Events(ctx)
	testutil.Require(t, err == nil && len(events) == 4 && events[0].ID == 90, "Events = %#v, %v", events, err)

	worldBlooms, err := selector.WorldBloomEvents(ctx)
	testutil.Require(t, err == nil && len(worldBlooms) == 2, "WorldBloomEvents = %#v, %v", worldBlooms, err)

	event, err := selector.EventByID(ctx, 100)
	testutil.Require(t, err == nil && event.ID == 100, "EventByID = %#v, %v", event, err)
	_, err = selector.EventByID(ctx, 999)
	testutil.RequireUserError(t, err, usererror.CodeNotFound, "event.not_found")

	chapters, err := selector.WorldBloomChapters(ctx, 100)
	testutil.Require(t, err == nil && len(chapters) == 2 && *chapters[0].GameCharacterID == 21, "WorldBloomChapters = %#v, %v", chapters, err)
	_, err = selector.WorldBloomChapters(ctx, 90)
	testutil.RequireUserError(t, err, usererror.CodeNotFound, "sk.wl.no_chapters")

	turn, err := selector.CharacterTurnForEvent(ctx, 100, 21)
	testutil.Require(t, err == nil && turn == 1, "character turn = %d, %v", turn, err)
	turn, err = selector.UnitTurnForEvent(ctx, 100, "piapro")
	testutil.Require(t, err == nil && turn == 1, "unit turn = %d, %v", turn, err)
	turn, err = selector.UnitTurnForEvent(ctx, 101, "piapro")
	testutil.Require(t, err == nil && turn == 2, "second unit turn = %d, %v", turn, err)

	testutil.Require(t, selector.EventTurn(ctx, event, chapters, 21, "") == 1, "event turn by character")
	testutil.Require(t, selector.EventTurn(ctx, event, chapters, 0, "") == 1, "event turn by default chapter")

	selected, err := selector.EventByCharacterTurn(ctx, 1, 21)
	testutil.Require(t, err == nil && selected.ID == 100, "character WL selection = %#v, %v", selected, err)
	_, err = selector.EventByCharacterTurn(ctx, 3, 21)
	var future *FutureWorldBloomTurnError
	testutil.Require(t, errors.As(err, &future) && future.Available == 2, "future character error = %v", err)

	selected, err = selector.EventByUnitTurn(ctx, 2, "piapro")
	testutil.Require(t, err == nil && selected.ID == 101, "unit WL selection = %#v, %v", selected, err)
	_, err = selector.EventByUnitTurn(ctx, 3, "piapro")
	testutil.Require(t, err != nil, "future unit WL selection unexpectedly succeeded")

	finale, err := selector.FinaleEventByTurn(ctx, 3)
	testutil.Require(t, err == nil && finale.ID == 101, "future finale selection = %#v, %v", finale, err)
	_, err = selector.FinaleEventByTurn(ctx, 4)
	var futureFinale *FutureWorldBloomFinaleTurnError
	testutil.Require(t, errors.As(err, &futureFinale) && futureFinale.Available == 3, "unavailable finale = %v", err)

	current, err := selector.PickAutoEvent(ctx, "event")
	testutil.Require(t, err == nil && current != nil && current.ID == 100, "current auto event = %#v, %v", current, err)
	current, err = selector.PickAutoEvent(ctx, "")
	testutil.Require(t, err == nil && current != nil && current.ID == 100, "current-or-next event = %#v, %v", current, err)
}

func TestEventSelectorWithoutSourceGuards(t *testing.T) {
	ctx := context.Background()
	selector := EventSelector{Region: renderregion.JP}

	_, err := selector.Events(ctx)
	testutil.Require(t, err != nil, "Events without source succeeded")
	_, err = selector.WorldBloomEvents(ctx)
	testutil.Require(t, err != nil && strings.Contains(testutil.ErrorDetail(err), "world bloom"), "WorldBloomEvents = %v", err)
	_, err = selector.EventByID(ctx, 0)
	testutil.RequireUserError(t, err, usererror.CodeUsage, "event.query_required")
	_, err = selector.EventByID(ctx, 1)
	testutil.RequireUserError(t, err, usererror.CodeNotFound, "event.not_found")
	_, err = selector.WorldBloomChapters(ctx, 1)
	testutil.Require(t, err != nil, "WorldBloomChapters without source succeeded")
	_, err = selector.PickAutoEvent(ctx, "event")
	testutil.Require(t, err != nil, "PickAutoEvent without source succeeded")

	ids, err := selector.publishedEventIDs(ctx)
	testutil.Require(t, err == nil && ids == nil, "publishedEventIDs = %v, %v", ids, err)

	now := time.Now().UnixMilli()
	testutil.Require(t, selector.EnsureUnlocked(ctx, nil) == nil, "nil event locked")
	testutil.Require(t, selector.EnsureUnlocked(ctx, &masterdata.Event{StartAt: now - 1}) == nil, "started event locked")
	err = selector.EnsureUnlocked(ctx, &masterdata.Event{ID: 1, StartAt: now + 60_000})
	var locked *EventLockedError
	testutil.Require(t, errors.As(err, &locked) && locked.EventID == 1, "future JP event = %v", err)
	testutil.RequireUserError(t, err, usererror.CodeForbidden, "deck.event.locked")
	cn := EventSelector{Region: renderregion.CN}
	testutil.Require(t, cn.EnsureUnlocked(ctx, &masterdata.Event{ID: 1, StartAt: now + 60_000}) == nil, "future non-JP event without a database locked")

	_, err = selector.FinaleEventByTurn(ctx, 1)
	testutil.RequireUserError(t, err, usererror.CodeInput, "deck.wl.finale_turn_invalid")
	finale, err := selector.FinaleEventByTurn(ctx, 2)
	testutil.Require(t, err == nil && finale.ID == WorldBloomFinaleEventID, "wl2 finale = %+v, %v", finale, err)
	_, err = selector.FinaleEventByTurn(ctx, 3)
	var futureFinale *FutureWorldBloomFinaleTurnError
	testutil.Require(t, errors.As(err, &futureFinale) && futureFinale.Available == 2, "future finale = %v", err)

	_, err = selector.EventByTurnSelection(ctx, nil)
	testutil.RequireUserError(t, err, usererror.CodeInput, "deck.wl.turn_invalid")
	turn := 1
	_, err = selector.EventByTurnSelection(ctx, &AutoQuery{WorldBloomEventTurn: &turn})
	testutil.RequireUserError(t, err, usererror.CodeUsage, "deck.wl.turn_needs_character")
	character := 21
	_, err = selector.EventByTurnSelection(ctx, &AutoQuery{WorldBloomEventTurn: &turn, WorldBloomCharacterID: &character})
	testutil.Require(t, err != nil, "character turn without data succeeded")
	_, err = selector.EventByCharacterTurn(ctx, 1, 0)
	testutil.RequireUserError(t, err, usererror.CodeInput, "deck.wl.character_invalid")
	_, err = selector.EventByUnitTurn(ctx, 1, "bad")
	testutil.RequireUserError(t, err, usererror.CodeUsage, "deck.wl.turn_needs_character_or_unit")

	for _, tc := range []struct {
		eventID, characterID int
		unit                 string
	}{{0, 21, ""}, {0, 0, "piapro"}, {1, 0, "bad"}} {
		if tc.unit == "" {
			got, err := selector.CharacterTurnForEvent(ctx, tc.eventID, tc.characterID)
			testutil.Require(t, err == nil && got == 0, "character turn guard = %d, %v", got, err)
			continue
		}
		got, err := selector.UnitTurnForEvent(ctx, tc.eventID, tc.unit)
		testutil.Require(t, err == nil && got == 0, "unit turn guard = %d, %v", got, err)
	}
	_, err = selector.CharacterTurnForEvent(ctx, 1, 21)
	testutil.Require(t, err != nil, "character turn without data succeeded")
	_, err = selector.UnitTurnForEvent(ctx, 1, "piapro")
	testutil.Require(t, err != nil, "unit turn without data succeeded")
	testutil.Require(t, selector.EventTurn(ctx, nil, nil, 21, "") == 0, "nil event turn")
	testutil.Require(t, selector.EventTurn(ctx, &masterdata.Event{}, nil, 0, "") == 0, "empty event turn")
}

func TestEventSelectorFutureAvailability(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UnixMilli()
	jp := EventSelector{Region: renderregion.JP}
	cn := EventSelector{Region: renderregion.CN}

	testutil.Require(t, !jp.futureEventAvailable(ctx, nil, nil, now), "nil event available")
	started := &masterdata.Event{ID: 1, StartAt: now - 1}
	testutil.Require(t, jp.futureEventAvailable(ctx, started, nil, now), "started event unavailable")
	future := &masterdata.Event{ID: 2, StartAt: now + 1000}
	testutil.Require(t, !jp.futureEventAvailable(ctx, future, nil, now), "unreleased JP event available")
	testutil.Require(t, cn.futureEventAvailable(ctx, future, nil, now), "future non-JP event without a database unavailable")
	testutil.Require(t, cn.futureEventAvailable(ctx, future, map[int]struct{}{2: {}}, now), "published non-JP event unavailable")
	testutil.Require(t, !cn.futureEventAvailable(ctx, future, map[int]struct{}{}, now), "unpublished non-JP event available")
	testutil.Require(t, !jp.leakReleased(ctx, 1, now), "leak released without a source")

	source := &eventSelectionTestSource{
		events: []*masterdata.Event{{ID: 5, StartAt: now + 60_000, AggregateAt: now + 120_000}},
		cards:  map[int][]*masterdata.Card{5: {nil, {ReleaseAt: 0}, {ReleaseAt: now + 1_000}, {ReleaseAt: now - 1_000}}},
	}
	jp.Source = source
	testutil.Require(t, jp.leakReleased(ctx, 5, now), "released leak card not detected")
	testutil.Require(t, !jp.leakReleased(ctx, 6, now), "event without cards released")
	picked, err := jp.PickAutoEvent(ctx, "")
	testutil.Require(t, err == nil && picked.ID == 5, "released JP leak = %+v, %v", picked, err)

	cn.Source = &eventSelectionTestSource{
		events:    []*masterdata.Event{{ID: 7, StartAt: now + 60_000, AggregateAt: now + 120_000}},
		published: map[int]struct{}{},
	}
	_, err = cn.PickAutoEvent(ctx, "event")
	var locked *EventLockedError
	testutil.Require(t, errors.As(err, &locked) && locked.EventID == 7, "unpublished CN event = %v", err)
	cn.Source = &eventSelectionTestSource{events: cn.Source.(*eventSelectionTestSource).events, publishedErr: errors.New("db down")}
	_, err = cn.PickAutoEvent(ctx, "event")
	testutil.Require(t, err != nil && strings.Contains(err.Error(), "query deck db events failed"), "published IDs error = %v", err)

	jpFallback := EventSelector{Region: renderregion.JP, Source: &eventSelectionTestSource{
		events: []*masterdata.Event{{ID: 8, StartAt: now + 60_000, AggregateAt: now + 120_000}},
	}}
	picked, err = jpFallback.PickAutoEvent(ctx, "event")
	testutil.Require(t, err == nil && picked == nil, "JP event fallback = %+v, %v", picked, err)
	empty := EventSelector{Region: renderregion.JP, Source: &eventSelectionTestSource{}}
	_, err = empty.PickAutoEvent(ctx, "")
	testutil.RequireUserError(t, err, usererror.CodeNotFound, "deck.event.none_available")
}

func TestWorldBloomUnitAndErrorHelpers(t *testing.T) {
	character := func(id int) *int { return &id }
	testutil.Require(t, !WorldBloomHasUnit(nil, "piapro"), "empty chapters matched")
	testutil.Require(t, !WorldBloomHasUnit([]*masterdata.WorldBloom{{GameCharacterID: character(21)}}, ""), "empty unit matched")
	testutil.Require(t, WorldBloomHasUnit([]*masterdata.WorldBloom{nil, {}, {GameCharacterID: character(21)}}, "piapro"), "piapro chapter not matched")
	testutil.Require(t, !WorldBloomHasUnit([]*masterdata.WorldBloom{{GameCharacterID: character(1)}}, "piapro"), "wrong unit matched")

	for id, unit := range map[int]string{1: "light_sound", 5: "idol", 9: "street", 13: "theme_park", 17: "school_refusal", 26: "piapro", 27: "", 0: ""} {
		testutil.Check(t, CharacterUnit(id) == unit, "CharacterUnit(%d) = %q", id, CharacterUnit(id))
	}
	testutil.Require(t, NormalizeUnit(" PiaPro ") == "piapro" && NormalizeUnit("bad") == "", "NormalizeUnit mismatch")

	var nilFinale *FutureWorldBloomFinaleTurnError
	testutil.RequireUserError(t, nilFinale, usererror.CodeInput, "deck.wl.turn_invalid")
	got := (&FutureWorldBloomFinaleTurnError{Turn: 4, Available: 2}).Error()
	testutil.Require(t, strings.Contains(got, "wl4"), "finale error = %q", got)
	var nilTurn *FutureWorldBloomTurnError
	testutil.RequireUserError(t, nilTurn, usererror.CodeInput, "deck.wl.turn_invalid")
	testutil.RequireUserError(t, &FutureWorldBloomTurnError{Turn: 3, Available: 1, Character: 21}, usererror.CodeInput, "deck.wl.future_turn_character")
	testutil.RequireUserError(t, &FutureWorldBloomTurnError{Turn: 3, Available: 1, Unit: "piapro"}, usererror.CodeInput, "deck.wl.future_turn_unit")
	testutil.Require(t, (&EventLockedError{EventID: 1}).Error() != "", "locked error text empty")
}

type eventSelectionTestSource struct {
	events       []*masterdata.Event
	cards        map[int][]*masterdata.Card
	chapters     map[int][]*masterdata.WorldBloom
	published    map[int]struct{}
	publishedErr error
}

func (s *eventSelectionTestSource) GetAll(context.Context) []*masterdata.Event { return s.events }

func (s *eventSelectionTestSource) GetByID(_ context.Context, id int) (*masterdata.Event, error) {
	for _, item := range s.events {
		if item != nil && item.ID == id {
			return item, nil
		}
	}
	return nil, errors.New("event not found")
}

func (s *eventSelectionTestSource) GetCards(_ context.Context, eventID int) ([]*masterdata.Card, error) {
	if cards, ok := s.cards[eventID]; ok {
		return cards, nil
	}
	return nil, errors.New("no cards")
}

func (s *eventSelectionTestSource) GetWorldBloomChapters(_ context.Context, eventID int) []*masterdata.WorldBloom {
	return s.chapters[eventID]
}

func (s *eventSelectionTestSource) GetPublishedEventIDs(context.Context) (map[int]struct{}, error) {
	return s.published, s.publishedErr
}
