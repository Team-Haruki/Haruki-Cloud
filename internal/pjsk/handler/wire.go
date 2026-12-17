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
	pjskalias "haruki-cloud/internal/pjsk/alias"
	"haruki-cloud/internal/pjsk/drawing"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	"haruki-cloud/internal/pjsk/render/profile"
	"haruki-cloud/internal/pjsk/render/snapshot"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/utils/censor"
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
		snapshots   = &snapshotService{}
		providers   *snapshot.RequestProviderFactory
		profileCtrl *profile.Controller
		characters  = &characterResolver{}
		aliases     *pjskalias.Service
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
		regions := app.ProviderSet()
		providers = newSnapshotProviderFactory(app)
		snapshots.configured = true
		snapshots.masterdata = regions
		snapshots.frameOverrides = app.FrameOverrides
		snapshots.framePreferences = app.FramePreferences
		profileCtrl = app.Profiles
		characters.configured = true
		characters.masterdata = regions
		characters.hasAliases = app.Aliases != nil
		aliases = app.Aliases
	}
	images.store = imageCache
	mysekaiGate.attempts = banService
	prefs.bindings = bindings
	prefs.settings = settings
	targets.bindings = bindings
	snapshots.providers = providers
	characters.aliases = aliases
	return &requestServices{
		images:        images,
		help:          &helpRenderer{drawing: drawingAPI, images: images},
		mysekaiGate:   mysekaiGate,
		bans:          banService,
		prefs:         prefs,
		targets:       targets,
		sekaiProfiles: profiles,
		snapshots:     snapshots,
		publicProfiles: &publicProfiles{
			profiles:      profileCtrl,
			targets:       targets,
			sekaiProfiles: profiles,
			snapshots:     snapshots,
		},
		characters: characters,
	}
}

// newSnapshotProviderFactory is the request snapshot chain of app: the live
// Toolbox provider, then the local fallback when allowed. The interface
// fields stay nil (never a typed-nil pointer) when app has no meta loader or
// fallback provider, as snapshot.RequestProviderFactory requires.
func newSnapshotProviderFactory(app *renderapp.App) *snapshot.RequestProviderFactory {
	factory := &snapshot.RequestProviderFactory{
		Bindings:      app.Bindings,
		Toolbox:       app.Toolbox,
		Sekai:         app.Sekai,
		PrivateData:   app.PrivateDataCache,
		Built:         app.BuiltSnapshotCache,
		Provider:      app.Config.UserSnapshot.Provider,
		AllowFallback: app.Config.UserSnapshot.AllowFallback,
	}
	if app.MetaLoader != nil {
		factory.MusicMeta = app.MetaLoader
	}
	if app.Snapshots != nil {
		factory.Fallback = app.Snapshots
	}
	return factory
}

// newCommandFamilies wires the command families in dependency order.
func newCommandFamilies(app *renderapp.App) *commandFamilies {
	var (
		costumes  costumeDeps
		cards     cardDeps
		gachas    gachaDeps
		edu       educationDeps
		stamps    stampDeps
		vlives    vliveDeps
		inventory inventoryDeps
		scores    scoreDeps
		alias     aliasDeps
		misc      miscDeps
		moderator moderationDeps
		bans      *accountdata.BanService
		profiles  = profileDeps{configured: app != nil}
		censorSvc *censor.Service
		toolbox   *sekaiapi.HarukiToolboxClient
		mysekai   mysekaiDeps
		decks     deckDeps
		planner   = eventPlannerDeps{configured: app != nil}
		events    = eventDeps{configured: app != nil}
	)
	if app != nil {
		costumes.costumes = app.Costumes
		cards.cards = app.Cards
		gachas.gachas = app.Gachas
		edu.edu = app.Edu
		stamps.stamps = app.Stamps
		stamps.assetHosts = app.AssetHosts
		vlives.vlive = app.VLive
		inventory.inventory = app.Inventory
		inventory.masterdata = app.ProviderSet()
		scores.score = app.Score
		alias.aliases = app.Aliases
		alias.misc = app.Misc
		misc.misc = app.Misc
		misc.masterdata = app.ProviderSet()
		misc.aliases = app.Aliases
		bans = app.BanChecker
		moderator.hasModerator = app.BanChecker != nil
		profiles.bindings = app.Bindings
		censorSvc = app.Censor
		profiles.hasCensor = app.Censor != nil
		toolbox = app.Toolbox
		profiles.profiles = app.Profiles
		profiles.drawing = app.Drawing
		profiles.hasSekaiAPI = app.SekaiAPI != nil
		mysekai.mysekai = app.MySekai
		mysekai.profiles = app.Profiles
		// MySekaiPayloads is an interface: unset, it stays nil, guarded by
		// hasPayloads.
		mysekai.payloads = app.MySekaiPayloads
		mysekai.hasPayloads = app.MySekaiPayloads != nil
		mysekai.masterdata = app.ProviderSet()
		mysekai.drawing = app.Drawing
		mysekai.sekaiAPI = app.SekaiAPI
		decks.decks = app.Decks
		decks.profiles = app.Profiles
		decks.config = deckConfig{
			recommendDisabled: app.Config.DeckRecommend.Disable,
			disableReason:     app.Config.DeckRecommend.DisableReason,
		}
		planner.decks = app.Decks
		planner.drawing = app.Drawing
		planner.masterdata = app.ProviderSet()
		planner.tracker = app.Tracker
		events.events = app.Events
		events.masterdata = app.ProviderSet()
	}
	moderator.moderator = bans
	profiles.censor = censorSvc
	profiles.toolbox = toolbox
	// The event family dispatches the planner mode into the planner family.
	eventPlanner := newEventPlannerFamily(planner)
	events.planner = eventPlanner
	return &commandFamilies{
		costume:    newCostumeFamily(costumes),
		card:       newCardFamily(cards),
		gacha:      newGachaFamily(gachas),
		education:  newEducationFamily(edu),
		stamp:      newStampFamily(stamps),
		vlive:      newVLiveFamily(vlives),
		inventory:  newInventoryFamily(inventory),
		music:      newMusicFamily(musicDeps{}),
		score:      newScoreFamily(scores),
		alias:      newAliasFamily(alias),
		misc:       newMiscFamily(misc),
		moderation: newModerationFamily(moderator),
		profile:    newProfileFamily(profiles),
		mysekai:    newMysekaiFamily(mysekai),
		deck:       newDeckFamily(decks),

		eventPlanner: eventPlanner,
		event:        newEventFamily(events),
	}
}
