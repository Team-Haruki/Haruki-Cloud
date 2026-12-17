package handler

import (
	"context"
	"errors"
	"slices"
	"testing"

	"haruki-cloud/internal/pjsk/accountdata"
	"haruki-cloud/internal/testutil"
	"haruki-cloud/utils/usererror"
)

// fakeBindingResult is one canned binding lookup answer.
type fakeBindingResult struct {
	hid     int
	binding *accountdata.ResolvedBinding
	err     error
}

// fakeBindingLookup is a bindingLookup (and preferenceBindings) over canned
// answers keyed by "user/server" (ResolveUserBinding) or
// "user/server/selector" (ResolveUserBindingBySelector). It records every
// lookup key in calls; an unknown key answers ErrNoBinding.
type fakeBindingLookup struct {
	results  map[string]fakeBindingResult
	notReady bool
	calls    []string
}

func (f *fakeBindingLookup) answer(key string) (int, *accountdata.ResolvedBinding, error) {
	f.calls = append(f.calls, key)
	result, ok := f.results[key]
	if !ok {
		return 0, nil, accountdata.ErrNoBinding
	}
	return result.hid, result.binding, result.err
}

func (f *fakeBindingLookup) ResolveUserBinding(_ context.Context, _, platformUserID, server string) (int, *accountdata.ResolvedBinding, error) {
	return f.answer(platformUserID + "/" + server)
}

func (f *fakeBindingLookup) ResolveUserBindingBySelector(_ context.Context, _, platformUserID, server, selector string) (int, *accountdata.ResolvedBinding, error) {
	return f.answer(platformUserID + "/" + server + "/" + selector)
}

func (f *fakeBindingLookup) IsReady() bool { return !f.notReady }

func newFakeTargets(results map[string]fakeBindingResult) (*targetResolver, *fakeBindingLookup) {
	fake := &fakeBindingLookup{results: results}
	return &targetResolver{bindings: fake, hasBindings: true}, fake
}

func TestTargetResolverUnconfigured(t *testing.T) {
	ctx := t.Context()
	for name, targets := range map[string]*targetResolver{
		"nil":         nil,
		"no bindings": {bindings: &fakeBindingLookup{}},
	} {
		if _, err := targets.gameTarget(ctx, userQueryParams{Mode: "uid", PJSKUserID: "1"}, "jp", true, accountdata.ExposureProfile); !errors.Is(err, accountdata.ErrBindingServiceUnavailable) {
			t.Fatalf("%s: gameTarget error = %v", name, err)
		}
		if _, _, err := targets.bindingWithFallback(ctx, "qq", "1", "jp", false, bindingResolutionOptions{}); !errors.Is(err, accountdata.ErrBindingServiceUnavailable) {
			t.Fatalf("%s: bindingWithFallback error = %v", name, err)
		}
		if got := targets.regionFromDefaultBinding(ctx, &CommandRequest{Region: "jp", RequesterPlatform: "qq", RequesterUserID: "1"}); got != "jp" {
			t.Fatalf("%s: default region = %q", name, got)
		}
		if targets.ready() {
			t.Fatalf("%s: unconfigured resolver is ready", name)
		}
	}
}

func TestTargetResolverSelfModes(t *testing.T) {
	ctx := t.Context()
	global := &accountdata.ResolvedBinding{PJSKUserID: "100", Server: "jp", Visibility: accountdata.UniformVisibility(true)}
	regional := &accountdata.ResolvedBinding{PJSKUserID: "200", Server: "tw", Visibility: accountdata.Visibility{UID: false}}
	selected := &accountdata.ResolvedBinding{PJSKUserID: "300", Server: "en"}
	targets, fake := newFakeTargets(map[string]fakeBindingResult{
		"42/" + accountdata.GlobalDefaultBindingScope: {hid: 7, binding: global},
		"42/tw":    {hid: 7, binding: regional},
		"42//u2":   {hid: 7, binding: selected},
		"42/tw/u2": {hid: 7, binding: regional},
		"43/tw":    {hid: 8, binding: regional},
	})
	self := userQueryParams{Mode: "self", Platform: "qq", PlatformUserID: "42"}

	// Without an explicit region the global default wins.
	target, err := targets.gameTarget(ctx, self, "tw", false, accountdata.ExposureProfile)
	if err != nil || target.HarukiUserID != 7 || target.PJSKUserID != "100" || !target.UIDVisible || target.Binding != global {
		t.Fatalf("implicit self target = %+v, %v", target, err)
	}
	// An explicit region skips the global default.
	fake.calls = nil
	target, err = targets.gameTarget(ctx, self, "tw", true, accountdata.ExposureProfile)
	if err != nil || target.PJSKUserID != "200" || target.UIDVisible || !slices.Equal(fake.calls, []string{"42/tw"}) {
		t.Fatalf("explicit self target = %+v, %v, calls %v", target, err, fake.calls)
	}
	// A missing global default falls back to the regional binding.
	fake.calls = nil
	other := userQueryParams{Mode: "self", Platform: "qq", PlatformUserID: "43"}
	target, err = targets.gameTarget(ctx, other, "tw", false, accountdata.ExposureProfile)
	if err != nil || target.HarukiUserID != 8 || !slices.Equal(fake.calls, []string{"43/" + accountdata.GlobalDefaultBindingScope, "43/tw"}) {
		t.Fatalf("fallback self target = %+v, %v, calls %v", target, err, fake.calls)
	}
	// A selector is global without an explicit region, server-scoped with one.
	withSelector := self
	withSelector.Selector = "u2"
	if target, err = targets.gameTarget(ctx, withSelector, "tw", false, accountdata.ExposureProfile); err != nil || target.PJSKUserID != "300" {
		t.Fatalf("global selector target = %+v, %v", target, err)
	}
	if target, err = targets.gameTarget(ctx, withSelector, "tw", true, accountdata.ExposureProfile); err != nil || target.PJSKUserID != "200" {
		t.Fatalf("scoped selector target = %+v, %v", target, err)
	}
	// No binding at all is the bind-first reply.
	missing := userQueryParams{Mode: "self", Platform: "qq", PlatformUserID: "nobody"}
	_, err = targets.gameTarget(ctx, missing, "jp", true, accountdata.ExposureProfile)
	testutil.RequireUserError(t, err, usererror.CodeSetup, "binding.required")
	targets.tempNotice = true
	_, err = targets.gameTarget(ctx, missing, "jp", true, accountdata.ExposureProfile)
	testutil.RequireUserError(t, err, usererror.CodeSetup, "binding.temp_environment")
}

func TestTargetResolverAtUserAndUIDModes(t *testing.T) {
	ctx := t.Context()
	shown := &accountdata.ResolvedBinding{PJSKUserID: "500", Server: "jp", Visibility: accountdata.UniformVisibility(true)}
	hidden := &accountdata.ResolvedBinding{PJSKUserID: "600", Server: "jp", Visibility: accountdata.Visibility{UID: true, SK: true}}
	targets, _ := newFakeTargets(map[string]fakeBindingResult{
		"shown/jp":  {hid: 9, binding: shown},
		"hidden/jp": {hid: 10, binding: hidden},
	})
	at := func(user string) userQueryParams {
		return userQueryParams{Mode: "at_user", Platform: "qq", PlatformUserID: "requester", AtUserID: user}
	}

	target, err := targets.gameTarget(ctx, at("shown"), "jp", true, accountdata.ExposureProfile)
	if err != nil || target.PJSKUserID != "500" || target.HarukiUserID != 0 || target.Binding != shown {
		t.Fatalf("at_user target = %+v, %v", target, err)
	}
	_, err = targets.gameTarget(ctx, at("hidden"), "jp", true, accountdata.ExposureProfile)
	testutil.RequireUserError(t, err, usererror.CodeForbidden, "binding.target_hidden")
	_, err = targets.gameTarget(ctx, at("hidden"), "jp", true, accountdata.ExposureArrest)
	testutil.RequireUserError(t, err, usererror.CodeForbidden, "binding.target_hidden_arrest")
	_, err = targets.gameTarget(ctx, at("missing"), "jp", true, accountdata.ExposureProfile)
	testutil.RequireUserError(t, err, usererror.CodeNotFound, "binding.target_not_bound")

	target, err = targets.gameTarget(ctx, userQueryParams{Mode: "uid", PJSKUserID: "123"}, "jp", true, accountdata.ExposureProfile)
	if err != nil || target.PJSKUserID != "123" || !target.UIDVisible || target.Binding != nil {
		t.Fatalf("uid target = %+v, %v", target, err)
	}
	if _, err := targets.gameTarget(ctx, userQueryParams{Mode: "other"}, "jp", true, accountdata.ExposureProfile); err == nil {
		t.Fatal("unknown mode accepted")
	}
}

func TestTargetResolverBindingFallbackOrder(t *testing.T) {
	ctx := t.Context()
	noSuite := &accountdata.ResolvedBinding{PJSKUserID: "1", Server: "jp"}
	withSuite := &accountdata.ResolvedBinding{PJSKUserID: "2", Server: "jp", SuiteVisible: true}
	boom := errors.New("boom")

	targets, fake := newFakeTargets(map[string]fakeBindingResult{
		"a/" + accountdata.GlobalDefaultBindingScope: {hid: 1, binding: noSuite},
		"a/jp": {hid: 2, binding: withSuite},
	})
	// The global default is tried first and kept when it is valid.
	hid, binding, err := targets.bindingWithFallback(ctx, "qq", "a", "jp", false, bindingResolutionOptions{})
	if err != nil || hid != 1 || binding != noSuite || !slices.Equal(fake.calls, []string{"a/" + accountdata.GlobalDefaultBindingScope}) {
		t.Fatalf("plain fallback = %d, %+v, %v, calls %v", hid, binding, err, fake.calls)
	}
	// RequireSuite moves on to the regional binding with suite data.
	fake.calls = nil
	hid, binding, err = targets.bindingWithFallback(ctx, "qq", "a", "jp", false, bindingResolutionOptions{RequireSuite: true})
	if err != nil || hid != 2 || binding != withSuite || len(fake.calls) != 2 {
		t.Fatalf("suite fallback = %d, %+v, %v, calls %v", hid, binding, err, fake.calls)
	}
	// An explicit region only looks at that region.
	fake.calls = nil
	if _, _, err = targets.bindingWithFallback(ctx, "qq", "a", "jp", true, bindingResolutionOptions{}); err != nil || !slices.Equal(fake.calls, []string{"a/jp"}) {
		t.Fatalf("explicit lookup = %v, calls %v", err, fake.calls)
	}
	// Candidates that all miss the private data return the best binding.
	targets, _ = newFakeTargets(map[string]fakeBindingResult{"b/jp": {hid: 3, binding: noSuite}})
	if hid, binding, err = targets.bindingWithFallback(ctx, "qq", "b", "jp", false, bindingResolutionOptions{RequireSuite: true}); err != nil || hid != 3 || binding != noSuite {
		t.Fatalf("invalid-only fallback = %d, %+v, %v", hid, binding, err)
	}
	// An unexpected error wins over a missing binding.
	targets, _ = newFakeTargets(map[string]fakeBindingResult{"c/jp": {err: boom}})
	if _, _, err = targets.bindingWithFallback(ctx, "qq", "c", "jp", false, bindingResolutionOptions{}); !errors.Is(err, boom) {
		t.Fatalf("unexpected error = %v", err)
	}
	// No binding anywhere is ErrNoBinding.
	if _, _, err = targets.bindingWithFallback(ctx, "qq", "nobody", "jp", false, bindingResolutionOptions{}); !errors.Is(err, accountdata.ErrNoBinding) {
		t.Fatalf("missing binding error = %v", err)
	}
	// A selector uses only the selector lookup.
	targets, fake = newFakeTargets(map[string]fakeBindingResult{"d/jp/u1": {hid: 4, binding: withSuite}})
	if hid, _, err = targets.bindingWithFallback(ctx, "qq", "d", "jp", true, bindingResolutionOptions{Selector: "u1"}); err != nil || hid != 4 || !slices.Equal(fake.calls, []string{"d/jp/u1"}) {
		t.Fatalf("selector lookup = %d, %v, calls %v", hid, err, fake.calls)
	}
	// An incomplete requester resolves nothing without a lookup.
	fake.calls = nil
	if hid, binding, err = targets.bindingWithFallback(ctx, "", "d", "jp", false, bindingResolutionOptions{}); hid != 0 || binding != nil || err != nil || len(fake.calls) != 0 {
		t.Fatalf("incomplete requester = %d, %+v, %v", hid, binding, err)
	}
}

func TestTargetResolverRegionFromDefaultBinding(t *testing.T) {
	ctx := t.Context()
	targets, _ := newFakeTargets(map[string]fakeBindingResult{
		"tw/" + accountdata.GlobalDefaultBindingScope:    {hid: 1, binding: &accountdata.ResolvedBinding{Server: "TW"}},
		"blank/" + accountdata.GlobalDefaultBindingScope: {hid: 2, binding: &accountdata.ResolvedBinding{Server: " "}},
		"err/" + accountdata.GlobalDefaultBindingScope:   {hid: 3, binding: &accountdata.ResolvedBinding{Server: "tw"}, err: errors.New("boom")},
	})
	request := func(user string, explicit bool) *CommandRequest {
		return &CommandRequest{Region: "jp", RegionExplicit: explicit, RequesterPlatform: "qq", RequesterUserID: user}
	}
	for _, tc := range []struct {
		req  *CommandRequest
		want string
	}{
		{request("tw", false), "tw"},
		{request("tw", true), "jp"},
		{request("blank", false), "jp"},
		{request("err", false), "jp"},
		{request("nobody", false), "jp"},
		{&CommandRequest{Region: "jp", RequesterPlatform: "qq"}, "jp"},
	} {
		if got := targets.regionFromDefaultBinding(ctx, tc.req); got != tc.want {
			t.Fatalf("regionFromDefaultBinding(%+v) = %q, want %q", tc.req, got, tc.want)
		}
	}
}

// The request context reaches the target resolver through its services:
// GetBinding and GetSelfTarget share one lookup.
func TestRequestContextResolvesBindingThroughTargets(t *testing.T) {
	binding := &accountdata.ResolvedBinding{PJSKUserID: "77", Server: "jp", Visibility: accountdata.UniformVisibility(true)}
	targets, fake := newFakeTargets(map[string]fakeBindingResult{
		"42/" + accountdata.GlobalDefaultBindingScope: {hid: 5, binding: binding},
	})
	services := unconfiguredRequestServices()
	services.targets = targets
	rc := newTestRequestContext(t.Context(), &CommandRequest{Region: "jp"}, withTestServices(services), withTestRequester("qq", "42"))
	if got, hid := rc.GetBinding(); got != binding || hid != 5 {
		t.Fatalf("GetBinding = %+v, %d", got, hid)
	}
	if target := rc.GetSelfTarget(); target == nil || target.PJSKUserID != "77" || target.HarukiUserID != 5 {
		t.Fatalf("GetSelfTarget = %+v", target)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("binding lookups = %v", fake.calls)
	}
	if rc.tempBindingNotice() {
		t.Fatal("temp notice without the temp profile")
	}
	targets.tempNotice = true
	if !rc.tempBindingNotice() {
		t.Fatal("temp notice must follow the target resolver")
	}
}
