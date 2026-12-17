package handler

import (
	"testing"

	renderregion "haruki-cloud/internal/pjsk/region"
	renderapp "haruki-cloud/internal/pjsk/render/app"
)

func TestEventRecordWithoutRuntime(t *testing.T) {
	for _, family := range []*eventFamily{appFamilies(&renderapp.App{}).event, appFamilies(nil).event} {
		if _, err := family.buildEventRecordFromSnapshot(nil, renderregion.JP); err == nil {
			t.Fatal("nil event-record request unexpectedly succeeded")
		}
	}
	if _, err := appFamilies(nil).event.buildEventRecordFromSnapshot(newTestRequestContext(t.Context(), nil), renderregion.JP); err == nil {
		t.Fatal("unconfigured event-record runtime unexpectedly succeeded")
	}
}
