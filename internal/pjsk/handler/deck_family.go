package handler

import (
	renderdeck "haruki-cloud/internal/pjsk/render/deck"
	"haruki-cloud/internal/pjsk/render/profile"
)

// deckConfig is the deck recommendation switch
// (pjsk_render.deck_recommend).
type deckConfig struct {
	// recommendDisabled turns every deck recommendation into the disabled
	// notice; disableReason is shown with it when set.
	recommendDisabled bool
	disableReason     string
}

// deckDeps are the dependencies of the deck family.
type deckDeps struct {
	// decks recommends and renders the decks.
	decks *renderdeck.Controller
	// profiles builds the detailed profile card shown with a deck; nil
	// renders the deck without it.
	profiles *profile.Controller
	config   deckConfig
}

// deckFamily executes the deck commands: the event, challenge, no-event,
// bonus and MySekai deck recommendations and the score-up calculator. The
// character, event and World Link selection of a query goes through the
// request's character resolver, the song through the request-bound music
// controller.
type deckFamily struct {
	decks    *renderdeck.Controller
	profiles *profile.Controller
	config   deckConfig
}

func newDeckFamily(deps deckDeps) *deckFamily {
	return &deckFamily{
		decks:    deps.decks,
		profiles: deps.profiles,
		config:   deps.config,
	}
}
