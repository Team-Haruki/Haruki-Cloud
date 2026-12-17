package commandlogs

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	botDB "haruki-cloud/database/bot"
	"haruki-cloud/database/bot/commandlog"
	botenttest "haruki-cloud/database/bot/enttest"

	_ "github.com/mattn/go-sqlite3"
)

func openTestClient(t *testing.T) *botDB.Client {
	t.Helper()
	client := botenttest.Open(t, "sqlite3", fmt.Sprintf("file:cmdlog_retention_%d?mode=memory&cache=shared&_fk=1", time.Now().UnixNano()))
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func seed(t *testing.T, client *botDB.Client, created time.Time, n int) {
	t.Helper()
	builders := make([]*botDB.CommandLogCreate, 0, n)
	for i := range n {
		builders = append(builders, client.CommandLog.Create().
			SetPlatform("qq").SetPid("1").SetGid("2").SetUID(fmt.Sprint(i)).
			SetCommand("/card").SetCreatedAt(created))
	}
	if _, err := client.CommandLog.CreateBulk(builders...).Save(t.Context()); err != nil {
		t.Fatalf("seed: %v", err)
	}
}

func newTestRetention(t *testing.T, client *botDB.Client, cfg Config, now time.Time) (*Retention, *int) {
	t.Helper()
	r := NewRetention(client, cfg, nil)
	if r == nil {
		t.Fatal("NewRetention returned nil")
	}
	r.now = func() time.Time { return now }
	sleeps := 0
	r.sleep = func(ctx context.Context, _ time.Duration) error {
		sleeps++
		return ctx.Err()
	}
	return r, &sleeps
}

func TestRunOnceDeletesOnlyRowsPastCutoffInBatches(t *testing.T) {
	client := openTestClient(t)
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	seed(t, client, now.AddDate(0, 0, -200), 7)
	seed(t, client, now.AddDate(0, 0, -181), 3)
	seed(t, client, now.AddDate(0, 0, -179), 4)
	seed(t, client, now, 2)

	r, sleeps := newTestRetention(t, client, Config{Batch: 4}, now)
	report, err := r.RunOnce(t.Context())
	if err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if report.Deleted != 10 || report.Batches != 3 || *sleeps != 2 {
		t.Fatalf("report = %+v, sleeps = %d; want 10 deleted in 3 batches with 2 pauses", report, *sleeps)
	}
	if want := now.AddDate(0, 0, -DefaultRetentionDays); !report.Cutoff.Equal(want) {
		t.Fatalf("cutoff = %v, want %v", report.Cutoff, want)
	}
	left, err := client.CommandLog.Query().Count(t.Context())
	if err != nil || left != 6 {
		t.Fatalf("remaining rows = %d, err = %v; want 6", left, err)
	}
	if old, _ := client.CommandLog.Query().Where(commandlog.CreatedAtLT(report.Cutoff)).Count(t.Context()); old != 0 {
		t.Fatalf("%d rows older than the cutoff survived", old)
	}

	again, err := r.RunOnce(t.Context())
	if err != nil || again.Deleted != 0 || again.Batches != 1 {
		t.Fatalf("second run = %+v, err = %v; want a single empty batch", again, err)
	}
}

func TestRunOnceStopsWhenCancelled(t *testing.T) {
	client := openTestClient(t)
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	seed(t, client, now.AddDate(0, 0, -365), 10)

	r, _ := newTestRetention(t, client, Config{Days: 30, Batch: 3}, now)
	ctx, cancel := context.WithCancel(t.Context())
	r.sleep = func(context.Context, time.Duration) error {
		cancel()
		return context.Canceled
	}
	report, err := r.RunOnce(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if report.Deleted != 3 || report.Batches != 1 {
		t.Fatalf("report = %+v, want one batch of 3 before the cancel", report)
	}
}

func TestNewRetentionSkipsDisabledAndReadOnly(t *testing.T) {
	client := openTestClient(t)
	cases := map[string]struct {
		client *botDB.Client
		cfg    Config
	}{
		"negative days": {client, Config{Days: -1}},
		"read-only":     {client, Config{ReadOnly: true}},
		"no client":     {nil, Config{}},
	}
	for name, tc := range cases {
		if r := NewRetention(tc.client, tc.cfg, nil); r != nil {
			t.Errorf("%s: NewRetention = %v, want nil", name, r)
		}
	}
	var nilRetention *Retention
	nilRetention.Start(t.Context())
	if report, err := nilRetention.RunOnce(t.Context()); err != nil || report.Deleted != 0 {
		t.Fatalf("nil RunOnce = %+v, %v", report, err)
	}
}

func TestConfigNormalized(t *testing.T) {
	got := Config{Batch: 50000}.normalized()
	want := Config{Days: DefaultRetentionDays, Batch: MaxBatch, BatchPause: DefaultBatchPause,
		Interval: DefaultInterval, InitialDelay: DefaultInitialDelay}
	if got != want {
		t.Fatalf("normalized = %+v, want %+v", got, want)
	}
}

func TestConfigNormalizedCapsDays(t *testing.T) {
	if got := (Config{Days: 106752}).normalized().Days; got != MaxRetentionDays {
		t.Fatalf("days = %d, want %d", got, MaxRetentionDays)
	}
}
