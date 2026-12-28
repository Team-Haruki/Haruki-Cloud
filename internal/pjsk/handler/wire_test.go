package handler

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	harukiConfig "haruki-cloud/config"
	pjskenttest "haruki-cloud/database/pjsk/enttest"
	pjskschema "haruki-cloud/ent/pjsk/schema"
	"haruki-cloud/internal/core/urlhost"
	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/accountdata"
	pjskalias "haruki-cloud/internal/pjsk/alias"
	"haruki-cloud/internal/pjsk/drawing"
	"haruki-cloud/internal/pjsk/parser"
	renderregion "haruki-cloud/internal/pjsk/region"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	renderassets "haruki-cloud/internal/pjsk/render/assets"
	rendercard "haruki-cloud/internal/pjsk/render/card"
	rendercostume "haruki-cloud/internal/pjsk/render/costume"
	renderdeck "haruki-cloud/internal/pjsk/render/deck"
	rendereducation "haruki-cloud/internal/pjsk/render/education"
	renderevent "haruki-cloud/internal/pjsk/render/event"
	rendergacha "haruki-cloud/internal/pjsk/render/gacha"
	renderinventory "haruki-cloud/internal/pjsk/render/inventory"
	rendermisc "haruki-cloud/internal/pjsk/render/misc"
	rendermusic "haruki-cloud/internal/pjsk/render/music"
	renderprofile "haruki-cloud/internal/pjsk/render/profile"
	renderprovider "haruki-cloud/internal/pjsk/render/provider"
	renderscore "haruki-cloud/internal/pjsk/render/score"
	rendersk "haruki-cloud/internal/pjsk/render/sk"
	renderstamp "haruki-cloud/internal/pjsk/render/stamp"
	rendervlive "haruki-cloud/internal/pjsk/render/vlive"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/internal/testutil"
	"haruki-cloud/utils/censor"
	"haruki-cloud/utils/imagecache"
)

// handlerPkgPath is the import path of this package, used to decide which
// struct types the wiring walk recurses into.
var handlerPkgPath = reflect.TypeFor[Runtime]().PkgPath()

// wiringField is one field reached by walkRuntimeWiring.
type wiringField struct {
	path  string
	value reflect.Value
}

// walkRuntimeWiring lists every field of rt, recursing through pointers to
// structs (and embedded structs) declared in package handler.
func walkRuntimeWiring(rt *Runtime) []wiringField {
	var fields []wiringField
	seen := map[uintptr]bool{}
	var walk func(path string, v reflect.Value)
	walk = func(path string, v reflect.Value) {
		if v.Kind() == reflect.Pointer {
			if v.IsNil() || v.Type().Elem().Kind() != reflect.Struct || v.Type().Elem().PkgPath() != handlerPkgPath {
				return
			}
			if seen[v.Pointer()] {
				return
			}
			seen[v.Pointer()] = true
			v = v.Elem()
		}
		if v.Kind() != reflect.Struct || v.Type().PkgPath() != handlerPkgPath {
			return
		}
		for i := range v.NumField() {
			field := v.Type().Field(i)
			value := v.Field(i)
			fieldPath := path + "." + field.Name
			fields = append(fields, wiringField{path: fieldPath, value: value})
			walk(fieldPath, value)
		}
	}
	walk("Runtime", reflect.ValueOf(rt))
	return fields
}

// requireRuntimeWiring checks the nil convention of wire.go: no interface
// field is an untyped nil (a typed nil keeps the nil-receiver behaviour,
// an untyped one panics), and every has* flag is false for an App that
// leaves the dependency unset.
func requireRuntimeWiring(t *testing.T, name string, rt *Runtime, wantHas map[string]bool) {
	t.Helper()
	if rt == nil {
		t.Fatalf("%s: NewRuntime returned nil", name)
	}
	fields := walkRuntimeWiring(rt)
	byPath := make(map[string]reflect.Value, len(fields))
	for _, field := range fields {
		byPath[field.path] = field.value
	}
	seenPassThrough := map[string]bool{}
	for _, field := range fields {
		_, passThrough := nilablePassThroughFields[field.path]
		if passThrough {
			seenPassThrough[field.path] = true
		}
		guard, guarded := guardedNilableFields[field.path]
		switch {
		case field.value.Kind() == reflect.Interface && field.value.IsNil() && guarded:
			if flag, ok := byPath[guard]; !ok || flag.Kind() != reflect.Bool {
				t.Errorf("%s: guard %s of %s is not a bool field", name, guard, field.path)
			} else if flag.Bool() {
				t.Errorf("%s: %s is an untyped nil interface although %s is true", name, field.path, guard)
			}
		case field.value.Kind() == reflect.Interface && field.value.IsNil() && !passThrough:
			t.Errorf("%s: %s is an untyped nil interface", name, field.path)
		case field.value.Kind() == reflect.Bool && strings.HasPrefix(field.path[strings.LastIndex(field.path, ".")+1:], "has"):
			if got := field.value.Bool(); got != wantHas[field.path] {
				t.Errorf("%s: %s = %t, want %t", name, field.path, got, wantHas[field.path])
			}
		}
	}
	for path := range nilablePassThroughFields {
		if !seenPassThrough[path] {
			t.Errorf("%s: stale nilable pass-through field %s", name, path)
		}
	}
	for path := range guardedNilableFields {
		if _, ok := byPath[path]; !ok {
			t.Errorf("%s: stale guarded nilable field %s", name, path)
		}
	}
}

// nilablePassThroughFields are interface fields that hold an App value the
// handler never calls: it hands them on unchanged, and a nil value is a
// documented "none" that every consumer checks. They may be untyped nil.
var nilablePassThroughFields = map[string]string{
	"Runtime.services.snapshots.framePreferences": "App.FramePreferences, passed to snapshot.Service.WithPlayerFrames, which skips a nil Preferences",
}

// guardedNilableFields are interface fields that take an App field that is
// itself an interface: unset, it stays an untyped nil (there is no concrete
// nil receiver to inherit), and request code checks the paired has* flag
// before every call. Such a field may be nil only while its guard is false.
var guardedNilableFields = map[string]string{
	"Runtime.families.mysekai.data.payloads": "Runtime.families.mysekai.data.hasPayloads",
}

func TestNewRuntimeWiringNilConvention(t *testing.T) {
	for _, tt := range []struct {
		name string
		app  *renderapp.App
	}{
		{name: "nil app", app: nil},
		{name: "empty app", app: &renderapp.App{}},
	} {
		rt := NewRuntime(tt.app)
		requireRuntimeWiring(t, tt.name, rt, nil)
		if rt.configured != (tt.app != nil) {
			t.Errorf("%s: configured = %t", tt.name, rt.configured)
		}
		if rt.services == nil || rt.families == nil || rt.forceLimiter == nil {
			t.Errorf("%s: runtime is missing its services, families or limiter", tt.name)
		}
	}
}

// A populated App wires its ban service, image cache, hosts, asset reader,
// Drawing client, CN allowlist and costume controller into the services and
// families, and sets the matching has* flags.
func TestNewRuntimeWiresEdgeServicesAndCostume(t *testing.T) {
	bans := &accountdata.BanService{}
	imageCache := imagecache.New("https://ic.example", t.TempDir())
	t.Cleanup(func() { _ = imageCache.Close() })
	drawingClient := drawing.NewHarukiDrawingClient("http://drawing.invalid")
	imageHosts := urlhost.Single("https://ic.example")
	assetHosts := urlhost.Single("https://assets.example")
	reader := renderassets.NewAssetReader(nil, nil)
	costumes := rendercostume.NewController(nil, nil, nil)
	allow := []harukiConfig.MySekaiCNWhitelistEntry{{Platform: "qq", GroupID: "1"}}
	app := &renderapp.App{
		BanChecker:  bans,
		ImageCache:  imageCache,
		Drawing:     drawingClient,
		ImageHosts:  imageHosts,
		AssetHosts:  assetHosts,
		AssetReader: reader,
		Costumes:    costumes,
		Config:      renderapp.Config{AllowCNMySekai: allow},
	}
	rt := NewRuntime(app)
	requireRuntimeWiring(t, "populated app", rt, map[string]bool{
		"Runtime.services.images.hasStore":         true,
		"Runtime.families.moderation.hasModerator": true,
	})

	services := rt.services
	images := services.images
	if !images.configured || images.store != imageStore(imageCache) || images.imageHosts != imageHosts || images.assetHosts != assetHosts || images.assetReader != reader {
		t.Fatalf("images = %+v", images)
	}
	if services.help.drawing != drawingClient || services.help.images != images {
		t.Fatalf("help = %+v", services.help)
	}
	if services.bans != banChecker(bans) || services.mysekaiGate.attempts != cnAttemptRecorder(bans) || len(services.mysekaiGate.allowCN) != 1 {
		t.Fatalf("bans = %v, gate = %+v", services.bans, services.mysekaiGate)
	}
	if rt.families.moderation.moderator != globalModerator(bans) {
		t.Fatalf("moderation family = %+v", rt.families.moderation)
	}
	if rt.families.costume == nil || rt.families.costume.costumes != costumes {
		t.Fatalf("costume family = %+v", rt.families.costume)
	}

	unconfigured := NewRuntime(nil).services.images
	if unconfigured.configured || unconfigured.hasStore {
		t.Fatalf("unconfigured images = %+v", unconfigured)
	}
}

// An App with the pjsk database, binding service and SekaiAPI client wires
// the account services: preferences, targets and the profile fetcher.
func TestNewRuntimeWiresAccountServices(t *testing.T) {
	db := pjskenttest.Open(t, "sqlite3", fmt.Sprintf("file:handler_wire_account_%d?mode=memory&cache=shared&_fk=1", time.Now().UnixNano()))
	t.Cleanup(func() { _ = db.Close() })
	bindings := newHandlerTestBindingService(t)
	client := sekaiapi.NewSekaiAPIClient(&harukiConfig.SekaiAPIConfig{BaseURL: "http://sekai.invalid"})
	cache := sekaiapi.NewProfileCache(sekaiapi.ProfileCacheConfig{TTL: time.Minute})
	app := &renderapp.App{
		PJSK:          db,
		Bindings:      bindings,
		SekaiAPI:      client,
		SekaiProfiles: cache,
		Config:        renderapp.Config{TempProfile: true},
	}
	rt := NewRuntime(app)
	requireRuntimeWiring(t, "account app", rt, map[string]bool{
		"Runtime.services.prefs.hasBindings":   true,
		"Runtime.services.prefs.hasSettings":   true,
		"Runtime.services.targets.hasBindings": true,
		"Runtime.families.profile.hasSekaiAPI": true,
	})
	services := rt.services
	if services.prefs.bindings != preferenceBindings(bindings) || services.targets.bindings != bindingLookup(bindings) {
		t.Fatalf("bindings = %v, %v", services.prefs.bindings, services.targets.bindings)
	}
	if _, ok := services.prefs.settings.(*accountdata.UserSettingsStore); !ok {
		t.Fatalf("settings = %T", services.prefs.settings)
	}
	if !services.targets.tempNotice {
		t.Fatal("targets must carry the temp profile")
	}
	if services.sekaiProfiles.client != client || services.sekaiProfiles.cache != cache {
		t.Fatalf("sekai profiles = %+v", services.sekaiProfiles)
	}
	if err := accountdata.UpsertUserSettings(t.Context(), db, 1, &pjskschema.UserSettings{TimeZone: "Asia/Tokyo"}); err != nil {
		t.Fatal(err)
	}
	if got := services.prefs.timeZone(t.Context(), 1); got != "Asia/Tokyo" {
		t.Fatalf("wired settings store time zone = %q", got)
	}

	// Without the App fields the typed-nil services keep their nil
	// behaviour.
	empty := NewRuntime(&renderapp.App{}).services
	if _, err := empty.sekaiProfiles.fetch(t.Context(), "jp", "1"); !errors.Is(err, sekaiapi.ErrClientNotConfigured) {
		t.Fatalf("unconfigured profile fetch error = %v", err)
	}
	if _, err := empty.prefs.settings.Get(t.Context(), 1); err == nil {
		t.Fatal("an unset pjsk database must fail settings reads")
	}
}

func TestNewRuntimeCopiesAppSettings(t *testing.T) {
	assets := &renderassets.AssetHelper{}
	music := &rendermusic.Controller{}
	app := &renderapp.App{
		Assets: assets,
		Music:  music,
		Config: renderapp.Config{DrawingForceCooldown: 3 * time.Second, TempProfile: true},
	}
	rt := NewRuntime(app)
	if rt.assets != assets || rt.music != music {
		t.Fatal("NewRuntime did not keep the App's assets and music")
	}
	if rt.forceCooldown != 3*time.Second || !rt.tempNotice {
		t.Fatalf("forceCooldown = %v, tempNotice = %t", rt.forceCooldown, rt.tempNotice)
	}
}

// NewRequestContext rebinds assets and music once per request.
func TestRuntimeNewRequestContextRebindsAssetsAndMusicOnce(t *testing.T) {
	app := &renderapp.App{Assets: &renderassets.AssetHelper{}, Music: &rendermusic.Controller{}}
	rt := NewRuntime(app)
	rc := rt.NewRequestContext(t.Context(), &CommandRequest{Region: "jp"})
	if rc.Assets() == nil || rc.Assets() == app.Assets || rc.Music() == nil || rc.Music() == app.Music {
		t.Fatal("request context must hold request-bound assets and music")
	}
	if rc.svc() != rt.services {
		t.Fatal("request context must use the runtime services")
	}

	unconfigured := NewRuntime(nil).NewRequestContext(t.Context(), &CommandRequest{})
	if unconfigured.Assets() != nil || unconfigured.Music() != nil || unconfigured.svc().snapshots.isConfigured() {
		t.Fatal("an unconfigured runtime must not bind assets or music")
	}
	var nilRC *RequestContext
	if nilRC.Assets() != nil || nilRC.Music() != nil {
		t.Fatal("nil request context accessors must return nil")
	}
	if nilRC.svc() == nil || (&RequestContext{}).svc() == nil {
		t.Fatal("svc must fall back to unconfigured services")
	}
}

// A nil *Runtime behaves like an unconfigured one.
func TestNilRuntimeBehavesUnconfigured(t *testing.T) {
	var rt *Runtime
	ctx := context.Background()
	if _, _, err := rt.prepare(ctx, &CommandRequest{}); err == nil || !strings.Contains(err.Error(), "nil render app") {
		t.Fatalf("nil runtime prepare error = %v", err)
	}
	message, err := rt.Execute(ctx, &CommandRequest{IsHelp: true, CommandPath: "generic"})
	if err != nil || len(message) != 1 || message[0].Type != onebot11.TypeText {
		t.Fatalf("nil runtime help = %+v, %v", message, err)
	}
	if reply, banned := rt.RequesterBanReply(ctx, "qq", "1", parser.ModuleMysekai); banned || reply != nil {
		t.Fatal("nil runtime must not ban")
	}
	if rt.MySekaiRegionAllowed("qq", "1", "1", "cn") || !rt.MySekaiRegionPolicy()("qq", "1", "1", "jp") {
		t.Fatal("nil runtime must refuse CN only")
	}
	if msg := rt.RejectCNMySekaiReply(ctx, "qq", "1"); len(msg) != 1 {
		t.Fatalf("nil runtime CN reply = %+v", msg)
	}
	if rc := rt.NewRequestContext(ctx, &CommandRequest{}); rc == nil || rc.Assets() != nil || rc.svc().snapshots.isConfigured() {
		t.Fatalf("nil runtime request context = %+v", rc)
	}
}

// The force limiter belongs to the runtime: requests through one runtime
// share the cooldown, another runtime has its own.
func TestRuntimeForceLimiterIsPerRuntime(t *testing.T) {
	forced := func() *CommandRequest {
		return &CommandRequest{IsForce: true, RequesterPlatform: "qq", RequesterUserID: "1", CommandPath: "music/detail", Region: "jp", RegionExplicit: true}
	}
	rt := NewRuntime(&renderapp.App{Config: renderapp.Config{DrawingForceCooldown: time.Hour}})
	first, _, err := rt.prepare(t.Context(), forced())
	if err != nil || !drawing.ForceRenderFrom(first.Context) {
		t.Fatalf("first forced request: err = %v", err)
	}
	second, _, err := rt.prepare(t.Context(), forced())
	if err != nil || drawing.ForceRenderFrom(second.Context) {
		t.Fatalf("second forced request within the cooldown: err = %v", err)
	}
	other, _, err := NewRuntime(&renderapp.App{}).prepare(t.Context(), forced())
	if err != nil || !drawing.ForceRenderFrom(other.Context) {
		t.Fatalf("another runtime shares the limiter: err = %v", err)
	}
}

func TestBindFamilyRejectsMissingRuntime(t *testing.T) {
	type family struct{ name string }
	bound := bindFamily(HarukiSekaiCommandHandler{}, func(*commandFamilies) *family { return &family{name: "f"} },
		func(f *family, rc *RequestContext) (onebot11.Message, error) {
			return onebot11.Message{onebot11.Text(f.name + rc.Cmd.Mode)}, nil
		})
	for _, runtime := range []*ExecutionRuntime{nil, {}, {Request: &RequestContext{}}} {
		if _, err := bound.executor(runtime); err == nil || err.Error() != "nil execution runtime" {
			t.Fatalf("executor(%+v) error = %v", runtime, err)
		}
	}
	rt := NewRuntime(&renderapp.App{})
	runtime, _, err := rt.prepare(t.Context(), &CommandRequest{Mode: "x", Region: "jp", RegionExplicit: true})
	if err != nil {
		t.Fatal(err)
	}
	message, err := bound.executor(runtime)
	if err != nil || len(message) != 1 {
		t.Fatalf("bound executor = %+v, %v", message, err)
	}
}

// A populated App wires the card, gacha, education, stamp, Virtual Live and
// inventory controllers, the asset hosts and the master data into their
// families; without them every family exists and holds nil controllers.
func TestNewRuntimeWiresSimpleFamilies(t *testing.T) {
	cards := rendercard.NewController(nil, nil, nil, nil)
	gachas := rendergacha.NewController(nil, nil, nil)
	edu := rendereducation.NewController(nil, nil, nil, renderregion.JP)
	stamps := renderstamp.NewController(nil, nil, nil)
	vlives := rendervlive.NewController(nil, renderregion.JP)
	inventory := &renderinventory.Controller{}
	assetHosts := urlhost.Single("https://assets.example")
	jp := renderprovider.NewLocalProvider(t.TempDir(), renderregion.JP)
	app := &renderapp.App{
		Cards:      cards,
		Gachas:     gachas,
		Edu:        edu,
		Stamps:     stamps,
		VLive:      vlives,
		Inventory:  inventory,
		AssetHosts: assetHosts,
		Providers:  map[renderregion.Value]renderprovider.MasterDataProvider{renderregion.JP: jp},
	}
	rt := NewRuntime(app)
	requireRuntimeWiring(t, "simple families app", rt, nil)
	families := rt.families
	if families.card.cards != cards || families.gacha.gachas != gachas || families.education.edu != edu || families.vlive.vlive != vlives {
		t.Fatalf("families = %+v", families)
	}
	if families.stamp.stamps != stamps || families.stamp.assetHosts != assetHosts {
		t.Fatalf("stamp family = %+v", families.stamp)
	}
	if families.inventory.inventory != inventory || families.inventory.masterdata.ForRegion(renderregion.JP) != jp {
		t.Fatalf("inventory family = %+v", families.inventory)
	}

	for _, empty := range []*Runtime{NewRuntime(nil), NewRuntime(&renderapp.App{})} {
		fs := empty.families
		if fs.card == nil || fs.gacha == nil || fs.education == nil || fs.stamp == nil || fs.vlive == nil || fs.inventory == nil {
			t.Fatalf("unconfigured families = %+v", fs)
		}
		if fs.card.cards != nil || fs.gacha.gachas != nil || fs.education.edu != nil || fs.stamp.stamps != nil ||
			fs.stamp.assetHosts != nil || fs.vlive.vlive != nil || fs.inventory.inventory != nil || fs.inventory.masterdata.ForRegion(renderregion.JP) != nil {
			t.Fatalf("unconfigured families hold dependencies: %+v", fs)
		}
	}
}

// A populated App wires the score and misc controllers, the alias service
// and the master data into the score, alias and misc families; without them
// every family exists, holds nil dependencies and the moderation family
// keeps the typed-nil ban service.
func TestNewRuntimeWiresMusicScoreAliasMiscAndModerationFamilies(t *testing.T) {
	score := renderscore.NewController(nil)
	misc := rendermisc.NewController(nil)
	aliasService := pjskalias.NewService(nil, nil, nil)
	jp := renderprovider.NewLocalProvider(t.TempDir(), renderregion.JP)
	app := &renderapp.App{
		Score:     score,
		Misc:      misc,
		Aliases:   aliasService,
		Providers: map[renderregion.Value]renderprovider.MasterDataProvider{renderregion.JP: jp},
	}
	rt := NewRuntime(app)
	requireRuntimeWiring(t, "music score alias misc app", rt, nil)
	families := rt.families
	if families.music == nil || families.score.score != score {
		t.Fatalf("music/score families = %+v, %+v", families.music, families.score)
	}
	if families.alias.aliases != aliasService || families.alias.misc != misc {
		t.Fatalf("alias family = %+v", families.alias)
	}
	if families.misc.misc != misc || families.misc.aliases != aliasService || families.misc.masterdata.ForRegion(renderregion.JP) != jp {
		t.Fatalf("misc family = %+v", families.misc)
	}

	for _, empty := range []*Runtime{NewRuntime(nil), NewRuntime(&renderapp.App{})} {
		fs := empty.families
		if fs.music == nil || fs.score == nil || fs.alias == nil || fs.misc == nil || fs.moderation == nil {
			t.Fatalf("unconfigured families = %+v", fs)
		}
		if fs.score.score != nil || fs.alias.aliases != nil || fs.alias.misc != nil || fs.misc.misc != nil ||
			fs.misc.aliases != nil || len(fs.misc.masterdata.Ordered()) != 0 {
			t.Fatalf("unconfigured families hold dependencies: %+v", fs)
		}
		if fs.moderation.hasModerator || fs.moderation.moderator.IsAdmin("qq", "1") {
			t.Fatalf("unconfigured moderation family = %+v", fs.moderation)
		}
		if err := fs.moderation.moderator.Back(t.Context(), "qq", "1"); err == nil {
			t.Fatal("an unset ban service must refuse back")
		}
	}
}

// A populated App wires the binding service, censor, Toolbox client, profile
// controller and Drawing client into the profile family and sets hasCensor
// and hasSekaiAPI; without them the family keeps the typed-nil censor and
// Toolbox client and reports them unset.
func TestNewRuntimeWiresProfileFamily(t *testing.T) {
	bindings := newHandlerTestBindingService(t)
	censorService := &censor.Service{}
	toolbox := sekaiapi.NewToolboxClient(&harukiConfig.ToolboxConfig{BaseURL: "http://toolbox.invalid"})
	drawingClient := drawing.NewHarukiDrawingClient("http://drawing.invalid")
	profiles := renderprofile.NewController(nil, drawingClient, nil, nil)
	app := &renderapp.App{
		Bindings: bindings,
		Censor:   censorService,
		Toolbox:  toolbox,
		Profiles: profiles,
		Drawing:  drawingClient,
		SekaiAPI: sekaiapi.NewSekaiAPIClient(&harukiConfig.SekaiAPIConfig{BaseURL: "http://sekai.invalid"}),
	}
	rt := NewRuntime(app)
	requireRuntimeWiring(t, "profile app", rt, map[string]bool{
		"Runtime.services.prefs.hasBindings":   true,
		"Runtime.services.targets.hasBindings": true,
		"Runtime.families.profile.hasCensor":   true,
		"Runtime.families.profile.hasSekaiAPI": true,
	})
	family := rt.families.profile
	if !family.configured || family.bindings != bindings || family.censor != nameCensor(censorService) ||
		family.toolbox != uploadTimeReader(toolbox) || family.profiles != profiles || family.drawing != drawingClient {
		t.Fatalf("profile family = %+v", family)
	}

	for _, tt := range []struct {
		name string
		app  *renderapp.App
	}{
		{name: "nil app", app: nil},
		{name: "empty app", app: &renderapp.App{}},
	} {
		empty := NewRuntime(tt.app).families.profile
		if empty == nil || empty.configured != (tt.app != nil) || empty.bindings != nil || empty.profiles != nil || empty.drawing != nil {
			t.Fatalf("%s: profile family = %+v", tt.name, empty)
		}
		if _, ok := empty.censor.(*censor.Service); !ok {
			t.Fatalf("%s: censor = %T, want a typed-nil *censor.Service", tt.name, empty.censor)
		}
		if _, err := empty.toolbox.GetUploadTimeContext(t.Context(), "jp", sekaiapi.ToolboxDataTypeSuite, 1, "qq", "1"); !errors.Is(err, sekaiapi.ErrClientNotConfigured) {
			t.Fatalf("%s: unset Toolbox client error = %v", tt.name, err)
		}
	}
}

// A populated App wires the deck and profile controllers and the deck
// recommendation switch into the deck family, the deck controller, Drawing
// client, master data and tracker into the event planner family, and the
// event controller, master data and that same planner into the event
// family; without them every family exists and holds nil dependencies.
func TestNewRuntimeWiresDeckEventAndPlannerFamilies(t *testing.T) {
	decks := &renderdeck.Controller{}
	events := renderevent.NewController(nil, nil, nil)
	drawingClient := drawing.NewHarukiDrawingClient("http://drawing.invalid")
	profiles := renderprofile.NewController(nil, drawingClient, nil, nil)
	tracker := sekaiapi.NewTrackerClient(&harukiConfig.TrackerConfig{BaseURL: "http://tracker.invalid"})
	jp := renderprovider.NewLocalProvider(t.TempDir(), renderregion.JP)
	app := &renderapp.App{
		Decks:     decks,
		Events:    events,
		Profiles:  profiles,
		Drawing:   drawingClient,
		Tracker:   tracker,
		Providers: map[renderregion.Value]renderprovider.MasterDataProvider{renderregion.JP: jp},
		Config: renderapp.Config{DeckRecommend: renderapp.DeckRecommendConfig{
			Disable:       true,
			DisableReason: "maintenance",
		}},
	}
	rt := NewRuntime(app)
	requireRuntimeWiring(t, "deck event app", rt, nil)
	families := rt.families
	deckFamily := families.deck
	if deckFamily.decks != decks || deckFamily.profiles != profiles ||
		deckFamily.config != (deckConfig{recommendDisabled: true, disableReason: "maintenance"}) {
		t.Fatalf("deck family = %+v", deckFamily)
	}
	planner := families.eventPlanner
	if !planner.configured || planner.decks != decks || planner.drawing != drawingClient || planner.tracker != tracker ||
		planner.masterdata.Region(renderregion.JP) != jp {
		t.Fatalf("event planner family = %+v", planner)
	}
	event := families.event
	if !event.configured || event.events != events || event.planner != planner || event.masterdata.ForRegion(renderregion.JP) != jp {
		t.Fatalf("event family = %+v", event)
	}

	for _, tt := range []struct {
		name string
		app  *renderapp.App
	}{
		{name: "nil app", app: nil},
		{name: "empty app", app: &renderapp.App{}},
	} {
		fs := NewRuntime(tt.app).families
		if fs.deck == nil || fs.eventPlanner == nil || fs.event == nil || fs.event.planner != fs.eventPlanner {
			t.Fatalf("%s: families = %+v", tt.name, fs)
		}
		if fs.deck.decks != nil || fs.deck.profiles != nil || fs.deck.config != (deckConfig{}) {
			t.Fatalf("%s: deck family = %+v", tt.name, fs.deck)
		}
		if fs.eventPlanner.configured != (tt.app != nil) || fs.eventPlanner.decks != nil || fs.eventPlanner.drawing != nil ||
			fs.eventPlanner.tracker != nil || len(fs.eventPlanner.masterdata.Ordered()) != 0 {
			t.Fatalf("%s: event planner family = %+v", tt.name, fs.eventPlanner)
		}
		if fs.event.configured != (tt.app != nil) || fs.event.events != nil || len(fs.event.masterdata.Ordered()) != 0 {
			t.Fatalf("%s: event family = %+v", tt.name, fs.event)
		}
	}
}

// A populated App wires its tracker controller into the SK family; without
// it the family exists and refuses SK commands as unconfigured.
func TestNewRuntimeWiresSKFamily(t *testing.T) {
	controller := rendersk.NewController(nil)
	rt := NewRuntime(&renderapp.App{SK: controller})
	requireRuntimeWiring(t, "sk app", rt, nil)
	if rt.families.sk == nil || rt.families.sk.sk != controller {
		t.Fatalf("sk family = %+v", rt.families.sk)
	}

	for _, tt := range []struct {
		name string
		app  *renderapp.App
	}{
		{name: "nil app", app: nil},
		{name: "empty app", app: &renderapp.App{}},
	} {
		family := NewRuntime(tt.app).families.sk
		if family == nil || family.sk != nil {
			t.Fatalf("%s: sk family = %+v", tt.name, family)
		}
		_, err := family.executeSK(newTestRequestContext(t.Context(), &CommandRequest{Mode: "sk-line"}))
		if err == nil || !strings.Contains(testutil.ErrorDetail(err), "tracker controller is not configured") {
			t.Fatalf("%s: unconfigured sk error = %v", tt.name, err)
		}
	}
}
