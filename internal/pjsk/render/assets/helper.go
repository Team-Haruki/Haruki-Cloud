package assets

import (
	"container/list"
	"context"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/sync/singleflight"

	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/storage"
	"haruki-cloud/utils/logger"
)

// AssetHelper resolves assets against a primary directory with legacy
// fallbacks and, once WithStore attached the assets slot, against the store
// when no local root answers.
type AssetHelper struct {
	roots           []string
	ctx             context.Context
	fs              assetFileSystem
	directoryCache  *assetDirectoryCache
	resolutionCache *assetResolutionCache
	store           *storeProbe
	metadata        MetadataIndex
}

type assetFileSystem interface {
	Stat(name string) (fs.FileInfo, error)
	ReadDir(name string) ([]fs.DirEntry, error)
}

type osAssetFileSystem struct{}

func (osAssetFileSystem) Stat(name string) (fs.FileInfo, error) {
	return os.Stat(name)
}

func (osAssetFileSystem) ReadDir(name string) ([]fs.DirEntry, error) {
	return os.ReadDir(name)
}

type assetDirectoryCache struct {
	mu         sync.Mutex
	entries    map[string]*assetDirectoryCacheEntry
	recent     list.List
	indexed    int
	maxEntries int
	maxNames   int
	loads      singleflight.Group
}

type assetDirectoryCacheEntry struct {
	index   *assetDirectoryIndex
	element *list.Element
}

type assetDirectoryIndex struct {
	modTime time.Time
	exact   map[string]string
	folded  map[string]string
}

const (
	assetDirectoryMaxEntries  = 4_096
	assetDirectoryMaxNames    = 262_144
	assetResolutionTTL        = 30 * time.Second
	assetResolutionMaxEntries = 65_536
)

type assetResolutionCache struct {
	mu         sync.Mutex
	entries    map[string]*assetResolutionEntry
	recent     list.List
	loads      singleflight.Group
	ttl        time.Duration
	maxEntries int
	generation uint64
}

type assetResolutionEntry struct {
	path      string
	expiresAt time.Time
	element   *list.Element
}

type assetResolutionFlightResult struct {
	path       string
	operations []commandtrace.Stats
}

type assetDirectoryFlightResult struct {
	index      *assetDirectoryIndex
	err        error
	operations []commandtrace.Stats
}

func NewAssetHelper(primary string, legacy []string) *AssetHelper {
	var roots []string
	seen := make(map[string]struct{})

	appendRoot := func(path string) {
		clean := strings.TrimSpace(path)
		if clean == "" {
			return
		}
		clean = normalizeAssetRoot(clean)
		if clean == "." {
			return
		}
		if _, ok := seen[clean]; ok {
			return
		}
		seen[clean] = struct{}{}
		roots = append(roots, clean)
	}

	appendRoot(primary)
	for _, dir := range legacy {
		appendRoot(dir)
	}
	if len(roots) == 0 {
		roots = []string{"."}
	}

	return &AssetHelper{
		roots: roots,
		fs:    osAssetFileSystem{},
		directoryCache: &assetDirectoryCache{
			entries:    make(map[string]*assetDirectoryCacheEntry),
			maxEntries: assetDirectoryMaxEntries,
			maxNames:   assetDirectoryMaxNames,
		},
		resolutionCache: &assetResolutionCache{
			entries:    make(map[string]*assetResolutionEntry),
			ttl:        assetResolutionTTL,
			maxEntries: assetResolutionMaxEntries,
		},
	}
}

// WithContext returns a shallow copy that records filesystem operations in the
// command trace carried by ctx. The directory cache remains shared by all copies.
func (h *AssetHelper) WithContext(ctx context.Context) *AssetHelper {
	if h == nil {
		return nil
	}
	clone := *h
	if h.store != nil && ctx != nil {
		// Copies made for one request share its store-probe budget.
		ctx = WithProbeBudget(ctx)
	}
	clone.ctx = ctx
	return &clone
}

// WithStore attaches the assets store that region path choice consults when
// no local root is configured or every local root misses. A nil or Disabled
// store detaches it. The probe is shared by every WithContext copy; WithStore
// mutates and returns h so the composition root can chain it.
func (h *AssetHelper) WithStore(store storage.Store, cfg StoreProbeConfig, log *logger.Logger) *AssetHelper {
	if h == nil {
		return nil
	}
	if store == nil || store == storage.Disabled() {
		h.store = nil
		return h
	}
	h.store = newStoreProbe(store, cfg, log)
	h.store.metadata = h.metadata
	return h
}

// WarmUp lists the probe's configured warm prefixes so the first renders
// after a restart find their directory listings cached. It returns when the
// prefixes are listed or ctx ends; without a store it is a no-op.
func (h *AssetHelper) WarmUp(ctx context.Context) {
	if !h.ProbesStore() {
		return
	}
	h.store.warm(ctx)
}

// WarmLoop runs WarmUp and then keeps the warm prefixes' listings fresh
// every StoreProbeConfig.WarmInterval until ctx ends or the helper closes.
func (h *AssetHelper) WarmLoop(ctx context.Context) {
	if !h.ProbesStore() {
		return
	}
	h.store.warmLoop(ctx)
}

// ProbesStore reports whether region path choice can consult a store.
func (h *AssetHelper) ProbesStore() bool {
	return h != nil && h.store != nil
}

// resolveStorePath returns the first candidate Drawing path whose object
// exists in the store, with each segment's case corrected to the stored
// spelling. A store failure ends the search (the probe logs it) so the caller
// falls back to its first candidate. definite reports a miss the store
// answered for every candidate, as opposed to one cut short by a failure.
func (h *AssetHelper) resolveStorePath(candidates []string) (path string, found, definite bool) {
	if !h.ProbesStore() {
		return "", false, false
	}
	ctx := h.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	// Cache the successful ordered choice, not just each individual key. A
	// fallback hit makes rechecking its known-missing predecessors unnecessary.
	selectionKey := assetResolutionKey(candidates)
	generation := h.store.selections.currentGeneration()
	indexed := false
	if h.store.metadata != nil {
		for _, candidate := range candidates {
			key, valid := candidateKey(candidate)
			if valid {
				_, _, authoritative := h.store.metadata.Lookup(key)
				indexed = indexed || authoritative
			}
		}
	}
	if resolved, ok := h.store.selections.lookup(selectionKey, h.store.now()); ok && !indexed {
		commandtrace.RecordOperation(ctx, "asset.store_selection_cache_hit", 0)
		return resolved, true, true
	}
	commandtrace.RecordOperation(ctx, "asset.store_selection_cache_miss", 0)
	expiresAt := h.store.now().Add(min(h.store.cfg.ListingTTL, h.store.cfg.PositiveTTL))
	probed := false
	for _, candidate := range candidates {
		key, ok := candidateKey(candidate)
		if !ok {
			continue
		}
		resolved, found, err := h.store.resolve(ctx, key)
		if err != nil {
			return "", false, false
		}
		probed = true
		if found {
			path := replaceDrawingKey(candidate, key, resolved)
			if !indexed && ctx.Err() == nil {
				h.store.selections.store(selectionKey, path, len(selectionKey)+len(path), expiresAt, generation)
			}
			return path, true, true
		}
	}
	return "", false, probed
}

// replaceDrawingKey swaps the object key at the end of candidate for its
// resolved spelling, keeping whatever prefix ("asset/", a leading "/") the
// caller built. A candidate that does not end in key is returned unchanged.
func replaceDrawingKey(candidate string, key, resolved storage.Key) string {
	clean := filepath.ToSlash(strings.TrimSpace(candidate))
	if key == resolved || !strings.HasSuffix(clean, string(key)) {
		return clean
	}
	return clean[:len(clean)-len(key)] + string(resolved)
}

func (h *AssetHelper) Roots() []string {
	out := make([]string, len(h.roots))
	copy(out, h.roots)
	return out
}

func (h *AssetHelper) Primary() string {
	if len(h.roots) == 0 {
		return ""
	}
	return h.roots[0]
}

// RelativePath returns target relative to the first configured local asset
// root that contains it, or target unchanged when no real local root does
// (including the zero-root "." helper left after E1). It is the single place
// that turns a local FirstExisting hit back into the Drawing-relative string,
// so callers never depend on Primary() being a real directory.
func (h *AssetHelper) RelativePath(target string) string {
	if h == nil || strings.TrimSpace(target) == "" {
		return target
	}
	cleanTarget := normalizeAssetRoot(target)
	for _, root := range h.roots {
		if root == "." || isAssetURL(root) {
			continue
		}
		if relative := MakeRelative(root, target); relative != cleanTarget {
			return relative
		}
	}
	return target
}

func (h *AssetHelper) Join(parts ...string) string {
	if len(h.roots) == 0 {
		return ""
	}
	return joinAssetPath(h.Primary(), parts...)
}

// FirstExisting returns the first candidate path that exists on disk. For each
// relative candidate it checks exact paths in every root before trying the
// case-insensitive fallback. Consequently, an exact match in a legacy root takes
// precedence over a differently-cased match in an earlier root.
func (h *AssetHelper) FirstExisting(relPaths ...string) string {
	key := assetResolutionKey(relPaths)
	if key == "" {
		return ""
	}
	cache := h.resolutions()
	if resolved, ok := cache.lookup(key, time.Now()); ok {
		commandtrace.RecordOperation(h.ctx, "asset.resolve_cache_hit", 0)
		return resolved
	}
	commandtrace.RecordOperation(h.ctx, "asset.resolve_cache_miss", 0)
	finishWait := commandtrace.MeasureOperation(h.ctx, "asset.resolve_wait")
	// Shared work: the singleflight probe serves every waiting requester.
	detachedHelper := h.WithContext(context.Background())
	generation := cache.currentGeneration()
	flightKey := key + "\x00generation=" + strconv.FormatUint(generation, 10)
	value, _, shared := cache.loads.Do(flightKey, func() (any, error) {
		// Shared work: a fresh trace so one requester's budget and trace stay its own.
		sharedCtx, trace := commandtrace.WithNewTrace(context.Background())
		sharedHelper := detachedHelper.WithContext(sharedCtx)
		if resolved, ok := cache.lookup(key, time.Now()); ok {
			return assetResolutionFlightResult{path: resolved, operations: trace.Snapshot().Operations}, nil
		}
		resolved := sharedHelper.firstExistingUncached(relPaths...)
		cache.storeForGeneration(key, resolved, time.Now(), generation)
		return assetResolutionFlightResult{path: resolved, operations: trace.Snapshot().Operations}, nil
	})
	finishWait()
	if shared {
		commandtrace.RecordOperation(h.ctx, "asset.resolve_shared", 0)
	}
	result, _ := value.(assetResolutionFlightResult)
	commandtrace.MergeOperations(h.ctx, result.operations)
	return result.path
}

func (h *AssetHelper) firstExistingUncached(relPaths ...string) string {
	for _, rel := range relPaths {
		if strings.TrimSpace(rel) == "" {
			continue
		}
		for _, candidateRel := range assetPathCandidates(rel) {
			candidates := h.localCandidatePaths(candidateRel)
			for _, candidate := range candidates {
				if _, err := h.stat(candidate); err == nil {
					return filepath.ToSlash(candidate)
				}
			}
			for _, candidate := range candidates {
				if resolved, ok := h.resolveCaseInsensitivePath(candidate); ok {
					return filepath.ToSlash(resolved)
				}
			}
		}
	}
	return ""
}

func assetResolutionKey(relPaths []string) string {
	parts := make([]string, 0, len(relPaths))
	for _, rel := range relPaths {
		if clean := filepath.ToSlash(strings.TrimSpace(rel)); clean != "" {
			parts = append(parts, clean)
		}
	}
	return strings.Join(parts, "\x00")
}

// ClearResolutionCache makes external asset updates visible immediately.
// Local resolutions use the short resolution TTL. Store keys, directory
// listings and successful candidate selections use the configured probe TTLs.
func (h *AssetHelper) ClearResolutionCache() {
	if h == nil {
		return
	}
	if h.resolutionCache != nil {
		h.resolutionCache.clear()
	}
	h.store.clear()
}

func (h *AssetHelper) localCandidatePaths(candidateRel string) []string {
	if filepath.IsAbs(candidateRel) {
		return []string{candidateRel}
	}
	candidates := make([]string, 0, len(h.roots))
	for _, root := range h.roots {
		if isAssetURL(root) {
			continue
		}
		candidates = append(candidates, filepath.Join(root, candidateRel))
	}
	return candidates
}

func assetPathCandidates(rel string) []string {
	clean := filepath.ToSlash(strings.TrimSpace(rel))
	if clean == "" {
		return nil
	}
	candidates := []string{clean}
	if strings.HasPrefix(clean, assetPathPrefix) {
		trimmed := strings.TrimPrefix(clean, assetPathPrefix)
		if trimmed != "" && trimmed != clean {
			candidates = append(candidates, trimmed)
		}
	}
	return candidates
}

func (h *AssetHelper) resolveCaseInsensitivePath(candidatePath string) (string, bool) {
	if commandtrace.FromContext(h.ctx) != nil {
		startedAt := time.Now()
		defer func() {
			commandtrace.RecordOperation(h.ctx, "asset.case_walk", time.Since(startedAt))
		}()
	}

	clean := filepath.Clean(candidatePath)
	if clean == "" {
		return "", false
	}

	current := "."
	remaining := clean

	if filepath.IsAbs(clean) {
		volume := filepath.VolumeName(clean)
		if volume != "" {
			current = volume + string(filepath.Separator)
			remaining = strings.TrimPrefix(clean, volume)
		} else {
			current = string(filepath.Separator)
		}
	}

	for _, segment := range strings.Split(filepath.ToSlash(remaining), "/") {
		if segment == "" || segment == "." {
			continue
		}
		if segment == ".." {
			current = filepath.Dir(current)
			continue
		}

		exact := filepath.Join(current, segment)
		if _, err := h.stat(exact); err == nil {
			current = exact
			continue
		}

		matched, ok := h.matchPathComponent(current, segment)
		if !ok {
			return "", false
		}
		current = filepath.Join(current, matched)
	}

	if _, err := h.stat(current); err != nil {
		return "", false
	}
	return current, true
}

func (h *AssetHelper) matchPathComponent(parent, segment string) (string, bool) {
	index, ok := h.directoryIndex(parent)
	if !ok {
		return "", false
	}
	if matched, exists := index.exact[segment]; exists {
		return matched, true
	}
	if matched, exists := index.folded[foldAssetName(segment)]; exists {
		return matched, true
	}
	return "", false
}

func (h *AssetHelper) directoryIndex(parent string) (*assetDirectoryIndex, bool) {
	parent = filepath.Clean(parent)
	info, err := h.stat(parent)
	if err != nil || !info.IsDir() {
		return nil, false
	}
	cache := h.cache()
	if cached, ok := cache.lookup(parent, info.ModTime()); ok {
		return cached, true
	}

	finishWait := commandtrace.MeasureOperation(h.ctx, "asset.directory_wait")
	// Shared work: the singleflight probe serves every waiting requester.
	detachedHelper := h.WithContext(context.Background())
	value, _, shared := cache.loads.Do(parent, func() (any, error) {
		// Shared work: a fresh trace so one requester's budget and trace stay its own.
		sharedCtx, trace := commandtrace.WithNewTrace(context.Background())
		sharedHelper := detachedHelper.WithContext(sharedCtx)
		complete := func(index *assetDirectoryIndex, err error) assetDirectoryFlightResult {
			return assetDirectoryFlightResult{
				index:      index,
				err:        err,
				operations: trace.Snapshot().Operations,
			}
		}

		currentInfo, statErr := sharedHelper.stat(parent)
		if statErr != nil {
			return complete(nil, statErr), nil
		}
		if cached, ok := cache.lookup(parent, currentInfo.ModTime()); ok {
			return complete(cached, nil), nil
		}

		entries, readErr := sharedHelper.readDir(parent)
		if readErr != nil {
			return complete(nil, readErr), nil
		}
		afterRead, statErr := sharedHelper.stat(parent)
		if statErr != nil {
			return complete(nil, statErr), nil
		}
		if !currentInfo.ModTime().Equal(afterRead.ModTime()) {
			entries, readErr = sharedHelper.readDir(parent)
			if readErr != nil {
				return complete(nil, readErr), nil
			}
			afterRead, statErr = sharedHelper.stat(parent)
			if statErr != nil {
				return complete(nil, statErr), nil
			}
		}

		index := newAssetDirectoryIndex(afterRead.ModTime(), entries)
		cache.store(parent, index)
		return complete(index, nil), nil
	})
	finishWait()
	if shared {
		commandtrace.RecordOperation(h.ctx, "asset.directory_shared", 0)
	}
	result, ok := value.(assetDirectoryFlightResult)
	if !ok {
		return nil, false
	}
	commandtrace.MergeOperations(h.ctx, result.operations)
	return result.index, result.err == nil && result.index != nil
}

func newAssetDirectoryIndex(modTime time.Time, entries []fs.DirEntry) *assetDirectoryIndex {
	index := &assetDirectoryIndex{
		modTime: modTime,
		exact:   make(map[string]string, len(entries)),
		folded:  make(map[string]string, len(entries)),
	}
	for _, entry := range entries {
		name := entry.Name()
		index.exact[name] = name
		folded := foldAssetName(name)
		if _, exists := index.folded[folded]; !exists {
			index.folded[folded] = name
		}
	}
	return index
}

// foldAssetName returns a stable representative for every rune's Unicode
// simple-fold cycle, matching the equivalence classes used by strings.EqualFold.
func foldAssetName(name string) string {
	var folded strings.Builder
	folded.Grow(len(name))
	for _, current := range name {
		canonical := current
		for candidate := unicode.SimpleFold(current); candidate != current; candidate = unicode.SimpleFold(candidate) {
			if candidate < canonical {
				canonical = candidate
			}
		}
		folded.WriteRune(canonical)
	}
	return folded.String()
}

func (h *AssetHelper) stat(name string) (fs.FileInfo, error) {
	if commandtrace.FromContext(h.ctx) == nil {
		return h.fileSystem().Stat(name)
	}
	startedAt := time.Now()
	info, err := h.fileSystem().Stat(name)
	commandtrace.RecordOperation(h.ctx, "asset.stat", time.Since(startedAt))
	return info, err
}

func (h *AssetHelper) readDir(name string) ([]fs.DirEntry, error) {
	if commandtrace.FromContext(h.ctx) == nil {
		return h.fileSystem().ReadDir(name)
	}
	startedAt := time.Now()
	entries, err := h.fileSystem().ReadDir(name)
	commandtrace.RecordOperation(h.ctx, "asset.readdir", time.Since(startedAt))
	return entries, err
}

func (h *AssetHelper) fileSystem() assetFileSystem {
	if h.fs == nil {
		return osAssetFileSystem{}
	}
	return h.fs
}

func (h *AssetHelper) cache() *assetDirectoryCache {
	if h.directoryCache == nil {
		// AssetHelpers are constructed by NewAssetHelper. Keep a nil-safe fallback
		// for zero-value helpers without adding synchronization to the hot path.
		return &assetDirectoryCache{
			entries:    make(map[string]*assetDirectoryCacheEntry),
			maxEntries: assetDirectoryMaxEntries,
			maxNames:   assetDirectoryMaxNames,
		}
	}
	return h.directoryCache
}

func (h *AssetHelper) resolutions() *assetResolutionCache {
	if h == nil || h.resolutionCache == nil {
		return &assetResolutionCache{
			entries:    make(map[string]*assetResolutionEntry),
			ttl:        assetResolutionTTL,
			maxEntries: assetResolutionMaxEntries,
		}
	}
	return h.resolutionCache
}

func (c *assetResolutionCache) lookup(key string, now time.Time) (string, bool) {
	if c == nil || c.ttl <= 0 {
		return "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return "", false
	}
	if now.Before(entry.expiresAt) {
		c.recent.MoveToFront(entry.element)
		return entry.path, true
	}
	c.removeLocked(key, entry)
	return "", false
}

func (c *assetResolutionCache) store(key, resolved string, now time.Time) {
	if c == nil || c.ttl <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.storeLocked(key, resolved, now)
}

func (c *assetResolutionCache) storeForGeneration(key, resolved string, now time.Time, generation uint64) bool {
	if c == nil || c.ttl <= 0 {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.generation != generation {
		return false
	}
	c.storeLocked(key, resolved, now)
	return true
}

func (c *assetResolutionCache) storeLocked(key, resolved string, now time.Time) {
	if c.entries == nil {
		c.entries = make(map[string]*assetResolutionEntry)
	}
	if entry, ok := c.entries[key]; ok {
		entry.path = resolved
		entry.expiresAt = now.Add(c.ttl)
		c.recent.MoveToFront(entry.element)
		return
	}
	entry := &assetResolutionEntry{path: resolved, expiresAt: now.Add(c.ttl)}
	entry.element = c.recent.PushFront(key)
	c.entries[key] = entry
	for len(c.entries) > c.entryLimit() {
		oldest := c.recent.Back()
		if oldest == nil {
			break
		}
		oldestKey, _ := oldest.Value.(string)
		c.removeLocked(oldestKey, c.entries[oldestKey])
	}
}

func (c *assetResolutionCache) clear() {
	c.mu.Lock()
	clear(c.entries)
	c.recent.Init()
	c.generation++
	c.mu.Unlock()
}

func (c *assetResolutionCache) currentGeneration() uint64 {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	generation := c.generation
	c.mu.Unlock()
	return generation
}

func (c *assetResolutionCache) entryLimit() int {
	if c.maxEntries > 0 {
		return c.maxEntries
	}
	return assetResolutionMaxEntries
}

func (c *assetResolutionCache) removeLocked(key string, entry *assetResolutionEntry) {
	delete(c.entries, key)
	if entry != nil && entry.element != nil {
		c.recent.Remove(entry.element)
		entry.element = nil
	}
}

func (c *assetDirectoryCache) lookup(parent string, modTime time.Time) (*assetDirectoryIndex, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[parent]
	if !ok {
		return nil, false
	}
	if entry.index == nil || !entry.index.modTime.Equal(modTime) {
		c.removeLocked(parent, entry)
		return nil, false
	}
	c.recent.MoveToFront(entry.element)
	return entry.index, true
}

func (c *assetDirectoryCache) store(parent string, index *assetDirectoryIndex) {
	if c == nil || index == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]*assetDirectoryCacheEntry)
	}
	if current, ok := c.entries[parent]; ok {
		c.removeLocked(parent, current)
	}
	names := len(index.exact)
	if names > c.nameLimit() {
		return
	}
	entry := &assetDirectoryCacheEntry{index: index}
	entry.element = c.recent.PushFront(parent)
	c.entries[parent] = entry
	c.indexed += names
	for len(c.entries) > c.entryLimit() || c.indexed > c.nameLimit() {
		oldest := c.recent.Back()
		if oldest == nil {
			break
		}
		oldestParent, _ := oldest.Value.(string)
		c.removeLocked(oldestParent, c.entries[oldestParent])
	}
}

func (c *assetDirectoryCache) entryLimit() int {
	if c.maxEntries > 0 {
		return c.maxEntries
	}
	return assetDirectoryMaxEntries
}

func (c *assetDirectoryCache) nameLimit() int {
	if c.maxNames > 0 {
		return c.maxNames
	}
	return assetDirectoryMaxNames
}

func (c *assetDirectoryCache) removeLocked(parent string, entry *assetDirectoryCacheEntry) {
	delete(c.entries, parent)
	if entry == nil {
		return
	}
	if entry.index != nil {
		c.indexed -= len(entry.index.exact)
		if c.indexed < 0 {
			c.indexed = 0
		}
	}
	if entry.element != nil {
		c.recent.Remove(entry.element)
		entry.element = nil
	}
}

func ResolveAssetPath(helper *AssetHelper, assetDir string, relPaths ...string) string {
	if len(relPaths) == 0 {
		return ""
	}
	if helper != nil {
		if resolved := helper.FirstExisting(relPaths...); resolved != "" {
			return filepath.ToSlash(resolved)
		}
	}
	base := assetDir
	if base == "" && helper != nil {
		base = helper.Primary()
	}
	if base == "" {
		return filepath.ToSlash(relPaths[0])
	}
	return joinAssetPath(base, relPaths[0])
}

const (
	RegionAssetStartApp = "startapp"
	RegionAssetOnDemand = "ondemand"
)

var onDemandPreferredTopLevel = map[string]struct{}{
	"event":        {},
	"event_story":  {},
	"gacha":        {},
	"lottery_game": {},
	"mysekai":      {},
	"unit_story":   {},
	"virtual_live": {},
}

// RegionAssetDir returns the region-specific startapp asset subdirectory prefix
// used by the Haruki Drawing API, e.g. "asset/jp-assets/startapp" for "jp".
func RegionAssetDir(region string) string {
	return RegionAssetDirByMode(region, RegionAssetStartApp)
}

func RegionAssetDirByMode(region, mode string) string {
	normalizedRegion := strings.ToLower(strings.TrimSpace(region))
	if normalizedRegion == "" {
		normalizedRegion = "jp"
	}
	normalizedMode := strings.ToLower(strings.TrimSpace(mode))
	if normalizedMode == "" {
		normalizedMode = RegionAssetStartApp
	}
	return assetPathPrefix + normalizedRegion + "-assets/" + normalizedMode
}

func RegionAssetDirs(region string) []string {
	return []string{
		RegionAssetDirByMode(region, RegionAssetStartApp),
		RegionAssetDirByMode(region, RegionAssetOnDemand),
	}
}

func preferredRegionAssetModes(relPath string) []string {
	parts := strings.Split(strings.Trim(filepath.ToSlash(relPath), "/"), "/")
	if len(parts) > 0 {
		if _, ok := onDemandPreferredTopLevel[parts[0]]; ok {
			return []string{RegionAssetOnDemand, RegionAssetStartApp}
		}
	}
	return []string{RegionAssetStartApp, RegionAssetOnDemand}
}

// ResolveRegionAssetPath resolves a region game asset by trying startapp first and
// ondemand second for each relative candidate path.
// For top-level paths that are primarily delivered from ondemand (for example
// gacha/event/event_story/music/mysekai), the priority is reversed to
// ondemand first and startapp second.
//
// Existence is probed on the local roots first, exactly as before. A helper
// with a store attached (WithStore) then asks the store when it has no local
// root or every local root missed, and returns the candidate with each
// segment's case corrected to the stored spelling. A store failure, a
// helper without a store or a total miss all yield the first candidate.
func ResolveRegionAssetPath(helper *AssetHelper, region string, relPaths ...string) string {
	path, _ := ResolveRegionAssetPresence(helper, region, relPaths...)
	return path
}

// AssetPresence is what a region path lookup learned about its candidates.
type AssetPresence uint8

const (
	// AssetPresenceUnknown means nothing answered: no probe is configured, or
	// the store failed, refused the probe budget or has its circuit open.
	AssetPresenceUnknown AssetPresence = iota
	// AssetPresent means a candidate exists; the returned path names it.
	AssetPresent
	// AssetMissing means every candidate was probed and none exists.
	AssetMissing
)

// ResolveRegionAssetPresence is ResolveRegionAssetPath that also reports
// whether the chosen path is known to exist. The path is the same: the first
// existing candidate, else the first candidate.
func ResolveRegionAssetPresence(helper *AssetHelper, region string, relPaths ...string) (string, AssetPresence) {
	if len(relPaths) == 0 {
		return "", AssetPresenceUnknown
	}
	candidates := RegionAssetCandidates(region, relPaths...)
	if len(candidates) == 0 {
		return "", AssetPresenceUnknown
	}
	return resolveRegionAssetCandidates(helper, candidates)
}

// RegionAssetCandidates constructs the same ordered paths as region resolution
// without probing storage. Drawing endpoints accepting AssetKey can resolve the
// candidates once at the point where the image bytes are needed.
func RegionAssetCandidates(region string, relPaths ...string) []string {
	candidates := make([]string, 0, len(relPaths)*2)
	for _, rel := range relPaths {
		cleanRel := filepath.ToSlash(strings.TrimSpace(rel))
		if cleanRel == "" {
			continue
		}
		for _, mode := range preferredRegionAssetModes(cleanRel) {
			base := RegionAssetDirByMode(region, mode)
			candidates = append(candidates, filepath.ToSlash(filepath.Join(base, cleanRel)))
		}
	}
	return candidates
}

func resolveRegionAssetCandidates(helper *AssetHelper, candidates []string) (string, AssetPresence) {
	// Probe local existence to choose the right candidate, but keep the returned
	// path relative for DrawingAPI callers that cannot access host-local absolute paths.
	// A store-backed helper without local roots skips the (cwd-relative) disk probe.
	// Fall back to the first candidate as a relative path so that callers forwarding
	// the result to the Drawing API always receive a relative path, not an absolute
	// local path that the Drawing API container cannot access.
	if helper == nil {
		return candidates[0], AssetPresenceUnknown
	}
	if !helper.ProbesStore() || helperHasLocalRoots(helper) {
		for _, candidate := range candidates {
			if helper.FirstExisting(candidate) != "" {
				return candidate, AssetPresent
			}
		}
	}
	if helper.ProbesStore() {
		resolved, found, definite := helper.resolveStorePath(candidates)
		switch {
		case found:
			return resolved, AssetPresent
		case definite:
			return candidates[0], AssetMissing
		default:
			return candidates[0], AssetPresenceUnknown
		}
	}
	if localMissIsDefinite(helper, candidates) {
		return candidates[0], AssetMissing
	}
	return candidates[0], AssetPresenceUnknown
}

// localMissIsDefinite reports whether a store-less helper's local miss over
// candidates proves absence: every root is a configured filesystem root (the
// cwd-relative default and URL roots prove nothing) and every stat failed
// with not-exist rather than, say, a permission error.
func localMissIsDefinite(helper *AssetHelper, candidates []string) bool {
	for _, root := range helper.roots {
		if root == "." || isAssetURL(root) {
			return false
		}
	}
	for _, candidate := range candidates {
		for _, rel := range assetPathCandidates(candidate) {
			for _, path := range helper.localCandidatePaths(rel) {
				if _, err := helper.stat(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
					return false
				}
			}
		}
	}
	return len(helper.roots) > 0
}

func ResolveEventBannerPath(helper *AssetHelper, region, assetBundleName string) string {
	assetBundleName = strings.TrimSpace(assetBundleName)
	if assetBundleName == "" {
		return ""
	}
	return ResolveRegionAssetPath(
		helper,
		region,
		filepath.Join("home", "banner", assetBundleName, assetBundleName+".png"),
		filepath.Join("event", assetBundleName, "banner.png"),
		filepath.Join("event_story", assetBundleName, "screen_image", "banner_event_story.png"),
	)
}

// ResolveEventListBannerPath is ResolveEventBannerPath for the event list,
// which must not send a path known to be missing: Drawing would draw a
// placeholder, and a render with a placeholder is never cached. When every
// banner candidate is known to be absent (some events, such as test events,
// ship no home banner), it falls back to the event logo, and to "" (Drawing
// skips the banner) when the logo is absent too. An unknown answer keeps the
// banner path so a store hiccup does not drop real banners.
func ResolveEventListBannerPath(helper *AssetHelper, region, assetBundleName string) string {
	assetBundleName = strings.TrimSpace(assetBundleName)
	if assetBundleName == "" {
		return ""
	}
	banner, presence := ResolveRegionAssetPresence(
		helper,
		region,
		filepath.Join("home", "banner", assetBundleName, assetBundleName+".png"),
		filepath.Join("event", assetBundleName, "banner.png"),
		filepath.Join("event_story", assetBundleName, "screen_image", "banner_event_story.png"),
	)
	if presence != AssetMissing {
		return banner
	}
	logo, logoPresence := ResolveRegionAssetPresence(helper, region, filepath.Join("event", assetBundleName, "logo", "logo.png"))
	switch logoPresence {
	case AssetPresent:
		return logo
	case AssetMissing:
		return ""
	default:
		return banner
	}
}

// StaticImagesDir is the base directory for Drawing API static UI images
// (card frames, rarity icons, attribute icons, character icons, unit logos,
// skill icons, play-result icons, etc.) within the Drawing API data root.
const StaticImagesDir = "static_images"

// ResolveProfilePlaceholderPath returns the stable Drawing placeholder avatar
// used when no region-specific leader image can be resolved.
func ResolveProfilePlaceholderPath(helper *AssetHelper) string {
	return ResolveAssetPath(helper, StaticImagesDir, "unknown.jpg")
}

var CharacterIDToNickname = map[int]string{
	1:  "ick",
	2:  "saki",
	3:  "hnm",
	4:  "shiho",
	5:  "mnr",
	6:  "hrk",
	7:  "airi",
	8:  "szk",
	9:  "khn",
	10: "an",
	11: "akt",
	12: "toya",
	13: "tks",
	14: "emu",
	15: "nene",
	16: "rui",
	17: "knd",
	18: "mfy",
	19: "ena",
	20: "mzk",
	21: "miku",
	22: "rin",
	23: "len",
	24: "luka",
	25: "meiko",
	26: "kaito",
}

func MakeRelative(base, target string) string {
	if base == "" || target == "" {
		return target
	}

	cleanBase := normalizeAssetRoot(base)
	cleanTarget := normalizeAssetRoot(target)
	if strings.HasPrefix(cleanTarget, cleanBase) {
		rel := strings.TrimPrefix(cleanTarget, cleanBase)
		rel = strings.TrimPrefix(rel, "/")
		return rel
	}
	return cleanTarget
}

func normalizeAssetRoot(root string) string {
	root = strings.TrimSpace(root)
	if root == "" {
		return ""
	}
	if isAssetURL(root) {
		return strings.TrimRight(root, "/")
	}
	return filepath.ToSlash(filepath.Clean(root))
}

func joinAssetPath(base string, parts ...string) string {
	base = normalizeAssetRoot(base)
	if base == "" {
		if len(parts) == 0 {
			return ""
		}
		return filepath.ToSlash(parts[0])
	}
	if isAssetURL(base) {
		parsed, err := url.Parse(base)
		if err != nil {
			return base
		}
		joined := make([]string, 0, len(parts)+1)
		if parsed.Path != "" {
			joined = append(joined, parsed.Path)
		}
		for _, part := range parts {
			if strings.TrimSpace(part) == "" {
				continue
			}
			joined = append(joined, filepath.ToSlash(part))
		}
		parsed.Path = path.Join(joined...)
		return parsed.String()
	}
	all := append([]string{base}, parts...)
	return filepath.ToSlash(filepath.Join(all...))
}

func isAssetURL(value string) bool {
	value = strings.ToLower(strings.TrimSpace(value))
	return strings.HasPrefix(value, "http://") || strings.HasPrefix(value, "https://")
}
