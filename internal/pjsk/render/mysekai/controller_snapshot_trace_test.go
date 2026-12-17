package mysekai

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	json "haruki-cloud/internal/jsonutil"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/pjsk/render/snapshot"
)

type snapshotTimerBytes struct {
	snapshot.Snapshot
	data []byte
	err  error
}

func (s snapshotTimerBytes) RawBytes() ([]byte, error) { return append([]byte(nil), s.data...), s.err }

func TestMysekaiSnapshotTimers(t *testing.T) {
	for _, tc := range []struct {
		name      string
		raw       []byte
		snap      snapshot.Snapshot
		wantError bool
		want      map[string]int
	}{
		{"direct", []byte(`{"updatedResources":{"private_field":"private_value"}}`), nil, false, map[string]int{"mysekai.snapshot_decode": 1, "mysekai.snapshot_flatten": 1}},
		{"suite", nil, snapshotTimerBytes{data: []byte(`{"private_field":"private_value"}`)}, false, map[string]int{"mysekai.snapshot_copy": 1, "mysekai.snapshot_decode": 1}},
		{"copy_failure", nil, snapshotTimerBytes{err: context.Canceled}, true, map[string]int{"mysekai.snapshot_copy": 1}},
		{"decode_failure", []byte(`{"private_field":`), nil, true, map[string]int{"mysekai.snapshot_decode": 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, trace := commandtrace.WithTrace(t.Context())
			controller := &Controller{requestCtx: ctx, rawMySekaiJSON: tc.raw, snapshot: tc.snap}
			data, _, err := controller.decodeSnapshot("jp")
			if (err != nil) != tc.wantError {
				t.Fatalf("decode error=%v", err)
			}
			if tc.name == "copy_failure" && !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if !tc.wantError && data["private_field"] != "private_value" {
				t.Fatal("decoded payload changed")
			}
			counts := map[string]int{}
			for _, operation := range trace.Snapshot().Operations {
				counts[operation.Name] = operation.Count
			}
			if !reflect.DeepEqual(counts, tc.want) {
				t.Fatalf("operations=%v want=%v", counts, tc.want)
			}
			raw, err := json.Marshal(trace.Snapshot())
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(raw), "private_field") || strings.Contains(string(raw), "private_value") {
				t.Fatalf("trace leaked data: %s", raw)
			}
		})
	}
}

// viewSnapshot lends its buffer through RawBytesView and refuses to copy.
type viewSnapshot struct {
	snapshot.Snapshot
	data  []byte
	views *int
}

func (s viewSnapshot) Require() error { return nil }

func (s viewSnapshot) RawBytes() ([]byte, error) {
	return nil, errors.New("RawBytes must not be used when a view is available")
}

func (s viewSnapshot) RawBytesView() ([]byte, error) {
	*s.views++
	return s.data, nil
}

func TestMysekaiSnapshotReadsBorrowSharedBuffer(t *testing.T) {
	shared := []byte(`{"upload_time":1700000000,"now":1700000000000,"userMysekaiHarvestMaps":[{"siteId":5}]}`)
	before := string(shared)
	views := 0
	controller := &Controller{requestCtx: t.Context(), snapshot: viewSnapshot{data: shared, views: &views}}

	status, err := controller.SnapshotStatus("jp", time.UnixMilli(1700000000000))
	if err != nil || status.LastUpdatedAt.UnixMilli() != 1700000000000 {
		t.Fatalf("SnapshotStatus() = %+v, %v", status, err)
	}
	merged, _, err := controller.decodeSnapshot("jp")
	if err != nil {
		t.Fatalf("decodeSnapshot() error = %v", err)
	}
	if views != 2 {
		t.Fatalf("RawBytesView calls = %d, want 2", views)
	}
	// Mutating the decoded document must not reach the shared buffer.
	merged["upload_time"] = "mutated"
	merged["userMysekaiHarvestMaps"].([]any)[0].(map[string]any)["siteId"] = "mutated"
	if string(shared) != before {
		t.Fatalf("decoding changed the shared snapshot buffer: %s", shared)
	}
}
