package handler

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/pjsk/accountdata"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/utils/usererror"
)

// bindingLookup resolves IM users to their bound game accounts (the binding
// service).
type bindingLookup interface {
	ResolveUserBinding(ctx context.Context, platform, platformUserID, server string) (int, *accountdata.ResolvedBinding, error)
	ResolveUserBindingBySelector(ctx context.Context, platform, platformUserID, server, selector string) (int, *accountdata.ResolvedBinding, error)
	IsReady() bool
}

// targetResolver resolves the game accounts a request is about: the
// requester's own binding (with the global-default -> regional fallback),
// another user's account, a raw UID, and the default region of a command
// without an explicit region. tempNotice selects the temporary-environment
// binding notice (pjsk_render temp profile). A nil *targetResolver behaves
// like an unconfigured one.
type targetResolver struct {
	bindings    bindingLookup
	hasBindings bool
	tempNotice  bool
}

func (t *targetResolver) configured() bool {
	return t != nil && t.hasBindings
}

// tempBindingNotice reports whether binding failures get the
// temporary-environment notice.
func (t *targetResolver) tempBindingNotice() bool {
	return t != nil && t.tempNotice
}

// gameTarget resolves the account a query is about. For another user's
// account (@群友), exposure is what the command shows of it; an owner who
// hid that exposure gets the request refused (hiddenTargetError).
func (t *targetResolver) gameTarget(ctx context.Context, p userQueryParams, region string, regionExplicit bool, exposure accountdata.Exposure) (ResolvedGameTarget, error) {
	if !t.configured() {
		return ResolvedGameTarget{}, accountdata.ErrBindingServiceUnavailable
	}
	switch p.Mode {
	case "self":
		var hid int
		var binding *accountdata.ResolvedBinding
		var err error
		if p.Selector != "" {
			hid, binding, err = t.bindings.ResolveUserBindingBySelector(ctx, p.Platform, p.PlatformUserID, selectorBindingServer(region, regionExplicit), p.Selector)
		} else if !regionExplicit {
			// No explicit region prefix — use global default binding directly,
			// so the user's global default account is picked instead of a
			// potentially different server-specific default.
			hid, binding, err = t.bindings.ResolveUserBinding(ctx, p.Platform, p.PlatformUserID, accountdata.GlobalDefaultBindingScope)
			if err != nil {
				hid, binding, err = t.bindings.ResolveUserBinding(ctx, p.Platform, p.PlatformUserID, region)
			}
		} else {
			hid, binding, err = t.bindings.ResolveUserBinding(ctx, p.Platform, p.PlatformUserID, region)
		}
		if err != nil {
			return ResolvedGameTarget{}, normalizeBindingLookupError(err, i18n.Message{}, t.tempBindingNotice())
		}
		return ResolvedGameTarget{
			HarukiUserID: hid,
			PJSKUserID:   binding.PJSKUserID,
			UIDVisible:   binding.Visibility.UID,
			BgSettings:   binding.Bg,
			Binding:      binding,
		}, nil
	case "at_user":
		_, binding, err := t.bindings.ResolveUserBinding(ctx, p.Platform, p.AtUserID, region)
		if err != nil {
			return ResolvedGameTarget{}, normalizeBindingLookupError(err, i18n.M("binding.target_not_bound"), t.tempBindingNotice())
		}
		if !binding.Visibility.Allows(exposure) {
			return ResolvedGameTarget{}, hiddenTargetError(exposure)
		}
		return ResolvedGameTarget{
			PJSKUserID: binding.PJSKUserID,
			UIDVisible: binding.Visibility.UID,
			BgSettings: binding.Bg,
			Binding:    binding,
		}, nil
	case "uid":
		return ResolvedGameTarget{
			PJSKUserID: p.PJSKUserID,
			UIDVisible: true,
		}, nil
	default:
		return ResolvedGameTarget{}, fmt.Errorf("unknown query mode %q", p.Mode)
	}
}

// hiddenTargetError is the reply when another user's account hides what a
// command would show of it.
func hiddenTargetError(exposure accountdata.Exposure) error {
	switch exposure {
	case accountdata.ExposureSK:
		return usererror.Forbidden(i18n.M("binding.target_hidden_sk"))
	case accountdata.ExposureArrest:
		return usererror.Forbidden(i18n.M("binding.target_hidden_arrest"))
	default:
		return usererror.Forbidden(i18n.M("binding.target_hidden"))
	}
}

// regionFromDefaultBinding resolves the region for a command where the user
// did not provide an explicit region prefix or -r flag. It looks up the
// user's global default binding (server = "default") and returns the server
// of the bound account (e.g. "jp", "tw", "kr", "en"). It keeps r.Region when
// the user has no global default binding or if any lookup fails.
func (t *targetResolver) regionFromDefaultBinding(ctx context.Context, r *CommandRequest) string {
	if r.RegionExplicit {
		return r.Region
	}
	platform := strings.TrimSpace(r.RequesterPlatform)
	platformUserID := strings.TrimSpace(r.RequesterUserID)
	if platform == "" || platformUserID == "" || !t.configured() {
		return r.Region
	}
	_, binding, err := t.bindings.ResolveUserBinding(ctx, platform, platformUserID, accountdata.GlobalDefaultBindingScope)
	if err != nil || binding == nil || strings.TrimSpace(binding.Server) == "" {
		return r.Region
	}
	normalized := renderregion.Normalize(binding.Server)
	if normalized.IsZero() {
		return r.Region
	}
	return normalized.String()
}

func selectorBindingServer(region string, regionExplicit bool) string {
	if !regionExplicit {
		return ""
	}
	return strings.TrimSpace(region)
}

func resolvedTargetRegion(region string, target ResolvedGameTarget) string {
	if target.Binding != nil {
		if normalized := renderregion.Normalize(target.Binding.Server); !normalized.IsZero() {
			return normalized.String()
		}
	}
	return regionWithDefault(region)
}

// bindingResolutionOptions specifies how to resolve a user binding using the
// global-default → regional fallback pattern. Each call site can customize the
// data requirement (suite vs mysekai) by setting the appropriate validator.
type bindingResolutionOptions struct {
	// RequireSuite, if true, considers a binding valid only when hasUsableSuiteData returns true.
	RequireSuite bool
	// RequireMySekai, if true, considers a binding valid only when hasUsableMySekaiData returns true.
	RequireMySekai bool
	// Selector, if non-empty, uses ResolveUserBindingBySelector instead of the
	// global-default → regional fallback pattern.
	Selector string
}

type bindingResolutionState struct {
	options        bindingResolutionOptions
	invalidHID     int
	invalidBinding *accountdata.ResolvedBinding
	unexpectedErr  error
	sawNoBinding   bool
}

func (s *bindingResolutionState) record(hid int, binding *accountdata.ResolvedBinding, err error) bool {
	if err == nil && s.valid(binding) {
		return true
	}
	if err == nil {
		if binding == nil {
			s.sawNoBinding = true
		} else {
			s.invalidHID = hid
			s.invalidBinding = binding
		}
		return false
	}
	if errors.Is(err, accountdata.ErrNoBinding) {
		s.sawNoBinding = true
	} else {
		s.unexpectedErr = err
	}
	return false
}

func (s *bindingResolutionState) valid(binding *accountdata.ResolvedBinding) bool {
	if binding == nil {
		return false
	}
	if s.options.RequireSuite && !hasUsableSuiteData(binding) {
		return false
	}
	return !s.options.RequireMySekai || hasUsableMySekaiData(binding)
}

// bindingWithFallback resolves a user binding using the standard pattern:
// 1. If regionExplicit is false, try global default binding first
// 2. Fall back to region-specific binding
// 3. Validate the binding against the options (suite/mysekai requirements)
//
// Returns (harukiUserID, binding, nil) on success. The binding is non-nil on success.
// Returns accountdata.ErrNoBinding when the user has no matching binding.
// Returns accountdata.ErrBindingServiceUnavailable when the binding service is unavailable.
// When RequireSuite/RequireMySekai is set, the function prefers a binding with
// usable private data, but still returns the best resolved binding when all
// candidates exist yet fail the private-data check so callers can surface a
// more specific "no suite/mysekai data" message.
func (t *targetResolver) bindingWithFallback(
	ctx context.Context,
	platform, platformUserID, regionStr string,
	regionExplicit bool,
	opts bindingResolutionOptions,
) (int, *accountdata.ResolvedBinding, error) {
	if !t.configured() {
		return 0, nil, accountdata.ErrBindingServiceUnavailable
	}
	if platform == "" || platformUserID == "" {
		return 0, nil, nil
	}

	snapshotDebugLogger.DebugContext(ctx, "binding resolve started",
		"region", strings.TrimSpace(regionStr),
		"region_explicit", regionExplicit,
		"has_selector", strings.TrimSpace(opts.Selector) != "",
		"require_suite", opts.RequireSuite,
		"require_mysekai", opts.RequireMySekai,
	)

	state := bindingResolutionState{options: opts}
	if opts.Selector != "" {
		hid, binding, err := t.bindings.ResolveUserBindingBySelector(ctx, platform, platformUserID, selectorBindingServer(regionStr, regionExplicit), opts.Selector)
		if state.record(hid, binding, err) {
			return hid, binding, nil
		}
	} else {
		scopes := []string{regionStr}
		if !regionExplicit {
			scopes = append([]string{accountdata.GlobalDefaultBindingScope}, scopes...)
		}
		for _, scope := range scopes {
			hid, binding, err := t.bindings.ResolveUserBinding(ctx, platform, platformUserID, scope)
			if state.record(hid, binding, err) {
				return hid, binding, nil
			}
		}
	}
	return state.result(ctx, regionStr, regionExplicit)
}

func (s *bindingResolutionState) result(ctx context.Context, regionStr string, regionExplicit bool) (int, *accountdata.ResolvedBinding, error) {
	switch {
	case s.unexpectedErr != nil:
		snapshotDebugLogger.WarnContext(ctx, "binding resolve failed",
			"region", strings.TrimSpace(regionStr),
			"region_explicit", regionExplicit,
			"has_selector", strings.TrimSpace(s.options.Selector) != "",
			"error_type", fmt.Sprintf("%T", s.unexpectedErr),
		)
		return 0, nil, s.unexpectedErr
	case s.invalidBinding != nil:
		snapshotDebugLogger.DebugContext(ctx, "binding resolve missing required private data",
			"region", strings.TrimSpace(regionStr),
			"region_explicit", regionExplicit,
			"has_selector", strings.TrimSpace(s.options.Selector) != "",
		)
		return s.invalidHID, s.invalidBinding, nil
	case s.sawNoBinding:
		snapshotDebugLogger.DebugContext(ctx, "binding resolve completed",
			"outcome", "not_found",
			"region", strings.TrimSpace(regionStr),
			"region_explicit", regionExplicit,
			"has_selector", strings.TrimSpace(s.options.Selector) != "",
		)
		return 0, nil, accountdata.ErrNoBinding
	default:
		snapshotDebugLogger.DebugContext(ctx, "binding resolve completed",
			"outcome", "invalid_private_data",
			"region", strings.TrimSpace(regionStr),
			"region_explicit", regionExplicit,
			"has_selector", strings.TrimSpace(s.options.Selector) != "",
		)
		return 0, nil, nil
	}
}

// ready reports whether the binding service is configured and ready (an SK
// tracker query about another user requires it).
func (t *targetResolver) ready() bool {
	return t.configured() && t.bindings.IsReady()
}
