package accountdata

import (
	"context"
	"errors"
	"slices"
	"sync"

	pjskdb "haruki-cloud/database/pjsk"
	"haruki-cloud/database/pjsk/userbinding"
	"haruki-cloud/database/pjsk/userdefaultbinding"
	usersdb "haruki-cloud/database/users"
	pjskschema "haruki-cloud/ent/pjsk/schema"
	"haruki-cloud/internal/observability/commandtrace"
)

// AccountView is one IM identity's account state as read at one point of a
// request: the Haruki user, its users row (ban fields) when the identity
// resolver provides it, every binding with its game account, and the
// default bindings. A view is immutable; every accessor builds fresh values,
// so a caller may change what it gets without touching the view.
type AccountView struct {
	HarukiUserID int

	user     *usersdb.User
	bindings []*pjskdb.UserBinding
	defaults []*pjskdb.UserDefaultBinding
}

// Bindings is the binding list (List order and flags).
func (v *AccountView) Bindings() []BindingListItem {
	if v == nil {
		return nil
	}
	return buildBindingListWithBackgrounds(v.bindings, v.defaults)
}

// GlobalBan is the effective global ban, evaluated now: a timed ban whose
// expiry passed reads as inactive. ok is false when the view has no users
// row (the identity resolver does not provide one).
func (v *AccountView) GlobalBan() (status GlobalBanStatus, ok bool) {
	if v == nil || v.user == nil {
		return GlobalBanStatus{}, false
	}
	return globalBanStatusForUser(v.user), true
}

// Resolve returns the active binding for scope (a server or
// GlobalDefaultBindingScope):
//  1. the user's default binding for scope;
//  2. otherwise the first binding on that server in display order (for users
//     who bound an account but never set a default). Visibility is not a
//     resolution rule: each exposure is checked by the caller that shows the
//     account to someone else.
//
// Returns ErrNoBinding if the user has no binding for scope.
func (v *AccountView) Resolve(scope string) (*ResolvedBinding, error) {
	if v == nil {
		return nil, ErrNoBinding
	}
	for _, def := range v.defaults {
		if def.Server != scope {
			continue
		}
		for _, b := range v.bindings {
			if b.ID == def.BindingID {
				return resolvedFromBinding(b), nil
			}
		}
		return nil, ErrNoBinding
	}
	onServer := make([]*pjskdb.UserBinding, 0, len(v.bindings))
	for _, b := range v.bindings {
		if account := b.Edges.GameAccount; account != nil && account.Server == scope {
			onServer = append(onServer, b)
		}
	}
	items := buildBindingList(onServer, nil)
	if len(items) == 0 {
		return nil, ErrNoBinding
	}
	for _, b := range onServer {
		if b.ID == items[0].BindingID {
			return resolvedFromBinding(b), nil
		}
	}
	return nil, ErrNoBinding
}

func resolvedFromBinding(b *pjskdb.UserBinding) *ResolvedBinding {
	return &ResolvedBinding{
		BindingID:      b.ID,
		PJSKUserID:     bindingUserID(b),
		Server:         bindingServer(b),
		Visibility:     bindingVisibility(b),
		SuiteVisible:   b.SuiteVisible,
		MySekaiVisible: b.MysekaiVisible,
		Verified:       b.Verified,
		Bg:             resolveBindingProfileBG(b),
	}
}

// userRowResolver is an IdentityResolver that also returns the users row
// (identity.Resolver), so the account view carries the ban fields.
type userRowResolver interface {
	ResolveOrCreateUser(ctx context.Context, platform, userID string) (*usersdb.User, error)
}

// accountView returns the account view of (platform, platformUserID). Inside
// a request account scope (WithRequestAccounts) the view is loaded once and
// shared by every later read of the request; outside one it is loaded fresh.
// Like ResolveOrCreate, a first-time identity gets its users row created.
// harukiUserID is set whenever the identity resolved, even if the binding
// read then failed.
func (s *BindingService) accountView(ctx context.Context, platform, platformUserID string) (harukiUserID int, view *AccountView, err error) {
	if s == nil || s.pjskDB == nil || s.identity == nil {
		return 0, nil, ErrBindingServiceUnavailable
	}
	slot := requestAccountsFrom(ctx).viewSlot(platform, platformUserID)
	slot.mu.Lock()
	defer slot.mu.Unlock()
	if slot.view != nil {
		commandtrace.RecordOperation(ctx, "account.view_hit", 0)
		return slot.view.HarukiUserID, slot.view, nil
	}
	finish := commandtrace.MeasureOperation(ctx, "account.view_load")
	defer finish()
	if slot.harukiUserID <= 0 {
		if rows, ok := s.identity.(userRowResolver); ok {
			u, err := rows.ResolveOrCreateUser(ctx, platform, platformUserID)
			if err != nil {
				return 0, nil, err
			}
			slot.user, slot.harukiUserID = u, u.ID
		} else {
			id, err := s.identity.ResolveOrCreate(ctx, platform, platformUserID)
			if err != nil {
				return 0, nil, err
			}
			slot.harukiUserID = id
		}
	}
	bindings, err := s.pjskDB.UserBinding.Query().
		Where(userbinding.HarukiUserID(slot.harukiUserID)).
		WithGameAccount().
		All(ctx)
	if err != nil {
		return slot.harukiUserID, nil, err
	}
	var defaults []*pjskdb.UserDefaultBinding
	// A default binding references a binding of the same user, so a user
	// without bindings has no defaults to read.
	if len(bindings) > 0 {
		defaults, err = s.pjskDB.UserDefaultBinding.Query().
			Where(userdefaultbinding.HarukiUserID(slot.harukiUserID)).
			All(ctx)
		if err != nil {
			return slot.harukiUserID, nil, err
		}
	}
	slot.view = &AccountView{
		HarukiUserID: slot.harukiUserID,
		user:         slot.user,
		bindings:     bindings,
		defaults:     defaults,
	}
	return slot.harukiUserID, slot.view, nil
}

// AccountView returns the account view of (platform, platformUserID); see
// accountView.
func (s *BindingService) AccountView(ctx context.Context, platform, platformUserID string) (*AccountView, error) {
	if err := s.requireReady(platform, platformUserID); err != nil {
		return nil, err
	}
	_, view, err := s.accountView(ctx, platform, platformUserID)
	return view, err
}

type requestAccountsKey struct{}

// requestAccountsBypassKey marks a context inside a write: its reads go to
// the database and see the write's own changes.
type requestAccountsBypassKey struct{}

// requestAccounts is the request account scope: the account views and user
// settings already read in one request. It is safe for concurrent use; a
// load holds only its own slot.
type requestAccounts struct {
	mu       sync.Mutex
	views    map[accountIdentity]*accountViewSlot
	settings map[int]*settingsSlot
}

// accountIdentity keys a view by the identity exactly as the caller passed
// it, the key the users row is looked up by.
type accountIdentity struct {
	platform string
	userID   string
}

type accountViewSlot struct {
	mu           sync.Mutex
	harukiUserID int
	user         *usersdb.User
	view         *AccountView
}

type settingsSlot struct {
	mu       sync.Mutex
	loaded   bool
	settings *pjskschema.UserSettings
	err      error
}

// WithRequestAccounts returns ctx with a request account scope: the account
// views (identity, ban fields, bindings, defaults) and user settings read
// under it are read from the database once per request. A write through
// this package drops the scope's state, so a read after it sees the write.
// ctx is returned unchanged when it already has a scope.
func WithRequestAccounts(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if store, _ := ctx.Value(requestAccountsKey{}).(*requestAccounts); store != nil {
		return ctx
	}
	return context.WithValue(ctx, requestAccountsKey{}, &requestAccounts{})
}

// requestAccountsFrom is the request account scope of ctx, nil outside one
// or inside a write.
func requestAccountsFrom(ctx context.Context) *requestAccounts {
	if ctx == nil {
		return nil
	}
	if bypass, _ := ctx.Value(requestAccountsBypassKey{}).(bool); bypass {
		return nil
	}
	store, _ := ctx.Value(requestAccountsKey{}).(*requestAccounts)
	return store
}

// beginAccountWrite starts a write against the account tables: the returned
// context reads the database directly, and done drops the request account
// scope's state so the reads after the write reload it. Callers defer done.
func beginAccountWrite(ctx context.Context) (context.Context, func()) {
	if ctx == nil {
		return ctx, func() {}
	}
	store, _ := ctx.Value(requestAccountsKey{}).(*requestAccounts)
	if store == nil {
		return ctx, func() {}
	}
	return context.WithValue(ctx, requestAccountsBypassKey{}, true), store.invalidate
}

// invalidateRequestAccounts drops the request account scope's state after a
// write that does not run under beginAccountWrite.
func invalidateRequestAccounts(ctx context.Context) {
	if ctx == nil {
		return
	}
	if store, _ := ctx.Value(requestAccountsKey{}).(*requestAccounts); store != nil {
		store.invalidate()
	}
}

func (r *requestAccounts) invalidate() {
	if r == nil {
		return
	}
	r.mu.Lock()
	// Loads in flight finish into their detached slots, never into the new
	// maps, so they cannot republish a pre-write read.
	r.views = nil
	r.settings = nil
	r.mu.Unlock()
}

// viewSlot is the slot of an identity: shared within the scope, a fresh
// unshared one outside a scope.
func (r *requestAccounts) viewSlot(platform, userID string) *accountViewSlot {
	if r == nil {
		return &accountViewSlot{}
	}
	key := accountIdentity{platform: platform, userID: userID}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.views == nil {
		r.views = make(map[accountIdentity]*accountViewSlot)
	}
	slot := r.views[key]
	if slot == nil {
		slot = &accountViewSlot{}
		r.views[key] = slot
	}
	return slot
}

// requestUserRow is the users row of an identity the request already read,
// nil when there is none.
func requestUserRow(ctx context.Context, platform, userID string) *usersdb.User {
	r := requestAccountsFrom(ctx)
	if r == nil {
		return nil
	}
	key := accountIdentity{platform: platform, userID: userID}
	r.mu.Lock()
	slot := r.views[key]
	r.mu.Unlock()
	if slot == nil {
		return nil
	}
	slot.mu.Lock()
	defer slot.mu.Unlock()
	return slot.user
}

func (r *requestAccounts) settingsSlot(harukiUserID int) *settingsSlot {
	if r == nil {
		return &settingsSlot{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.settings == nil {
		r.settings = make(map[int]*settingsSlot)
	}
	slot := r.settings[harukiUserID]
	if slot == nil {
		slot = &settingsSlot{}
		r.settings[harukiUserID] = slot
	}
	return slot
}

// requestUserSettings is GetUserSettings memoized in the request account
// scope. A missing row is remembered; other errors are not. The result is a
// copy the caller may change.
func requestUserSettings(ctx context.Context, db *pjskdb.Client, harukiUserID int) (*pjskschema.UserSettings, error) {
	r := requestAccountsFrom(ctx)
	if r == nil || db == nil || harukiUserID <= 0 {
		return GetUserSettings(ctx, db, harukiUserID)
	}
	slot := r.settingsSlot(harukiUserID)
	slot.mu.Lock()
	defer slot.mu.Unlock()
	if slot.loaded {
		commandtrace.RecordOperation(ctx, "account.settings_hit", 0)
		return cloneUserSettings(slot.settings), slot.err
	}
	finish := commandtrace.MeasureOperation(ctx, "account.settings_load")
	settings, err := GetUserSettings(ctx, db, harukiUserID)
	finish()
	if err != nil && !errors.Is(err, ErrUserSettingsNotFound) {
		return nil, err
	}
	slot.loaded, slot.settings, slot.err = true, settings, err
	return cloneUserSettings(settings), err
}

func cloneUserSettings(settings *pjskschema.UserSettings) *pjskschema.UserSettings {
	if settings == nil {
		return nil
	}
	cloned := *settings
	cloned.PJSKEnabledDifficulties = slices.Clone(settings.PJSKEnabledDifficulties)
	return &cloned
}
