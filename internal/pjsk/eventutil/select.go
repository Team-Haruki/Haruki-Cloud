package eventutil

// Window names the timestamp that ends an event's "current" phase. Two
// windows are in use and the difference is deliberate:
//
//   - WindowCurrent runs from startAt to the effective closedAt (closedAt, or
//     aggregateAt+1000ms when closedAt is missing). The event is still live in
//     the game between aggregation and closing: rankings are final and are
//     being shown, so the sk/ranking views keep treating it as current.
//   - WindowRankingOpen runs from startAt to aggregateAt, while ranking still
//     accepts points. Deck recommendation uses it: a deck tuned for an event
//     whose ranking has been aggregated is no longer useful, so after
//     aggregateAt deck moves on to the next event.
//
// Between aggregateAt and closedAt the two windows can therefore pick
// different events for the same "current event" request.
type Window int

const (
	// WindowCurrent ends at the effective closedAt. See IsCurrent.
	WindowCurrent Window = iota
	// WindowRankingOpen ends at aggregateAt. See IsRankingOpen.
	WindowRankingOpen
)

// Timing is the subset of an event's timestamps (Unix milliseconds) the
// selectors need.
type Timing struct {
	StartAt     int64
	AggregateAt int64
	ClosedAt    int64
}

// Contains reports whether now falls inside w for an event with timing t.
func (w Window) Contains(t Timing, now int64) bool {
	if w == WindowRankingOpen {
		return IsRankingOpen(t.StartAt, t.AggregateAt, now)
	}
	return IsCurrent(t.StartAt, t.AggregateAt, t.ClosedAt, now)
}

// SelectCurrentOrNext picks one event out of items for a request that names
// no event: the latest-starting event that is current under window, else the
// earliest event that has not started yet, else the latest-starting event of
// all. timing returns an item's timestamps and false for an item to skip (a
// nil pointer, for example). It reports false when no item was considered.
//
// This is the "default event" choice of the deck and sk commands. The event
// list/detail commands resolve prev/current/next by index over a sorted list
// and deck's automatic recommendation also checks that a future event is
// published; those keep their own selection.
func SelectCurrentOrNext[T any](items []T, now int64, window Window, timing func(T) (Timing, bool)) (T, bool) {
	var (
		current, next, latest             T
		haveCurrent, haveNext, haveLatest bool
		currentStart, nextStart           int64
		latestStart                       int64
	)
	for _, item := range items {
		t, ok := timing(item)
		if !ok {
			continue
		}
		if !haveLatest || t.StartAt > latestStart {
			latest, latestStart, haveLatest = item, t.StartAt, true
		}
		if window.Contains(t, now) {
			if !haveCurrent || t.StartAt > currentStart {
				current, currentStart, haveCurrent = item, t.StartAt, true
			}
			continue
		}
		if t.StartAt > now && (!haveNext || t.StartAt < nextStart) {
			next, nextStart, haveNext = item, t.StartAt, true
		}
	}
	switch {
	case haveCurrent:
		return current, true
	case haveNext:
		return next, true
	default:
		return latest, haveLatest
	}
}
