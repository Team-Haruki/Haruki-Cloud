package handler

import (
	"context"
	"strings"
	"testing"

	"haruki-cloud/internal/onebot11"

	renderregion "haruki-cloud/internal/pjsk/region"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	renderassets "haruki-cloud/internal/pjsk/render/assets"
	rendermusic "haruki-cloud/internal/pjsk/render/music"
	rendersnapshot "haruki-cloud/internal/pjsk/render/snapshot"
)

// testRequestOption customizes a RequestContext built by
// newTestRequestContext.
type testRequestOption func(*RequestContext)

// withTestServices sets the request services (default: unconfigured).
func withTestServices(services *requestServices) testRequestOption {
	return func(rc *RequestContext) { rc.services = services }
}

// withTestAssets sets the request-bound asset helper.
func withTestAssets(assets *renderassets.AssetHelper) testRequestOption {
	return func(rc *RequestContext) { rc.assets = assets }
}

// withTestMusic sets the request-bound music controller.
func withTestMusic(music *rendermusic.Controller) testRequestOption {
	return func(rc *RequestContext) { rc.music = music }
}

// withTestRequester sets the requester platform and user ID.
func withTestRequester(platform, userID string) testRequestOption {
	return func(rc *RequestContext) {
		rc.Platform = strings.TrimSpace(platform)
		rc.PlatformUserID = strings.TrimSpace(userID)
		if rc.Cmd != nil {
			rc.Cmd.RequesterPlatform = platform
			rc.Cmd.RequesterUserID = userID
		}
	}
}

// newTestRequestContext builds a RequestContext for family and service unit
// tests without an App: region and requester come from cmd as in
// Runtime.NewRequestContext, services default to the unconfigured ones and
// opts inject fakes.
func newTestRequestContext(ctx context.Context, cmd *CommandRequest, opts ...testRequestOption) *RequestContext {
	if cmd == nil {
		cmd = &CommandRequest{}
	}
	regionStr := regionWithDefault(cmd.Region)
	rc := &RequestContext{
		Ctx:            ctx,
		Cmd:            cmd,
		RegionStr:      regionStr,
		Region:         renderregion.Normalize(regionStr),
		Platform:       strings.TrimSpace(cmd.RequesterPlatform),
		PlatformUserID: strings.TrimSpace(cmd.RequesterUserID),
		services:       unconfiguredRequestServices(),
	}
	for _, opt := range opts {
		opt(rc)
	}
	return rc
}

func TestNewTestRequestContextOptions(t *testing.T) {
	services := &requestServices{}
	assets := &renderassets.AssetHelper{}
	music := &rendermusic.Controller{}
	rc := newTestRequestContext(t.Context(), &CommandRequest{Region: "en"},
		withTestServices(services), withTestAssets(assets), withTestMusic(music), withTestRequester("qq", " 42 "))
	if rc.svc() != services || rc.Assets() != assets || rc.Music() != music {
		t.Fatal("options were not applied")
	}
	if rc.RegionStr != "en" || rc.Platform != "qq" || rc.PlatformUserID != "42" || rc.Cmd.RequesterUserID != " 42 " {
		t.Fatalf("request context = %+v", rc)
	}
	if plain := newTestRequestContext(t.Context(), nil); plain.svc() == nil || plain.Cmd == nil || plain.RegionStr != DefaultRegionStr {
		t.Fatalf("default request context = %+v", plain)
	}
}

// withAppServices gives a RequestContext literal that still carries the
// transitional App the request services NewRuntime(rc.App) wires, and the
// App's asset helper and music controller as the request-bound ones when
// the literal sets none. It returns rc. Build rc after the App is complete:
// later App changes do not reach the services.
func withAppServices(rc *RequestContext) *RequestContext {
	rt := NewRuntime(rc.App)
	rc.services = rt.services
	if rc.assets == nil {
		rc.assets = rt.assets
	}
	if rc.music == nil {
		rc.music = rt.music
	}
	return rc
}

// appServices is the request services NewRuntime wires from app, for tests
// that call a service or a helper taking the services directly.
func appServices(app *renderapp.App) *requestServices {
	return NewRuntime(app).services
}

// appFamilies is the command families NewRuntime wires from app, for tests
// that call a family executor directly with a request context they build
// themselves. Build it after the App is complete.
func appFamilies(app *renderapp.App) *commandFamilies {
	return NewRuntime(app).families
}

// appCharacters is the character resolver NewRuntime wires from app.
func appCharacters(app *renderapp.App) *characterResolver {
	return appServices(app).characters
}

// snapshotProvidersFunc is a snapshotProviderSource fake: tests install it
// as rt.services.snapshots.providers (or rc.svc().snapshots.providers) to
// replace the request snapshot chain.
type snapshotProvidersFunc func(*renderassets.AssetHelper) rendersnapshot.HarukiSnapshotProvider

func (f snapshotProvidersFunc) For(assetHelper *renderassets.AssetHelper) rendersnapshot.HarukiSnapshotProvider {
	return f(assetHelper)
}

// fixedSnapshotProviders is a snapshotProviderSource that always returns
// provider, ignoring the request assets.
func fixedSnapshotProviders(provider rendersnapshot.HarukiSnapshotProvider) snapshotProviderSource {
	return snapshotProvidersFunc(func(*renderassets.AssetHelper) rendersnapshot.HarukiSnapshotProvider { return provider })
}

// runMysekai builds a request context on rt for cmd and runs the MySekai
// family executor on it, as the MySekai registry entries do.
func runMysekai(rt *Runtime, ctx context.Context, cmd *CommandRequest) (onebot11.Message, error) {
	return rt.families.mysekai.executeMysekai(rt.NewRequestContext(ctx, cmd))
}

// mysekaiResolverForTest resolves MySekai render contexts through the
// MySekai data, request services and asset helper of one runtime.
type mysekaiResolverForTest struct{ rt *Runtime }

// appMysekaiResolver is the MySekai render context resolution NewRuntime
// wires from app. Build it after the App is complete.
func appMysekaiResolver(app *renderapp.App) mysekaiResolverForTest {
	return mysekaiResolverForTest{rt: NewRuntime(app)}
}

func (r mysekaiResolverForTest) resolveRenderContext(ctx context.Context, params userQueryParams, regionStr string, regionExplicit bool) (mySekaiRenderContext, error) {
	return r.rt.families.mysekai.data.resolveRenderContext(ctx, r.rt.services, r.rt.assets, params, regionStr, regionExplicit)
}

func (r mysekaiResolverForTest) resolveRenderContextWithOptions(ctx context.Context, params userQueryParams, regionStr string, regionExplicit bool, opts mySekaiRenderContextOptions) (mySekaiRenderContext, error) {
	return r.rt.families.mysekai.data.resolveRenderContextWithOptions(ctx, r.rt.services, r.rt.assets, params, regionStr, regionExplicit, opts)
}

// runDeck builds a request context on rt for cmd and runs the deck family
// executor on it, as the deck registry entries do.
func runDeck(rt *Runtime, ctx context.Context, cmd *CommandRequest) (onebot11.Message, error) {
	return rt.families.deck.executeDeck(rt.NewRequestContext(ctx, cmd))
}

// runEvent builds a request context on rt for cmd and runs the event family
// executor on it, as the event registry entries do.
func runEvent(rt *Runtime, ctx context.Context, cmd *CommandRequest) (onebot11.Message, error) {
	return rt.families.event.executeEvent(rt.NewRequestContext(ctx, cmd))
}
