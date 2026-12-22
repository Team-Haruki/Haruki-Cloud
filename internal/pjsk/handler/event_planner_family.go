package handler

import (
	"haruki-cloud/internal/pjsk/drawing"
	renderdeck "haruki-cloud/internal/pjsk/render/deck"
	"haruki-cloud/internal/pjsk/render/provider"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
)

// eventPlannerDeps are the dependencies of the event planner family.
type eventPlannerDeps struct {
	// configured reports whether the runtime was built from an App.
	configured bool
	// decks builds and renders the plan; nil replies that the deck service
	// is unavailable.
	decks *renderdeck.Controller
	// drawing is only checked: the planner requires a Drawing client.
	drawing *drawing.HarukiDrawingClient
	// masterdata serves the event provider of the planned region.
	masterdata provider.RegionSet
	// tracker reads the ranking lines of a rank target; nil plans without
	// them.
	tracker *sekaiapi.TrackerClient
}

// eventPlannerFamily executes the event planner ("/活动规划"). Its registry
// entry is an event command, so it runs through the event family.
type eventPlannerFamily struct {
	configured bool
	decks      *renderdeck.Controller
	drawing    *drawing.HarukiDrawingClient
	masterdata provider.RegionSet
	tracker    *sekaiapi.TrackerClient
}

func newEventPlannerFamily(deps eventPlannerDeps) *eventPlannerFamily {
	return &eventPlannerFamily{
		configured: deps.configured,
		decks:      deps.decks,
		drawing:    deps.drawing,
		masterdata: deps.masterdata,
		tracker:    deps.tracker,
	}
}
