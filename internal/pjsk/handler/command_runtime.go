package handler

import (
	"fmt"
	"time"

	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/connection"
	renderassets "haruki-cloud/internal/pjsk/render/assets"
	rendermusic "haruki-cloud/internal/pjsk/render/music"
)

// Runtime is the PJSK command runtime. NewRuntime (wire.go) builds it once
// per process; it is immutable afterwards and shared by every request. A
// Runtime built from a nil App is usable and reproduces the unconfigured
// behaviour (help still answers as text, commands fail with
// "bridge: nil render app"). A nil *Runtime behaves like an unconfigured one.
type Runtime struct {
	// configured is false when NewRuntime got a nil App.
	configured bool
	// assets and music are rebound per request by NewRequestContext.
	assets *renderassets.AssetHelper
	music  *rendermusic.Controller
	// forceLimiter grants forced renders; forceCooldown is
	// pjsk_render.drawing_cache.force_cooldown.
	forceLimiter  *forceRenderLimiter
	forceCooldown time.Duration
	// tempNotice selects the temporary-environment binding notice.
	tempNotice bool
	// connections runs the connection commands; nil while connections are off.
	connections *connection.Service
	services    *requestServices
	families    *commandFamilies
}

// requestServices are the shared, typed services request code reaches through
// RequestContext.svc().
type requestServices struct {
	// images turns rendered images, bytes and asset paths into messages.
	images *imageOutput
	// help answers "-help".
	help *helpRenderer
	// mysekaiGate is the CN MySekai policy.
	mysekaiGate *mysekaiGate
	// bans is the requester ban check of the execution prelude.
	bans banChecker
	// prefs are the users' display preferences.
	prefs *userPreferences
	// targets resolves bindings, game targets and the default region.
	targets *targetResolver
	// sekaiProfiles fetches public SekaiAPI profiles through the cache.
	sekaiProfiles *sekaiProfileFetcher
	// snapshots resolves request snapshots through the provider chain.
	snapshots *snapshotService
	// publicProfiles builds profile cards from public SekaiAPI profiles.
	publicProfiles *publicProfiles
	// characters resolves characters, World Link chapters and their names.
	characters *characterResolver
	// connectionsOpen selects the replies for the time when every user can use
	// connections; see withPlatformWording.
	connectionsOpen bool
}

// commandFamilies holds one executor family per command group; registry
// entries bound with bindFamily select theirs at execution time.
type commandFamilies struct {
	costume    *costumeFamily
	card       *cardFamily
	gacha      *gachaFamily
	education  *educationFamily
	stamp      *stampFamily
	vlive      *vliveFamily
	inventory  *inventoryFamily
	music      *musicFamily
	score      *scoreFamily
	alias      *aliasFamily
	misc       *miscFamily
	moderation *moderationFamily
	profile    *profileFamily
	mysekai    *mysekaiFamily
	deck       *deckFamily
	// eventPlanner is built before event, which holds it.
	eventPlanner *eventPlannerFamily
	event        *eventFamily
	sk           *skFamily
}

// svc returns the runtime's shared request services, or the unconfigured
// ones for a nil runtime.
func (rt *Runtime) svc() *requestServices {
	if rt == nil || rt.services == nil {
		return unconfiguredRequestServices()
	}
	return rt.services
}

// bindFamily binds a registry entry to an executor method of a command
// family. The family is picked from the request's runtime when the command
// runs, so the registry itself stays free of dependencies.
func bindFamily[F any](h HarukiSekaiCommandHandler, pick func(*commandFamilies) F, run func(F, *RequestContext) (onebot11.Message, error)) HarukiSekaiCommandHandler {
	h.executor = func(runtime *ExecutionRuntime) (onebot11.Message, error) {
		if runtime == nil || runtime.Request == nil || runtime.families == nil {
			return nil, fmt.Errorf("nil execution runtime")
		}
		return run(pick(runtime.families), runtime.Request)
	}
	return h
}
