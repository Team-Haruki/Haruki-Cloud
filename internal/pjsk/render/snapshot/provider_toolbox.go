package snapshot

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	sekaiDB "haruki-cloud/database/sekai"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/pjsk/accountdata"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/assets"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/utils/logger"
)

type bindingLookup interface {
	ResolveUserBinding(ctx context.Context, platform, platformUserID, server string) (int, *accountdata.ResolvedBinding, error)
	List(ctx context.Context, platform, platformUserID string) ([]accountdata.BindingListItem, error)
}

// privateDataClient reads private game-data snapshots with the conditional
// contract: a positive knownUploadTime lets upstream answer notModified=true
// instead of resending an unchanged payload (see
// sekai.GetPrivateDataConditionalContext, which also emulates the contract for
// Toolbox deployments without conditional read support). Each body carries
// its compressed form as received, which the private-data cache retains.
//
// GetSuiteDataBodyConditionalContext reads the whole Suite in the client's
// Suite profile, which SuiteProfile reports so the caches can key on it.
type privateDataClient interface {
	SuiteProfile() string
	GetSuiteDataBodyConditionalContext(ctx context.Context, server string, userID int64, platform, platformUserID string, knownUploadTime int64) (sekaiapi.PrivateDataBody, bool, error)
	GetSuiteDataFieldsBodyConditionalContext(ctx context.Context, server string, userID int64, platform, platformUserID string, knownUploadTime int64, fields []string) (sekaiapi.PrivateDataBody, bool, error)
	GetMySekaiDataBodyConditionalContext(ctx context.Context, server string, userID int64, platform, platformUserID string, knownUploadTime int64) (sekaiapi.PrivateDataBody, bool, error)
}

type musicMetaSource interface {
	Get(region string) []byte
}

type conditionalPrivateDataFetcher func(knownUploadTime int64) (sekaiapi.PrivateDataBody, bool, error)

type toolboxPrivateDataResult struct {
	privateDataPayload
	requestCacheHit      bool
	crossRequestCacheHit bool
	elapsed              time.Duration
}

// ToolboxSnapshotProvider is the current request-scoped provider implementation.
// It keeps the existing Toolbox live-data path behind a stable provider
// contract, so future DB-backed snapshot stores can replace it without forcing
// controller and bridge layers to change again.
type ToolboxSnapshotProvider struct {
	bindings     bindingLookup
	client       privateDataClient
	factory      HarukiSnapshotFactory
	metas        musicMetaSource
	privateCache *PrivateDataCache
	builtCache   *BuiltSnapshotCache
	denials      *PrivateDataDenialCache
	logger       *logger.Logger
}

func NewToolboxSnapshotProvider(bindings bindingLookup, client privateDataClient, sekai *sekaiDB.Client, assetHelper *assets.AssetHelper) *ToolboxSnapshotProvider {
	return &ToolboxSnapshotProvider{
		bindings: bindings,
		client:   client,
		factory:  NewDefaultSnapshotFactory(sekai, assetHelper),
		logger:   logger.NewLoggerFromGlobal("ToolboxSnapshot"),
	}
}

func (p *ToolboxSnapshotProvider) WithMusicMetaSource(source musicMetaSource) *ToolboxSnapshotProvider {
	if p == nil {
		return nil
	}
	p.metas = source
	return p
}

// WithPrivateDataCache attaches a process-wide, upload_time-validated cache of
// Toolbox private-data payloads shared across bot commands. A nil cache leaves
// the provider fetching every payload directly (the pre-cache behavior).
func (p *ToolboxSnapshotProvider) WithPrivateDataCache(cache *PrivateDataCache) *ToolboxSnapshotProvider {
	if p == nil {
		return nil
	}
	p.privateCache = cache
	return p
}

// WithDenialCache attaches the process-wide cache of Toolbox denials, keyed by
// full request identity. A nil cache asks Toolbox every time.
func (p *ToolboxSnapshotProvider) WithDenialCache(cache *PrivateDataDenialCache) *ToolboxSnapshotProvider {
	if p == nil {
		return nil
	}
	p.denials = cache
	return p
}

// WithBuiltSnapshotCache attaches a process-wide memo of fully built snapshots,
// keyed by region + account + source upload_times, so warm renders of unchanged
// data skip factory.Build. A nil cache leaves every resolve rebuilding.
func (p *ToolboxSnapshotProvider) WithBuiltSnapshotCache(cache *BuiltSnapshotCache) *ToolboxSnapshotProvider {
	if p == nil {
		return nil
	}
	p.builtCache = cache
	return p
}

func (p *ToolboxSnapshotProvider) Resolve(ctx context.Context, selector Selector, opts ResolveOptions) (Snapshot, error) {
	if p == nil || p.bindings == nil || p.client == nil || p.factory == nil {
		return nil, ErrProviderUnavailable
	}

	platform := strings.TrimSpace(selector.IMPlatform)
	imUserID := strings.TrimSpace(selector.IMUserID)
	if platform == "" || imUserID == "" {
		return nil, fmt.Errorf("snapshot: snapshot selector is incomplete")
	}

	fields, err := normalizeSuiteFields(opts.SuiteFields)
	if err != nil {
		return nil, err
	}
	opts.SuiteFields = fields
	projection := strings.Join(fields, ",")
	// A profile applies only to whole-Suite reads; Toolbox refuses it with ?key=.
	suiteProfile := ""
	if len(fields) == 0 {
		suiteProfile = p.client.SuiteProfile()
	}

	tResolve := time.Now()
	region := renderregion.WithDefault(selector.Region)
	binding, uid, err := p.resolveAccount(ctx, selector, opts, platform, imUserID, region)
	if err != nil {
		return nil, err
	}

	snapshotRegion := snapshotRegionForBinding(region, binding.Server)
	built, hasBuilt := p.revalidationCandidate(snapshotRegion, uid, projection, suiteProfile, opts)
	fetchSuite := func(knownUploadTime int64) (sekaiapi.PrivateDataBody, bool, error) {
		if len(fields) > 0 {
			return p.client.GetSuiteDataFieldsBodyConditionalContext(ctx, binding.Server, uid, platform, imUserID, knownUploadTime, fields)
		}
		return p.client.GetSuiteDataBodyConditionalContext(ctx, binding.Server, uid, platform, imUserID, knownUploadTime)
	}
	suiteRequest := privateDataRequest{server: binding.Server, dataType: "suite", uid: uid, platform: platform, imUserID: imUserID, projection: projection, profile: suiteProfile}
	if hasBuilt {
		suiteRequest.fallbackKnown = built.SuiteUploadTime
	}
	var mysekai *mySekaiFetch
	if opts.NeedMySekai {
		mysekaiRequest := privateDataRequest{server: binding.Server, dataType: "mysekai", uid: uid, platform: platform, imUserID: imUserID}
		mysekai = p.startMySekaiFetch(ctx, mysekaiRequest, built, hasBuilt)
	}
	// Settles the MySekai read if the Suite read panics before wait/abandon.
	defer mysekai.release()
	suiteResult, err := p.fetchPrivateData(ctx, suiteRequest, fetchSuite)
	if err == nil && suiteResult.size() == 0 && !suiteResult.versionOnly {
		p.logEmptyPrivateData(ctx, binding.Server, "suite")
		err = fmt.Errorf("snapshot: suite snapshot is empty")
	}
	if err != nil {
		mysekai.abandon(ctx)
		return nil, err
	}
	mysekaiJSON, err := mysekai.wait(ctx, suiteResult.uploadTime)
	if err != nil {
		return nil, err
	}
	if suiteResult.versionOnly || mysekaiJSON.versionOnly {
		if snapshot := p.revalidatedSnapshot(ctx, snapshotRegion, uid, suiteResult.privateDataPayload, mysekaiJSON, suiteProfile, opts); snapshot != nil {
			return snapshot, nil
		}
		if suiteResult, mysekaiJSON, err = p.refetchPayloads(ctx, suiteRequest, fetchSuite, suiteResult, mysekaiJSON, suiteResult.versionOnly, mysekaiJSON.versionOnly); err != nil {
			return nil, err
		}
	}
	snapshotRegion, musicMetaJSON := p.resolveSupplementalData(region, binding.Server, opts)
	snapshot, err := p.resolveBuiltSnapshot(ctx, tResolve, snapshotRegion, uid, suiteResult.privateDataPayload, mysekaiJSON, musicMetaJSON, suiteProfile, opts)
	if !errors.Is(err, errCachedBodyUndecodable) {
		return snapshot, err
	}
	// A cached body upstream confirmed failed to decode and was dropped, and
	// this command's request cache holds the failure: read it again in full.
	commandtrace.RecordOperation(ctx, "snapshot.raw_cache_corrupt_refetch", 0)
	suiteBad, mysekaiBad := suiteResult.undecodable(ctx), mysekaiJSON.undecodable(ctx)
	if suiteResult, mysekaiJSON, err = p.refetchPayloads(ctx, suiteRequest, fetchSuite, suiteResult, mysekaiJSON, suiteBad, mysekaiBad); err != nil {
		return nil, err
	}
	return p.resolveBuiltSnapshot(ctx, tResolve, snapshotRegion, uid, suiteResult.privateDataPayload, mysekaiJSON, musicMetaJSON, suiteProfile, opts)
}

// revalidationCandidate returns the newest memoized snapshot key for this
// account and field set, whose upload_times a raw-cache miss can revalidate
// instead of transferring a body the built snapshot already covers.
func (p *ToolboxSnapshotProvider) revalidationCandidate(region renderregion.Value, uid int64, projection, profile string, opts ResolveOptions) (builtSnapshotKey, bool) {
	if opts.NeedMusicMeta {
		return builtSnapshotKey{}, false
	}
	return p.builtCache.latestKey(builtSnapshotIdentity{
		Region:          region.String(),
		UID:             uid,
		SuiteProjection: projection,
		SuiteProfile:    profile,
		NeedMySekai:     opts.NeedMySekai,
	})
}

// revalidatedSnapshot returns the built snapshot whose upload_times this
// request just confirmed. A versionOnly result can also come from this
// command's request cache for a resolve the built cache does not memoize
// (music meta), so that case never serves an entry.
func (p *ToolboxSnapshotProvider) revalidatedSnapshot(ctx context.Context, region renderregion.Value, uid int64, suite, mysekai privateDataPayload, suiteProfile string, opts ResolveOptions) Snapshot {
	if opts.NeedMusicMeta {
		return nil
	}
	snapshot := p.builtCache.Get(newBuiltSnapshotKey(region, uid, suite, mysekai, suiteProfile, opts))
	if snapshot != nil {
		commandtrace.RecordOperation(ctx, "snapshot.built_cache_revalidated", 0)
	}
	return snapshot
}

// refetchPayloads replaces the selected results with full reads, replacing
// this command's request-cache entries: versionOnly results no built entry
// can be served for (it was evicted since the lookup), or cached bodies that
// failed to decode.
func (p *ToolboxSnapshotProvider) refetchPayloads(
	ctx context.Context,
	suiteRequest privateDataRequest,
	fetchSuite conditionalPrivateDataFetcher,
	suite toolboxPrivateDataResult,
	mysekai privateDataPayload,
	refetchSuite, refetchMySekai bool,
) (toolboxPrivateDataResult, privateDataPayload, error) {
	var err error
	if refetchSuite {
		if suite, err = p.refetchPrivateData(ctx, suiteRequest, fetchSuite); err != nil {
			return suite, mysekai, err
		}
		if suite.size() == 0 {
			p.logEmptyPrivateData(ctx, suiteRequest.server, "suite")
			return suite, mysekai, fmt.Errorf("snapshot: suite snapshot is empty")
		}
	}
	if refetchMySekai {
		mysekai, err = p.refetchMySekaiData(ctx, suiteRequest.server, suiteRequest.uid, suiteRequest.platform, suiteRequest.imUserID)
	}
	return suite, mysekai, err
}

func newBuiltSnapshotKey(region renderregion.Value, uid int64, suite, mysekai privateDataPayload, suiteProfile string, opts ResolveOptions) builtSnapshotKey {
	return builtSnapshotKey{
		Region:            region.String(),
		UID:               uid,
		SuiteUploadTime:   suite.uploadTime,
		SuiteProjection:   strings.Join(opts.SuiteFields, ","),
		SuiteProfile:      suiteProfile,
		NeedMySekai:       opts.NeedMySekai,
		MySekaiUploadTime: mysekai.uploadTime,
	}
}

func (p *ToolboxSnapshotProvider) resolveAccount(
	ctx context.Context,
	selector Selector,
	opts ResolveOptions,
	platform, imUserID string,
	region renderregion.Value,
) (*accountdata.ResolvedBinding, int64, error) {
	finishBinding := commandtrace.MeasureOperation(ctx, "snapshot.binding")
	binding, err := resolveSnapshotBinding(ctx, p.bindings, platform, imUserID, region, selector.PJSKUserID, opts)
	finishBinding()
	if err != nil {
		p.logger.WarnContext(ctx, "toolbox snapshot binding failed",
			"upstream", "toolbox",
			"region", region.String(),
			"need_mysekai", opts.NeedMySekai,
			"error_type", fmt.Sprintf("%T", err),
		)
		return nil, 0, err
	}
	p.logger.DebugContext(ctx, "toolbox snapshot binding selected",
		"upstream", "toolbox",
		"region", region.String(),
		"binding_region", binding.Server,
	)

	uid, err := strconv.ParseInt(binding.PJSKUserID, 10, 64)
	if err != nil {
		return nil, 0, fmt.Errorf("snapshot: invalid bound pjsk user id: %w", err)
	}
	return binding, uid, nil
}

// privateDataRequest identifies one private-data read. projection and profile
// select the body's shape (at most one is set, profile only for a whole-Suite
// read). fallbackKnown is the upload_time of a built snapshot to revalidate
// when the raw entry is gone.
type privateDataRequest struct {
	server, dataType   string
	uid                int64
	platform, imUserID string
	projection         string
	profile            string
	fallbackKnown      int64
}

func (p *ToolboxSnapshotProvider) fetchPrivateData(ctx context.Context, request privateDataRequest, fetch conditionalPrivateDataFetcher) (toolboxPrivateDataResult, error) {
	return p.fetchPrivateDataMode(ctx, request, false, fetch)
}

// refetchPrivateData replaces this command's result with a full read.
func (p *ToolboxSnapshotProvider) refetchPrivateData(ctx context.Context, request privateDataRequest, fetch conditionalPrivateDataFetcher) (toolboxPrivateDataResult, error) {
	request.fallbackKnown = 0
	return p.fetchPrivateDataMode(ctx, request, true, fetch)
}

func (p *ToolboxSnapshotProvider) fetchPrivateDataMode(ctx context.Context, request privateDataRequest, refresh bool, fetch conditionalPrivateDataFetcher) (toolboxPrivateDataResult, error) {
	result, failure, err := p.fetchPrivateDataDeferLog(ctx, request, refresh, fetch)
	if err != nil {
		failure.log(ctx, p.logger, false)
	}
	return result, err
}

// privateDataFailure is the WARN a failed read owes; fetchPrivateDataDeferLog
// leaves writing it to the caller.
type privateDataFailure struct {
	dataType, server string
	elapsed          time.Duration
	err              error
	// quiet marks a failure this command already logged, or a denial
	// Toolbox gave the same requester moments ago: logged at debug level.
	quiet  bool
	cached bool
	denied bool
}

// log writes the failure; demote forces debug level, for a read whose
// failure no longer decides the outcome.
func (f privateDataFailure) log(ctx context.Context, log *logger.Logger, demote bool) {
	if f.err == nil || log == nil {
		return
	}
	logFailure := log.WarnContext
	if f.quiet || demote {
		logFailure = log.DebugContext
	}
	logFailure(ctx, "toolbox private data fetch failed",
		"upstream", "toolbox",
		"data_type", f.dataType,
		"region", f.server,
		"duration_ms", commandtrace.Milliseconds(f.elapsed),
		"error_type", fmt.Sprintf("%T", f.err),
		"error_kind", privateDataErrorKind(f.err),
		"request_cache_hit", f.cached,
		"negative_cache_hit", f.denied,
	)
}

// fetchPrivateDataDeferLog is fetchPrivateDataMode without the failure log,
// which it returns instead.
func (p *ToolboxSnapshotProvider) fetchPrivateDataDeferLog(ctx context.Context, request privateDataRequest, refresh bool, fetch conditionalPrivateDataFetcher) (toolboxPrivateDataResult, privateDataFailure, error) {
	server, dataType := request.server, request.dataType
	started := time.Now()
	result := toolboxPrivateDataResult{}
	requestKey := privateDataCacheKey{
		Server:         server,
		DataType:       dataType,
		UserID:         request.uid,
		Platform:       request.platform,
		PlatformUserID: request.imUserID,
		Projection:     request.projection,
		Profile:        request.profile,
	}
	// fetched is set only by the call that ran the read (not one reusing this
	// command's earlier result), so a failure is logged once per read.
	fetched, denied := false, false
	load := func() (privateDataPayload, error) {
		fetched = true
		data, cachedDenial, ferr := p.denials.fetch(ctx, requestKey, func() (privateDataPayload, error) {
			data, cross, ferr := p.privateCache.fetchPayloadWithFallback(
				ctx,
				PrivateDataKey{Server: server, DataType: dataType, UID: request.uid, Projection: request.projection, Profile: request.profile},
				request.fallbackKnown,
				fetch,
			)
			result.crossRequestCacheHit = cross
			return data, ferr
		})
		denied = cachedDenial
		return data, ferr
	}
	var (
		data            privateDataPayload
		err             error
		requestCacheHit bool
	)
	if refresh {
		data, err = refreshPrivateData(ctx, requestKey, load)
	} else {
		data, err, requestCacheHit = cachedPrivateData(ctx, requestKey, load)
	}
	result.privateDataPayload = data
	result.requestCacheHit = requestCacheHit
	result.elapsed = time.Since(started)
	if err != nil {
		return toolboxPrivateDataResult{}, privateDataFailure{
			dataType: dataType, server: server, elapsed: result.elapsed, err: err,
			quiet: !fetched || denied, cached: !fetched, denied: denied,
		}, err
	}
	p.logger.DebugContext(ctx, "toolbox private data fetch completed",
		"upstream", "toolbox",
		"data_type", dataType,
		"region", server,
		"cache_hit", result.requestCacheHit,
		"cross_request_cache_hit", result.crossRequestCacheHit,
		"duration_ms", commandtrace.Milliseconds(result.elapsed),
		"response_bytes", result.size(),
	)
	return result, privateDataFailure{}, nil
}

func (p *ToolboxSnapshotProvider) logEmptyPrivateData(ctx context.Context, server, dataType string) {
	p.logger.WarnContext(ctx, "toolbox private data fetch returned empty payload",
		"upstream", "toolbox",
		"data_type", dataType,
		"region", server,
	)
}

// mySekaiFetch is the MySekai read of a Resolve, started before the Suite
// read so the two Toolbox round trips overlap. Its only dependency on the
// Suite is the revalidation fallback: when a built snapshot could be
// revalidated (hasBuilt with a MySekai upload_time) and the raw MySekai entry
// is not cached, the read needs the Suite's upload_time and waits for it,
// exactly as the sequential order did; it is skipped if the Suite failed.
// Otherwise the read runs at once. Either way Resolve reports a Suite
// failure first and logs a MySekai failure only when the Suite succeeded,
// so the result, error precedence and WARN-once logging are those of the
// sequential order.
type mySekaiFetch struct {
	// suite delivers the Suite outcome to a read waiting on it (buffered).
	suite chan mySekaiSuiteOutcome
	done  chan struct{}
	// settled is set by wait, abandon or release, all on Resolve's goroutine.
	settled bool

	logger   *logger.Logger
	payload  privateDataPayload
	err      error
	failure  privateDataFailure
	panicked any
}

type mySekaiSuiteOutcome struct {
	ok         bool
	uploadTime int64
}

func (p *ToolboxSnapshotProvider) startMySekaiFetch(ctx context.Context, request privateDataRequest, built builtSnapshotKey, hasBuilt bool) *mySekaiFetch {
	f := &mySekaiFetch{suite: make(chan mySekaiSuiteOutcome, 1), done: make(chan struct{}), logger: p.logger}
	fallbackMatters := hasBuilt && built.MySekaiUploadTime > 0 &&
		!p.privateCache.holds(PrivateDataKey{Server: request.server, DataType: request.dataType, UID: request.uid})
	fetch := p.mySekaiFetcher(ctx, request.server, request.uid, request.platform, request.imUserID)
	go func() {
		defer close(f.done)
		defer func() {
			if recovered := recover(); recovered != nil {
				f.panicked = recovered
			}
		}()
		if fallbackMatters {
			suite := <-f.suite
			if !suite.ok {
				return
			}
			if suite.uploadTime == built.SuiteUploadTime {
				request.fallbackKnown = built.MySekaiUploadTime
			}
		}
		var result toolboxPrivateDataResult
		result, f.failure, f.err = p.fetchPrivateDataDeferLog(ctx, request, false, fetch)
		f.payload = result.privateDataPayload
	}()
	return f
}

// wait returns the MySekai read after the Suite succeeded with uploadTime.
// A nil f (MySekai not needed) returns an empty payload.
func (f *mySekaiFetch) wait(ctx context.Context, suiteUploadTime int64) (privateDataPayload, error) {
	if f == nil {
		return privateDataPayload{}, nil
	}
	f.settled = true
	f.suite <- mySekaiSuiteOutcome{ok: true, uploadTime: suiteUploadTime}
	<-f.done
	if f.panicked != nil {
		panic(f.panicked)
	}
	if f.err != nil {
		f.failure.log(ctx, f.logger, false)
	}
	return f.payload, f.err
}

// abandon waits for the MySekai read after the Suite failed. A read still
// waiting on the Suite is skipped; a failed one is logged at debug level,
// since the Suite failure is the one Resolve reports.
func (f *mySekaiFetch) abandon(ctx context.Context) {
	if f == nil {
		return
	}
	f.settled = true
	f.suite <- mySekaiSuiteOutcome{}
	<-f.done
	if f.panicked != nil {
		panic(f.panicked)
	}
	if f.err != nil {
		f.failure.log(ctx, f.logger, true)
	}
}

// release is Resolve's deferred guard for a read neither waited for nor
// abandoned, which happens only when the Suite read panicked. It skips a read
// still waiting on the Suite and waits for one in flight, so the goroutine
// neither leaks nor writes to this command's caches or trace after Resolve
// unwound. The read's own outcome, panic included, is dropped: the Suite
// panic keeps unwinding.
func (f *mySekaiFetch) release() {
	if f == nil || f.settled {
		return
	}
	f.settled = true
	f.suite <- mySekaiSuiteOutcome{}
	<-f.done
}

func (p *ToolboxSnapshotProvider) refetchMySekaiData(ctx context.Context, server string, uid int64, platform, imUserID string) (privateDataPayload, error) {
	request := privateDataRequest{server: server, dataType: "mysekai", uid: uid, platform: platform, imUserID: imUserID}
	result, err := p.refetchPrivateData(ctx, request, p.mySekaiFetcher(ctx, server, uid, platform, imUserID))
	return result.privateDataPayload, err
}

func (p *ToolboxSnapshotProvider) mySekaiFetcher(ctx context.Context, server string, uid int64, platform, imUserID string) conditionalPrivateDataFetcher {
	return func(knownUploadTime int64) (sekaiapi.PrivateDataBody, bool, error) {
		return p.client.GetMySekaiDataBodyConditionalContext(ctx, server, uid, platform, imUserID, knownUploadTime)
	}
}

func snapshotRegionForBinding(region renderregion.Value, bindingServer string) renderregion.Value {
	if bindingRegion := renderregion.Normalize(bindingServer); !bindingRegion.IsZero() {
		return bindingRegion
	}
	return region
}

func (p *ToolboxSnapshotProvider) resolveSupplementalData(region renderregion.Value, bindingServer string, opts ResolveOptions) (renderregion.Value, []byte) {
	metaRegion := snapshotRegionForBinding(region, bindingServer)
	if opts.NeedMusicMeta && p.metas != nil {
		return metaRegion, p.metas.Get(metaRegion.String())
	}
	return metaRegion, nil
}

func (p *ToolboxSnapshotProvider) resolveBuiltSnapshot(
	ctx context.Context,
	started time.Time,
	region renderregion.Value,
	uid int64,
	suite, mysekai privateDataPayload,
	musicMetaJSON []byte,
	suiteProfile string,
	opts ResolveOptions,
) (Snapshot, error) {
	// Toolbox advances upload_time whenever the payload changes. Reuse the
	// version parsed at ingestion; every request has already authorized its read.
	memoizable := !opts.NeedMusicMeta && suite.uploadTime > 0 && (!opts.NeedMySekai || mysekai.uploadTime > 0)
	memoKey := newBuiltSnapshotKey(region, uid, suite, mysekai, suiteProfile, opts)
	build := func(buildCtx context.Context) (Snapshot, error) {
		suiteJSON, err := suite.bytes(buildCtx)
		if err != nil {
			return nil, err
		}
		mysekaiJSON, err := mysekai.bytes(buildCtx)
		if err != nil {
			return nil, err
		}
		return p.factory.Build(buildCtx, BuildInput{
			Region:        region,
			Source:        "toolbox_live",
			SuiteJSON:     suiteJSON,
			MySekaiJSON:   mysekaiJSON,
			MusicMetaJSON: musicMetaJSON,
			// Private-data payloads are immutable once ingested, so the built
			// snapshot shares the cached bytes instead of holding a second copy.
			SuiteJSONImmutable: true,
		})
	}
	var (
		snapshot Snapshot
		err      error
		cacheHit bool
	)
	if memoizable {
		snapshot, cacheHit, err = p.builtCache.getOrBuild(ctx, memoKey, int64(suite.size()+mysekai.size()), build)
	} else {
		commandtrace.RecordOperation(ctx, "snapshot.built_cache_bypass", 0)
		snapshot, err = build(ctx)
	}
	if err != nil {
		p.logger.WarnContext(ctx, "toolbox snapshot build failed",
			"upstream", "toolbox",
			"region", region.String(),
			"suite_bytes", suite.size(),
			"mysekai_bytes", mysekai.size(),
			"error_type", fmt.Sprintf("%T", err),
		)
		return nil, err
	}
	p.logger.DebugContext(ctx, "toolbox snapshot resolved",
		"upstream", "toolbox",
		"region", region.String(),
		"built_cache_hit", cacheHit,
		"duration_ms", commandtrace.Milliseconds(time.Since(started)),
	)
	return snapshot, nil
}
