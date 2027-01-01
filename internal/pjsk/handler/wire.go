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
	"haruki-cloud/internal/pjsk/connection"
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
//
// NewRuntime is the only function that sees the App: it copies the App's
// dependencies into the request services first, then into the command
// families in dependency order. The App itself is not kept.
func NewRuntime(app *renderapp.App) *Runtime {
	rt := &Runtime{
		configured:   app != nil,
		forceLimiter: newForceRenderLimiter(),
	}
	if app != nil {
		rt.assets = app.Assets
		rt.music = app.Music
		rt.forceCooldown = app.Config.DrawingForceCooldown
		rt.tempNotice = app.Config.TempProfile
		if app.Toolbox.ConnectionsEnabled() && app.Bindings != nil {
			rt.connections = connection.New(app.Toolbox, app.Bindings, app.Config.LegacyGrantReminders)
		}
	}

	// Request services.
	var (
		imageCache   *imagecache.Client
		closedImages *imagecache.Client
		banService   *accountdata.BanService
		drawingAPI   *drawing.HarukiDrawingClient
		images       = &imageOutput{configured: app != nil}
		mysekaiGate  = &mysekaiGate{}
		bindings     *accountdata.BindingService
		settings     = accountdata.NewUserSettingsStore(nil)
		prefs        = &userPreferences{}
		targets      = &targetResolver{}
		profiles     = &sekaiProfileFetcher{}
		snapshots    = &snapshotService{}
		providers    *snapshot.RequestProviderFactory
		profileCtrl  *profile.Controller
		characters   = &characterResolver{}
		aliases      *pjskalias.Service
	)
	if app != nil {
		imageCache = app.ImageCache
		banService = app.BanChecker
		drawingAPI = app.Drawing
		images.hasStore = app.ImageCache != nil
		images.imageHosts = app.ImageHosts
		images.assetHosts = app.AssetHosts
		images.overseasAssetHosts = app.OverseasAssetHosts
		closedImages = app.ClosedPlatformImages
		images.storesClosedApart = app.Config.Overseas != nil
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
		// The request snapshot chain: the live Toolbox provider, then the
		// local fallback when allowed. The interface fields stay nil (never
		// a typed-nil pointer) when app has no meta loader or fallback
		// provider, as snapshot.RequestProviderFactory requires.
		providers = &snapshot.RequestProviderFactory{
			Bindings:      app.Bindings,
			Toolbox:       app.Toolbox,
			Sekai:         app.Sekai,
			PrivateData:   app.PrivateDataCache,
			Built:         app.BuiltSnapshotCache,
			Provider:      app.Config.UserSnapshot.Provider,
			AllowFallback: app.Config.UserSnapshot.AllowFallback,
		}
		if app.MetaLoader != nil {
			providers.MusicMeta = app.MetaLoader
		}
		if app.Snapshots != nil {
			providers.Fallback = app.Snapshots
		}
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
	images.closedPlatformStore = closedImages
	mysekaiGate.attempts = banService
	prefs.bindings = bindings
	prefs.settings = settings
	targets.bindings = bindings
	snapshots.providers = providers
	characters.aliases = aliases
	rt.services = &requestServices{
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
		characters:      characters,
		connectionsOpen: app != nil && app.Toolbox.ConnectionsOpenToAll(),
	}

	// Command families, in dependency order.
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
		profileFs = profileDeps{configured: app != nil}
		censorSvc *censor.Service
		toolbox   *sekaiapi.HarukiToolboxClient
		mysekai   mysekaiDeps
		decks     deckDeps
		planner   = eventPlannerDeps{configured: app != nil}
		events    = eventDeps{configured: app != nil}
		sks       skDeps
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
		moderator.hasModerator = app.BanChecker != nil
		profileFs.bindings = app.Bindings
		censorSvc = app.Censor
		profileFs.hasCensor = app.Censor != nil
		toolbox = app.Toolbox
		profileFs.profiles = app.Profiles
		profileFs.drawing = app.Drawing
		profileFs.hasSekaiAPI = app.SekaiAPI != nil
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
		sks.sk = app.SK
	}
	moderator.moderator = banService
	profileFs.censor = censorSvc
	profileFs.toolbox = toolbox
	profileFs.connections = rt.connections
	// The event family dispatches the planner mode into the planner family.
	eventPlanner := newEventPlannerFamily(planner)
	events.planner = eventPlanner
	rt.families = &commandFamilies{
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
		profile:    newProfileFamily(profileFs),
		mysekai:    newMysekaiFamily(mysekai),
		deck:       newDeckFamily(decks),

		eventPlanner: eventPlanner,
		event:        newEventFamily(events),
		sk:           newSKFamily(sks),
	}
	return rt
}
