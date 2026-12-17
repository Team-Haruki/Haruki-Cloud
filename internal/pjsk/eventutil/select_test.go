package eventutil

import "testing"

type testEvent struct {
	id                          int
	startAt, aggregateAt, close int64
}

func testTiming(e *testEvent) (Timing, bool) {
	if e == nil {
		return Timing{}, false
	}
	return Timing{StartAt: e.startAt, AggregateAt: e.aggregateAt, ClosedAt: e.close}, true
}

func selectID(t *testing.T, events []*testEvent, now int64, window Window) int {
	t.Helper()
	got, ok := SelectCurrentOrNext(events, now, window, testTiming)
	if !ok {
		return 0
	}
	return got.id
}

func TestSelectCurrentOrNextPrefersLatestCurrent(t *testing.T) {
	events := []*testEvent{
		nil,
		{id: 1, startAt: 100, aggregateAt: 2_000, close: 3_000},
		{id: 2, startAt: 500, aggregateAt: 2_000, close: 3_000},
		{id: 3, startAt: 5_000, aggregateAt: 6_000},
		{id: 4, startAt: 4_000, aggregateAt: 6_000},
	}
	for _, window := range []Window{WindowCurrent, WindowRankingOpen} {
		if got := selectID(t, events, 1_000, window); got != 2 {
			t.Fatalf("window %d: current = %d, want 2", window, got)
		}
	}
}

func TestSelectCurrentOrNextWindowsDifferAfterAggregation(t *testing.T) {
	events := []*testEvent{
		{id: 1, startAt: 100, aggregateAt: 1_000, close: 3_000},
		{id: 2, startAt: 5_000, aggregateAt: 6_000},
	}
	if got := selectID(t, events, 2_000, WindowCurrent); got != 1 {
		t.Fatalf("WindowCurrent between aggregate and close = %d, want 1", got)
	}
	if got := selectID(t, events, 2_000, WindowRankingOpen); got != 2 {
		t.Fatalf("WindowRankingOpen between aggregate and close = %d, want 2", got)
	}
	// Without closedAt the current window ends at aggregateAt+1000.
	events[0].close = 0
	if got := selectID(t, events, 1_500, WindowCurrent); got != 1 {
		t.Fatalf("WindowCurrent with closedAt fallback = %d, want 1", got)
	}
	if got := selectID(t, events, 2_001, WindowCurrent); got != 2 {
		t.Fatalf("WindowCurrent after closedAt fallback = %d, want 2", got)
	}
}

func TestSelectCurrentOrNextFallsBackToEarliestNextThenLatest(t *testing.T) {
	events := []*testEvent{
		{id: 1, startAt: 100, aggregateAt: 200, close: 300},
		{id: 3, startAt: 5_000, aggregateAt: 6_000},
		{id: 2, startAt: 4_000, aggregateAt: 6_000},
	}
	if got := selectID(t, events, 1_000, WindowCurrent); got != 2 {
		t.Fatalf("next = %d, want 2", got)
	}
	if got := selectID(t, events, 10_000, WindowCurrent); got != 3 {
		t.Fatalf("latest = %d, want 3", got)
	}
	if got := selectID(t, nil, 10_000, WindowCurrent); got != 0 {
		t.Fatalf("empty = %d, want 0", got)
	}
	if _, ok := SelectCurrentOrNext([]*testEvent{nil}, 0, WindowCurrent, testTiming); ok {
		t.Fatal("only skipped items should report false")
	}
}
