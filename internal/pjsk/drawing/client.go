package drawing

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"haruki-cloud/internal/core/upstream"
	"haruki-cloud/internal/core/upstreamerr"
	"haruki-cloud/internal/httpcoding"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/utils/imagecache"
	"haruki-cloud/utils/logger"

	"github.com/go-resty/resty/v2"
	json "haruki-cloud/internal/jsonutil"
	"haruki-cloud/internal/observability/upstreamcall"
)

const drawingMaxResponseBytes = 64 << 20

const drawingErrorClassificationBytes = 8 << 10

const drawingErrorDetailMaxBytes = 512

// ErrDrawingDataInsufficient is wrapped by a StatusError whose body says the
// data was too thin to draw (see upstreamerr: KindDataInsufficient).
var ErrDrawingDataInsufficient error = upstreamerr.NewSentinel(upstreamerr.ServiceRender, upstreamerr.KindDataInsufficient, 0, "drawing response data is insufficient")

// ErrNotConfigured is returned when a render is requested without a Drawing
// client (a deployment without the renderer).
var ErrNotConfigured error = upstreamerr.NewSentinel(upstreamerr.ServiceRender, upstreamerr.KindNotConfigured, 0, "drawing client is not configured")

// StatusError is a non-2xx answer of Drawing. Detail is the response's
// "detail" for a 4xx answer (sanitized, bounded); Code is the response's
// structured "code" for any status. upstreamerr classifies Code first.
type StatusError struct {
	StatusCode   int
	Detail       string
	Code         string
	insufficient bool
}

func (e *StatusError) Error() string {
	switch {
	case e.insufficient:
		return fmt.Sprintf("drawing request failed with status %d: %s", e.StatusCode, ErrDrawingDataInsufficient)
	case e.Detail != "":
		return fmt.Sprintf("drawing request failed with status %d: %s", e.StatusCode, e.Detail)
	default:
		return fmt.Sprintf("drawing request failed with status %d", e.StatusCode)
	}
}

// Unwrap exposes ErrDrawingDataInsufficient for an insufficient-data answer.
func (e *StatusError) Unwrap() error {
	if e.insufficient {
		return ErrDrawingDataInsufficient
	}
	return nil
}

func (e *StatusError) UpstreamService() upstreamerr.Service { return upstreamerr.ServiceRender }
func (e *StatusError) UpstreamStatus() int                  { return e.StatusCode }
func (e *StatusError) UpstreamMessage() string              { return e.Detail }
func (e *StatusError) UpstreamCode() string                 { return e.Code }

// WithTimeout sets pjsk_render.drawing_timeout: the per-request HTTP timeout
// and the budget of one shared render flight in the in-process render cache.
func WithTimeout(timeout time.Duration) ClientOption {
	return func(client *resty.Client, drawingClient *HarukiDrawingClient) {
		if client != nil {
			client.SetTimeout(timeout)
		}
		if drawingClient != nil && drawingClient.localCache != nil {
			drawingClient.localCache.flightTimeout = timeout
		}
	}
}

func WithRetryCount(retryCount int) ClientOption {
	return func(client *resty.Client, _ *HarukiDrawingClient) {
		client.SetRetryCount(retryCount)
	}
}

func NewHarukiDrawingClient(baseURL string, options ...ClientOption) *HarukiDrawingClient {
	return newHarukiDrawingClient(false, baseURL, nil, nil, options...)
}

func NewHarukiDrawingClientWithTargets(legacyBaseURL string, targets []upstream.TargetConfig, options ...ClientOption) *HarukiDrawingClient {
	return newHarukiDrawingClient(true, legacyBaseURL, targets, nil, options...)
}

func NewHarukiDrawingClientWithTargetsAndResources(legacyBaseURL string, targets []upstream.TargetConfig, shared *upstream.SharedResources, options ...ClientOption) *HarukiDrawingClient {
	return newHarukiDrawingClient(true, legacyBaseURL, targets, shared, options...)
}

func newHarukiDrawingClient(strict bool, legacyBaseURL string, targets []upstream.TargetConfig, shared *upstream.SharedResources, options ...ClientOption) *HarukiDrawingClient {
	resolvedTargets := upstream.ResolveTargets(legacyBaseURL, targets, "drawing")
	if strict && len(resolvedTargets) == 0 {
		return nil
	}

	newLogger := logger.NewLoggerFromGlobal("haruki.client")
	baseURL := ""
	if len(resolvedTargets) > 0 {
		baseURL = resolvedTargets[0].BaseURL
	}
	client := resty.New().
		SetResponseBodyLimit(drawingMaxResponseBytes).
		SetTransport(upstream.NewTunedTransport(upstream.TunedTransportConfig{}))
	drawingClient := &HarukiDrawingClient{
		client:            client,
		baseURL:           baseURL,
		pool:              upstream.NewPoolWithResources(resolvedTargets, shared),
		limiter:           newDrawingLimiter(LimiterConfig{}),
		logger:            newLogger,
		localCache:        newLocalRenderCache(0),
		directiveRejected: new(atomic.Int64),
		coding:            httpcoding.NewNegotiator(),
		health:            newNodeHealth(drawingNodeCooldown),
	}
	for _, option := range options {
		if option != nil {
			option(client, drawingClient)
		}
	}
	return drawingClient
}

func (c *HarukiDrawingClient) SetRenderCache(cache *RenderCacheClient) {
	if c == nil {
		return
	}
	c.cache = cache
}

// DirectiveRejectedCount reports drawing_directive_rejected: Drawing 400s
// that name a malformed artifact directive.
func (c *HarukiDrawingClient) DirectiveRejectedCount() int64 {
	if c == nil || c.directiveRejected == nil {
		return 0
	}
	return c.directiveRejected.Load()
}

func (c *HarukiDrawingClient) WithContext(ctx context.Context) *HarukiDrawingClient {
	if c == nil {
		return nil
	}
	clone := *c
	clone.requestCtx = ctx
	return &clone
}

func (c *HarukiDrawingClient) RenderWithCache(endpoint string, request any, render func(any) ([]byte, error)) ([]byte, error) {
	return c.renderWithCacheRequestAndPrepare(endpoint, request, request, nil, func(_ context.Context, prepared any) ([]byte, error) {
		return render(prepared)
	}, true)
}

func (c *HarukiDrawingClient) RenderWithCacheAndPrepare(endpoint string, request any, prepare func(any) error, render func(any) ([]byte, error)) ([]byte, error) {
	return c.renderWithCacheRequestAndPrepare(endpoint, request, request, func(_ context.Context, prepared any) error {
		if prepare == nil {
			return nil
		}
		return prepare(prepared)
	}, func(_ context.Context, prepared any) ([]byte, error) {
		return render(prepared)
	}, true)
}

func (c *HarukiDrawingClient) RenderWithCacheRequestAndPrepare(endpoint string, cacheRequest any, renderRequest any, prepare func(any) error, render func(any) ([]byte, error)) ([]byte, error) {
	return c.renderWithCacheRequestAndPrepare(endpoint, cacheRequest, renderRequest, func(_ context.Context, prepared any) error {
		if prepare == nil {
			return nil
		}
		return prepare(prepared)
	}, func(_ context.Context, prepared any) ([]byte, error) {
		return render(prepared)
	}, false)
}

func (c *HarukiDrawingClient) renderWithCacheRequestAndPrepare(endpoint string, cacheRequest any, renderRequest any, prepare func(context.Context, any) error, render func(context.Context, any) ([]byte, error), sameRequest bool) ([]byte, error) {
	image, err := c.renderImageWithCacheRequestAndPrepare(endpoint, cacheRequest, renderRequest, prepare, render, sameRequest)
	if err != nil {
		return nil, err
	}
	var ctx context.Context
	if c != nil {
		ctx = c.requestCtx
	}
	return image.Bytes(ctx)
}

func (c *HarukiDrawingClient) renderImageWithCacheRequestAndPrepare(endpoint string, cacheRequest any, renderRequest any, prepare func(context.Context, any) error, render func(context.Context, any) ([]byte, error), sameRequest bool) (ImageResult, error) {
	var requestCtx context.Context
	if c != nil {
		requestCtx = c.requestCtx
	}
	requestCtx = c.withArtifactMode(requestCtx, endpoint)
	now := time.Now()
	finishCachePrepare := commandtrace.MeasureOperation(requestCtx, "drawing.prepare_cache")
	preparedCache := prepareDrawingRequestBody(endpoint, cacheRequest, now, requestCtx)
	finishCachePrepare()
	var prepareRenderOnce sync.Once
	var preparedRender any
	prepareRender := func(renderCtx context.Context) any {
		prepareRenderOnce.Do(func() {
			if sameRequest {
				preparedRender = preparedCache
				return
			}
			finishRenderPrepare := commandtrace.MeasureOperation(renderCtx, "drawing.prepare_render")
			preparedRender = prepareDrawingRequestBody(endpoint, renderRequest, now, renderCtx)
			finishRenderPrepare()
		})
		return preparedRender
	}
	if c != nil {
		versionPayload := preparedCache
		if c.versions != nil && !sameRequest {
			// Cache-only inputs may omit assets sent to Drawing. Normalize both
			// bodies, while retaining the expensive prepare hook until a miss.
			versionPayload = []any{preparedCache, prepareRender(requestCtx)}
		}
		requestCtx = attachVersions(requestCtx, c.versions.snapshot(versionPayload))
	}
	if c == nil {
		body := prepareRender(requestCtx)
		if prepare != nil {
			if err := prepare(requestCtx, body); err != nil {
				return ImageResult{}, err
			}
		}
		data, err := render(requestCtx, body)
		return ImageBytes(data), err
	}
	renderPrepared := func(renderCtx context.Context) ([]byte, error) {
		body := prepareRender(renderCtx)
		if prepare != nil {
			finishPrepareHook := commandtrace.MeasureOperation(renderCtx, "drawing.prepare_hook")
			err := prepare(renderCtx, body)
			finishPrepareHook()
			if err != nil {
				return nil, err
			}
		}
		if state := versionFrom(renderCtx); state != nil && !state.ready {
			if directive, ok := c.WithContext(renderCtx).newUncachedDirective(endpoint, body); ok {
				renderCtx = withDirective(renderCtx, directive)
			}
		}
		active := c.WithContext(renderCtx)
		return active.renderWithPermit(endpoint, body, func(prepared any) ([]byte, error) {
			return render(renderCtx, prepared)
		})
	}
	if state := versionFrom(requestCtx); state != nil && !state.ready {
		data, err := renderPrepared(requestCtx)
		return ImageBytes(data), err
	}
	if c.cache != nil {
		return c.cache.RenderImageSharedContext(requestCtx, endpoint, preparedRenderCachePayload{payload: preparedCache}, renderPrepared)
	}
	if c.localCache != nil {
		data, err := c.localCache.RenderSharedContext(requestCtx, endpoint, preparedRenderCachePayload{payload: preparedCache}, renderPrepared)
		return ImageBytes(data), err
	}
	data, err := renderPrepared(requestCtx)
	return ImageBytes(data), err
}

func (c *HarukiDrawingClient) renderWithPermit(endpoint string, prepared any, render func(any) ([]byte, error)) ([]byte, error) {
	finishQueue := commandtrace.MeasureOperation(c.requestCtx, "drawing.queue")
	permit, err := c.acquireRenderPermit(endpoint)
	finishQueue()
	if err != nil {
		return nil, err
	}
	defer permit.release()
	return render(prepared)
}

// StoreRefRejectedCount reports drawing_store_ref_rejected: store-refs Cloud
// could not use (wrong bucket or backend, or not Cloud's key layout), each
// answered by re-requesting the render without the store-ref mode.
func (c *HarukiDrawingClient) StoreRefRejectedCount() int64 {
	if c == nil || c.artifact == nil {
		return 0
	}
	return c.artifact.storeRefRejected.Load()
}

// postPrepared sends one render. A store-ref Cloud cannot use carries no
// bytes, so the render is requested once more without the store-ref mode and
// its bytes take the ordinary image cache PUT. Re-rendering costs a render,
// but the image is still delivered; failing the image instead would turn a
// Drawing misconfiguration into user-visible errors. An unusable cache-ref is
// requested again the same way, and Drawing then writes the index itself.
func (c *HarukiDrawingClient) postPrepared(endpoint string, requestBody any) ([]byte, error) {
	data, err := c.postPreparedOnce(endpoint, requestBody)
	if !errors.Is(err, errStoreRefUnusable) {
		return data, err
	}
	directive := c.activeDirective()
	if directive != nil && directive.CacheRef {
		commandtrace.RecordOperation(c.requestCtx, "drawing.cache_ref_rejected", 0)
		c.logger.WarnContext(c.requestCtx, "drawing cache-ref rejected; rendering again without cache-ref",
			"upstream", "drawing",
			"upstream_path", endpoint,
			"api_path", directive.APIPath,
			"error", err,
			"metric", "drawing_cache_ref_rejected",
		)
		directive.CacheRef = false
		*directive.outcome = renderOutcome{}
		return c.postPreparedOnce(endpoint, requestBody)
	}
	if directive == nil || !directive.StoreRef {
		return data, err
	}
	c.artifact.storeRefRejected.Add(1)
	commandtrace.RecordOperation(c.requestCtx, "drawing.store_ref_rejected", 0)
	c.logger.WarnContext(c.requestCtx, "drawing store-ref rejected; rendering again without store-ref",
		"upstream", "drawing",
		"upstream_path", endpoint,
		"api_path", directive.APIPath,
		"error", err,
		"rejected_total", c.artifact.storeRefRejected.Load(),
		"metric", "drawing_store_ref_rejected",
	)
	directive.StoreRef = false
	*directive.outcome = renderOutcome{}
	return c.postPreparedOnce(endpoint, requestBody)
}

func (c *HarukiDrawingClient) postPreparedOnce(endpoint string, requestBody any) ([]byte, error) {
	if c == nil {
		return nil, ErrNotConfigured
	}

	requestCtx := c.requestCtx
	finishEncode := commandtrace.MeasureOperation(requestCtx, "drawing.encode")
	encodedBody, err := json.Marshal(requestBody)
	finishEncode()
	if err != nil {
		return nil, fmt.Errorf("drawing request encode failed: %w", err)
	}

	directive := c.activeDirective()
	attempt, err := c.sendWithFailover(endpoint, encodedBody, directive)
	if attempt.lease != nil {
		defer attempt.lease.Release()
	}
	if err != nil {
		return nil, err
	}
	resp, elapsed := attempt.resp, attempt.elapsed

	if resp.StatusCode() != http.StatusOK {
		code := drawingResponseErrorCode(resp.Body())
		insufficientData := drawingResponseIndicatesInsufficientData(code, resp.Body())
		detail := ""
		if !insufficientData && resp.StatusCode() >= http.StatusBadRequest && resp.StatusCode() < http.StatusInternalServerError {
			detail = drawingResponseErrorDetail(resp.Body())
		}
		c.logger.WarnContext(requestCtx, "drawing request returned non-success status",
			"upstream", "drawing",
			"upstream_path", endpoint,
			"status_code", resp.StatusCode(),
			"duration_ms", commandtrace.Milliseconds(elapsed),
			"response_bytes", len(resp.Body()),
			"upstream_detail", detail,
			"upstream_code", code,
		)
		c.noteDirectiveRejection(endpoint, directive, resp)
		return nil, &StatusError{StatusCode: resp.StatusCode(), Detail: detail, Code: code, insufficient: insufficientData}
	}
	c.logger.DebugContext(requestCtx, "drawing request completed",
		"upstream", "drawing",
		"upstream_path", endpoint,
		"status_code", resp.StatusCode(),
		"duration_ms", commandtrace.Milliseconds(elapsed),
		"response_bytes", len(resp.Body()),
	)
	return c.successBody(endpoint, directive, resp)
}

// drawingLegacyTargetName names the single drawing_base_url target when no
// drawing_targets pool is configured.
const drawingLegacyTargetName = "drawing"

func recordDrawingCall(ctx context.Context, timing *upstreamcall.Timing, target, endpoint string, requestBytes int, resp *resty.Response, err error) {
	call := upstreamcall.Call{
		Op:           "drawing.http",
		Target:       target,
		Path:         endpoint,
		RequestBytes: requestBytes,
		Err:          err,
	}
	if resp != nil {
		call.StatusCode = resp.StatusCode()
		call.ResponseBytes = len(resp.Body())
		call.Node = resp.Header().Get(upstreamcall.NodeHeader)
	}
	upstreamcall.Record(ctx, timing, time.Now(), call)
}

// sendPrepared posts one encoded render request. The body goes out
// zstd-encoded once the node has advertised support; a node that then
// refuses the encoding (415) is withdrawn and the request resent as identity.
func (c *HarukiDrawingClient) sendPrepared(requestCtx context.Context, targetBaseURL, endpoint string, encodedBody []byte, directive *renderDirective) (*resty.Response, error) {
	body, coding := c.coding.PrepareBody(targetBaseURL, "application/json", encodedBody)
	resp, err := c.postOnce(requestCtx, targetBaseURL, endpoint, body, coding, directive)
	if err != nil || !httpcoding.RefusedEncoding(resp.StatusCode(), coding) {
		return resp, err
	}
	c.coding.Reject(targetBaseURL)
	c.logger.InfoContext(requestCtx, "drawing refused zstd body; resending identity",
		"upstream", "drawing", "upstream_path", endpoint)
	return c.postOnce(requestCtx, targetBaseURL, endpoint, encodedBody, "", directive)
}

func (c *HarukiDrawingClient) postOnce(requestCtx context.Context, targetBaseURL, endpoint string, body []byte, coding string, directive *renderDirective) (*resty.Response, error) {
	request := c.client.R().
		SetHeader("Content-Type", "application/json").
		SetBody(body)
	if coding != "" {
		request.SetHeader("Content-Encoding", coding)
	}
	if directive != nil {
		directive.apply(request)
		c.applyVersionHeaders(requestCtx, targetBaseURL, request, directive)
		if ForceRenderFrom(requestCtx) {
			request.SetHeader(headerRenderForce, "1")
		}
	}
	if requestCtx != nil {
		request.SetContext(requestCtx)
	}
	resp, err := request.Post(targetBaseURL + endpoint)
	if err == nil {
		c.coding.Observe(targetBaseURL, resp.Header())
	}
	return resp, err
}

// successBody branches a 200 on the directive: a degraded write and plain
// image bytes return bytes, a JSON artifact_ref lands on the outcome and
// returns (nil, nil). Without a directive the body is returned as today.
func (c *HarukiDrawingClient) successBody(endpoint string, d *renderDirective, resp *resty.Response) ([]byte, error) {
	node := resp.Header().Get(headerNode)
	contentType := resp.Header().Get("Content-Type")
	noStore := strings.TrimSpace(resp.Header().Get(headerCacheStore)) == "0" || strings.Contains(strings.ToLower(resp.Header().Get("Cache-Control")), "no-store")
	if noStore {
		markRenderNoStore(c.requestCtx)
		commandtrace.RecordOperation(c.requestCtx, "drawing.response_no_store", 0)
		if d != nil {
			d.outcome.NoStore = true
		}
	}
	missingAssets := parseRenderMissingAssets(resp.Header().Get(headerRenderMissingAssets))
	c.notePlaceholderRender(endpoint, d, node, missingAssets)
	switch {
	case d != nil && resp.Header().Get(headerArtifactDegraded) == "1":
		d.outcome.Degraded = true
		d.outcome.Node = node
		d.outcome.ContentType = contentType
		if d.StoreRef {
			commandtrace.RecordOperation(c.requestCtx, "drawing.store_ref_degraded", 0)
		}
		if d.CacheRef {
			commandtrace.RecordOperation(c.requestCtx, "drawing.cache_ref_degraded", 0)
		}
		return resp.Body(), nil
	case d != nil && d.StoreRef && strings.EqualFold(strings.TrimSpace(resp.Header().Get(headerArtifactMode)), artifactModeStoreRef):
		return nil, c.acceptStoreRef(endpoint, d, resp, node, contentType, missingAssets)
	case d != nil && d.CacheRef && strings.EqualFold(strings.TrimSpace(resp.Header().Get(headerArtifactMode)), artifactModeCacheRef):
		return nil, c.acceptCacheRef(endpoint, d, resp, node, contentType, noStore || missingAssets > 0)
	case d != nil && d.Artifact && strings.HasPrefix(strings.ToLower(strings.TrimSpace(contentType)), "application/json"):
		finishDecode := commandtrace.MeasureOperation(c.requestCtx, "drawing.decode")
		ref, err := parseArtifactRef(resp.Body())
		finishDecode()
		if err != nil {
			return nil, errDrawingBadArtifact(err)
		}
		if ref.NodeName == "" {
			ref.NodeName = node
		}
		if d.CacheRef {
			// A Drawing that predates cache-ref wrote both index rows itself.
			commandtrace.RecordOperation(c.requestCtx, "drawing.cache_ref_unsupported", 0)
		}
		d.outcome.Ref = ref
		d.outcome.Node = ref.NodeName
		d.outcome.ContentType = contentType
		return nil, nil
	default:
		if d != nil {
			d.outcome.Node = node
			d.outcome.ContentType = contentType
			if d.StoreRef {
				// A Drawing that predates store-ref answers Cache-Store: 0 bytes.
				commandtrace.RecordOperation(c.requestCtx, "drawing.store_ref_unsupported", 0)
			}
		}
		return resp.Body(), nil
	}
}

// storeRefIndexTimeout bounds recording a store-ref's row (content lock,
// lookup, insert) after its request may have gone away.
const storeRefIndexTimeout = 10 * time.Second

// acceptStoreRef validates a store-ref, records its image_cache_entries row
// and lands the served location on the outcome. The object already exists, so
// a failed row write is logged and the ref is still used: the image is
// delivered, and only GC loses sight of the object.
func (c *HarukiDrawingClient) acceptStoreRef(endpoint string, d *renderDirective, resp *resty.Response, node, contentType string, headerMissingAssets int64) error {
	finishDecode := commandtrace.MeasureOperation(c.requestCtx, "drawing.decode")
	ref, err := parseArtifactRef(resp.Body())
	finishDecode()
	if err != nil {
		return errDrawingBadArtifact(err)
	}
	if headerMissingAssets == 0 {
		c.notePlaceholderRender(endpoint, d, node, ref.MissingAssets)
	}
	if ref.NodeName == "" {
		ref.NodeName = node
	}
	object := imagecache.AdoptedObject{
		Hash: ref.Hash, Group: directiveCacheGroup, CDNPath: ref.CDNPath,
		MediaType: ref.MediaType, SizeBytes: ref.SizeBytes, WriterNode: ref.NodeName,
	}
	if err := validateStoreRef(ref, object, c.artifact.storeRefBucket); err != nil {
		// No row is written for an object Cloud cannot serve or collect.
		return fmt.Errorf("%w: %w", errStoreRefUnusable, err)
	}
	commandtrace.RecordOperation(c.requestCtx, "drawing.store_ref", 0)
	if indexer := c.artifact.storeRefIndexer; indexer != nil {
		// The object exists whether or not this caller is still waiting: an
		// unrecorded object is invisible to GC, so the row write outlives a
		// cancelled request, bounded on its own.
		indexCtx, cancel := context.WithTimeout(context.WithoutCancel(c.requestCtx), storeRefIndexTimeout)
		location, err := indexer.AdoptObject(indexCtx, object, time.Now())
		cancel()
		if err != nil {
			commandtrace.RecordOperation(c.requestCtx, "image.ref_index_error", 0)
			c.logger.ErrorContext(c.requestCtx, "store-ref index row not written; object is invisible to GC",
				"upstream", "drawing",
				"hash", ref.Hash,
				"cdn_path", ref.CDNPath,
				"writer_node", ref.NodeName,
				"error", err,
				"metric", "drawing_store_ref_unindexed",
			)
		} else {
			ref.CDNPath, ref.ObjectKey, ref.NodeName = location.CDNPath, location.CDNPath, location.WriterNode
		}
	}
	d.outcome.Ref = ref
	d.outcome.StoreRef = true
	d.outcome.Node = node
	d.outcome.ContentType = contentType
	return nil
}

// acceptCacheRef validates a cache-ref, records its image_cache_entries and
// render_cache_index rows in one content-locked transaction (the write Drawing
// makes in artifact mode) and lands the served location on the outcome. The
// row carries Cloud's own directive values, never the ref's. As for a
// store-ref, a failed write is logged and the ref is still used: the image is
// delivered, only the cache entry is missing and GC loses sight of the object.
func (c *HarukiDrawingClient) acceptCacheRef(endpoint string, d *renderDirective, resp *resty.Response, node, contentType string, uncacheable bool) error {
	finishDecode := commandtrace.MeasureOperation(c.requestCtx, "drawing.decode")
	ref, err := parseArtifactRef(resp.Body())
	finishDecode()
	if err != nil {
		return errDrawingBadArtifact(err)
	}
	if ref.NodeName == "" {
		ref.NodeName = node
	}
	object := imagecache.AdoptedObject{
		Hash: ref.Hash, Group: directiveCacheGroup, CDNPath: ref.CDNPath,
		MediaType: ref.MediaType, SizeBytes: ref.SizeBytes, WriterNode: ref.NodeName,
	}
	if err := validateStoreRef(ref, object, c.artifact.storeRefBucket); err != nil {
		return fmt.Errorf("%w: %w", errStoreRefUnusable, err)
	}
	// A placeholder render must never be keyed under the request. Drawing
	// answers those store0, so a cache-ref that is not cacheable, or names
	// another key, breaks the contract: render again without the mode.
	if uncacheable || ref.MissingAssets != 0 || !strings.EqualFold(ref.CacheKey, d.Key) {
		return fmt.Errorf("%w: cache-ref is not cacheable under this request key", errStoreRefUnusable)
	}
	commandtrace.RecordOperation(c.requestCtx, "drawing.cache_ref", 0)
	render := imagecache.AdoptedRender{
		RequestKey: d.Key, APIPath: d.APIPath, UserID: d.UserID, GroupName: d.Group,
		KeyVersion: d.KeyVersion, TTLSeconds: d.wireTTLSeconds(),
	}
	// Same detached budget as a store-ref row: the object exists either way.
	indexCtx, cancel := context.WithTimeout(context.WithoutCancel(c.requestCtx), storeRefIndexTimeout)
	location, err := c.artifact.cacheRefIndexer.AdoptRender(indexCtx, object, render, time.Now())
	cancel()
	if err != nil {
		commandtrace.RecordOperation(c.requestCtx, "image.render_index_error", 0)
		c.logger.ErrorContext(c.requestCtx, "cache-ref index rows not written; render not cached and object invisible to GC",
			"upstream", "drawing",
			"upstream_path", endpoint,
			"api_path", d.APIPath,
			"hash", ref.Hash,
			"cdn_path", ref.CDNPath,
			"writer_node", ref.NodeName,
			"error", err,
			"metric", "drawing_cache_ref_unindexed",
		)
	} else {
		ref.CDNPath, ref.ObjectKey, ref.NodeName = location.CDNPath, location.CDNPath, location.WriterNode
		ref.IndexWritten = true
	}
	d.outcome.Ref = ref
	d.outcome.CacheRef = true
	d.outcome.Node = node
	d.outcome.ContentType = contentType
	return nil
}

// errStoreRefUnusable marks a well-formed ref that Cloud cannot adopt. The
// render is requested again without the store-ref (or cache-ref) mode.
var errStoreRefUnusable = errors.New("drawing store-ref is unusable")

// validateStoreRef rejects a store-ref Cloud could not have written itself:
// its own image-cache bucket and key layout for the ref's hash, a garage
// object, no index row.
func validateStoreRef(ref *ArtifactRef, object imagecache.AdoptedObject, bucket string) error {
	if ref.Bucket != bucket {
		return fmt.Errorf("store-ref bucket %q is not the image cache bucket %q", ref.Bucket, bucket)
	}
	if ref.ObjectKey != "" && ref.ObjectKey != ref.CDNPath {
		return fmt.Errorf("store-ref object_key %q differs from cdn_path %q", ref.ObjectKey, ref.CDNPath)
	}
	if ref.StorageBackend != artifactStorageGarage {
		return fmt.Errorf("store-ref storage_backend %q", ref.StorageBackend)
	}
	if ref.IndexWritten || ref.Reused {
		return fmt.Errorf("store-ref claims an index row")
	}
	return imagecache.ValidateAdoptedObject(object)
}

// noteDirectiveRejection logs a Drawing 400 that names a malformed directive
// (X-Haruki-Directive-Error or the body code) at ERROR and counts it. The
// request still fails as a render error.
func (c *HarukiDrawingClient) noteDirectiveRejection(endpoint string, d *renderDirective, resp *resty.Response) {
	if resp.StatusCode() != http.StatusBadRequest {
		return
	}
	header := strings.TrimSpace(resp.Header().Get(headerDirectiveError))
	code := ""
	if header == "" && d == nil {
		return
	}
	body := resp.Body()
	if len(body) > drawingErrorClassificationBytes {
		body = body[:drawingErrorClassificationBytes]
	}
	var payload struct {
		Header string `json:"header"`
		Code   string `json:"code"`
	}
	if err := json.Unmarshal(body, &payload); err == nil {
		code = strings.TrimSpace(payload.Code)
		if header == "" && strings.HasPrefix(strings.ToLower(strings.TrimSpace(payload.Header)), "x-haruki-") {
			header = strings.TrimSpace(payload.Header)
		}
	}
	if header == "" {
		return
	}
	if c.directiveRejected != nil {
		c.directiveRejected.Add(1)
	}
	apiPath, key := "", ""
	if d != nil {
		apiPath, key = d.APIPath, shortRenderCacheKey(d.Key)
	}
	c.logger.ErrorContext(c.requestCtx, "drawing rejected the render cache directive",
		"upstream", "drawing",
		"upstream_path", endpoint,
		"api_path", apiPath,
		"directive_header", header,
		"directive_code", code,
		"cache_key", key,
		"metric", "drawing_directive_rejected",
	)
}

func drawingResponseErrorDetail(body []byte) string {
	if len(body) > drawingErrorClassificationBytes {
		body = body[:drawingErrorClassificationBytes]
	}
	var payload struct {
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ""
	}
	detail := strings.TrimSpace(payload.Detail)
	if detail == "" {
		return ""
	}
	detail = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, detail)
	if len(detail) > drawingErrorDetailMaxBytes {
		detail = strings.TrimSpace(detail[:drawingErrorDetailMaxBytes]) + "..."
	}
	return detail
}

// drawingResponseErrorCode is the structured "code" of a Drawing error body,
// or "" when the body has none (a Drawing that predates it) or is not JSON.
func drawingResponseErrorCode(body []byte) string {
	if len(body) > drawingErrorClassificationBytes {
		body = body[:drawingErrorClassificationBytes]
	}
	var payload struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ""
	}
	code := strings.TrimSpace(payload.Code)
	if upstreamerr.MatchCode(upstreamerr.ServiceRender, code) == upstreamerr.KindUnknown {
		return ""
	}
	return code
}

// drawingResponseIndicatesInsufficientData reports a thin-data answer: by its
// code, else (older Drawing) by its text.
func drawingResponseIndicatesInsufficientData(code string, body []byte) bool {
	if code != "" {
		return upstreamerr.MatchCode(upstreamerr.ServiceRender, code) == upstreamerr.KindDataInsufficient
	}
	if len(body) > drawingErrorClassificationBytes {
		body = body[:drawingErrorClassificationBytes]
	}
	return upstreamerr.MatchMessage(upstreamerr.ServiceRender, string(body)) == upstreamerr.KindDataInsufficient
}

func (c *HarukiDrawingClient) cachedPost(endpoint string, body any) ([]byte, error) {
	return c.renderWithCacheRequestAndPrepare(endpoint, body, body, nil, func(renderCtx context.Context, prepared any) ([]byte, error) {
		return c.WithContext(renderCtx).postPrepared(endpoint, prepared)
	}, true)
}

// =========================== Music API ===========================

func (c *HarukiDrawingClient) GenerateMusicDetail(req *MusicDetailRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/music/detail", req)
}

func (c *HarukiDrawingClient) GenerateMusicBriefList(req *MusicBriefListRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/music/brief-list", req)
}

func (c *HarukiDrawingClient) GenerateMusicList(req *MusicListRequest, showID bool, showLeak bool) ([]byte, error) {
	// Query params: show_id, show_leak
	endpoint := fmt.Sprintf("/api/pjsk/music/list?show_id=%v&show_leak=%v", showID, showLeak)
	return c.cachedPost(endpoint, req)
}

func (c *HarukiDrawingClient) GeneratePlayProgress(req *PlayProgressRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/music/progress", req)
}

func (c *HarukiDrawingClient) GenerateDetailMusicRewards(req *DetailMusicRewardsRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/music/rewards/detail", req)
}

func (c *HarukiDrawingClient) GenerateBasicMusicRewards(req *BasicMusicRewardsRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/music/rewards/basic", req)
}

// =========================== Profile API ===========================

func (c *HarukiDrawingClient) GenerateProfile(req *ProfileRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/profile", req)
}

func (c *HarukiDrawingClient) GenerateCustomProfileCard(req *CustomProfileCardRenderRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/profile/custom-profile-card", req)
}

// =========================== Card API ===========================

func (c *HarukiDrawingClient) GenerateCardDetail(req *CardDetailRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/card/detail", req)
}

func (c *HarukiDrawingClient) GenerateCardList(req *CardListRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/card/list", req)
}

func (c *HarukiDrawingClient) GenerateCardBox(req *CardBoxRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/card/box", req)
}

// =========================== Costume API ===========================

func (c *HarukiDrawingClient) GenerateCostumeList(req *CostumeListRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/costume/list", req)
}

func (c *HarukiDrawingClient) GenerateCostumeDetail(req *CostumeDetailRequest) ([]byte, error) {
	return c.cachedPost(costumeDetailEndpoint, req)
}

func (c *HarukiDrawingClient) GenerateCostumeDetailWithPrepare(cacheReq any, req *CostumeDetailRequest, prepare func(any) error) ([]byte, error) {
	return c.GenerateCostumeDetailWithContextPrepare(cacheReq, req, func(_ context.Context, prepared any) error {
		if prepare == nil {
			return nil
		}
		return prepare(prepared)
	})
}

func (c *HarukiDrawingClient) GenerateCostumeDetailWithContextPrepare(cacheReq any, req *CostumeDetailRequest, prepare func(context.Context, any) error) ([]byte, error) {
	return c.renderWithCacheRequestAndPrepare(costumeDetailEndpoint, cacheReq, req, prepare, func(renderCtx context.Context, prepared any) ([]byte, error) {
		return c.WithContext(renderCtx).postPrepared(costumeDetailEndpoint, prepared)
	}, false)
}

// =========================== Deck API ===========================

func (c *HarukiDrawingClient) GenerateDeckRecommendation(req *DeckRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/deck/recommend", req)
}

// =========================== Education API ===========================

func (c *HarukiDrawingClient) GenerateChallengeLiveDetails(req *ChallengeLiveDetailsRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/education/challenge-live", req)
}

func (c *HarukiDrawingClient) GeneratePowerBonusDetail(req *PowerBonusDetailRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/education/power-bonus", req)
}

func (c *HarukiDrawingClient) GenerateAreaItemUpgradeMaterials(req *AreaItemUpgradeMaterialsRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/education/area-item", req)
}

func (c *HarukiDrawingClient) GenerateBonds(req *BondsRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/education/bonds", req)
}

func (c *HarukiDrawingClient) GenerateLeaderCount(req *LeaderCountRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/education/leader-count", req)
}

func (c *HarukiDrawingClient) GenerateCharacterMissionOverview(req *CharacterMissionOverviewRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/education/character-mission-overview", req)
}

func (c *HarukiDrawingClient) GenerateCharacterMissionAll(req *CharacterMissionAllRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/education/character-mission-all", req)
}

// =========================== Inventory API ===========================

func (c *HarukiDrawingClient) GenerateInventoryList(req *InventoryListRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/inventory/list", req)
}

// =========================== Event API ===========================

func (c *HarukiDrawingClient) GenerateEventDetail(req *EventDetailRequest) ([]byte, error) {
	return c.postUncached("/api/pjsk/event/detail", req)
}

func (c *HarukiDrawingClient) GenerateEventRecord(req *EventRecordRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/event/record", req)
}

func (c *HarukiDrawingClient) GenerateEventList(req *EventListRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/event/list", req)
}

func (c *HarukiDrawingClient) GenerateEventPlanner(req *EventPlannerRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/event/planner", req)
}

// =========================== VLive API ===========================

func (c *HarukiDrawingClient) GenerateVLiveList(req *VLiveListRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/vlive/list", req)
}

func (c *HarukiDrawingClient) GenerateVLiveDetail(req *VLiveDetailRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/vlive/detail", req)
}

// =========================== Gacha API ===========================

func (c *HarukiDrawingClient) GenerateGachaList(req *GachaListRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/gacha/list", req)
}

func (c *HarukiDrawingClient) GenerateGachaDetail(req *GachaDetailRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/gacha/detail", req)
}

// =========================== Honor API ===========================

func (c *HarukiDrawingClient) GenerateHonor(req *HonorRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/honor", req)
}

// =========================== Misc API ===========================

func (c *HarukiDrawingClient) GenerateCharacterBirthday(req *CharaBirthdayRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/misc/chara-birthday", req)
}

func (c *HarukiDrawingClient) GenerateAliasList(req *AliasListRequest) ([]byte, error) {
	// Alias-list watermarks include request DT, so we intentionally bypass the
	// render cache here to avoid serving stale timestamps.
	return c.postUncached("/api/pjsk/misc/alias-list", req)
}

func (c *HarukiDrawingClient) GenerateCommandHelp(req *CommandHelpRenderRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/help/render", req)
}

// =========================== MySekai API ===========================

func (c *HarukiDrawingClient) GenerateMysekaiResource(req *MysekaiResourceRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/mysekai/resource", req)
}

func (c *HarukiDrawingClient) GenerateMysekaiMap(req *MysekaiMsrMapRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/mysekai/map", req)
}

func (c *HarukiDrawingClient) GenerateMysekaiFixtureList(req *MysekaiFixtureListRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/mysekai/fixture-list", req)
}

func (c *HarukiDrawingClient) GenerateMysekaiFixtureDetail(req *MysekaiFixtureDetailRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/mysekai/fixture-detail", []any{req})
}

func (c *HarukiDrawingClient) GenerateMysekaiDoorUpgrade(req *MysekaiDoorUpgradeRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/mysekai/door-upgrade", req)
}

func (c *HarukiDrawingClient) GenerateMysekaiMusicRecord(req *MysekaiMusicrecordRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/mysekai/music-record", req)
}

func (c *HarukiDrawingClient) GenerateMysekaiTalkList(req *MysekaiTalkListRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/mysekai/talk-list", req)
}

func (c *HarukiDrawingClient) GenerateMysekaiShop(req *MysekaiShopRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/mysekai/shop", req)
}

func (c *HarukiDrawingClient) GenerateMysekaiBlueprintTerm(req *MysekaiBlueprintTermRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/mysekai/blueprint-term", req)
}

func (c *HarukiDrawingClient) GenerateMysekaiHousingCompetition(req *MysekaiHousingCompetitionRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/mysekai/housing-competition", req)
}

// =========================== Score API ===========================

func (c *HarukiDrawingClient) GenerateScoreControl(req *ScoreControlRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/score/control", req)
}

func (c *HarukiDrawingClient) GenerateCustomRoomScore(req *CustomRoomScoreRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/score/custom-room", req)
}

func (c *HarukiDrawingClient) GenerateMusicMeta(req []MusicMetaRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/score/music-meta", req)
}

func (c *HarukiDrawingClient) GenerateMusicBoard(req *MusicBoardRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/score/music-board", req)
}

// =========================== Stamp API ===========================

func (c *HarukiDrawingClient) GenerateStampList(req *StampListRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/stamp/list", req)
}

// =========================== Chart API ===========================

func (c *HarukiDrawingClient) GenerateMusicChart(req *GenerateMusicChartRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/chart", req)
}

// =========================== SK API ===========================

func (c *HarukiDrawingClient) GenerateSKLine(req *SklRequest, full bool) ([]byte, error) {
	// Full arg needs to be passed as query param. `post` helper doesn't support query params easily.
	// We might need to handle query params manually or modify `post` helper, but simplicity first:
	// Let's assume URL query construction.
	url := fmt.Sprintf("/api/pjsk/sk/line?full=%t", full)
	return c.cachedPost(url, req)
}

func (c *HarukiDrawingClient) GenerateSKQuery(req *SKRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/sk/query", req)
}

func (c *HarukiDrawingClient) GenerateSKCheckRoom(req *CFRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/sk/check-room", req)
}

func (c *HarukiDrawingClient) GenerateSKCSB(req *CSBRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/sk/csb", req)
}

func (c *HarukiDrawingClient) GenerateSKSpeed(req *SpeedRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/sk/speed", req)
}

func (c *HarukiDrawingClient) GenerateSKPlayerTrace(req *PlayerTraceRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/sk/player-trace", req)
}

func (c *HarukiDrawingClient) GenerateSKRankTrace(req *RankTraceRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/sk/rank-trace", req)
}

func (c *HarukiDrawingClient) GenerateSKWinRate(req *WinRateRequest) ([]byte, error) {
	return c.cachedPost("/api/pjsk/sk/winrate", req)
}

func (c *HarukiDrawingClient) GenerateCardDetailImage(req *CardDetailRequest) (ImageResult, error) {
	return c.cachedPostImage("/api/pjsk/card/detail", req)
}

func (c *HarukiDrawingClient) GenerateCardListImage(req *CardListRequest) (ImageResult, error) {
	return c.cachedPostImage("/api/pjsk/card/list", req)
}

func (c *HarukiDrawingClient) GenerateCardBoxImage(req *CardBoxRequest) (ImageResult, error) {
	return c.cachedPostImage("/api/pjsk/card/box", req)
}

func (c *HarukiDrawingClient) GenerateMusicDetailImage(req *MusicDetailRequest) (ImageResult, error) {
	return c.cachedPostImage("/api/pjsk/music/detail", req)
}

func (c *HarukiDrawingClient) GenerateMusicListImage(req *MusicListRequest, showID bool, showLeak bool) (ImageResult, error) {
	// Query params: show_id, show_leak
	endpoint := fmt.Sprintf("/api/pjsk/music/list?show_id=%v&show_leak=%v", showID, showLeak)
	return c.cachedPostImage(endpoint, req)
}

func (c *HarukiDrawingClient) GenerateMusicBriefListImage(req *MusicBriefListRequest) (ImageResult, error) {
	return c.cachedPostImage("/api/pjsk/music/brief-list", req)
}

func (c *HarukiDrawingClient) GenerateProfileImage(req *ProfileRequest) (ImageResult, error) {
	return c.cachedPostImage("/api/pjsk/profile", req)
}

func (c *HarukiDrawingClient) GenerateCustomProfileCardImage(req *CustomProfileCardRenderRequest) (ImageResult, error) {
	return c.cachedPostImage("/api/pjsk/profile/custom-profile-card", req)
}

// GenerateInfoPanelImage renders the profile card on its own: a transparent PNG
// whose watermark is the request DT over "Generated by HarukiBot NEO".
func (c *HarukiDrawingClient) GenerateInfoPanelImage(req *ProfileCardRequest) (ImageResult, error) {
	return c.cachedPostImage(InfoPanelEndpoint, req)
}

func (c *HarukiDrawingClient) GenerateDetailMusicRewardsImage(req *DetailMusicRewardsRequest) (ImageResult, error) {
	return c.cachedPostImage("/api/pjsk/music/rewards/detail", req)
}

func (c *HarukiDrawingClient) GeneratePlayProgressImage(req *PlayProgressRequest) (ImageResult, error) {
	return c.cachedPostImage("/api/pjsk/music/progress", req)
}

func (c *HarukiDrawingClient) GenerateMusicChartImage(req *GenerateMusicChartRequest) (ImageResult, error) {
	return c.cachedPostImage("/api/pjsk/chart", req)
}
