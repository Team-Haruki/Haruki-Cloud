package app

import (
	"context"
	"fmt"
	"sync"
	"time"

	sekaiDB "haruki-cloud/database/sekai"
	pjskalias "haruki-cloud/internal/pjsk/alias"
	"haruki-cloud/internal/pjsk/render/assets"
	"haruki-cloud/internal/pjsk/render/card"
	"haruki-cloud/internal/pjsk/render/snapshot"
	"haruki-cloud/utils/logger"
)

// cardNicknameReloadTimeout bounds one reload of the approved character
// aliases; a reload triggered by an alias change outlives its request.
const cardNicknameReloadTimeout = 10 * time.Second

// cardNicknameRefresher keeps the card controller's character nicknames in
// step with the approved character aliases: New loads them once, every
// committed character alias approval or deletion reloads them, and so does
// every masterdata cache reset (which also reaches nodes that never see the
// change itself, such as read-only nodes).
type cardNicknameRefresher struct {
	lifecycle context.Context
	cards     *card.Controller
	aliases   *pjskalias.Service
	// mu serialises reloads so a reload that read the table before a later
	// commit cannot overwrite the reload that read it after.
	mu sync.Mutex
}

// newCardNicknameRefresher returns nil when there is no card controller or
// no usable alias service; every method is nil-safe.
func newCardNicknameRefresher(lifecycle context.Context, cards *card.Controller, aliases *pjskalias.Service) *cardNicknameRefresher {
	if cards == nil || !aliases.IsReady() {
		return nil
	}
	return &cardNicknameRefresher{lifecycle: lifecycle, cards: cards, aliases: aliases}
}

// refresh replaces the card nicknames with the defaults plus the approved
// character aliases. A failed read keeps the current nicknames.
func (r *cardNicknameRefresher) refresh(ctx context.Context, reason string) {
	if r == nil {
		return
	}
	if ctx == nil {
		ctx = r.lifecycle
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, cardNicknameReloadTimeout)
	defer cancel()

	r.mu.Lock()
	defer r.mu.Unlock()
	nicknames, err := r.aliases.ListApprovedCharacterAliasMap(ctx)
	if err != nil {
		logger.WarnContext(ctx, "approved character aliases load failed",
			"consumer", "card_controller",
			"reason", reason,
			"error_type", fmt.Sprintf("%T", err),
		)
		return
	}
	r.cards.ReplaceApprovedNicknames(nicknames)
}

// onAliasChange is the alias service change listener: a committed character
// alias approval or deletion reloads the card nicknames before the command
// that made it returns. The reload is detached from the request's
// cancellation so a client disconnect cannot leave the nicknames stale.
func (r *cardNicknameRefresher) onAliasChange(ctx context.Context, changes []pjskalias.AliasChange) {
	if r == nil {
		return
	}
	for _, change := range changes {
		if change.AliasType == pjskalias.PjskAliasTypeCharacter {
			if ctx == nil {
				ctx = r.lifecycle
			} else {
				ctx = context.WithoutCancel(ctx)
			}
			r.refresh(ctx, "alias_change")
			return
		}
	}
}

// ResetMasterdataCache lets the masterdata refresh loops reload the card
// nicknames with the rest of the shared tables.
func (r *cardNicknameRefresher) ResetMasterdataCache() {
	if r == nil {
		return
	}
	r.refresh(r.lifecycle, "masterdata_reset")
}

// appAccountServices are the user snapshot providers built on the account
// bindings, or the local static snapshot alone without them.
type appAccountServices struct {
	snapshots          snapshot.HarukiSnapshotProvider
	mySekaiPayloads    snapshot.MySekaiPayloadProvider
	privateDataCache   *snapshot.PrivateDataCache
	builtSnapshotCache *snapshot.BuiltSnapshotCache
}

// newAppAccountServices puts the Toolbox snapshot provider in front of the
// local static snapshot (kept only as the debug fallback) when bindings are
// configured.
func newAppAccountServices(sekaiClient *sekaiDB.Client, assetHelper *assets.AssetHelper, static snapshot.HarukiSnapshotProvider, cfg Config) appAccountServices {
	if cfg.Bindings == nil {
		return appAccountServices{snapshots: static}
	}
	privateData := snapshot.NewPrivateDataCacheWithLimits(cfg.UserSnapshot.PrivateDataCache)
	built := snapshot.NewBuiltSnapshotCacheFromLimits(cfg.UserSnapshot.BuiltCache)
	denials := snapshot.NewPrivateDataDenialCache(cfg.UserSnapshot.NegativeCacheTTL)
	return appAccountServices{
		snapshots: snapshot.NewFallbackSnapshotProvider(
			cfg.UserSnapshot.AllowFallback,
			snapshot.NewToolboxSnapshotProvider(cfg.Bindings, cfg.Toolbox, sekaiClient, assetHelper).
				WithPrivateDataCache(privateData).
				WithBuiltSnapshotCache(built).
				WithDenialCache(denials),
			static,
		),
		mySekaiPayloads: snapshot.NewFallbackMySekaiPayloadProvider(
			snapshot.NewToolboxMySekaiPayloadProvider(cfg.Bindings, cfg.Toolbox).
				WithPrivateDataCache(privateData).
				WithDenialCache(denials),
		),
		privateDataCache:   privateData,
		builtSnapshotCache: built,
	}
}
