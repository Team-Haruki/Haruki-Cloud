package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	pjskDB "haruki-cloud/database/pjsk"
	sekaiDB "haruki-cloud/database/sekai"
	"haruki-cloud/internal/core/upstream"
	"haruki-cloud/internal/core/urlhost"
	pjskalias "haruki-cloud/internal/pjsk/alias"
	"haruki-cloud/internal/pjsk/drawing"
	"haruki-cloud/internal/pjsk/meta"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/assetindex"
	"haruki-cloud/internal/pjsk/render/assets"
	"haruki-cloud/internal/pjsk/render/card"
	"haruki-cloud/internal/pjsk/render/costume"
	"haruki-cloud/internal/pjsk/render/deck"
	"haruki-cloud/internal/pjsk/render/education"
	"haruki-cloud/internal/pjsk/render/event"
	"haruki-cloud/internal/pjsk/render/gacha"
	"haruki-cloud/internal/pjsk/render/honor"
	"haruki-cloud/internal/pjsk/render/inventory"
	"haruki-cloud/internal/pjsk/render/misc"
	"haruki-cloud/internal/pjsk/render/music"
	"haruki-cloud/internal/pjsk/render/mysekai"
	"haruki-cloud/internal/pjsk/render/playerframe"
	"haruki-cloud/internal/pjsk/render/profile"
	"haruki-cloud/internal/pjsk/render/provider"
	"haruki-cloud/internal/pjsk/render/score"
	"haruki-cloud/internal/pjsk/render/sk"
	"haruki-cloud/internal/pjsk/render/snapshot"
	"haruki-cloud/internal/pjsk/render/stamp"
	"haruki-cloud/internal/pjsk/render/vlive"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/internal/pjsk/subscription"
	"haruki-cloud/internal/storage"
	"haruki-cloud/utils/imagecache"
	"haruki-cloud/utils/logger"
)

func New(sekaiClient *sekaiDB.Client, pjskClient *pjskDB.Client, cfg Config) *App {
	parent := cfg.InitContext
	if parent == nil {
		parent = context.Background()
	}
	initCtx, lifecycleCancel := context.WithCancel(parent)
	cfg.InitContext = initCtx
	normalizeAppConfig(&cfg)
	dependencies := newAppDependencies(initCtx, sekaiClient, cfg)
	assetHelper := dependencies.assets
	snapshotService := dependencies.snapshots
	staticSnapshotProvider := dependencies.staticSnapshots
	drawingClient := dependencies.drawing
	imgStore := dependencies.imageStore
	miscController := misc.NewController(drawingClient)
	localMasterdataFallback := dependencies.localMasterdataFallback
	localMasterdataDir := dependencies.localMasterdataDir
	inventoryMasterdataDir := dependencies.inventoryMasterdataDir
	inventoryController := inventory.NewController(drawingClient, assetHelper, snapshotService, cfg.DefaultRegion, inventory.MasterdataOptions{
		Sekai:    sekaiClient,
		LocalDir: inventoryMasterdataDir,
	})
	deckController := newAppDeckController(nil, nil, drawingClient, assetHelper, snapshotService, cfg)
	educationController := education.NewController(drawingClient, assetHelper, snapshotService, cfg.DefaultRegion)
	scoreController := score.NewController(drawingClient)
	skController := sk.NewControllerWithConfig(drawingClient, cfg.SKForecast)
	skController.SetTrackerIntegration(cfg.Tracker, nil, assetHelper)

	databaseControllers := configureAppDatabaseControllers(
		sekaiClient, cfg, localMasterdataFallback, localMasterdataDir, drawingClient, assetHelper,
		snapshotService, deckController, educationController, skController,
	)
	databaseControllers.setAssetReader(dependencies.assetReader)
	deckController = databaseControllers.decks
	deckController.SetMusicChartSource(music.NewChartTextSource(dependencies.assetReader))
	musicController := databaseControllers.music
	cardController := databaseControllers.cards
	costumeController := databaseControllers.costumes
	eventController := databaseControllers.events
	gachaController := databaseControllers.gachas
	honorController := databaseControllers.honors
	profileController := databaseControllers.profiles
	framePreferences := playerframe.NewToolboxPreferencesWithConfig(cfg.Toolbox, cfg.SponsorFrame)
	profileController.SetFramePreferences(framePreferences)
	if profileController != nil {
		skController.SetPlayerProfileBuilder(profileController)
	}
	stampController := databaseControllers.stamps
	vliveController := databaseControllers.virtual
	masterProvider := databaseControllers.provider
	providersByRegion := databaseControllers.providers
	mysekaiController := mysekai.NewController(drawingClient, snapshotService, cfg.DefaultRegion, assetHelper, mysekai.MasterdataOptions{
		RegistryURL:                       resolveMasterdataRegistryURL(cfg),
		Databases:                         mysekaiDatabases(providersByRegion),
		LocalDir:                          localMasterdataDir,
		AllowFallback:                     localMasterdataFallback && cfg.LocalMasterdata.AllowFallback,
		AssetReader:                       dependencies.assetReader,
		AssetHosts:                        cfg.AssetHosts,
		HousingCompetitionStatsCachePath:  cfg.MySekaiHousingCompetitionCachePath,
		HousingCompetitionCacheStore:      cfg.MySekaiHousingCompetitionCacheStore,
		HousingCompetitionStatsCacheKey:   cfg.MySekaiHousingCompetitionCacheKey,
		HousingCompetitionRefreshInterval: cfg.MySekaiHousingCompetitionRefreshInterval,
		FixtureFriendcodes:                cfg.MySekaiFixtureFriendcodes,
	})

	aliasService := cfg.Aliases
	if aliasService == nil {
		aliasService = pjskalias.NewService(sekaiClient, pjskClient, nil)
		aliasService.SetReadOnly(cfg.ReadOnly)
	}
	if musicController != nil {
		if aliasService != nil {
			musicController.SetAliasResolver(aliasService)
		}
		musicController.SetBPMIndexSource(dependencies.assetIndex, cfg.Stores.Assets)
	}
	cardNicknames := newCardNicknameRefresher(initCtx, cardController, aliasService)
	if cardNicknames != nil {
		cardNicknames.refresh(initCtx, "startup")
		aliasService.AddChangeListener(cardNicknames.onAliasChange)
	}

	if cfg.CensorService != nil {
		skController.SetCensor(cfg.CensorService)
		if profileController != nil {
			profileController.SetCensor(cfg.CensorService)
		}
	}
	accounts := newAppAccountServices(sekaiClient, assetHelper, staticSnapshotProvider, cfg)

	configureAppCachePersistence(initCtx, cfg.CachePersistenceNamespace, map[string]func(context.Context, string) error{
		"sk":      skController.ConfigureCachePersistence,
		"mysekai": mysekaiController.ConfigureCachePersistence,
	})
	skController.StartDefaultPredictWarmupContext(initCtx)

	runtime := &App{
		Sekai:                sekaiClient,
		PJSK:                 pjskClient,
		Drawing:              drawingClient,
		Assets:               assetHelper,
		MetaLoader:           cfg.MetaLoader,
		Provider:             masterProvider,
		Providers:            providersByRegion,
		Cards:                cardController,
		Costumes:             costumeController,
		Decks:                deckController,
		Edu:                  educationController,
		Events:               eventController,
		Gachas:               gachaController,
		Honors:               honorController,
		Inventory:            inventoryController,
		Misc:                 miscController,
		MySekai:              mysekaiController,
		Music:                musicController,
		Aliases:              aliasService,
		Profiles:             profileController,
		FrameOverrides:       playerframe.NewOverrides(cfg.PlayerFrameOverrides),
		FramePreferences:     framePreferences,
		Score:                scoreController,
		SK:                   skController,
		Stamps:               stampController,
		VLive:                vliveController,
		Bindings:             cfg.Bindings,
		BanChecker:           cfg.BanChecker,
		Snapshots:            accounts.snapshots,
		MySekaiPayloads:      accounts.mySekaiPayloads,
		PrivateDataCache:     accounts.privateDataCache,
		BuiltSnapshotCache:   accounts.builtSnapshotCache,
		EventStreams:         cfg.EventStreams,
		HMES:                 subscription.NewHMESClient(cfg.HMES),
		ImageCache:           newAppImageCache(initCtx, cfg, imgStore),
		ImageIndex:           imgStore,
		OverseasImageIndex:   dependencies.overseas.index,
		OverseasAssetHosts:   dependencies.overseas.assetHosts,
		ClosedPlatformImages: dependencies.overseas.closedPlatforms,
		ImageAgeLimits:       dependencies.overseas.ageLimits,
		Censor:               cfg.CensorService,
		SekaiAPI:             cfg.SekaiAPI,
		SekaiProfiles:        sekaiapi.NewProfileCache(cfg.SekaiProfileCache),
		Toolbox:              cfg.Toolbox,
		Tracker:              cfg.Tracker,
		Stores:               cfg.Stores,
		ImageHosts:           cfg.ImageHosts,
		AssetHosts:           cfg.AssetHosts,
		AssetReader:          dependencies.assetReader,
		AssetIndex:           dependencies.assetIndex,
		lifecycleCancel:      lifecycleCancel,
		masterdataWarm:       newMasterdataWarmup(),
		cardNicknames:        cardNicknames,
		Config:               cfg,
		initErr:              dependencies.initErr,
	}
	if localMasterdataFallback {
		runtime.startLocalMasterdataRefresh(initCtx, localMasterdataDir, cfg.LocalMasterdata.RefreshInterval)
	}
	runtime.startRegistryMasterdataRefresh(initCtx, cfg)
	mysekaiController.StartHousingCompetitionStatsRefresh(initCtx, cfg.SekaiAPI, cfg.DefaultRegion.String())
	return runtime
}

// configureAppCachePersistence restores the persisted private caches. The
// caches are independent, so their store reads run concurrently and startup
// waits for the slowest one instead of their sum.
func configureAppCachePersistence(initCtx context.Context, namespace string, caches map[string]func(context.Context, string) error) {
	startedAt := time.Now()
	var wg sync.WaitGroup
	for name, configure := range caches {
		wg.Add(1)
		go func(name string, configure func(context.Context, string) error) {
			defer wg.Done()
			if err := configure(initCtx, namespace); err != nil {
				logger.WarnContext(initCtx, "cache persistence configuration failed", "cache", name, "error_type", fmt.Sprintf("%T", err))
			}
		}(name, configure)
	}
	wg.Wait()
	logger.InfoContext(initCtx, "cache persistence configured", "caches", len(caches), "elapsed_ms", time.Since(startedAt).Milliseconds())
}

type appDependencies struct {
	assets                  *assets.AssetHelper
	assetReader             *assets.AssetReader
	assetIndex              *assetindex.Manager
	snapshots               snapshot.Snapshot
	staticSnapshots         snapshot.HarukiSnapshotProvider
	drawing                 *drawing.HarukiDrawingClient
	imageStore              *imagecache.PGStore
	overseas                overseasChain
	initErr                 error
	localMasterdataFallback bool
	localMasterdataDir      string
	inventoryMasterdataDir  string
}

type appDatabaseControllers struct {
	cards     *card.Controller
	costumes  *costume.Controller
	decks     *deck.Controller
	events    *event.Controller
	gachas    *gacha.Controller
	honors    *honor.Controller
	music     *music.Controller
	profiles  *profile.Controller
	stamps    *stamp.Controller
	virtual   *vlive.Controller
	provider  provider.MasterDataProvider
	providers map[renderregion.Value]provider.MasterDataProvider
}

func configureAppDatabaseControllers(sekaiClient *sekaiDB.Client, cfg Config, localFallback bool, localDir string, drawingClient *drawing.HarukiDrawingClient, assetHelper *assets.AssetHelper, snapshotService snapshot.Snapshot, decks *deck.Controller, educationController *education.Controller, skController *sk.Controller) appDatabaseControllers {
	controllers := appDatabaseControllers{decks: decks, providers: make(map[renderregion.Value]provider.MasterDataProvider)}
	if sekaiClient == nil {
		return controllers
	}
	controllers.configureDefaultProvider(sekaiClient, cfg, localFallback, localDir, drawingClient, assetHelper, snapshotService, educationController, skController)
	controllers.configureRegionProviders(sekaiClient, cfg, localFallback, localDir, educationController, skController)
	return controllers
}

// setAssetReader threads the shared asset reader into every controller whose
// asset reads or remaining existence checks go through it. The setters are
// nil-safe, so controllers that were not built (no sekai client) are skipped.
// Honor and profile keep the reader for the honor overlays Drawing does not yet
// tolerate as missing (pending contract item C1-overlays).
func (c *appDatabaseControllers) setAssetReader(reader *assets.AssetReader) {
	c.honors.SetAssetReader(reader)
	c.music.SetAssetReader(reader)
	c.profiles.SetAssetReader(reader)
}

func (c *appDatabaseControllers) registerProvider(source provider.MasterDataProvider) {
	if source == nil {
		return
	}
	region := renderregion.WithDefault(source.Region())
	c.providers[region] = source
	if c.provider == nil {
		c.provider = source
	}
}

func (c *appDatabaseControllers) configureDefaultProvider(sekaiClient *sekaiDB.Client, cfg Config, localFallback bool, localDir string, drawingClient *drawing.HarukiDrawingClient, assetHelper *assets.AssetHelper, snapshotService snapshot.Snapshot, educationController *education.Controller, skController *sk.Controller) {
	databaseProvider := provider.NewDatabaseProvider(sekaiClient, cfg.DefaultRegion, provider.WithSekaiDatabase(cfg.SekaiDBType, cfg.SekaiDSN), provider.WithSekaiPool(cfg.SekaiProviderPool))
	if localFallback {
		databaseProvider.SetLocalMasterdataDir(localDir, cfg.LocalMasterdata.AllowLeaks)
	}
	c.registerProvider(databaseProvider)
	cardAdapter := card.NewProviderAdapter(c.provider)
	costumeAdapter := costume.NewProviderAdapter(c.provider)
	eventAdapter := event.NewProviderAdapter(c.provider)
	musicAdapter := music.NewProviderAdapter(c.provider)
	skController.SetTrackerIntegration(cfg.Tracker, eventAdapter, assetHelper)
	c.decks = newAppDeckController(cardAdapter, eventAdapter, drawingClient, assetHelper, snapshotService, cfg)
	c.decks.RegisterMusicSource(musicAdapter)
	c.cards = card.NewController(cardAdapter, eventAdapter, drawingClient, assetHelper)
	c.costumes = costume.NewController(costumeAdapter, drawingClient, assetHelper)
	preview3D := cfg.Preview3D
	if preview3D.StaticStore == nil {
		preview3D.StaticStore = cfg.Stores.Static
	}
	c.costumes.Set3DPreviewConfig(preview3D)
	educationController.RegisterSource(education.NewProviderAdapter(c.provider))
	c.events = event.NewController(eventAdapter, drawingClient, assetHelper)
	c.gachas = gacha.NewController(gacha.NewProviderAdapter(c.provider), drawingClient, assetHelper)
	c.honors = honor.NewController(honor.NewProviderAdapter(c.provider), drawingClient, assetHelper)
	c.music = music.NewController(musicAdapter, drawingClient, assetHelper, snapshotService, cfg.MetaLoader)
	c.music.SetCustomMusicScoreClient(cfg.SekaiAPI)
	c.profiles = profile.NewController(profile.NewProviderAdapter(c.provider), drawingClient, assetHelper, snapshotService)
	c.profiles.SetFrameOverrides(cfg.PlayerFrameOverrides)
	c.stamps = stamp.NewController(stamp.NewProviderAdapter(c.provider), drawingClient, assetHelper)
	c.virtual = vlive.NewControllerWithDrawing(vlive.NewProviderAdapter(c.provider), drawingClient, assetHelper, cfg.DefaultRegion)
}

func (c *appDatabaseControllers) configureRegionProviders(sekaiClient *sekaiDB.Client, cfg Config, localFallback bool, localDir string, educationController *education.Controller, skController *sk.Controller) {
	regions := []renderregion.Value{renderregion.JP, renderregion.CN, renderregion.TW, renderregion.KR, renderregion.EN}
	for _, region := range regions {
		if renderregion.WithDefault(region) == renderregion.WithDefault(cfg.DefaultRegion) {
			continue
		}
		c.configureRegionProvider(sekaiClient, region, cfg, localFallback, localDir, educationController, skController)
	}
}

func (c *appDatabaseControllers) configureRegionProvider(sekaiClient *sekaiDB.Client, region renderregion.Value, cfg Config, localFallback bool, localDir string, educationController *education.Controller, skController *sk.Controller) {
	regionProvider := provider.NewDatabaseProvider(sekaiClient, region, provider.WithSekaiDatabase(cfg.SekaiDBType, cfg.SekaiDSN), provider.WithSekaiPool(cfg.SekaiProviderPool))
	if localFallback {
		regionProvider.SetLocalMasterdataDir(localDir, cfg.LocalMasterdata.AllowLeaks)
	}
	c.registerProvider(regionProvider)
	cardAdapter := card.NewProviderAdapter(regionProvider)
	eventAdapter := event.NewProviderAdapter(regionProvider)
	c.cards.RegisterSource(cardAdapter)
	c.cards.RegisterEventSource(eventAdapter)
	c.costumes.RegisterSource(costume.NewProviderAdapter(regionProvider))
	c.decks.RegisterCardSource(cardAdapter)
	c.decks.RegisterEventSource(eventAdapter)
	c.decks.RegisterMusicSource(music.NewProviderAdapter(regionProvider))
	educationController.RegisterSource(education.NewProviderAdapter(regionProvider))
	c.events.RegisterSource(eventAdapter)
	c.gachas.RegisterSource(gacha.NewProviderAdapter(regionProvider))
	c.honors.RegisterSource(honor.NewProviderAdapter(regionProvider))
	c.music.RegisterSource(music.NewProviderAdapter(regionProvider))
	c.profiles.RegisterSource(profile.NewProviderAdapter(regionProvider))
	skController.RegisterEventSource(eventAdapter)
	c.stamps.RegisterSource(stamp.NewProviderAdapter(regionProvider))
	c.virtual.RegisterSource(vlive.NewProviderAdapter(regionProvider))
}

// mysekaiDatabases hands each region's provider row store to the MySekai
// controller, so MySekai reads its master tables through the same
// connection, shared fills and ingest reset as the other row consumers.
// Regions whose provider has no database are left out.
func mysekaiDatabases(providers map[renderregion.Value]provider.MasterDataProvider) map[renderregion.Value]mysekai.DatabaseMasterdata {
	databases := make(map[renderregion.Value]mysekai.DatabaseMasterdata, len(providers))
	for region, src := range providers {
		if src == nil {
			continue
		}
		rows, ok := src.MySekai().(mysekai.DatabaseMasterdata)
		if !ok || rows == nil || !rows.DatabaseConfigured() {
			continue
		}
		databases[renderregion.WithDefault(region)] = rows
	}
	return databases
}

func newAppDeckController(cardProvider deck.CardSource, eventProvider deck.EventSource, drawingClient *drawing.HarukiDrawingClient, assetHelper *assets.AssetHelper, snapshotService snapshot.Snapshot, cfg Config) *deck.Controller {
	return deck.NewControllerWithConfig(cardProvider, eventProvider, drawingClient, assetHelper, snapshotService, cfg.DefaultRegion, deck.RecommendConfig{
		Enabled: cfg.DeckRecommend.Enabled, Disable: cfg.DeckRecommend.Disable,
		DisableReason: cfg.DeckRecommend.DisableReason, ServiceBaseURL: cfg.DeckRecommend.ServiceBaseURL,
		Targets: slices.Clone(cfg.DeckRecommend.Targets), SharedResources: cfg.SharedUpstreamResources,
		MasterdataDir: cfg.DeckRecommend.MasterdataDir, MasterdataRefreshInterval: cfg.DeckRecommend.MasterdataRefreshInterval,
		RegistryURL: cfg.DeckRecommend.RegistryURL, AdminToken: cfg.DeckRecommend.AdminToken,
		Timeout: cfg.DeckRecommend.Timeout, MaxRetries: cfg.DeckRecommend.MaxRetries,
		RetryWaitTime: cfg.DeckRecommend.RetryWaitTime, DefaultAlgs: slices.Clone(cfg.DeckRecommend.DefaultAlgs),
		Lifecycle: cfg.InitContext,
	}, cfg.MetaLoader)
}

func normalizeAppConfig(cfg *Config) context.Context {
	cfg.DefaultRegion = renderregion.WithDefault(cfg.DefaultRegion)
	cfg.Stores = cfg.Stores.Normalized()
	if cfg.ImageHosts == nil {
		cfg.ImageHosts = urlhost.Single("")
	}
	if cfg.AssetHosts == nil {
		cfg.AssetHosts = urlhost.Single("")
	}
	initCtx := cfg.InitContext
	if initCtx == nil {
		initCtx = context.Background()
	}
	cfg.MetaLoader = resolveMetaLoader(initCtx, cfg.MetaLoader, cfg.MusicMetaRefreshInterval, musicMetaPersistence(cfg), cfg.MusicMetaSource, cfg.MusicMetaBaseURL)
	if cfg.SharedUpstreamResources == nil {
		cfg.SharedUpstreamResources = &upstream.SharedResources{}
	}
	return initCtx
}

func newAppDependencies(initCtx context.Context, sekaiClient *sekaiDB.Client, cfg Config) appDependencies {
	cfg.AssetProbe.Lifecycle = initCtx
	assetHelper := assets.NewAssetHelper(cfg.AssetPrimaryDir, cfg.AssetLegacyDirs).
		WithStore(cfg.Stores.Assets, cfg.AssetProbe, logger.NewLoggerFromGlobal("PJSKAssets"))
	assetReader := assets.NewAssetReader(assetHelper, cfg.Stores.Assets)
	index := assetindex.New(cfg.Stores.Assets, cfg.AssetIndex, func() {
		assetHelper.ClearResolutionCache()
		assetReader.ClearMetadataCache()
	})
	if index != nil {
		assetHelper = assetHelper.WithMetadataIndex(index)
		index.Start(initCtx)
	}
	if len(cfg.AssetProbe.WarmPrefixes) > 0 {
		go assetHelper.WarmLoop(initCtx)
	}
	snapshotService, staticSnapshotProvider := newAppSnapshotServices(initCtx, sekaiClient, assetHelper, cfg)
	drawingClient, imageStore, overseas, imageStoreErr := newAppDrawingClient(initCtx, cfg, index)
	localFallback, localDir, inventoryDir := appMasterdataDirs(cfg)
	return appDependencies{
		assets: assetHelper, assetReader: assetReader, assetIndex: index, snapshots: snapshotService, staticSnapshots: staticSnapshotProvider,
		drawing: drawingClient, imageStore: imageStore, overseas: overseas, initErr: imageStoreErr, localMasterdataFallback: localFallback,
		localMasterdataDir: localDir, inventoryMasterdataDir: inventoryDir,
	}
}

func newAppSnapshotServices(initCtx context.Context, sekaiClient *sekaiDB.Client, assetHelper *assets.AssetHelper, cfg Config) (snapshot.Snapshot, snapshot.HarukiSnapshotProvider) {
	if !shouldEnableLocalSnapshotFallback(cfg) {
		return nil, nil
	}
	service := snapshot.NewLocalFileServiceWithContext(initCtx, sekaiClient, assetHelper, snapshot.LocalFileConfig{
		DefaultRegion: cfg.DefaultRegion, UserJSON: cfg.UserSnapshot.UserJSON,
		MusicMetaJSON: cfg.UserSnapshot.MusicMetaJSON, MySekaiJSON: cfg.UserSnapshot.MySekaiJSON,
	})
	return service, snapshot.NewStaticSnapshotProvider(service)
}

// newAppDrawingClient builds the render chain in China and, when configured,
// the one overseas behind it. The error is that of the chain in China: a broken
// overseas chain is left out and everything is drawn in China.
func newAppDrawingClient(initCtx context.Context, cfg Config, resources drawing.ResourceVersionSource) (*drawing.HarukiDrawingClient, *imagecache.PGStore, overseasChain, error) {
	client, index, err := newAppDrawingChain(initCtx, cfg, resources)
	return client, index, attachOverseasChain(initCtx, client, cfg, resources), err
}

const (
	defaultOverseasDrawingTimeout = 12 * time.Second
	defaultOverseasDialTimeout    = 3 * time.Second
)

// overseasChain is what the runtime owns of the chain in use; zero without one.
type overseasChain struct {
	index           *imagecache.PGStore
	assetHosts      *urlhost.Set
	closedPlatforms *imagecache.Client
	ageLimits       []*imagecache.AgeLimit
}

// attachOverseasChain gives client the overseas chain. An incomplete chain is
// left out: pictures that nothing would delete again must not be stored there
// in the first place. The store in China for closed platforms does not depend
// on the rest; while it is unusable their pictures drawn there are not sent.
func attachOverseasChain(initCtx context.Context, client *drawing.HarukiDrawingClient, cfg Config, resources drawing.ResourceVersionSource) overseasChain {
	if cfg.Overseas == nil || client == nil {
		return overseasChain{}
	}
	var used overseasChain
	client.StoreClosedPlatformsApart()
	closedPlatforms, closedLimit, err := newShortLivedImages(initCtx, cfg)
	if err != nil {
		logger.ErrorContext(initCtx, "pictures for closed platforms cannot be stored in China", "error", err)
	} else {
		used.closedPlatforms, used.ageLimits = closedPlatforms, append(used.ageLimits, closedLimit)
	}
	chain := overseasChainConfig(cfg)
	overseas, index, err := newAppDrawingChain(initCtx, chain, resources, drawing.WithDialTimeout(cmp.Or(cfg.Overseas.DialTimeout, defaultOverseasDialTimeout)))
	var ageLimit *imagecache.AgeLimit
	if err == nil {
		ageLimit, err = imagecache.NewAgeLimit("overseas", index, chain.Stores.ImageCache, nil)
	}
	if err != nil || overseas == nil || chain.ImageHosts.Len() == 0 {
		logger.ErrorContext(initCtx, "overseas drawing disabled: its render chain is incomplete", "error", err,
			"has_client", overseas != nil, "has_index", index != nil, "hosts", chain.ImageHosts.Len())
		_ = overseas.Close()
		_ = index.Close()
		return used
	}
	client.SetOverseas(overseas, chain.ImageHosts)
	logger.InfoContext(initCtx, "overseas drawing enabled", "nodes", len(chain.DrawingTargets), "timeout", chain.DrawingTimeout)
	used.index, used.assetHosts = index, cfg.Overseas.AssetHosts
	used.ageLimits = append(used.ageLimits, ageLimit)
	return used
}

// newShortLivedImages opens the store in China for closed platforms with the
// limit that empties it. It returns either both or an error.
func newShortLivedImages(initCtx context.Context, cfg Config) (*imagecache.Client, *imagecache.AgeLimit, error) {
	store := cfg.Overseas.ChinaStore
	index, err := openAppImageStore(initCtx, store.PGURL, imagecache.PGStoreOptions{
		MaxOpen: store.PGMaxOpen, RenderIndexDDL: cfg.ImageCacheRenderIndexDDL,
	})
	if err != nil {
		_ = index.Close()
		return nil, nil, err
	}
	limit, err := imagecache.NewAgeLimit("china_closed_platforms", index, store.Objects, nil)
	if err != nil {
		_ = index.Close()
		return nil, nil, err
	}
	client, err := imagecache.NewClient(imagecache.ClientConfig{Hosts: store.Hosts, Objects: store.Objects, Index: index})
	if err != nil {
		_ = index.Close()
		return nil, nil, err
	}
	return client, limit, nil
}

// overseasChainConfig is cfg with everything that names a place replaced by
// the overseas one; what is rendered and how it is cached stays the same.
func overseasChainConfig(cfg Config) Config {
	overseas := cfg.Overseas
	cfg.Overseas = nil
	cfg.DrawingBaseURL, cfg.DrawingTargets = "", overseas.DrawingTargets
	cfg.DrawingTimeout = cmp.Or(overseas.DrawingTimeout, defaultOverseasDrawingTimeout)
	// China takes over instead of a second try.
	cfg.DrawingRetryCount = 0
	cfg.SharedUpstreamResources = &upstream.SharedResources{}
	cfg.ImageCachePGURL, cfg.ImageCachePGMaxOpen = overseas.PGURL, overseas.PGMaxOpen
	cfg.ImageCacheLocalRoot = ""
	cfg.Stores.ImageCache = overseas.Objects
	cfg.Stores = cfg.Stores.Normalized()
	cfg.ImageHosts = overseas.Hosts
	cfg.DrawingArtifact.Objects, cfg.DrawingArtifact.Hosts = nil, nil
	cfg.DrawingArtifact.StoreRefIndexer, cfg.DrawingArtifact.CacheRefIndexer = nil, nil
	cfg.DrawingArtifact.StoreRefBucket = overseas.Bucket
	return cfg
}

func newAppDrawingChain(initCtx context.Context, cfg Config, resources drawing.ResourceVersionSource, extra ...drawing.ClientOption) (*drawing.HarukiDrawingClient, *imagecache.PGStore, error) {
	imageStore, imageStoreErr := openAppImageStore(initCtx, cfg.ImageCachePGURL, imagecache.PGStoreOptions{
		MaxOpen: cfg.ImageCachePGMaxOpen, RenderIndexDDL: cfg.ImageCacheRenderIndexDDL,
	})
	cacheConfig := cfg.DrawingCache
	cacheConfig.FlightTimeout = cfg.DrawingTimeout
	configureRenderIndex(initCtx, &cacheConfig, imageStore, cfg)
	options := appDrawingOptions(initCtx, cfg, imageStore)
	options = append(options, drawing.WithCacheVersions(initCtx, cfg.DrawingCacheVersions, resources, upstream.ResolveTargets(cfg.DrawingBaseURL, cfg.DrawingTargets, "drawing")))
	options = append(options, extra...)
	client := drawing.NewHarukiDrawingClientWithTargetsAndResources(
		cfg.DrawingBaseURL, cfg.DrawingTargets, cfg.SharedUpstreamResources, options...,
	)
	if client != nil {
		client.SetRenderCache(drawing.NewRenderCacheClient(cacheConfig))
	}
	return client, imageStore, imageStoreErr
}

// configureRenderIndex switches the render cache to index mode when
// render_index.lookup_enabled is set and the index is open. The index is
// assigned only from a non-nil pointer.
func configureRenderIndex(initCtx context.Context, cacheConfig *drawing.RenderCacheConfig, imageStore *imagecache.PGStore, cfg Config) {
	if !cfg.ImageCacheRenderIndexLookup {
		return
	}
	if imageStore == nil {
		logger.WarnContext(initCtx, "render index lookups disabled: the image cache index is not available")
		return
	}
	cacheConfig.Index = imageStore
	if cfg.Stores.ImageCache != storage.Disabled() {
		cacheConfig.Artifacts = cfg.Stores.ImageCache
	}
	cacheConfig.Hosts = cfg.ImageHosts
	cacheConfig.TouchInterval = cfg.ImageCacheRenderIndexTouchInterval
	cacheConfig.FetchTimeout = cfg.DrawingArtifact.FetchTimeout
}

func appDrawingOptions(initCtx context.Context, cfg Config, imageStore *imagecache.PGStore) []drawing.ClientOption {
	var options []drawing.ClientOption
	if cfg.DrawingTimeout > 0 {
		options = append(options, drawing.WithTimeout(cfg.DrawingTimeout))
	}
	if cfg.DrawingRetryCount > 0 {
		options = append(options, drawing.WithRetryCount(cfg.DrawingRetryCount))
	}
	if cfg.DrawingCache.PlaceholderTTL > 0 {
		options = append(options, drawing.WithPlaceholderCacheTTL(cfg.DrawingCache.PlaceholderTTL))
	}
	if len(cfg.DrawingArtifact.Endpoints) > 0 {
		options = append(options, drawing.WithArtifactConfig(appArtifactConfig(initCtx, cfg, imageStore)))
	}
	if cfg.DrawingSKMaxConcurrency > 0 || cfg.DrawingSKAcquireTimeout > 0 || cfg.DrawingMaxConcurrency > 0 {
		options = append(options, drawing.WithLimiter(drawing.LimiterConfig{
			SKMaxConcurrency: cfg.DrawingSKMaxConcurrency, SKAcquireTimeout: cfg.DrawingSKAcquireTimeout,
			MaxConcurrency: cfg.DrawingMaxConcurrency,
		}))
	}
	return options
}

// appArtifactConfig fills the artifact read-back dependencies from the
// image_cache slot and the per-node image hosts, and the store-ref and
// cache-ref indexers from the image cache index.
func appArtifactConfig(initCtx context.Context, cfg Config, imageStore *imagecache.PGStore) drawing.ArtifactConfig {
	artifact := cfg.DrawingArtifact
	if artifact.Objects == nil {
		artifact.Objects = cfg.Stores.ImageCache
	}
	if artifact.Hosts == nil {
		artifact.Hosts = cfg.ImageHosts
	}
	if len(artifact.StoreRefPaths) > 0 {
		switch {
		case strings.TrimSpace(cfg.ImageCacheLocalRoot) != "" || cfg.Stores.ImageCache == nil || cfg.Stores.ImageCache == storage.Disabled() ||
			strings.TrimSpace(artifact.StoreRefBucket) == "":
			// Drawing writes the bucket; a local image cache serves its own directory.
			logger.WarnContext(initCtx, "drawing store-ref disabled: the image_cache slot is not a remote object store with a bucket")
			artifact.StoreRefPaths = nil
		case artifact.StoreRefIndexer == nil && imageStore != nil:
			artifact.StoreRefIndexer = imageStore
		}
	}
	if len(artifact.CacheRefPaths) > 0 {
		switch {
		case strings.TrimSpace(cfg.ImageCacheLocalRoot) != "" || cfg.Stores.ImageCache == nil || cfg.Stores.ImageCache == storage.Disabled() ||
			strings.TrimSpace(artifact.StoreRefBucket) == "":
			logger.WarnContext(initCtx, "drawing cache-ref disabled: the image_cache slot is not a remote object store with a bucket")
			artifact.CacheRefPaths = nil
		case imageStore == nil || !cfg.ImageCacheRenderIndexLookup:
			// Rows Cloud never reads back would only defeat Drawing's own cache.
			logger.WarnContext(initCtx, "drawing cache-ref disabled: the render index is not in use")
			artifact.CacheRefPaths = nil
		case artifact.CacheRefIndexer == nil:
			artifact.CacheRefIndexer = imageStore
		}
	}
	return artifact
}

// openAppImageStore opens the image cache index. An empty DSN disables the
// index (nil, nil); any other failure is returned for startup to report.
func openAppImageStore(initCtx context.Context, dsn string, opts imagecache.PGStoreOptions) (*imagecache.PGStore, error) {
	return openAppImageStoreWith(initCtx, dsn, opts, imagecache.NewPGStoreWithOptions)
}

type imageStoreOpener func(dsn string, opts imagecache.PGStoreOptions) (*imagecache.PGStore, error)

func openAppImageStoreWith(initCtx context.Context, dsn string, opts imagecache.PGStoreOptions, open imageStoreOpener) (*imagecache.PGStore, error) {
	if strings.TrimSpace(dsn) == "" {
		logger.WarnContext(initCtx, "image cache index disabled: pjsk_render.image_cache.pg_url is empty")
		return nil, nil
	}
	startedAt := time.Now()
	store, err := open(dsn, opts)
	if err != nil {
		return nil, fmt.Errorf("image cache index: %w", err)
	}
	if err := store.Init(initCtx); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("image cache index schema: %w", err)
	}
	logger.InfoContext(initCtx, "image cache index ready", "render_index_ddl", opts.RenderIndexDDL, "elapsed_ms", time.Since(startedAt).Milliseconds())
	return store, nil
}

// newAppImageCache builds the image cache client on the image_cache slot.
// Nothing configured at all keeps the client nil silently; a half-configured client (hosts without objects or the
// reverse) is logged at ERROR instead of being dropped silently.
func newAppImageCache(initCtx context.Context, cfg Config, index *imagecache.PGStore) *imagecache.Client {
	objects, localRoot := cfg.Stores.ImageCache, strings.TrimSpace(cfg.ImageCacheLocalRoot)
	if objects == storage.Disabled() {
		objects, localRoot = nil, ""
	}
	hostsConfigured := cfg.ImageHosts.Len() > 0
	if !hostsConfigured && objects == nil {
		return nil
	}
	client, err := imagecache.NewClient(imagecache.ClientConfig{
		Hosts: cfg.ImageHosts, Objects: objects, LocalRoot: localRoot, Index: index,
	})
	if err != nil {
		logger.ErrorContext(initCtx, "image cache client not configured", "error", err)
		return nil
	}
	return client
}

// appMasterdataDirs resolves the local masterdata root. Every local reader,
// the inventory tables included, is gated by the fallback flag: without it
// the directories stay blank and the database is the only source.
func appMasterdataDirs(cfg Config) (bool, string, string) {
	localFallback := shouldEnableLocalMasterdataFallback(cfg)
	localDir := ""
	if localFallback {
		localDir = resolveRenderProviderMasterdataDir(cfg)
	}
	return localFallback, localDir, localDir
}

func shouldEnableLocalMasterdataFallback(cfg Config) bool {
	if !cfg.LocalMasterdata.Enabled {
		return false
	}
	if !cfg.LocalMasterdata.AllowFallback && !cfg.LocalMasterdata.AllowLeaks {
		return false
	}
	return strings.TrimSpace(cfg.LocalMasterdata.Dir) != ""
}

func shouldEnableLocalSnapshotFallback(cfg Config) bool {
	if !cfg.UserSnapshot.AllowFallback {
		return false
	}
	if strings.TrimSpace(cfg.UserSnapshot.UserJSON) == "" {
		return false
	}

	switch strings.ToLower(strings.TrimSpace(cfg.UserSnapshot.Provider)) {
	case "", "local_file", "toolbox", "internal_cloud":
		return true
	default:
		return false
	}
}

// musicMetaPersistence selects the loader persistence option: the store when
// set, else the local output directory.
func musicMetaPersistence(cfg *Config) meta.LoaderOption {
	if cfg.MusicMetaStore != nil {
		return meta.WithStore(cfg.MusicMetaStore)
	}
	return meta.WithOutputDir(cfg.MusicMetaOutputDir)
}

func resolveMetaLoader(initCtx context.Context, configured *meta.Loader, refreshInterval time.Duration, persistence meta.LoaderOption, source, baseURL string) *meta.Loader {
	if configured != nil {
		return configured
	}

	if initCtx == nil {
		initCtx = context.Background()
	}

	if refreshInterval <= 0 {
		refreshInterval = defaultMusicMetaRefreshInterval
	}

	loader := meta.NewLoader(logger.NewLoggerFromGlobal("PJSKMeta"), persistence, meta.WithSource(source), meta.WithBaseURL(baseURL))
	loader.Start(initCtx, refreshInterval)
	return loader
}

// LocalMasterdataFallbackEnabled reports whether readers may fall back to
// the local masterdata directory (pjsk_render.local_masterdata enabled with
// allow_fallback or allow_leaks and a directory).
func (a *App) LocalMasterdataFallbackEnabled() bool {
	if a == nil {
		return false
	}
	return shouldEnableLocalMasterdataFallback(a.Config)
}

func (a *App) AssetRoots() []string {
	if a == nil || a.Assets == nil {
		return nil
	}
	return a.Assets.Roots()
}

func (a *App) Close() error {
	if a == nil {
		return nil
	}
	var err error
	if a.lifecycleCancel != nil {
		a.lifecycleCancel()
	}
	// Lifecycle: Close has no caller context; shutdown is bounded by its own timeout.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if a.MySekai != nil {
		a.MySekai.Close()
	}
	err = errors.Join(err, a.SK.CloseCachePersistence(shutdownCtx), a.MySekai.CloseCachePersistence(shutdownCtx))
	a.AssetIndex.Close()
	a.Assets.Close()
	if a.Toolbox != nil {
		err = errors.Join(err, a.Toolbox.Close())
	}
	if a.Drawing != nil {
		err = errors.Join(err, a.Drawing.Close())
	}
	if a.ImageCache != nil {
		err = errors.Join(err, a.ImageCache.Close())
	}
	// The index can be configured even when no object client could be built.
	// sql.DB.Close is idempotent when ImageCache already closed the shared pool.
	err = errors.Join(err, a.ImageIndex.Close(), a.OverseasImageIndex.Close(), a.ClosedPlatformImages.Close())
	closeProvider := func(p provider.MasterDataProvider) {
		if closer, ok := p.(interface{ Close() error }); ok {
			err = errors.Join(err, closer.Close())
		}
	}
	if len(a.Providers) > 0 {
		for _, p := range a.Providers {
			closeProvider(p)
		}
	} else {
		closeProvider(a.Provider)
	}
	return err
}
