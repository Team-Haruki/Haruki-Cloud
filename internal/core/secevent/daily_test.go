package secevent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func newDailyTestMonitor() (m *Monitor, now *time.Time, alerts *[]alertPayload) {
	clock := time.Date(2026, 12, 28, 23, 0, 0, 0, time.UTC)
	alerts = &[]alertPayload{}
	m = New(Config{Threshold: 3, Window: time.Minute}, &memCounter{})
	m.now = func() time.Time { return clock }
	m.spawn = func(f func()) { f() }
	m.post = func(_ context.Context, payload []byte) error {
		var alert alertPayload
		if err := json.Unmarshal(payload, &alert); err != nil {
			return err
		}
		*alerts = append(*alerts, alert)
		return nil
	}
	return m, &clock, alerts
}

func TestDailyAlertsOncePerSubjectAndDay(t *testing.T) {
	m, now, alerts := newDailyTestMonitor()
	report := func(kind Kind, bot string) int {
		before := len(*alerts)
		m.Report(t.Context(), Event{Kind: kind, BotID: bot, Reason: "why", Daily: &DailyAlert{Subject: bot}})
		return len(*alerts) - before
	}
	for i, want := range []int{1, 0, 0, 0} {
		if got := report(KindProofInvalid, "1"); got != want {
			t.Fatalf("report %d raised %d alerts, want %d", i+1, got, want)
		}
	}
	if report(KindProofInvalid, "2") != 1 || report(KindProofMissing, "1") != 1 {
		t.Fatal("another bot or kind did not alert")
	}
	if alert := (*alerts)[0]; alert.Kind != "proof_invalid" || alert.BotID != "1" || alert.Reason != "why" || alert.Count != 1 || alert.WindowSeconds != 86400 {
		t.Fatalf("alert = %+v", alert)
	}
	*now = now.Add(time.Hour) // the next day in UTC
	if report(KindProofInvalid, "1") != 1 {
		t.Fatal("no alert on the next day")
	}
}

func TestDailyAlertsOfAGroupEndWithASummary(t *testing.T) {
	m, now, alerts := newDailyTestMonitor()
	var logs bytes.Buffer
	m.logger = slog.New(slog.NewTextHandler(&logs, nil))
	report := func(build string, bot int) {
		m.Report(t.Context(), Event{Kind: KindProofTampered, BotID: fmt.Sprint(bot), BuildID: build, Reason: "why",
			Daily: &DailyAlert{Subject: fmt.Sprint(bot), Group: build, GroupLimit: 2}})
	}
	for bot := range 10 {
		report("a", bot)
		report("a", bot)
	}
	if len(*alerts) != 3 {
		t.Fatalf("%d alerts, want 2 and a summary", len(*alerts))
	}
	if (*alerts)[1].Reason != "why" {
		t.Fatalf("second alert = %+v", (*alerts)[1])
	}
	if last := (*alerts)[2]; last.Count != 3 || !strings.Contains(last.Reason, "more than 2 alerts") || !strings.Contains(last.Reason, "why") {
		t.Fatalf("summary = %+v", last)
	}
	// Without a webhook the log is all there is.
	if got := strings.Count(logs.String(), "more than 2 alerts"); got != 1 {
		t.Fatalf("the summary is %d times in the log: %s", got, logs.String())
	}
	report("b", 100)
	if len(*alerts) != 4 {
		t.Fatal("another build is silent too")
	}
	*now = now.Add(time.Hour)
	report("a", 0)
	if len(*alerts) != 5 {
		t.Fatal("no alert on the next day")
	}
}
