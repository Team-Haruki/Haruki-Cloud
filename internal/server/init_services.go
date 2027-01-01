package server

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
	"haruki-cloud/api"
	publicPJSK "haruki-cloud/api/public/pjsk"
	botapps "haruki-cloud/internal/bot/apps"
	"haruki-cloud/internal/core/authban"
	"haruki-cloud/internal/core/buildpolicy"
	"haruki-cloud/internal/core/secevent"
	"haruki-cloud/internal/pjsk/render/assetindex"
	"os"
	"path/filepath"
	"strings"
	"time"

	harukiConfig "haruki-cloud/config"
	"haruki-cloud/internal/core/crypto"
	"haruki-cloud/internal/core/trustsign"
	"haruki-cloud/internal/core/urlhost"
	"haruki-cloud/internal/identity"
	"haruki-cloud/internal/pjsk/accountdata"
	pjskalias "haruki-cloud/internal/pjsk/alias"
	"haruki-cloud/internal/pjsk/connection"
	"haruki-cloud/internal/pjsk/drawing"
	"haruki-cloud/internal/pjsk/meta"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/internal/pjsk/subscription"
	"haruki-cloud/internal/realtime"
	"haruki-cloud/internal/storage"
	storages3 "haruki-cloud/internal/storage/s3"
	"haruki-cloud/utils/censor"
	harukiLogger "haruki-cloud/utils/logger"

	botDB "haruki-cloud/database/bot"
	censorDB "haruki-cloud/database/censor"
	pjskDB "haruki-cloud/database/pjsk"
	sekaiDB "haruki-cloud/database/sekai"
	usersDB "haruki-cloud/database/users"

	renderapp "haruki-cloud/internal/pjsk/render/app"
	renderassets "haruki-cloud/internal/pjsk/render/assets"
	rendercostume "haruki-cloud/internal/pjsk/render/costume"
	rendermysekai "haruki-cloud/internal/pjsk/render/mysekai"
	renderplayerframe "haruki-cloud/internal/pjsk/render/playerframe"
	rendersk "haruki-cloud/internal/pjsk/render/sk"
	rendersnapshot "haruki-cloud/internal/pjsk/render/snapshot"
)

// renderRuntimeServices are the services built before the render runtime
// that renderapp.New wires in; New receives them fully constructed.
type renderRuntimeServices struct {
	users      *usersDB.Client
	banChecker *accountdata.BanService
	censor     *censor.Service
	// imageModerationRequired is true when Tencent IMS credentials are
	// configured; binding uploads then fail closed without a censor service.
	imageModerationRequired bool
	redis                   *redis.Client
	eventStreams            realtime.Closer
}

// sekaiRuntimeServices are the account and alias services of the process.
type sekaiRuntimeServices struct {
	aliases    *pjskalias.Service
	bindings   *accountdata.BindingService
	banChecker *accountdata.BanService
}

// newSekaiRuntimeServices builds the single alias service of the process and,
// with the users database, the identity resolver and binding service. Without
// the PJSK database there are none.
func newSekaiRuntimeServices(sekaiClient *sekaiDB.Client, pjskClient *pjskDB.Client, deps renderRuntimeServices, sekaiAPIClient *sekaiapi.HarukiSekaiAPIClient, toolboxClient *sekaiapi.HarukiToolboxClient, stores storage.Set) sekaiRuntimeServices {
	var services sekaiRuntimeServices
	if pjskClient == nil {
		return services
	}
	readOnly := nodeReadOnly()
	// A nil interface, not a typed-nil *identity.Resolver: the alias service
	// tests the identity resolver against nil.
	var aliasIdentity pjskalias.IdentityResolver
	if deps.users != nil {
		resolver := identity.NewResolver(deps.users)
		resolver.SetReadOnly(readOnly)
		aliasIdentity = resolver
		bindings := accountdata.NewBindingService(pjskClient, resolver, sekaiAPIClient)
		bindings.SetUsersDB(deps.users)
		bindings.SetReadOnly(readOnly)
		bindings.SetFastVerificationProvider(toolboxClient)
		bindings.SetProfileBGStorage(profileBGStorageFor(stores))
		if deps.censor != nil {
			bindings.SetCensorService(deps.censor)
		}
		bindings.SetImageModerationRequired(deps.imageModerationRequired)
		services.bindings = bindings
		services.banChecker = deps.banChecker
	}
	services.aliases = pjskalias.NewService(sekaiClient, pjskClient, aliasIdentity)
	services.aliases.SetReadOnly(readOnly)
	// Approvals and deletions clear the cached public alias responses.
	services.aliases.AddChangeListener(publicPJSK.AliasCacheInvalidator(deps.redis))
	return services
}

// snapshotCacheLimits carries one snapshot cache's configured bounds; zero
// fields keep the cache defaults.
func snapshotCacheLimits(c harukiConfig.SnapshotCacheConfig) rendersnapshot.CacheLimits {
	return rendersnapshot.CacheLimits{MaxBytes: c.MaxBytes, MaxEntries: c.MaxEntries, IdleTTL: c.IdleTTL}
}

// profileBGStorageFor builds the profile background store on the user_upload
// slot (E1), never on the asset primary root. An unset slot is Disabled and
// reports "profile background storage is not configured".
func profileBGStorageFor(stores storage.Set) *accountdata.ProfileBGStore {
	return accountdata.NewProfileBGStore(stores.Normalized().UserUpload)
}

func initPJSKRenderIfEnabled(ctx context.Context, mainLogger *harukiLogger.Logger, sekaiClient *sekaiDB.Client, pjskClient *pjskDB.Client, deps renderRuntimeServices) *renderapp.App {
	if !harukiConfig.Cfg.PJSKRender.Enabled {
		return nil
	}
	if err := harukiConfig.Cfg.PJSKRender.Validate(); err != nil {
		fatalStartup(mainLogger, "PJSK render configuration invalid", "error", err)
	}
	if sekaiClient == nil {
		fatalStartup(mainLogger, "PJSK render runtime requires Sekai database")
	}
	ctx = ensureContext(ctx)

	stores, err := buildRenderStores(harukiConfig.Cfg.PJSKRender, mainLogger)
	if err != nil {
		fatalStartup(mainLogger, "storage configuration invalid", "error", err)
	}
	cacheTargets, err := resolveRenderCacheTargets(harukiConfig.Cfg.PJSKRender, stores, mainLogger)
	if err != nil {
		fatalStartup(mainLogger, "cache storage configuration invalid", "error", err)
	}
	imageCacheLocalRoot, err := resolveImageCacheTarget(harukiConfig.Cfg.PJSKRender, &stores, mainLogger)
	if err != nil {
		fatalStartup(mainLogger, "image cache storage configuration invalid", "error", err)
	}

	metaRefreshInterval := harukiConfig.Cfg.PJSKRender.MusicMeta.RefreshInterval
	if metaRefreshInterval <= 0 {
		metaRefreshInterval = harukiConfig.MetaRefreshInterval
	}
	metaOutputDir := harukiConfig.Cfg.PJSKRender.MusicMeta.OutputDir
	metaSource := harukiConfig.Cfg.PJSKRender.MusicMeta.Source
	metaBaseURL := harukiConfig.Cfg.PJSKRender.MusicMeta.BaseURL
	metaLoader := meta.NewLoader(
		harukiLogger.NewLoggerFromGlobal("MusicMeta"),
		meta.WithStore(cacheTargets.musicMeta),
		meta.WithSource(metaSource),
		meta.WithBaseURL(metaBaseURL),
	)
	// Persisted copies are served at once; the remote fetch runs in the
	// background and swaps each region in when it arrives.
	metaLoader.Start(ctx, metaRefreshInterval)
	metaLoader.PublishStatus()
	mainLogger.Info("music meta loader started", "refresh_interval", metaRefreshInterval, "has_output_dir", strings.TrimSpace(metaOutputDir) != "", "persisted", cacheTargets.musicMeta != nil, "source", strings.TrimSpace(metaSource), "has_base_url", strings.TrimSpace(metaBaseURL) != "")

	sekaiAPIClient := sekaiapi.NewSekaiAPIClient(&harukiConfig.Cfg.SekaiAPI)
	toolboxClient := sekaiapi.NewToolboxClient(&harukiConfig.Cfg.Toolbox)
	trackerClient := sekaiapi.NewTrackerClient(&harukiConfig.Cfg.Tracker)

	imageHosts, assetHosts, err := buildRenderHosts(harukiConfig.Cfg.PJSKRender, mainLogger)
	if errors.Is(err, errAssetHostsRequired) {
		fatalStartup(mainLogger, "asset_dirs.assets_base_urls is required", "error", err)
	} else if err != nil {
		fatalStartup(mainLogger, "public host configuration invalid", "error", err)
	}

	overseas, err := buildOverseasChain(harukiConfig.Cfg.PJSKRender.Overseas, mainLogger)
	if err != nil {
		fatalStartup(mainLogger, "overseas render configuration invalid", "error", err)
	}

	sekaiServices := newSekaiRuntimeServices(sekaiClient, pjskClient, deps, sekaiAPIClient, toolboxClient, stores)

	runtime := renderapp.New(sekaiClient, pjskClient, renderapp.Config{
		Overseas:             overseas,
		PlayerFrameOverrides: harukiConfig.Cfg.PJSKRender.PlayerFrameOverrides,
		SponsorFrame: renderplayerframe.PreferencesConfig{
			CacheTTL:    harukiConfig.Cfg.PJSKRender.SponsorFrame.CacheTTL,
			NotFoundTTL: harukiConfig.Cfg.PJSKRender.SponsorFrame.NotFoundTTL,
		},
		LegacyGrantReminders:      connection.NewRedisReminderLimiter(deps.redis),
		InitContext:               ctx,
		CachePersistenceNamespace: cachePersistenceNamespace(harukiConfig.Cfg.PJSKRender.CachePersistenceNamespace),
		AssetIndex: assetindex.Config{
			Enabled:      harukiConfig.Cfg.PJSKRender.AssetIndex.Enabled,
			PollInterval: harukiConfig.Cfg.PJSKRender.AssetIndex.PollInterval,
			Timeout:      harukiConfig.Cfg.PJSKRender.AssetIndex.Timeout,
			MaxStale:     harukiConfig.Cfg.PJSKRender.AssetIndex.MaxStale,
			MaxObjects:   harukiConfig.Cfg.PJSKRender.AssetIndex.MaxObjects,
		},
		DrawingCacheVersions: drawing.CacheVersionConfig{
			Enabled:       harukiConfig.Cfg.PJSKRender.DrawingCacheVersions.Enabled,
			PollInterval:  harukiConfig.Cfg.PJSKRender.DrawingCacheVersions.PollInterval,
			MaxStale:      harukiConfig.Cfg.PJSKRender.DrawingCacheVersions.MaxStale,
			RendererEpoch: harukiConfig.Cfg.PJSKRender.DrawingCacheVersions.RendererEpoch,
		},
		SekaiAPI: sekaiAPIClient,
		Toolbox:  toolboxClient,
		Tracker:  trackerClient,
		SekaiProfileCache: sekaiapi.ProfileCacheConfig{
			TTL:          harukiConfig.Cfg.Backend.APICacheTTL,
			MaxEntries:   harukiConfig.Cfg.SekaiAPI.ProfileCache.MaxEntries,
			NotFoundTTL:  harukiConfig.Cfg.SekaiAPI.ProfileCache.NotFoundTTL,
			FailureTTL:   harukiConfig.Cfg.SekaiAPI.ProfileCache.FailureTTL,
			SoftDeadline: harukiConfig.Cfg.SekaiAPI.ProfileCache.SoftDeadline,
		},
		DrawingBaseURL:          harukiConfig.Cfg.PJSKRender.DrawingBaseURL,
		DrawingTargets:          harukiConfig.Cfg.PJSKRender.DrawingTargets,
		DrawingTimeout:          harukiConfig.Cfg.PJSKRender.DrawingTimeout,
		DrawingRetryCount:       harukiConfig.Cfg.PJSKRender.DrawingRetryCount,
		DrawingSKMaxConcurrency: harukiConfig.Cfg.PJSKRender.DrawingSKMaxConcurrency,
		DrawingSKAcquireTimeout: harukiConfig.Cfg.PJSKRender.DrawingSKAcquireTimeout,
		DrawingMaxConcurrency:   harukiConfig.Cfg.PJSKRender.DrawingMaxConcurrency,
		DrawingArtifact: drawing.ArtifactConfig{
			Endpoints:       harukiConfig.Cfg.PJSKRender.DrawingArtifact.Endpoints,
			FetchTimeout:    harukiConfig.Cfg.PJSKRender.DrawingArtifact.FetchTimeout,
			ArtifactTimeout: harukiConfig.Cfg.PJSKRender.DrawingArtifact.ArtifactTimeout,
			NoStorePaths:    harukiConfig.Cfg.PJSKRender.DrawingArtifact.NoStorePaths,
			StoreRefPaths:   harukiConfig.Cfg.PJSKRender.DrawingArtifact.EffectiveStoreRefPaths(),
			StoreRefBucket:  imageCacheBucket(harukiConfig.Cfg.PJSKRender.Storage.ImageCache),
			CacheRefPaths:   harukiConfig.Cfg.PJSKRender.DrawingArtifact.EffectiveCacheRefPaths(),
		},
		DrawingForceCooldown: harukiConfig.Cfg.PJSKRender.DrawingCache.ForceCooldown,
		DrawingCache: drawing.RenderCacheConfig{
			TTL:            harukiConfig.Cfg.PJSKRender.DrawingCache.TTL,
			PlaceholderTTL: harukiConfig.Cfg.PJSKRender.DrawingCache.PlaceholderTTL,
		},
		ImageCachePGURL:                    harukiConfig.Cfg.PJSKRender.ImageCache.PGURL,
		ImageCachePGMaxOpen:                harukiConfig.Cfg.PJSKRender.ImageCache.PGMaxOpen,
		ImageCacheRenderIndexDDL:           harukiConfig.Cfg.PJSKRender.ImageCache.RenderIndex.DDLEnabled,
		ImageCacheRenderIndexLookup:        harukiConfig.Cfg.PJSKRender.ImageCache.RenderIndex.LookupEnabled,
		ImageCacheRenderIndexTouchInterval: harukiConfig.Cfg.PJSKRender.ImageCache.RenderIndex.TouchInterval,
		ImageCacheLocalRoot:                imageCacheLocalRoot,
		AssetPrimaryDir:                    harukiConfig.Cfg.PJSKRender.AssetDirs.Primary,
		AssetLegacyDirs:                    harukiConfig.Cfg.PJSKRender.AssetDirs.Legacy,
		AssetProbe: renderassets.StoreProbeConfig{
			PositiveTTL:          harukiConfig.Cfg.PJSKRender.AssetProbe.PositiveTTL,
			NegativeTTL:          harukiConfig.Cfg.PJSKRender.AssetProbe.NegativeTTL,
			ListingTTL:           harukiConfig.Cfg.PJSKRender.AssetProbe.ListingTTL,
			Timeout:              harukiConfig.Cfg.PJSKRender.AssetProbe.Timeout,
			WarmPrefixes:         renderassets.ResolveWarmPrefixes(harukiConfig.Cfg.PJSKRender.AssetProbe.WarmPrefixes),
			WarmInterval:         harukiConfig.Cfg.PJSKRender.AssetProbe.WarmInterval,
			RequestBudget:        harukiConfig.Cfg.PJSKRender.AssetProbe.RequestBudget,
			RequestMaxStoreCalls: harukiConfig.Cfg.PJSKRender.AssetProbe.RequestMaxStoreCalls,
			RequestConcurrency:   harukiConfig.Cfg.PJSKRender.AssetProbe.RequestConcurrency,
		},
		LocalMasterdata: renderapp.LocalMasterdataConfig{
			Enabled:         harukiConfig.Cfg.PJSKRender.LocalMasterdata.Enabled,
			AllowFallback:   harukiConfig.Cfg.PJSKRender.LocalMasterdata.AllowFallback,
			AllowLeaks:      harukiConfig.Cfg.PJSKRender.LocalMasterdata.AllowLeaks,
			Dir:             harukiConfig.Cfg.PJSKRender.LocalMasterdata.Dir,
			RefreshInterval: harukiConfig.Cfg.PJSKRender.LocalMasterdata.RefreshInterval,
		},
		MasterdataRegistry: renderapp.MasterdataRegistryConfig{
			URL:          harukiConfig.Cfg.PJSKRender.MasterdataRegistry.URL,
			PollInterval: harukiConfig.Cfg.PJSKRender.MasterdataRegistry.PollInterval,
			SettleDelays: harukiConfig.Cfg.PJSKRender.MasterdataRegistry.SettleDelays,
		},
		SekaiDBType:       harukiConfig.Cfg.Sekai.DBType,
		SekaiDSN:          harukiConfig.Cfg.Sekai.DBURL,
		SekaiProviderPool: harukiConfig.Cfg.Sekai.ProviderDBPool(),
		UserSnapshot: renderapp.UserSnapshotConfig{
			Provider:         harukiConfig.Cfg.PJSKRender.UserSnapshot.Provider,
			AllowFallback:    harukiConfig.Cfg.PJSKRender.UserSnapshot.AllowFallback,
			UserJSON:         harukiConfig.Cfg.PJSKRender.UserSnapshot.UserJSON,
			MusicMetaJSON:    harukiConfig.Cfg.PJSKRender.UserSnapshot.MusicMetaJSON,
			MySekaiJSON:      harukiConfig.Cfg.PJSKRender.UserSnapshot.MySekaiJSON,
			PrivateDataCache: snapshotCacheLimits(harukiConfig.Cfg.PJSKRender.UserSnapshot.PrivateDataCache),
			BuiltCache:       snapshotCacheLimits(harukiConfig.Cfg.PJSKRender.UserSnapshot.BuiltCache),
			NegativeCacheTTL: harukiConfig.Cfg.PJSKRender.UserSnapshot.NegativeCacheTTL,
		},
		MusicMetaOutputDir: metaOutputDir,
		MusicMetaStore:     cacheTargets.musicMeta,
		MusicMetaSource:    metaSource,
		MusicMetaBaseURL:   metaBaseURL,
		MetaLoader:         metaLoader,
		SKForecast: renderapp.SKForecastConfig{
			LocalBaseURL: harukiConfig.Cfg.PJSKRender.SKForecast.LocalBaseURL,
			ProxyURL:     harukiConfig.Cfg.PJSKRender.SKForecast.ProxyURL,
			Sources: rendersk.ForecastSourceURLs{
				ThirtyThreeKit:         harukiConfig.Cfg.PJSKRender.SKForecast.ThirtyThreeKitURL,
				ThirtyThreeKitCheerful: harukiConfig.Cfg.PJSKRender.SKForecast.ThirtyThreeKitCheerfulURL,
				Moesekai:               harukiConfig.Cfg.PJSKRender.SKForecast.MoesekaiBaseURL,
				SnowyLegacy:            harukiConfig.Cfg.PJSKRender.SKForecast.SnowyLegacyBaseURL,
				SekaRun:                harukiConfig.Cfg.PJSKRender.SKForecast.SekaRunBaseURL,
			},
			CacheStore: cacheTargets.forecast,
			CacheKey:   cacheTargets.forecastKey,
		},
		MySekaiFixtureFriendcodes: rendermysekai.FixtureFriendcodeConfig{
			Disabled:   harukiConfig.Cfg.PJSKRender.MySekaiFixtureFriendcodes.Disabled,
			URL:        harukiConfig.Cfg.PJSKRender.MySekaiFixtureFriendcodes.URL,
			Label:      harukiConfig.Cfg.PJSKRender.MySekaiFixtureFriendcodes.Label,
			TTL:        harukiConfig.Cfg.PJSKRender.MySekaiFixtureFriendcodes.TTL,
			FailureTTL: harukiConfig.Cfg.PJSKRender.MySekaiFixtureFriendcodes.FailureTTL,
			Timeout:    harukiConfig.Cfg.PJSKRender.MySekaiFixtureFriendcodes.Timeout,
		},
		MySekaiHousingCompetitionCacheStore:      cacheTargets.housing,
		MySekaiHousingCompetitionCacheKey:        cacheTargets.housingKey,
		MySekaiHousingCompetitionRefreshInterval: harukiConfig.Cfg.PJSKRender.MySekaiHousingCompetition.RefreshInterval,
		AllowCNMySekai:                           harukiConfig.Cfg.PJSK.AllowCNMySekai,
		ReadOnly:                                 nodeReadOnly(),
		TempProfile:                              harukiConfig.Cfg.Profile.IsTemp(),
		Preview3D: rendercostume.Preview3DConfig{
			Enabled:               harukiConfig.Cfg.PJSKRender.Preview3D.Enabled,
			EngineBaseURL:         harukiConfig.Cfg.PJSKRender.Preview3D.EngineBaseURL,
			EngineBaseURLs:        harukiConfig.Cfg.PJSKRender.Preview3D.EngineBaseURLs,
			StaticRelativeDir:     harukiConfig.Cfg.PJSKRender.Preview3D.StaticRelativeDir,
			StaticOutputDir:       harukiConfig.Cfg.PJSKRender.Preview3D.StaticOutputDir,
			Width:                 harukiConfig.Cfg.PJSKRender.Preview3D.Width,
			Height:                harukiConfig.Cfg.PJSKRender.Preview3D.Height,
			Scale:                 harukiConfig.Cfg.PJSKRender.Preview3D.Scale,
			Timeout:               harukiConfig.Cfg.PJSKRender.Preview3D.Timeout,
			RegistryCacheTTL:      harukiConfig.Cfg.PJSKRender.Preview3D.RegistryCacheTTL,
			CaptureExistsTTL:      harukiConfig.Cfg.PJSKRender.Preview3D.CaptureExistsTTL,
			CaptureMaxConcurrency: harukiConfig.Cfg.PJSKRender.Preview3D.CaptureMaxConcurrency,
			CaptureAcquireTimeout: harukiConfig.Cfg.PJSKRender.Preview3D.CaptureAcquireTimeout,
			TemporaryCaptureTTL:   harukiConfig.Cfg.PJSKRender.Preview3D.TemporaryCaptureTTL,
			CaptureCacheVersion:   harukiConfig.Cfg.PJSKRender.Preview3D.CaptureCacheVersion,
			CameraPreset:          harukiConfig.Cfg.PJSKRender.Preview3D.CameraPreset,
			CameraProfile:         harukiConfig.Cfg.PJSKRender.Preview3D.CameraProfile,
		},
		DeckRecommend: renderapp.DeckRecommendConfig{
			Enabled:                   harukiConfig.Cfg.PJSKRender.DeckRecommend.Enabled,
			Disable:                   harukiConfig.Cfg.PJSKRender.DeckRecommend.Disable,
			DisableReason:             harukiConfig.Cfg.PJSKRender.DeckRecommend.DisableReason,
			ServiceBaseURL:            harukiConfig.Cfg.PJSKRender.DeckRecommend.ServiceBaseURL,
			Targets:                   harukiConfig.Cfg.PJSKRender.DeckRecommend.Targets,
			MasterdataDir:             resolveDeckRecommendMasterdataDir(),
			MasterdataRefreshInterval: harukiConfig.Cfg.PJSKRender.DeckRecommend.MasterdataRefreshInterval,
			RegistryURL:               strings.TrimSpace(harukiConfig.Cfg.PJSKRender.DeckRecommend.RegistryURL),
			AdminToken:                strings.TrimSpace(harukiConfig.Cfg.PJSKRender.DeckRecommend.AdminToken),
			Timeout:                   harukiConfig.Cfg.PJSKRender.DeckRecommend.Timeout,
			MaxRetries:                harukiConfig.Cfg.PJSKRender.DeckRecommend.MaxRetries,
			RetryWaitTime:             harukiConfig.Cfg.PJSKRender.DeckRecommend.RetryWaitTime,
			DefaultAlgs:               harukiConfig.Cfg.PJSKRender.DeckRecommend.DefaultAlgs,
		},
		Stores:        stores,
		ImageHosts:    imageHosts,
		AssetHosts:    assetHosts,
		CensorService: deps.censor,
		Aliases:       sekaiServices.aliases,
		Bindings:      sekaiServices.bindings,
		BanChecker:    sekaiServices.banChecker,
		EventStreams:  deps.eventStreams,
		HMES: subscription.HMESConfig{
			PublicBaseURL:   harukiConfig.Cfg.HMES.PublicBaseURL,
			InternalBaseURL: harukiConfig.Cfg.HMES.InternalBaseURL,
			InternalToken:   harukiConfig.Cfg.HMES.InternalToken,
			UserAgent:       harukiConfig.Cfg.HMES.UserAgent,
		},
	})

	if err := renderInitFailure(mainLogger, runtime, harukiConfig.Cfg.PJSKRender.ImageCache.RenderIndex.RequirePG); err != nil {
		fatalStartup(mainLogger, "PJSK render runtime failed to initialise", "error", err)
	}
	if runtime.Drawing == nil {
		mainLogger.Warn("PJSK render runtime initialized without drawing service", "build_only", true)
	}
	mainLogger.Info("PJSK render runtime initialized", "asset_root_count", len(runtime.AssetRoots()), "bindings", runtime.Bindings != nil, "aliases", runtime.Aliases != nil)
	return runtime
}

// imageCacheBucket is the bucket of an S3 image_cache slot, "" otherwise. It is
// what a Drawing store-ref must name to be adopted.
func imageCacheBucket(c storage.ProviderConfig) string {
	resolved, err := storage.Resolve(c)
	if err != nil || resolved.Scheme != storage.SchemeS3 {
		return ""
	}
	return resolved.Bucket
}

// buildRenderStores opens the five storage slots from pjsk_render.storage,
// deriving absent slots from the legacy directory settings. Nothing reads the
// stores yet; an invalid block still fails startup so misconfiguration is
// caught before a consumer is migrated.
func buildRenderStores(cfg harukiConfig.PJSKRenderConfig, log *harukiLogger.Logger) (storage.Set, error) {
	return storage.BuildSet(cfg.Storage, storage.LegacyRoots{
		AssetPrimary:  cfg.AssetDirs.Primary,
		CacheDir:      cfg.DrawingCache.StorageDir,
		ImageCacheDir: cfg.ImageCache.Dir,
	}, storage.Backends{S3: storages3.Open}, log)
}

// buildOverseasChain opens the bucket and public hosts of
// pjsk_render.overseas; nil when it is off. The bucket gets an I/O budget of
// its own, so a slow line cannot hold up the stores in China.
func buildOverseasChain(cfg harukiConfig.OverseasRenderConfig, log *harukiLogger.Logger) (*renderapp.OverseasConfig, error) {
	if !cfg.Enabled {
		return nil, nil
	}
	objects, hosts, err := openOverseasStore("overseas", cfg.Storage, cfg.Hosts, cfg.HostOrder, log)
	if err != nil {
		return nil, err
	}
	china := cfg.ChinaStore
	chinaObjects, chinaHosts, err := openOverseasStore("overseas.china_store", china.Storage, china.Hosts, china.HostOrder, log)
	if err != nil {
		return nil, err
	}
	assetHosts, err := urlhost.FromList(cfg.AssetsBaseURLs, urlhost.Options{})
	if err != nil {
		return nil, fmt.Errorf("overseas.assets_base_urls: %w", err)
	}
	return &renderapp.OverseasConfig{
		DrawingTargets: cfg.DrawingTargets, DrawingTimeout: cfg.DrawingTimeout, DialTimeout: cfg.DialTimeout,
		PGURL: cfg.PGURL, PGMaxOpen: cfg.PGMaxOpen,
		Objects: objects, Bucket: imageCacheBucket(cfg.Storage), Hosts: hosts,
		AssetHosts: assetHosts,
		ChinaStore: renderapp.ShortLivedStore{
			PGURL: china.PGURL, PGMaxOpen: china.PGMaxOpen, Objects: chinaObjects, Hosts: chinaHosts,
		},
	}, nil
}

func openOverseasStore(name string, cfg storage.ProviderConfig, baseURLs map[string]string, order []string, log *harukiLogger.Logger) (storage.Store, *urlhost.Set, error) {
	hosts, err := urlhost.New(baseURLs, urlhost.Options{Order: order})
	if err != nil {
		return nil, nil, fmt.Errorf("%s.hosts: %w", name, err)
	}
	if imageCacheBucket(cfg) == "" {
		return nil, nil, fmt.Errorf("%s.storage must be an s3 bucket", name)
	}
	stores, err := storage.BuildSet(storage.SetConfig{ImageCache: cfg}, storage.LegacyRoots{}, storage.Backends{S3: storages3.Open}, log)
	if err != nil {
		return nil, nil, fmt.Errorf("%s.storage: %w", name, err)
	}
	return stores.ImageCache, hosts, nil
}

// renderInitFailure classifies the runtime's recorded initialisation error. It
// returns the error when startup must stop (image_cache.render_index.require_pg);
// otherwise it logs the error at ERROR and returns nil, so the runtime starts
// without dedup and the render index.
func renderInitFailure(log *harukiLogger.Logger, runtime interface{ InitError() error }, requirePG bool) error {
	if runtime == nil {
		return nil
	}
	err := runtime.InitError()
	if err == nil {
		return nil
	}
	if requirePG {
		return err
	}
	log.Error("image cache index unavailable; dedup and render index disabled", "error", err)
	return nil
}

// resolveImageCacheTarget applies the image_cache.dir precedence rule to the
// image_cache slot and returns the slot's local root ("" unless it is local).
// An explicit image_cache.dir keeps precedence over storage.image_cache (one
// Warn when both are set), exactly like the other explicit cache paths; delete
// image_cache.dir to move the image cache onto the slot.
func resolveImageCacheTarget(cfg harukiConfig.PJSKRenderConfig, stores *storage.Set, log *harukiLogger.Logger) (string, error) {
	slotCfg := cfg.Storage.ImageCache
	if dir := strings.TrimSpace(cfg.ImageCache.Dir); dir != "" {
		root, err := filepath.Abs(dir)
		if err != nil {
			return "", fmt.Errorf("image_cache.dir: %w", err)
		}
		store, err := storage.NewLocal(root, 0)
		if err != nil {
			return "", fmt.Errorf("image_cache.dir: %w", err)
		}
		if !slotCfg.IsZero() {
			log.Warn("image_cache.dir takes precedence over storage.image_cache",
				"slot", string(storage.SlotImageCache), "slot_root", strings.TrimSpace(slotCfg.Root), "legacy_path", dir)
		}
		stores.ImageCache = store
		return root, nil
	}
	if slotCfg.IsZero() {
		return "", nil
	}
	resolved, err := storage.Resolve(slotCfg)
	if err != nil {
		return "", fmt.Errorf("storage.image_cache: %w", err)
	}
	if resolved.Scheme == storage.SchemeFS {
		return resolved.Root, nil
	}
	return "", nil
}

// errAssetHostsRequired reports an empty public asset host set after the
// assets_base_url derivation (addendum B6 / C4): startup must fail instead of
// silently degrading asset messages to byte responses.
var errAssetHostsRequired = errors.New("asset_dirs.assets_base_urls (or assets_base_url) must name at least one public asset base URL")

// buildRenderHosts builds the per-node image-cache host set (image_cache.hosts,
// derived as {"default": uri} when empty) and the ordered public asset host set
// (asset_dirs.assets_base_urls, derived as [assets_base_url] when empty). The
// asset set is mandatory; the image set stays optional, and a legacy uri that
// is not an absolute http(s) URL only warns because nothing selects image
// hosts yet.
func buildRenderHosts(cfg harukiConfig.PJSKRenderConfig, log *harukiLogger.Logger) (*urlhost.Set, *urlhost.Set, error) {
	imageOpts := urlhost.Options{
		Order:         cfg.ImageCache.HostOrder,
		ProbePath:     strings.TrimSpace(cfg.ImageCache.HostsProbePath),
		ProbeInterval: cfg.ImageCache.HostsProbeInterval,
	}
	imageHosts, err := urlhost.New(cfg.ImageCache.Hosts, imageOpts)
	if err != nil {
		return nil, nil, fmt.Errorf("image_cache.hosts: %w", err)
	}
	if imageHosts.Len() == 0 {
		if uri := strings.TrimSpace(cfg.ImageCache.URI); uri != "" {
			derived, derr := urlhost.New(map[string]string{"default": uri}, imageOpts)
			if derr != nil {
				log.Warn("image_cache.uri is not an absolute http(s) URL; image host set left empty", "error", derr)
			} else {
				imageHosts = derived
			}
		}
	}

	assetURLs := cfg.AssetDirs.AssetsBaseURLs
	if len(assetURLs) == 0 && strings.TrimSpace(cfg.AssetDirs.AssetsBaseURL) != "" {
		assetURLs = []string{cfg.AssetDirs.AssetsBaseURL}
	}
	assetHosts, err := urlhost.FromList(assetURLs, urlhost.Options{})
	if err != nil {
		return nil, nil, fmt.Errorf("asset_dirs.assets_base_urls: %w", err)
	}
	if assetHosts.Len() == 0 {
		return nil, nil, errAssetHostsRequired
	}
	log.Info("public host sets configured", "image_hosts", imageHosts.Len(), "asset_hosts", assetHosts.Len(),
		"image_hosts_probing", imageOpts.ProbePath != "")
	return imageHosts, assetHosts, nil
}

// startRenderHostProbers starts the optional host probers with the run
// context; both are no-ops unless a probe path is configured.
func startRenderHostProbers(ctx context.Context, runtime *renderapp.App) {
	if runtime == nil {
		return
	}
	runtime.ImageHosts.Start(ctx)
	runtime.AssetHosts.Start(ctx)
}

func resolveDeckRecommendMasterdataDir() string {
	return strings.TrimSpace(harukiConfig.Cfg.PJSKRender.DeckRecommend.MasterdataDir)
}

// Keys of the Cloud-private cache objects on the cache slot.
const (
	skForecastCacheKey         storage.Key = "sk_forecast_cache.json"
	housingCompetitionCacheKey storage.Key = "mysekai_housing_competition_stats.json"
)

// renderCacheTargets names where each Cloud-private cache is persisted. A nil
// store means the cache is not persisted, exactly as when no path was set.
type renderCacheTargets struct {
	forecast    storage.Store
	forecastKey storage.Key
	housing     storage.Store
	housingKey  storage.Key
	musicMeta   storage.Store
}

// resolveRenderCacheTargets picks the store and key of each Cloud-private
// cache. An explicit per-feature path (sk_forecast.cache_path,
// mysekai_housing_competition.cache_path, music_meta.output_dir) keeps
// precedence and lands at exactly its old location through a local store; a
// configured storage.cache slot then only earns a Warn. Without an explicit
// path the forecast and housing caches use the cache slot, which itself
// derives from drawing_cache.storage_dir. music_metas were never persisted
// under drawing_cache.storage_dir, so they use the slot only when
// storage.cache is configured explicitly.
func resolveRenderCacheTargets(cfg harukiConfig.PJSKRenderConfig, stores storage.Set, log *harukiLogger.Logger) (renderCacheTargets, error) {
	slotConfigured := !cfg.Storage.Cache.IsZero()
	slot := enabledStore(stores.Cache)
	var targets renderCacheTargets
	var err error
	targets.forecast, targets.forecastKey, err = resolveCacheFile(cfg.SKForecast.CachePath, "sk_forecast.cache_path", slot, skForecastCacheKey, cfg.Storage.Cache, log)
	if err != nil {
		return renderCacheTargets{}, err
	}
	targets.housing, targets.housingKey, err = resolveCacheFile(cfg.MySekaiHousingCompetition.CachePath, "mysekai_housing_competition.cache_path", slot, housingCompetitionCacheKey, cfg.Storage.Cache, log)
	if err != nil {
		return renderCacheTargets{}, err
	}
	if dir := strings.TrimSpace(cfg.MusicMeta.OutputDir); dir != "" {
		warnExplicitCachePath(log, "music_meta.output_dir", dir, cfg.Storage.Cache)
		targets.musicMeta, err = storage.NewLocalAt(dir, 0)
		if err != nil {
			return renderCacheTargets{}, fmt.Errorf("music_meta.output_dir: %w", err)
		}
	} else if slotConfigured {
		targets.musicMeta = slot
	}
	return targets, nil
}

func resolveCacheFile(explicitPath, legacyKey string, slot storage.Store, slotKey storage.Key, slotCfg storage.ProviderConfig, log *harukiLogger.Logger) (storage.Store, storage.Key, error) {
	explicitPath = strings.TrimSpace(explicitPath)
	if explicitPath == "" {
		if slot == nil {
			return nil, "", nil
		}
		return slot, slotKey, nil
	}
	warnExplicitCachePath(log, legacyKey, explicitPath, slotCfg)
	store, err := storage.NewLocalAt(filepath.Dir(explicitPath), 0)
	if err != nil {
		return nil, "", fmt.Errorf("%s: %w", legacyKey, err)
	}
	return store, storage.Key(filepath.Base(explicitPath)), nil
}

// warnExplicitCachePath logs the one startup Warn for an explicit legacy path
// that shadows a configured storage.cache slot.
func warnExplicitCachePath(log *harukiLogger.Logger, legacyKey, legacyPath string, slotCfg storage.ProviderConfig) {
	if slotCfg.IsZero() {
		return
	}
	log.Warn("storage slot root disagrees with legacy path",
		"slot", string(storage.SlotCache), "slot_root", strings.TrimSpace(slotCfg.Root),
		"legacy_key", legacyKey, "legacy_path", legacyPath)
}

// enabledStore returns store, or nil when it is absent or Disabled(), so a
// cache with nowhere to persist skips encoding entirely.
func enabledStore(store storage.Store) storage.Store {
	if store == nil || store == storage.Disabled() {
		return nil
	}
	return store
}

// validateBotAuthSecrets fails fast when a bot JWT signing secret is empty.
// An empty HMAC key signs/verifies tokens with a zero-length key, which is
// forgeable — the Noise keys are already validated the same way, and bot auth
// routes are always registered, so these must be configured too.
func validateBotAuthSecrets(mainLogger *harukiLogger.Logger) {
	if strings.TrimSpace(harukiConfig.Cfg.HarukiBotDB.SessionSignToken) == "" {
		fatalStartup(mainLogger, "bot session signing token is not configured")
	}
	if strings.TrimSpace(harukiConfig.Cfg.HarukiBotDB.CredentialSignToken) == "" {
		fatalStartup(mainLogger, "bot credential signing token is not configured")
	}
}

// initManifestSigner loads the online Ed25519 manifest signing key. A missing
// key is tolerated so local development works unsigned, but production logs a
// warning: AuthV3 clients are expected to verify manifests.
func initManifestSigner(mainLogger *harukiLogger.Logger) *trustsign.Signer {
	botCfg := harukiConfig.Cfg.HarukiBotDB
	seedHex := strings.TrimSpace(botCfg.ManifestSigningKey)
	if seedHex == "" {
		if harukiConfig.Cfg.Profile.IsProduction() {
			mainLogger.Warn("manifest signing key is not configured; command manifests are served unsigned")
		}
		return nil
	}
	keyID := strings.TrimSpace(botCfg.ManifestSigningKeyID)
	if keyID == "" {
		fatalStartup(mainLogger, "manifest_signing_key_id is required when manifest_signing_key is set")
	}
	signer, err := trustsign.NewSignerFromHex(keyID, seedHex)
	if err != nil {
		fatalStartup(mainLogger, "invalid manifest signing key", "error_type", fmt.Sprintf("%T", err))
	}
	mainLogger.Info("manifest signing enabled", "algorithm", trustsign.Algorithm, "key_id", keyID, "public_key", signer.PublicKeyHex())
	return signer
}

func initNoiseKeyRing(mainLogger *harukiLogger.Logger) *crypto.KeyRing {
	botCfg := harukiConfig.Cfg.HarukiBotDB
	keys := make([]crypto.StaticKey, 0, 1+len(botCfg.NoiseKeys))
	if legacy := strings.TrimSpace(botCfg.NoisePrivateKey); legacy != "" {
		keys = append(keys, crypto.StaticKey{ID: crypto.DefaultKeyID, Pair: parseNoisePrivateKey(mainLogger, "noise_private_key", legacy)})
	}
	for i, entry := range botCfg.NoiseKeys {
		field := fmt.Sprintf("noise_keys[%d]", i)
		keyID := strings.TrimSpace(entry.KeyID)
		if keyID == "" {
			fatalStartup(mainLogger, "Noise key id is empty", "config_field", field)
		}
		keys = append(keys, crypto.StaticKey{ID: keyID, Pair: parseNoisePrivateKey(mainLogger, field, entry.PrivateKey)})
	}
	if len(keys) == 0 {
		fatalStartup(mainLogger, "Noise private key is not configured")
	}
	ring, err := crypto.NewKeyRing(keys...)
	if err != nil {
		fatalStartup(mainLogger, "invalid Noise key ring", "error_type", fmt.Sprintf("%T", err), "detail", err.Error())
	}
	for i, key := range ring.Keys() {
		role := "rotation"
		if i == 0 {
			role = "primary"
		}
		mainLogger.Info("Noise NK static key loaded", "key_id", key.ID, "role", role, "public_key", hex.EncodeToString(key.Pair.Public))
	}
	return ring
}

func parseNoisePrivateKey(mainLogger *harukiLogger.Logger, field string, keyHex string) *crypto.KeyPair {
	privBytes, err := hex.DecodeString(strings.TrimSpace(keyHex))
	if err != nil {
		fatalStartup(mainLogger, "invalid Noise private key hex", "config_field", field, "error_type", fmt.Sprintf("%T", err))
	}
	if len(privBytes) != 32 {
		fatalStartup(mainLogger, "Noise private key has invalid length", "config_field", field, "key_bytes", len(privBytes))
	}
	kp, err := crypto.KeyPairFromPrivate(privBytes)
	if err != nil {
		fatalStartup(mainLogger, "failed to derive Noise key pair", "config_field", field, "error_type", fmt.Sprintf("%T", err))
	}
	return kp
}

func censorDBConfigured() bool {
	cfg := harukiConfig.Cfg.Censor
	return strings.TrimSpace(cfg.CensorDBType) != "" && strings.TrimSpace(cfg.CensorDBURL) != ""
}

func openCensorClient() (*censorDB.Client, error) {
	cfg := harukiConfig.Cfg.Censor
	drv, err := openEntDriver("censor", cfg.CensorDBType, cfg.CensorDBURL, cfg.DBPool())
	if err != nil {
		return nil, err
	}
	return censorDB.NewClient(censorDB.Driver(drv)), nil
}

// imageModerationConfigured reports whether Tencent IMS credentials are set.
// With them, profile background moderation is mandatory: when the censor
// service cannot be built, uploads fail closed rather than run unmoderated.
func imageModerationConfigured() bool {
	cfg := harukiConfig.Cfg.Censor
	return strings.TrimSpace(cfg.TencentSecretID) != "" && strings.TrimSpace(cfg.TencentSecretKey) != ""
}

func initCensorIfEnabled(ctx context.Context, mainLogger *harukiLogger.Logger) *censor.Service {
	required := imageModerationConfigured()
	if !censorDBConfigured() {
		if required {
			mainLogger.Error("image moderation is configured but censor_db_type/censor_db_url are not set; profile background uploads will be refused",
				"event", "censor_unavailable")
		}
		return nil
	}
	ctx = ensureContext(ctx)
	cfg := harukiConfig.Cfg.Censor

	censorClient, err := openCensorClient()
	if err != nil {
		logCensorUnavailable(mainLogger, required, "failed to connect to Censor DB", err)
		return nil
	}
	if autoMigrateEnabled() {
		if err := censorClient.Schema.Create(ctx, keepUnknownSchema); err != nil {
			logCensorUnavailable(mainLogger, required, "failed to create schema for Censor DB", err)
			_ = censorClient.Close()
			return nil
		}
	}
	installEntTracing(censorClient)

	svc := censor.NewService(
		cfg.BaiduAPIKey, cfg.BaiduSecret,
		cfg.TencentSecretID, cfg.TencentSecretKey, cfg.TencentRegion, cfg.TencentBizType,
		censorClient,
	)

	mainLogger.Info("censor service initialized", "image_moderation", svc.ImageModerationEnabled())
	return svc
}

// logCensorUnavailable logs a censor DB failure without the DSN. When image
// moderation is required it also states that uploads now fail closed.
func logCensorUnavailable(mainLogger *harukiLogger.Logger, required bool, msg string, err error) {
	if required {
		msg += "; image moderation is configured, so profile background uploads will be refused"
	}
	mainLogger.Error(msg, "event", "censor_unavailable", "error_type", fmt.Sprintf("%T", err))
}

// initBuildPolicy loads the client build policy (release allowlist and
// revocations). Without a path the policy is off; with a path but no explicit
// mode it runs log-only so unlisted builds are measured before being refused.
func initBuildPolicy(mainLogger *harukiLogger.Logger) *buildpolicy.Store {
	botCfg := harukiConfig.Cfg.HarukiBotDB
	path := strings.TrimSpace(botCfg.BuildPolicyPath)
	mode, err := buildpolicy.ParseMode(botCfg.BuildPolicyMode, path != "")
	if err != nil {
		fatalStartup(mainLogger, "invalid build_policy_mode", "error_type", fmt.Sprintf("%T", err))
	}
	if mode == buildpolicy.ModeOff {
		if harukiConfig.Cfg.Profile.IsProduction() {
			mainLogger.Warn("client build policy is off; build_id is recorded but never enforced")
		}
		return nil
	}
	if path == "" {
		fatalStartup(mainLogger, "build_policy_path is required when build_policy_mode is not off")
	}
	var rootPub ed25519.PublicKey
	if pubHex := strings.TrimSpace(botCfg.BuildPolicyRootPublicKey); pubHex != "" {
		rootPub, err = trustsign.ParsePublicKeyHex(pubHex)
		if err != nil {
			fatalStartup(mainLogger, "invalid build_policy_root_public_key", "error_type", fmt.Sprintf("%T", err))
		}
	} else if harukiConfig.Cfg.Profile.IsProduction() {
		mainLogger.Warn("build policy is not signature-verified; set build_policy_root_public_key to pin the offline root")
	}
	// The root-signed keyset served to clients also carries the delegated
	// release signing keys, so the same file authorises policy signatures.
	keysetPath := strings.TrimSpace(botCfg.TrustKeysetPath)
	if rootPub != nil && keysetPath == "" {
		mainLogger.Warn("build policy accepts root-signed envelopes only; set trust_keyset_path to honour delegated release keys")
	}
	store := buildpolicy.NewStore(path, mode, rootPub, keysetPath)
	if doc, err := store.Document(); err != nil {
		mainLogger.Warn("client build policy could not be loaded; logins are admitted fail-open until it is",
			"build_policy_path", path, "error_type", fmt.Sprintf("%T", err))
	} else {
		mainLogger.Info("client build policy loaded",
			"build_policy_mode", string(mode), "policy_version", doc.Version, "builds", len(doc.Builds),
			"revoked_versions", len(doc.RevokedVersions), "revoked_bots", len(doc.RevokedBots),
			"blocked_sources", len(doc.BlockedSources), "signature_verified", rootPub != nil,
			"signed_by", doc.SignedBy)
	}
	return store
}

// initBotAppCheck builds the check of requests against the apps registered in the
// Bot database, or nil without that database. The configured mode applies to
// official QQ bots; Discord and Telegram are always enforced.
func initBotAppCheck(mainLogger *harukiLogger.Logger, client *botDB.Client) *botapps.Checker {
	botCfg := harukiConfig.Cfg.HarukiBotDB
	mode, err := botapps.ParseMode(botCfg.QQBotAppCheckMode)
	if err != nil {
		fatalStartup(mainLogger, "invalid qqbot_app_check_mode; want off, log-only or enforce")
	}
	if client == nil {
		mainLogger.Warn("there are no registered apps without a Bot database; Discord and Telegram requests are refused")
		return nil
	}
	if mode == botapps.ModeOff {
		mainLogger.Warn("official bot requests are not checked against registered apps")
	} else {
		mainLogger.Info("official bot requests are checked against registered apps",
			"mode", string(mode), "log_only_bots", len(botCfg.QQBotAppCheckLogOnlyBots))
	}
	return botapps.NewChecker(botapps.DatabaseSource(client), mode, botCfg.QQBotAppCheckLogOnlyBots)
}

// sessionPolicyFor converts a possibly-nil store into the api.SessionPolicy
// interface without smuggling a typed nil through it.
func sessionPolicyFor(store *buildpolicy.Store) api.SessionPolicy {
	if store == nil {
		return nil
	}
	return store
}

// initSecurityMonitor wires the security event funnel to Redis-backed
// counters and the alert webhook.
func initSecurityMonitor(mainLogger *harukiLogger.Logger, redisClient *redis.Client) *secevent.Monitor {
	secCfg := harukiConfig.Cfg.Security
	var counter secevent.Counter
	if redisClient != nil {
		counter = redisSecurityCounter{rc: redisClient}
	}
	monitor := secevent.New(secevent.Config{
		WebhookURL:   secCfg.AlertWebhookURL,
		WebhookToken: secCfg.AlertWebhookToken,
		Threshold:    secCfg.AlertThreshold,
		Window:       secCfg.AlertWindow,
		Node:         harukiConfig.Cfg.Node.Name,
	}, counter)
	if strings.TrimSpace(secCfg.AlertWebhookURL) == "" && harukiConfig.Cfg.Profile.IsProduction() {
		mainLogger.Warn("security alert webhook is not configured; alerts are logged only")
	}
	return monitor
}

// authIPBanSweepInterval is how often expired login IP bans are logged.
const authIPBanSweepInterval = time.Minute

// initAuthIPBan builds the AuthV3 login IP ban; see buildAuthIPBan.
func initAuthIPBan(ctx context.Context, mainLogger *harukiLogger.Logger, app *fiber.App, redisClient *redis.Client, reporter secevent.Reporter) *authban.Guard {
	guard, err := buildAuthIPBan(ctx, mainLogger, app, redisClient, reporter)
	if err != nil {
		fatalStartup(mainLogger, "invalid security.auth_ip_ban.never_ban_cidrs", "error_type", fmt.Sprintf("%T", err))
	}
	return guard
}

// buildAuthIPBan returns nil when the ban is disabled in config or Redis is
// missing. With block_bot_routes it also guards every bot route, so it must
// run before those routes are registered. The expiry sweeper stops with ctx.
func buildAuthIPBan(ctx context.Context, mainLogger *harukiLogger.Logger, app *fiber.App, redisClient *redis.Client, reporter secevent.Reporter) (*authban.Guard, error) {
	cfg, enabled := authban.ConfigFromSettings(harukiConfig.Cfg.Security.AuthIPBan)
	if !enabled {
		mainLogger.Info("auth ip ban disabled")
		return nil, nil
	}
	if redisClient == nil {
		mainLogger.Warn("auth ip ban needs Redis; disabled")
		return nil, nil
	}
	guard, err := authban.New(cfg, redisClient, reporter)
	if err != nil {
		return nil, err
	}
	if guard.BlocksBotRoutes() {
		app.Use(guard.BotRoutesMiddleware())
	}
	go guard.RunExpirySweeper(ensureContext(ctx), authIPBanSweepInterval)
	eff := guard.Config()
	mainLogger.Info("auth ip ban enabled",
		"threshold", eff.Threshold, "window", eff.Window.String(),
		"ban_duration", eff.BanDuration.String(), "max_ban_duration", eff.MaxBanDuration.String(),
		"count_build_rejected", eff.CountBuildRejected, "exempt_known_bots", eff.ExemptKnownBots,
		"block_bot_routes", eff.BlockBotRoutes, "extra_never_ban", len(eff.NeverBan))
	return guard, nil
}

type redisSecurityCounter struct{ rc *redis.Client }

func (c redisSecurityCounter) Incr(ctx context.Context, key string) (int64, error) {
	return c.rc.Incr(ctx, key).Result()
}

func (c redisSecurityCounter) Expire(ctx context.Context, key string, ttl time.Duration) error {
	return c.rc.Expire(ctx, key, ttl).Err()
}

// An explicit instance name preserves warm caches across restarts. The hostname
// fallback isolates simultaneous containers rather than sharing a writable key.
func cachePersistenceNamespace(configured string) string {
	if configured = strings.TrimSpace(configured); configured != "" {
		return configured
	}
	hostname, _ := os.Hostname()
	if hostname == "" {
		return ""
	}
	return fmt.Sprintf("%s-%d", hostname, os.Getpid())
}
