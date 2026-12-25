package deck

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/pjsk/eventutil"
	"haruki-cloud/internal/pjsk/notfound"
	renderregion "haruki-cloud/internal/pjsk/region"
	renderevent "haruki-cloud/internal/pjsk/render/event"
	"haruki-cloud/internal/pjsk/render/masterdata"
	"haruki-cloud/utils/usererror"
)

// WorldBloomFinaleEventID is the event of the first World Link finale.
const WorldBloomFinaleEventID = 180

// MaxSimulatedWorldBloomTurn is the last World Link turn deck-service can
// simulate, chapters and finales alike. It refuses later turns, so those need
// their event in the master data.
const MaxSimulatedWorldBloomTurn = 3

// EventMasterSource is the event master data deck event selection reads;
// provider.EventProvider satisfies it.
type EventMasterSource interface {
	GetAll(ctx context.Context) []*masterdata.Event
	GetByID(ctx context.Context, id int) (*masterdata.Event, error)
	GetCards(ctx context.Context, eventID int) ([]*masterdata.Card, error)
	GetWorldBloomChapters(ctx context.Context, eventID int) []*masterdata.WorldBloom
	GetPublishedEventIDs(ctx context.Context) (map[int]struct{}, error)
}

// errNoEventMasterData reports a selection without event master data.
var errNoEventMasterData = errors.New("deck event resolve requires event master data")

// EventSelector picks and checks deck events from one region's event master
// data. A selector without a Source fails every lookup that needs data.
type EventSelector struct {
	Source EventMasterSource
	Region renderregion.Value
}

// NewEventSelector returns a selector over source for region.
func NewEventSelector(source EventMasterSource, region renderregion.Value) EventSelector {
	return EventSelector{Source: source, Region: region}
}

// Events lists the region's events in start order.
func (s EventSelector) Events(ctx context.Context) ([]*masterdata.Event, error) {
	if s.Source == nil {
		return nil, errNoEventMasterData
	}
	items := s.Source.GetAll(ctx)
	events := make([]*masterdata.Event, 0, len(items))
	for _, item := range items {
		if item != nil {
			events = append(events, item)
		}
	}
	sort.SliceStable(events, func(i, j int) bool {
		return events[i].StartAt < events[j].StartAt
	})
	return events, nil
}

// EventByID returns the event; a missing event is a notfound.Event error.
func (s EventSelector) EventByID(ctx context.Context, eventID int) (*masterdata.Event, error) {
	if eventID <= 0 {
		return nil, usererror.Misuse(i18n.M("event.query_required"))
	}
	if s.Source == nil {
		return nil, notfound.Event()
	}
	item, err := s.Source.GetByID(ctx, eventID)
	if err != nil {
		return nil, err
	}
	if item == nil {
		return nil, notfound.Event()
	}
	return item, nil
}

// WorldBloomChapters lists the event's World Link chapters; an event without
// chapters is a not-found user error.
func (s EventSelector) WorldBloomChapters(ctx context.Context, eventID int) ([]*masterdata.WorldBloom, error) {
	if s.Source == nil {
		return nil, errNoEventMasterData
	}
	items := s.Source.GetWorldBloomChapters(ctx, eventID)
	chapters := make([]*masterdata.WorldBloom, 0, len(items))
	for _, item := range items {
		if item != nil {
			chapters = append(chapters, item)
		}
	}
	if len(chapters) == 0 {
		return nil, usererror.New(usererror.CodeNotFound, i18n.M("sk.wl.no_chapters", i18n.Data{"Event": renderevent.Label(s.Region.String(), eventID)}))
	}
	return chapters, nil
}

// WorldBloomEvents lists the region's World Link events in start order.
func (s EventSelector) WorldBloomEvents(ctx context.Context) ([]*masterdata.Event, error) {
	events, err := s.Events(ctx)
	if err != nil {
		return nil, fmt.Errorf("query deck world bloom events failed: %w", err)
	}
	worldBloomEvents := make([]*masterdata.Event, 0, len(events))
	for _, eventInfo := range events {
		if renderevent.IsWorldBloom(eventInfo) {
			worldBloomEvents = append(worldBloomEvents, eventInfo)
		}
	}
	if len(worldBloomEvents) == 0 {
		return nil, usererror.New(usererror.CodeNotFound, i18n.M("deck.wl.none_available"))
	}
	return worldBloomEvents, nil
}

// publishedEventIDs is nil when every listed event counts as published.
func (s EventSelector) publishedEventIDs(ctx context.Context) (map[int]struct{}, error) {
	if s.Source == nil {
		return nil, nil
	}
	ids, err := s.Source.GetPublishedEventIDs(ctx)
	if err != nil {
		return nil, fmt.Errorf("query deck db events failed: %w", err)
	}
	return ids, nil
}

// PickAutoEvent picks the event an event deck query without an event ID
// means: the event whose ranking is open, else the next released event.
// A JP "event" recommendation returns nil, nil when neither exists, so the
// caller can fall back to a no-event deck.
func (s EventSelector) PickAutoEvent(ctx context.Context, recommendType string) (*masterdata.Event, error) {
	if s.Source == nil {
		return nil, errNoEventMasterData
	}
	events, err := s.Events(ctx)
	if err != nil {
		return nil, fmt.Errorf("query deck events failed: %w", err)
	}
	if len(events) == 0 {
		return nil, usererror.New(usererror.CodeNotFound, i18n.M("deck.event.none_available"))
	}
	published, err := s.publishedEventIDs(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	isJPEventFallback := s.Region == renderregion.JP && strings.EqualFold(strings.TrimSpace(recommendType), "event")
	candidates := autoEventCandidates{ctx: ctx, selector: s, published: published, now: now}
	for _, eventInfo := range events {
		candidates.observe(eventInfo)
	}
	return candidates.selectEvent(isJPEventFallback)
}

type autoEventCandidates struct {
	ctx         context.Context
	selector    EventSelector
	published   map[int]struct{}
	now         int64
	active      *masterdata.Event
	current     *masterdata.Event
	next        *masterdata.Event
	blockedNext *masterdata.Event
}

func (c *autoEventCandidates) observe(eventInfo *masterdata.Event) {
	if eventInfo == nil {
		return
	}
	if eventutil.IsCurrent(eventInfo.StartAt, eventInfo.AggregateAt, eventInfo.ClosedAt, c.now) {
		c.active = laterEvent(c.active, eventInfo)
	}
	if eventutil.IsRankingOpen(eventInfo.StartAt, eventInfo.AggregateAt, c.now) {
		c.current = laterEvent(c.current, eventInfo)
		return
	}
	if eventInfo.StartAt > c.now {
		c.observeFuture(eventInfo)
	}
}

func (c *autoEventCandidates) observeFuture(eventInfo *masterdata.Event) {
	if c.selector.futureEventAvailable(c.ctx, eventInfo, c.published, c.now) {
		c.next = earlierEvent(c.next, eventInfo)
		return
	}
	c.blockedNext = earlierEvent(c.blockedNext, eventInfo)
}

func laterEvent(current, candidate *masterdata.Event) *masterdata.Event {
	if current == nil || candidate.StartAt > current.StartAt {
		return candidate
	}
	return current
}

func earlierEvent(current, candidate *masterdata.Event) *masterdata.Event {
	if current == nil || candidate.StartAt < current.StartAt {
		return candidate
	}
	return current
}

func (c autoEventCandidates) selectEvent(isJPEventFallback bool) (*masterdata.Event, error) {
	if c.current != nil {
		return c.current, nil
	}
	if c.next != nil {
		return c.next, nil
	}
	if isJPEventFallback {
		return nil, nil
	}
	if c.blockedNext != nil {
		return nil, &EventLockedError{EventID: c.blockedNext.ID}
	}
	if c.active != nil {
		return c.active, nil
	}
	return nil, usererror.New(usererror.CodeNotFound, i18n.M("deck.event.none_available"))
}

// EnsureUnlocked returns an EventLockedError for a future event that is not
// released yet.
func (s EventSelector) EnsureUnlocked(ctx context.Context, eventInfo *masterdata.Event) error {
	now := time.Now().UnixMilli()
	if eventInfo == nil || eventInfo.StartAt <= now {
		return nil
	}
	published, err := s.publishedEventIDs(ctx)
	if err != nil {
		return err
	}
	if s.futureEventAvailable(ctx, eventInfo, published, now) {
		return nil
	}
	return &EventLockedError{EventID: eventInfo.ID}
}

// futureEventAvailable reports whether a deck may target the event: started
// events always, future JP events once an event card is released, and
// other future events when the database lists them (or when there is no
// database, published is nil).
func (s EventSelector) futureEventAvailable(ctx context.Context, eventInfo *masterdata.Event, published map[int]struct{}, now int64) bool {
	if eventInfo == nil {
		return false
	}
	if eventInfo.StartAt <= now {
		return true
	}
	if s.Region == renderregion.JP {
		return s.leakReleased(ctx, eventInfo.ID, now)
	}
	if published == nil {
		return true
	}
	_, ok := published[eventInfo.ID]
	return ok
}

// leakReleased reports whether the earliest event card is released by now.
func (s EventSelector) leakReleased(ctx context.Context, eventID int, now int64) bool {
	if s.Source == nil {
		return false
	}
	cards, err := s.Source.GetCards(ctx, eventID)
	if err != nil || len(cards) == 0 {
		return false
	}
	earliest := int64(0)
	for _, cardInfo := range cards {
		if cardInfo == nil || cardInfo.ReleaseAt <= 0 {
			continue
		}
		if earliest == 0 || cardInfo.ReleaseAt < earliest {
			earliest = cardInfo.ReleaseAt
		}
	}
	return earliest > 0 && earliest <= now
}

// EventTurn is the World Link turn of the event for the query's character,
// else for its unit (the event's own unit when the query names none), or 0
// when neither resolves.
func (s EventSelector) EventTurn(ctx context.Context, eventInfo *masterdata.Event, chapters []*masterdata.WorldBloom, characterID int, unit string) int {
	if eventInfo == nil {
		return 0
	}
	if characterID <= 0 {
		characterID = renderevent.ChapterCharacterID(renderevent.DefaultChapter(eventInfo, chapters, time.Now().UnixMilli()))
	}
	if characterID > 0 {
		if turn, err := s.CharacterTurnForEvent(ctx, eventInfo.ID, characterID); err == nil && turn > 0 {
			return turn
		}
	}
	unit = strings.TrimSpace(unit)
	if unit == "" {
		unit = NormalizeUnit(eventInfo.Unit)
	}
	if unit != "" {
		if turn, err := s.UnitTurnForEvent(ctx, eventInfo.ID, unit); err == nil && turn > 0 {
			return turn
		}
	}
	return 0
}

// CharacterTurnForEvent is the event's position among the character's World
// Link events, or 0 when the character has no chapter in it.
func (s EventSelector) CharacterTurnForEvent(ctx context.Context, eventID, characterID int) (int, error) {
	if eventID <= 0 || characterID <= 0 {
		return 0, nil
	}
	worldBloomEvents, err := s.WorldBloomEvents(ctx)
	if err != nil {
		return 0, err
	}
	turn := 0
	for _, item := range worldBloomEvents {
		chapters, err := s.WorldBloomChapters(ctx, item.ID)
		if err != nil {
			return 0, err
		}
		if !renderevent.HasChapterCharacter(chapters, characterID) {
			continue
		}
		turn++
		if item.ID == eventID {
			return turn, nil
		}
	}
	return 0, nil
}

// UnitTurnForEvent is the event's position among the unit's World Link
// events, or 0 when the unit is not in it.
func (s EventSelector) UnitTurnForEvent(ctx context.Context, eventID int, unit string) (int, error) {
	if eventID <= 0 {
		return 0, nil
	}
	unit = NormalizeUnit(unit)
	if unit == "" {
		return 0, nil
	}
	worldBloomEvents, err := s.WorldBloomEvents(ctx)
	if err != nil {
		return 0, err
	}
	turn := 0
	for _, item := range worldBloomEvents {
		hasUnit := NormalizeUnit(item.Unit) == unit
		if !hasUnit {
			chapters, err := s.WorldBloomChapters(ctx, item.ID)
			if err != nil {
				return 0, err
			}
			hasUnit = WorldBloomHasUnit(chapters, unit)
		}
		if !hasUnit {
			continue
		}
		turn++
		if item.ID == eventID {
			return turn, nil
		}
	}
	return 0, nil
}

// EventByTurnSelection resolves the query's World Link turn for its
// character, else for its unit.
func (s EventSelector) EventByTurnSelection(ctx context.Context, q *AutoQuery) (*masterdata.Event, error) {
	if q == nil || q.WorldBloomEventTurn == nil || *q.WorldBloomEventTurn <= 0 {
		return nil, usererror.Invalid(i18n.M("deck.wl.turn_invalid"))
	}
	turn := *q.WorldBloomEventTurn
	if q.WorldBloomCharacterID != nil && *q.WorldBloomCharacterID > 0 {
		return s.EventByCharacterTurn(ctx, turn, *q.WorldBloomCharacterID)
	}
	if unit := strings.TrimSpace(q.EventUnit); unit != "" {
		return s.EventByUnitTurn(ctx, turn, unit)
	}
	return nil, usererror.Misuse(i18n.M("deck.wl.turn_needs_character", i18n.Data{"UserTurn": i18n.UserNumber(turn)}))
}

// EventByCharacterTurn returns the character's turn-th World Link event; a
// turn past the listed events is a FutureWorldBloomTurnError.
func (s EventSelector) EventByCharacterTurn(ctx context.Context, turn, characterID int) (*masterdata.Event, error) {
	if characterID <= 0 {
		return nil, usererror.Invalid(i18n.M("deck.wl.character_invalid"))
	}
	worldBloomEvents, err := s.WorldBloomEvents(ctx)
	if err != nil {
		return nil, err
	}
	matched := make([]*masterdata.Event, 0, len(worldBloomEvents))
	for _, eventInfo := range worldBloomEvents {
		chapters, err := s.WorldBloomChapters(ctx, eventInfo.ID)
		if err != nil {
			return nil, err
		}
		if renderevent.HasChapterCharacter(chapters, characterID) {
			matched = append(matched, eventInfo)
		}
	}
	if turn > len(matched) {
		return nil, &FutureWorldBloomTurnError{Turn: turn, Available: len(matched), Character: characterID}
	}
	return matched[turn-1], nil
}

// EventByUnitTurn returns the unit's turn-th World Link event; a turn past
// the listed events is a FutureWorldBloomTurnError.
func (s EventSelector) EventByUnitTurn(ctx context.Context, turn int, unit string) (*masterdata.Event, error) {
	unit = NormalizeUnit(unit)
	if unit == "" {
		return nil, usererror.Misuse(i18n.M("deck.wl.turn_needs_character_or_unit", i18n.Data{"UserTurn": i18n.UserNumber(turn)}))
	}
	worldBloomEvents, err := s.WorldBloomEvents(ctx)
	if err != nil {
		return nil, err
	}
	matched := make([]*masterdata.Event, 0, len(worldBloomEvents))
	for _, eventInfo := range worldBloomEvents {
		if eventUnit := NormalizeUnit(eventInfo.Unit); eventUnit != "" {
			if eventUnit == unit {
				matched = append(matched, eventInfo)
			}
			continue
		}
		chapters, err := s.WorldBloomChapters(ctx, eventInfo.ID)
		if err != nil {
			return nil, err
		}
		if WorldBloomHasUnit(chapters, unit) {
			matched = append(matched, eventInfo)
		}
	}
	if turn > len(matched) {
		return nil, &FutureWorldBloomTurnError{Turn: turn, Available: len(matched), Unit: unit}
	}
	return matched[turn-1], nil
}

// FinaleEventByTurn returns the turn-th World Link finale event; turn 2 is
// event 180, and later turns count the World Link events with a finale
// chapter. A turn past the listed finales is a
// FutureWorldBloomFinaleTurnError.
func (s EventSelector) FinaleEventByTurn(ctx context.Context, turn int) (*masterdata.Event, error) {
	if turn < 2 {
		return nil, usererror.Invalid(i18n.M("deck.wl.finale_turn_invalid", i18n.Data{"UserTurn": i18n.UserNumber(turn)}))
	}
	if turn == 2 {
		return &masterdata.Event{ID: WorldBloomFinaleEventID}, nil
	}
	if s.Source == nil {
		return nil, &FutureWorldBloomFinaleTurnError{Turn: turn, Available: 2}
	}
	worldBloomEvents, err := s.WorldBloomEvents(ctx)
	if err != nil {
		return nil, err
	}
	finaleEvents := []*masterdata.Event{{ID: WorldBloomFinaleEventID}}
	for _, eventInfo := range worldBloomEvents {
		if eventInfo.ID == WorldBloomFinaleEventID {
			continue
		}
		chapters, err := s.WorldBloomChapters(ctx, eventInfo.ID)
		if err != nil {
			return nil, err
		}
		if renderevent.HasFinaleChapter(chapters) {
			finaleEvents = append(finaleEvents, eventInfo)
		}
	}
	index := turn - 2
	if index >= len(finaleEvents) {
		return nil, &FutureWorldBloomFinaleTurnError{Turn: turn, Available: len(finaleEvents) + 1}
	}
	return finaleEvents[index], nil
}

// WorldBloomHasUnit reports whether a chapter character belongs to unit.
func WorldBloomHasUnit(chapters []*masterdata.WorldBloom, unit string) bool {
	unit = strings.TrimSpace(unit)
	if unit == "" {
		return false
	}
	for _, chapter := range chapters {
		if id := renderevent.ChapterCharacterID(chapter); id > 0 && CharacterUnit(id) == unit {
			return true
		}
	}
	return false
}

// CharacterUnit is the unit of a game character ID, or "" for an unknown
// character.
func CharacterUnit(characterID int) string {
	switch {
	case characterID >= 1 && characterID <= 4:
		return "light_sound"
	case characterID >= 5 && characterID <= 8:
		return "idol"
	case characterID >= 9 && characterID <= 12:
		return "street"
	case characterID >= 13 && characterID <= 16:
		return "theme_park"
	case characterID >= 17 && characterID <= 20:
		return "school_refusal"
	case characterID >= 21 && characterID <= 26:
		return "piapro"
	default:
		return ""
	}
}

// NormalizeUnit lower-cases a known unit name and returns "" otherwise.
func NormalizeUnit(raw string) string {
	return normalizeRecommendUnit(raw)
}

// EventLockedError reports a future event whose cards are not released yet.
type EventLockedError struct {
	EventID int
}

func (e *EventLockedError) Error() string {
	return "deck event is locked until gacha release"
}

// Unwrap exposes the typed user reply.
func (e *EventLockedError) Unwrap() error {
	return usererror.Forbidden(i18n.M("deck.event.locked"))
}

// FutureWorldBloomTurnError reports a World Link turn past the listed events
// of a character or unit.
type FutureWorldBloomTurnError struct {
	Turn      int
	Available int
	Character int
	Unit      string
}

func (e *FutureWorldBloomTurnError) Error() string { return e.userError().Error() }

// Unwrap exposes the typed user reply.
func (e *FutureWorldBloomTurnError) Unwrap() error { return e.userError() }

func (e *FutureWorldBloomTurnError) userError() *usererror.Error {
	switch {
	case e == nil:
		return usererror.Invalid(i18n.M("deck.wl.turn_invalid"))
	case e.Character > 0:
		return usererror.Invalid(i18n.M("deck.wl.future_turn_character", i18n.Data{"Available": e.Available, "UserTurn": i18n.UserNumber(e.Turn)}))
	default:
		return usererror.Invalid(i18n.M("deck.wl.future_turn_unit", i18n.Data{"Available": e.Available, "UserTurn": i18n.UserNumber(e.Turn)}))
	}
}

// FutureWorldBloomFinaleTurnError reports a World Link finale turn past the
// listed finales.
type FutureWorldBloomFinaleTurnError struct {
	Turn      int
	Available int
}

func (e *FutureWorldBloomFinaleTurnError) Error() string { return e.userError().Error() }

// Unwrap exposes the typed user reply.
func (e *FutureWorldBloomFinaleTurnError) Unwrap() error { return e.userError() }

func (e *FutureWorldBloomFinaleTurnError) userError() *usererror.Error {
	if e == nil {
		return usererror.Invalid(i18n.M("deck.wl.turn_invalid"))
	}
	return usererror.Invalid(i18n.M("deck.wl.future_finale", i18n.Data{"Available": e.Available, "UserTurn": i18n.UserNumber(e.Turn)}))
}
