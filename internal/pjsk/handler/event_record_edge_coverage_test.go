package handler

import (
	"testing"

	renderregion "haruki-cloud/internal/pjsk/region"
)

func TestEventRecordWithoutRuntime(t *testing.T) {
	if _, err := buildEventRecordFromSnapshot(nil, renderregion.JP); err == nil {
		t.Fatal("nil event-record runtime unexpectedly succeeded")
	}
}
