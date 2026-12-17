package handler

import (
	renderevent "haruki-cloud/internal/pjsk/render/event"
	"haruki-cloud/internal/pjsk/render/provider"
)

// eventDeps are the dependencies of the event family.
type eventDeps struct {
	// configured reports whether the runtime was built from an App.
	configured bool
	// events renders the event list, detail and record; nil replies that
	// the event service is unavailable.
	events *renderevent.Controller
	// masterdata serves the event and education master data of the event
	// record.
	masterdata provider.RegionSet
	// planner runs the "event-planner" mode.
	planner *eventPlannerFamily
}

// eventFamily executes the event commands: the event list and detail, the
// event record and, through planner, the event planner.
type eventFamily struct {
	configured bool
	events     *renderevent.Controller
	masterdata provider.RegionSet
	planner    *eventPlannerFamily
}

func newEventFamily(deps eventDeps) *eventFamily {
	return &eventFamily{
		configured: deps.configured,
		events:     deps.events,
		masterdata: deps.masterdata,
		planner:    deps.planner,
	}
}
