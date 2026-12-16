package masterdata

import "haruki-cloud/internal/pjsk/eventutil"

// EventTiming returns the timestamps eventutil's selectors read from e, and
// false for a nil event. It fits eventutil.SelectCurrentOrNext's timing
// parameter.
func EventTiming(e *Event) (eventutil.Timing, bool) {
	if e == nil {
		return eventutil.Timing{}, false
	}
	return eventutil.Timing{StartAt: e.StartAt, AggregateAt: e.AggregateAt, ClosedAt: e.ClosedAt}, true
}
