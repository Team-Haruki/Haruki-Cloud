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
	"haruki-cloud/internal/pjsk/accountdata"
	"haruki-cloud/internal/pjsk/drawing"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	rendercostume "haruki-cloud/internal/pjsk/render/costume"
	"haruki-cloud/utils/imagecache"
)

// NewRuntime builds the command runtime from app. A nil app yields a usable,
// unconfigured Runtime that reproduces every nil-App behaviour.
func NewRuntime(app *renderapp.App) *Runtime {
	rt := &Runtime{
		configured:   app != nil,
		app:          app,
		forceLimiter: newForceRenderLimiter(),
	}
	if app != nil {
		rt.assets = app.Assets
		rt.music = app.Music
		rt.forceCooldown = app.Config.DrawingForceCooldown
		rt.tempNotice = app.Config.TempProfile
	}
	rt.services = newRequestServices(app)
	rt.families = newCommandFamilies(app)
	return rt
}

// newRequestServices wires the shared request services.
func newRequestServices(app *renderapp.App) *requestServices {
	var (
		imageCache  *imagecache.Client
		banService  *accountdata.BanService
		drawingAPI  *drawing.HarukiDrawingClient
		images      = &imageOutput{configured: app != nil}
		mysekaiGate = &mysekaiGate{}
		bindings    *accountdata.BindingService
		settings    = accountdata.NewUserSettingsStore(nil)
		prefs       = &userPreferences{}
		targets     = &targetResolver{}
		profiles    = &sekaiProfileFetcher{}
	)
	if app != nil {
		imageCache = app.ImageCache
		banService = app.BanChecker
		drawingAPI = app.Drawing
		images.hasStore = app.ImageCache != nil
		images.imageHosts = app.ImageHosts
		images.assetHosts = app.AssetHosts
		images.assetReader = app.AssetReader
		mysekaiGate.allowCN = app.Config.AllowCNMySekai
		bindings = app.Bindings
		settings = accountdata.NewUserSettingsStore(app.PJSK)
		prefs.hasBindings = app.Bindings != nil
		prefs.hasSettings = app.PJSK != nil
		targets.hasBindings = app.Bindings != nil
		targets.tempNotice = app.Config.TempProfile
		profiles.client = app.SekaiAPI
		profiles.cache = app.SekaiProfiles
	}
	images.store = imageCache
	mysekaiGate.attempts = banService
	prefs.bindings = bindings
	prefs.settings = settings
	targets.bindings = bindings
	return &requestServices{
		images:        images,
		help:          &helpRenderer{drawing: drawingAPI, images: images},
		mysekaiGate:   mysekaiGate,
		bans:          banService,
		prefs:         prefs,
		targets:       targets,
		sekaiProfiles: profiles,
	}
}

// newCommandFamilies wires the command families in dependency order.
func newCommandFamilies(app *renderapp.App) *commandFamilies {
	var costumes *rendercostume.Controller
	if app != nil {
		costumes = app.Costumes
	}
	return &commandFamilies{
		costume: newCostumeFamily(costumeDeps{costumes: costumes}),
	}
}
