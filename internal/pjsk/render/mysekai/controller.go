package mysekai

import (
	"context"
	"path/filepath"
	"strings"

	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/assets"
	"haruki-cloud/internal/pjsk/render/common"
	"haruki-cloud/internal/pjsk/render/snapshot"
	"haruki-cloud/internal/storage"
)

var (
	mysekaiMapSiteOrder   = []int{5, 6, 7, 8}
	mysekaiMapSiteConfigs = map[int]mysekaiMapSiteConfig{
		5: {
			SiteImageName: "grassland",
			GridSize:      33.333,
			OffsetX:       0,
			OffsetZ:       -60,
			DirX:          -1,
			DirZ:          -1,
			RevXZ:         true,
			CropBBox:      []int{300, 0, 1280, 1080},
		},
		6: {
			SiteImageName: "beach",
			GridSize:      20.513,
			OffsetX:       0,
			OffsetZ:       80,
			DirX:          1,
			DirZ:          -1,
			RevXZ:         false,
			CropBBox:      []int{300, 0, 1280, 1080},
		},
		7: {
			SiteImageName: "flowergarden",
			GridSize:      24.806,
			OffsetX:       -62.015,
			OffsetZ:       20.672,
			DirX:          -1,
			DirZ:          -1,
			RevXZ:         true,
			CropBBox:      []int{350, 0, 1280, 1080},
		},
		8: {
			SiteImageName: "memorialplace",
			GridSize:      21.333,
			OffsetX:       0,
			OffsetZ:       -130,
			DirX:          1,
			DirZ:          -1,
			RevXZ:         false,
			CropBBox:      []int{200, 0, 1280, 1080},
		},
	}
)

func newMasterdataResolver(opts MasterdataOptions) *masterdataResolver {
	return &masterdataResolver{
		registryURL:   strings.TrimSpace(opts.RegistryURL),
		databases:     databasesByRegion(opts.Databases),
		localDir:      cleanMasterdataDir(opts.LocalDir),
		allowFallback: opts.AllowFallback,
		cache:         make(map[string]masterdataSource),
	}
}

// databasesByRegion copies the per-region row stores keyed by the resolved
// region, dropping nil entries.
func databasesByRegion(databases map[renderregion.Value]DatabaseMasterdata) map[renderregion.Value]DatabaseMasterdata {
	result := make(map[renderregion.Value]DatabaseMasterdata, len(databases))
	for region, rows := range databases {
		if rows != nil {
			result[renderregion.WithDefault(region)] = rows
		}
	}
	return result
}

func cleanMasterdataDir(dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return ""
	}
	return filepath.Clean(dir)
}

func (r *masterdataResolver) Resolve(region renderregion.Value) masterdataSource {
	// Lifecycle: used by NewController to bind the default region at construction.
	return r.ResolveContext(context.Background(), region)
}

// ResolveContext returns the region's source bound to ctx. Building a
// source does no I/O (the database rows come from the render provider,
// which owns the connection), so each region is built once and cached,
// including a region with no source at all. Whether a region has a database
// is static configuration: a row store whose database is down at startup
// still reports one and recovers on its own once the database answers.
func (r *masterdataResolver) ResolveContext(ctx context.Context, region renderregion.Value) masterdataSource {
	if r == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	resolved := renderregion.WithDefault(region)
	key := resolved.String()

	r.mu.RLock()
	cached, ok := r.cache[key]
	r.mu.RUnlock()
	if ok {
		return bindMasterdataContext(cached, ctx)
	}

	r.mu.Lock()
	if existing, exists := r.cache[key]; exists {
		cached = existing
	} else {
		cached = r.build(resolved)
		r.cache[key] = cached
	}
	r.mu.Unlock()
	return bindMasterdataContext(cached, ctx)
}

func (r *masterdataResolver) build(region renderregion.Value) masterdataSource {
	if r == nil {
		return nil
	}

	var primary masterdataSource
	if source := newDatabaseMasterdataSource(r.databases[region]); source != nil {
		primary = source
	}

	var fallback masterdataSource
	if r.allowFallback {
		regionDir := ""
		if r.localDir != "" {
			regionDir = filepath.Join(r.localDir, region.String())
		}
		if store := newLocalMasterdataStore(regionDir, r.localDir); store != nil && store.Configured() {
			fallback = store
		}
	}

	var source masterdataSource
	switch {
	case primary != nil && fallback != nil:
		source = newLayeredMasterdataSource(primary, fallback)
	case primary != nil:
		source = primary
	case fallback != nil:
		source = fallback
	default:
		return nil
	}
	return newRegistryMasterdataStore(r.registryURL, region.String(), source)
}

// NewController creates a mysekai Controller. A region with an entry in
// Databases reads its master tables from the sekai database through that
// row store (the render provider's). AllowFallback is a
// legacy/dev escape hatch for reading JSON files from LocalDir; production
// should keep it disabled so DB gaps are visible instead of hidden by files.
func NewController(drawingClient *drawing.HarukiDrawingClient, snapshot snapshot.Snapshot, defaultRegion renderregion.Value, assetHelper *assets.AssetHelper, mdOpts MasterdataOptions) *Controller {
	region := renderregion.WithDefault(defaultRegion)
	resolver := newMasterdataResolver(mdOpts)
	md := resolver.Resolve(region)
	reader := assets.ReaderOr(mdOpts.AssetReader, assetHelper)
	cacheStore, statsKey := housingCompetitionCacheStore(mdOpts)
	stats := newHousingCompetitionStatsCacheWithStore(cacheStore, statsKey, mdOpts.HousingCompetitionRefreshInterval)
	if mdOpts.HousingCompetitionCacheStore == nil {
		stats.loadLocalSnapshot()
	}
	return &Controller{
		drawing:                 drawingClient,
		snapshot:                snapshot,
		masterdata:              md,
		resolver:                resolver,
		defaultRegion:           region,
		nicknames:               common.DefaultNicknames(),
		assets:                  assetHelper,
		assetReader:             reader,
		housingCompetitionStats: stats,
		housingCompetitionBanners: newHousingCompetitionBannerCache(
			cacheStore,
			reader,
			mdOpts.AssetHosts,
		),
		friendcodes: newFixtureFriendcodeSource(mdOpts.FixtureFriendcodes),
	}
}

// housingCompetitionCacheStore picks the store holding the housing stats
// object and the banner cache: the configured store and key, else a local
// store at the directory of HousingCompetitionStatsCachePath (so the banners
// keep landing next to the stats file), else none.
func housingCompetitionCacheStore(opts MasterdataOptions) (storage.Store, storage.Key) {
	if opts.HousingCompetitionCacheStore != nil {
		key := opts.HousingCompetitionStatsCacheKey
		if key == "" {
			key = DefaultHousingCompetitionStatsCacheKey
		}
		return opts.HousingCompetitionCacheStore, key
	}
	return localHousingCompetitionCacheStore(opts.HousingCompetitionStatsCachePath)
}

func (c *Controller) WithContext(ctx context.Context) *Controller {
	if c == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	clone := *c
	clone.requestCtx = ctx
	clone.drawing = c.drawing.WithContext(ctx)
	clone.assets = c.assets.WithContext(ctx)
	clone.masterdata = bindMasterdataContext(c.masterdata, ctx)
	return &clone
}

func bindMasterdataContext(source masterdataSource, ctx context.Context) masterdataSource {
	if contextual, ok := source.(contextualMasterdataSource); ok {
		return contextual.WithContext(ctx)
	}
	return source
}

// regionPath resolves a region-specific asset path through the AssetHelper.
// For paths starting with "mysekai/", "event/", "gacha/" the ondemand mode is
// tried first; for others startapp is tried first.
func (c *Controller) regionPath(region renderregion.Value, relPath string) string {
	return assets.ResolveRegionAssetPath(c.assets, region.String(), relPath)
}

// staticPath resolves a path under the Drawing API's static_images directory.
func (c *Controller) staticPath(relPath string) string {
	relPath = strings.TrimSpace(strings.TrimPrefix(relPath, "/"))
	if relPath == "" {
		return ""
	}

	resolved := filepath.ToSlash(strings.TrimSpace(assets.ResolveAssetPath(c.assets, assets.StaticImagesDir, relPath)))
	if resolved == "" {
		return filepath.ToSlash(filepath.Join(assets.StaticImagesDir, relPath))
	}
	if strings.HasPrefix(resolved, "http://") || strings.HasPrefix(resolved, "https://") {
		return resolved
	}
	if strings.HasPrefix(resolved, assets.StaticImagesDir+"/") {
		return resolved
	}
	if relative := strings.TrimPrefix(c.assets.RelativePath(resolved), "./"); relative != resolved && strings.HasPrefix(relative, assets.StaticImagesDir+"/") {
		return relative
	}

	// Never return local absolute filesystem paths to Drawing API. Cloud and
	// Drawing may run in different containers, so absolute paths here are often
	// unreadable on the Drawing side.
	if filepath.IsAbs(resolved) {
		return filepath.ToSlash(filepath.Join(assets.StaticImagesDir, relPath))
	}

	return resolved
}

// WithSnapshot returns a shallow copy of this Controller that uses the given
// snapshot instead of the one configured at construction time. This is used by
// the bridge layer to inject a live Toolbox snapshot on a per-request basis.
func (c *Controller) WithSnapshot(s snapshot.Snapshot) *Controller {
	if c == nil {
		return nil
	}
	clone := *c
	clone.snapshot = s
	clone.decoded = &snapshotDecodeMemo{}
	return &clone
}

// WithMySekaiData returns a shallow copy that uses raw mysekai JSON bytes
// directly, without going through the snapshot.Service merge path. This is
// the preferred injection for mysekai-only commands: suite data is not needed
// because the profile card comes from the public API via query.Profile.
func (c *Controller) WithMySekaiData(data []byte) *Controller {
	if c == nil || len(data) == 0 {
		return nil
	}
	clone := *c
	clone.rawMySekaiJSON = data
	clone.decoded = &snapshotDecodeMemo{}
	return &clone
}

func (c *Controller) withRegion(region string) *Controller {
	if c == nil {
		return nil
	}

	clone := *c
	resolved := c.resolveRegion(region)
	clone.defaultRegion = resolved
	if c.resolver != nil {
		clone.masterdata = c.resolver.ResolveContext(c.requestCtx, resolved)
	}
	return &clone
}

func (c *Controller) Close() {
	if c == nil || c.resolver == nil {
		return
	}
	c.resolver.Close()
}

// ResetMasterdataCache invalidates the registry and local file tables cached
// for every resolved region; the next lookup reloads them. The database rows
// belong to the render provider, which the same refresh resets first.
func (c *Controller) ResetMasterdataCache() {
	if c == nil || c.resolver == nil {
		return
	}
	c.resolver.ResetMasterdataCache()
}

func (r *masterdataResolver) ResetMasterdataCache() {
	if r == nil {
		return
	}
	r.mu.RLock()
	sources := make([]masterdataSource, 0, len(r.cache))
	for _, source := range r.cache {
		sources = append(sources, source)
	}
	r.mu.RUnlock()

	for _, source := range sources {
		if resetter, ok := source.(resettableMasterdataSource); ok {
			resetter.resetCache()
		}
	}
}

func (r *masterdataResolver) Close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, source := range r.cache {
		if closer, ok := source.(interface{ Close() }); ok {
			closer.Close()
		}
	}
	r.cache = make(map[string]masterdataSource)
}
