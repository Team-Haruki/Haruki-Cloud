package handler

// wire.go is the single place that turns the render composition root
// (*renderapp.App) into the PJSK command Runtime.
//
// Nil convention:
//   - App pointers are assigned to interface fields as they are. A typed-nil
//     interface is intentional: it inherits the concrete type's nil-receiver
//     behaviour unchanged.
//   - wire.go never collapses such a pointer to a nil interface.
//   - An explicit `app.X == nil` branch of request code becomes a hasX bool
//     dependency field, set here as `app != nil && app.X != nil`.

import (
	renderapp "haruki-cloud/internal/pjsk/render/app"
)

// NewRuntime builds the command runtime from app. A nil app yields a usable,
// unconfigured Runtime that reproduces every nil-App behaviour.
func NewRuntime(app *renderapp.App) *Runtime {
	rt := &Runtime{
		configured:   app != nil,
		app:          app,
		forceLimiter: newForceRenderLimiter(),
		services:     &requestServices{},
		families:     &commandFamilies{},
	}
	if app != nil {
		rt.assets = app.Assets
		rt.music = app.Music
		rt.forceCooldown = app.Config.DrawingForceCooldown
		rt.tempNotice = app.Config.TempProfile
	}
	return rt
}
