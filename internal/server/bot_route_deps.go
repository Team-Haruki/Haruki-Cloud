package server

import (
	botPJSK "haruki-cloud/api/bot/pjsk"
	pjskhandler "haruki-cloud/internal/pjsk/handler"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	"haruki-cloud/internal/pjsk/subscription"
)

// newBotRouteDeps builds the PJSK bot route dependencies from the render
// runtime: one command Runtime and one pair of birthday monitor services for
// the whole process. A nil runtime (PJSK render disabled) yields zero deps,
// so no bot routes are registered.
func newBotRouteDeps(renderRuntime *renderapp.App) botPJSK.BotRouteDeps {
	if renderRuntime == nil {
		return botPJSK.BotRouteDeps{}
	}
	handlerRuntime := pjskhandler.NewRuntime(renderRuntime)
	deps := botPJSK.BotRouteDeps{
		Commands:           handlerRuntime,
		ReadOnly:           renderRuntime.Config.ReadOnly,
		Preview3DEnabled:   renderRuntime.Config.Preview3D.Enabled,
		ConnectionsEnabled: renderRuntime.Toolbox.ConnectionsEnabled(),
		Birthday: botPJSK.BirthdayDeps{
			Subscriptions: newBirthdayToolboxService(renderRuntime, handlerRuntime),
			Events:        newBirthdayDBService(renderRuntime),
			PublicBaseURL: renderRuntime.Config.HMES.PublicBaseURL,
		},
	}
	// Only a configured ban checker installs the owner guard: a nil
	// *BanService would become a typed-nil, non-nil interface.
	if renderRuntime.BanChecker != nil {
		deps.OwnerBans = renderRuntime.BanChecker
	}
	return deps
}

// newBirthdayToolboxService is the Toolbox-backed birthday monitor service
// the bot routes and the internal subscription routes share.
func newBirthdayToolboxService(renderApp *renderapp.App, rt *pjskhandler.Runtime) *subscription.Service {
	service := subscription.NewServiceWithToolbox(renderApp.PJSK, renderApp.Bindings, renderApp.Toolbox)
	service.SetReadOnly(renderApp.Config.ReadOnly)
	service.SetEventStreams(renderApp.EventStreams)
	service.SetHMESClient(renderApp.HMES)
	service.SetRegionPolicy(rt.MySekaiRegionPolicy())
	return service
}

// newBirthdayDBService is the DB-only birthday monitor service the
// internal event write route stores with.
func newBirthdayDBService(renderApp *renderapp.App) *subscription.Service {
	service := subscription.NewService(renderApp.PJSK, renderApp.Bindings)
	service.SetReadOnly(renderApp.Config.ReadOnly)
	return service
}
