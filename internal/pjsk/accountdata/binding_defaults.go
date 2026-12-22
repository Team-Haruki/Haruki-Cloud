package accountdata

import (
	"context"
	"strings"

	pjskdb "haruki-cloud/database/pjsk"
	"haruki-cloud/database/pjsk/userbinding"
	"haruki-cloud/database/pjsk/userdefaultbinding"
	"haruki-cloud/internal/i18n"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/utils/usererror"
)

// SetDefault sets the default binding for the given scope (global or server-specific).
func (s *BindingService) SetDefault(ctx context.Context, platform, platformUserID, selector, selectorServer, serverScope string) (*DefaultBindingResult, error) {
	ctx, done := beginAccountWrite(ctx)
	defer done()
	if err := s.requireWritable(); err != nil {
		return nil, err
	}
	return s.updateDefault(ctx, platform, platformUserID, selector, selectorServer, serverScope, false)
}

// ClearDefault clears the default binding. If selector is empty, clears by scope alone.
func (s *BindingService) ClearDefault(ctx context.Context, platform, platformUserID, selector, selectorServer, serverScope string) (*DefaultBindingResult, error) {
	ctx, done := beginAccountWrite(ctx)
	defer done()
	if err := s.requireWritable(); err != nil {
		return nil, err
	}
	if selector == "" {
		return s.clearDefaultByScope(ctx, platform, platformUserID, serverScope)
	}
	return s.updateDefault(ctx, platform, platformUserID, selector, selectorServer, serverScope, true)
}

// clearDefaultByScope clears the default binding for a scope without requiring
// a specific binding selector. Used when user calls /清除默认绑定 with no arguments.
func (s *BindingService) clearDefaultByScope(ctx context.Context, platform, platformUserID, serverScope string) (*DefaultBindingResult, error) {
	if err := s.requireReady(platform, platformUserID); err != nil {
		return nil, err
	}
	if err := s.requireWritable(); err != nil {
		return nil, err
	}
	harukiUserID, err := s.identity.ResolveOrCreate(ctx, platform, platformUserID)
	if err != nil {
		return nil, err
	}
	scope, scopeLabel, err := normalizeDefaultScope(serverScope)
	if err != nil {
		return nil, err
	}
	existing, err := s.pjskDB.UserDefaultBinding.Query().
		Where(
			userdefaultbinding.HarukiUserID(harukiUserID),
			userdefaultbinding.Server(scope),
		).
		WithBinding(func(q *pjskdb.UserBindingQuery) {
			q.WithGameAccount()
		}).
		Only(ctx)
	if err != nil {
		if pjskdb.IsNotFound(err) {
			return nil, usererror.New(usererror.CodeNotFound, i18n.M("binding.default.none", i18n.Data{"Scope": scopeLabel}))
		}
		return nil, err
	}
	// Resolve the response before mutating the default. If this read fails, the
	// caller gets an error without the clear operation having partially applied.
	items, err := s.List(ctx, platform, platformUserID)
	if err != nil {
		return nil, err
	}
	var target *BindingListItem
	for i := range items {
		if items[i].BindingID == existing.BindingID {
			target = &items[i]
			break
		}
	}
	if target == nil {
		return nil, usererror.New(usererror.CodeNotFound, i18n.M("binding.default.target_missing"))
	}
	if err := s.pjskDB.UserDefaultBinding.DeleteOneID(existing.ID).Exec(ctx); err != nil {
		return nil, err
	}
	if scope == GlobalDefaultBindingScope {
		target.IsGlobalDefault = false
	} else {
		target.IsServerDefault = false
	}
	return &DefaultBindingResult{
		Scope:   defaultScopeType(scope),
		Server:  scope,
		Binding: *target,
	}, nil
}

// updateDefault handles both setting and clearing default bindings.
func (s *BindingService) updateDefault(ctx context.Context, platform, platformUserID, selector, selectorServer, serverScope string, clear bool) (*DefaultBindingResult, error) {
	if err := s.requireReady(platform, platformUserID); err != nil {
		return nil, err
	}
	if err := s.requireWritable(); err != nil {
		return nil, err
	}
	harukiUserID, err := s.identity.ResolveOrCreate(ctx, platform, platformUserID)
	if err != nil {
		return nil, err
	}

	bindings, err := s.pjskDB.UserBinding.Query().
		Where(userbinding.HarukiUserID(harukiUserID)).
		WithGameAccount().
		All(ctx)
	if err != nil {
		return nil, err
	}
	defaults, err := s.pjskDB.UserDefaultBinding.Query().
		Where(userdefaultbinding.HarukiUserID(harukiUserID)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	items := buildBindingList(bindings, defaults)
	target, err := selectBinding(items, selector, selectorServer)
	if err != nil {
		return nil, err
	}

	scope, scopeLabel, err := normalizeDefaultScope(serverScope)
	if err != nil {
		return nil, err
	}
	if scope != GlobalDefaultBindingScope && target.Server != scope {
		return nil, usererror.Invalid(i18n.M("binding.default.wrong_region", i18n.Data{"Region": i18n.RegionLabel(scope)}))
	}

	existing, err := s.pjskDB.UserDefaultBinding.Query().
		Where(
			userdefaultbinding.HarukiUserID(harukiUserID),
			userdefaultbinding.Server(scope),
		).
		Only(ctx)
	if err != nil && !pjskdb.IsNotFound(err) {
		return nil, err
	}

	if clear {
		return s.clearSelectedDefault(ctx, existing, err, scope, scopeLabel, target)
	}
	return s.setSelectedDefault(ctx, harukiUserID, scope, target)
}

func (s *BindingService) clearSelectedDefault(
	ctx context.Context,
	existing *pjskdb.UserDefaultBinding,
	lookupErr error,
	scope string,
	scopeLabel i18n.Message,
	target BindingListItem,
) (*DefaultBindingResult, error) {
	if pjskdb.IsNotFound(lookupErr) {
		return nil, usererror.New(usererror.CodeNotFound, i18n.M("binding.default.none", i18n.Data{"Scope": scopeLabel}))
	}
	if existing.BindingID != target.BindingID {
		return nil, usererror.Invalid(i18n.M("binding.default.not_current", i18n.Data{"Scope": scopeLabel}))
	}
	if err := s.pjskDB.UserDefaultBinding.DeleteOneID(existing.ID).Exec(ctx); err != nil {
		return nil, err
	}
	return &DefaultBindingResult{
		Scope:   defaultScopeType(scope),
		Server:  scope,
		Binding: target,
	}, nil
}

func (s *BindingService) setSelectedDefault(
	ctx context.Context,
	harukiUserID int,
	scope string,
	target BindingListItem,
) (*DefaultBindingResult, error) {
	tx, err := s.pjskDB.Tx(ctx)
	if err != nil {
		return nil, err
	}
	defer func() {
		if tx != nil {
			_ = tx.Rollback()
		}
	}()

	if _, err := upsertDefaultBindingTx(ctx, tx, harukiUserID, scope, target.BindingID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	tx = nil

	if scope == GlobalDefaultBindingScope {
		target.IsGlobalDefault = true
	} else {
		target.IsServerDefault = true
	}
	return &DefaultBindingResult{
		Scope:   defaultScopeType(scope),
		Server:  scope,
		Binding: target,
	}, nil
}

// ensureDefaultBindingTx creates a default binding only if one doesn't already exist for the scope.
// Returns true if a new default was created, false if one already existed.
func ensureDefaultBindingTx(ctx context.Context, tx *pjskdb.Tx, harukiUserID int, scope string, bindingID int) (bool, error) {
	_, err := tx.UserDefaultBinding.Query().
		Where(
			userdefaultbinding.HarukiUserID(harukiUserID),
			userdefaultbinding.Server(scope),
		).
		Only(ctx)
	if err == nil {
		return false, nil
	}
	if !pjskdb.IsNotFound(err) {
		return false, err
	}
	if _, err := tx.UserDefaultBinding.Create().
		SetHarukiUserID(harukiUserID).
		SetServer(scope).
		SetBindingID(bindingID).
		Save(ctx); err != nil {
		return false, err
	}
	return true, nil
}

// upsertDefaultBindingTx creates or updates a default binding for the given scope.
func upsertDefaultBindingTx(ctx context.Context, tx *pjskdb.Tx, harukiUserID int, scope string, bindingID int) (*pjskdb.UserDefaultBinding, error) {
	existing, err := tx.UserDefaultBinding.Query().
		Where(
			userdefaultbinding.HarukiUserID(harukiUserID),
			userdefaultbinding.Server(scope),
		).
		Only(ctx)
	if err == nil {
		return tx.UserDefaultBinding.UpdateOneID(existing.ID).
			SetBindingID(bindingID).
			Save(ctx)
	}
	if !pjskdb.IsNotFound(err) {
		return nil, err
	}
	return tx.UserDefaultBinding.Create().
		SetHarukiUserID(harukiUserID).
		SetServer(scope).
		SetBindingID(bindingID).
		Save(ctx)
}

// hasDefaultScope checks if a default binding exists for the given scope.
func hasDefaultScope(items []*pjskdb.UserDefaultBinding, scope string) bool {
	for _, item := range items {
		if item.Server == scope {
			return true
		}
	}
	return false
}

// normalizeDefaultScope normalizes a scope string into a canonical form.
// Returns the normalized scope, a human-readable label, and any error.
func normalizeDefaultScope(scope string) (string, i18n.Message, error) {
	scope = strings.TrimSpace(strings.ToLower(scope))
	if scope == "" || scope == GlobalDefaultBindingScope {
		return GlobalDefaultBindingScope, i18n.M("binding.default.scope_global"), nil
	}
	normalized := renderregion.Normalize(scope)
	if normalized.IsZero() {
		return "", i18n.Message{}, usererror.BadParam(scope, i18n.M("common.param.region_invalid"))
	}
	return normalized.String(), i18n.RegionLabel(normalized.String()), nil
}

// defaultScopeType returns the DefaultScope type for a given scope string.
func defaultScopeType(scope string) DefaultScope {
	if scope == GlobalDefaultBindingScope {
		return DefaultScopeGlobal
	}
	return DefaultScopeServer
}
