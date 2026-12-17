package costume

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/storage"
	"haruki-cloud/utils/logger"
	"haruki-cloud/utils/usererror"
)

func (s *Preview3DService) captureExists(ctx context.Context, endpoint preview3DEndpoint, imageID string) bool {
	finishLookup := commandtrace.MeasureOperation(ctx, "preview3d.capture_lookup")
	if s.cachedCaptureExists(endpoint, imageID) {
		finishLookup()
		return true
	}
	finishLookup()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, s.url(endpoint, "/captures/"+imageID+".png"), nil)
	if err != nil {
		return false
	}
	finishHTTP := commandtrace.MeasureOperation(ctx, "preview3d.capture_head")
	resp, err := s.client.Do(req)
	finishHTTP()
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	ok := resp.StatusCode >= 200 && resp.StatusCode < 300
	if ok {
		s.markCaptureExists(endpoint, imageID)
	}
	return ok
}

func (s *Preview3DService) cachedCaptureExists(endpoint preview3DEndpoint, imageID string) bool {
	if s == nil || s.cfg.CaptureExistsTTL < 0 {
		return false
	}
	key := endpoint.captureKey(imageID)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.sweepCaptureCacheLocked(now)
	expiresAt, ok := s.captures[key]
	if !ok {
		return false
	}
	if now.Before(expiresAt) {
		return true
	}
	delete(s.captures, key)
	return false
}

func (s *Preview3DService) markCaptureExists(endpoint preview3DEndpoint, imageID string) {
	if s == nil || s.cfg.CaptureExistsTTL < 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.sweepCaptureCacheLocked(now)
	s.captures[endpoint.captureKey(imageID)] = now.Add(s.cfg.CaptureExistsTTL)
}

func (s *Preview3DService) sweepCaptureCacheLocked(now time.Time) {
	if s.captures == nil {
		s.captures = make(map[string]time.Time)
	}
	if now.Before(s.captureNextSweep) && len(s.captures) < preview3DCaptureCacheMaxEntries {
		return
	}
	for key, expiresAt := range s.captures {
		if !now.Before(expiresAt) {
			delete(s.captures, key)
		}
	}
	s.captureNextSweep = now.Add(preview3DCaptureCacheSweepEvery)

	if len(s.captures) < preview3DCaptureCacheMaxEntries {
		return
	}
	// The existence cache is only an optimization. Evict a batch instead of
	// paying an O(n) oldest-entry search on every insertion at capacity.
	target := preview3DCaptureCacheMaxEntries * 3 / 4
	for key := range s.captures {
		delete(s.captures, key)
		if len(s.captures) <= target {
			break
		}
	}
}

func (s *Preview3DService) ensureCapture(ctx context.Context, endpoint preview3DEndpoint, selection preview3DSelection, cacheMode string) error {
	if s.captureExists(ctx, endpoint, selection.ImageID) {
		return nil
	}
	callerToken := new(preview3DFlightToken)
	resultCh := s.captureFlight.DoChan(endpoint.captureKey(selection.ImageID), func() (any, error) {
		timeout := s.cfg.CaptureAcquireTimeout + 3*s.cfg.Timeout
		if timeout <= 0 {
			timeout = 30 * time.Second
		}
		// Shared work: the singleflight capture serves every waiting requester.
		detached := logger.WithContextAttrs(context.Background(), slog.Bool("shared_work", true))
		sharedBase, cancel := context.WithTimeout(detached, timeout)
		defer cancel()
		sharedCtx, trace := commandtrace.WithNewTrace(sharedBase)
		result := preview3DFlightResult{leader: callerToken}
		if s.captureExists(sharedCtx, endpoint, selection.ImageID) {
			result.operations = trace.Snapshot().Operations
			return result, nil
		}
		release, err := s.acquireCapturePermit(sharedCtx)
		if err != nil {
			result.err = err
			result.operations = trace.Snapshot().Operations
			return result, nil
		}
		defer release()
		if s.captureExists(sharedCtx, endpoint, selection.ImageID) {
			result.operations = trace.Snapshot().Operations
			return result, nil
		}
		if err := s.captureSelection(sharedCtx, endpoint, selection, cacheMode); err != nil {
			result.err = err
			result.operations = trace.Snapshot().Operations
			return result, nil
		}
		s.markCaptureExists(endpoint, selection.ImageID)
		result.operations = trace.Snapshot().Operations
		return result, nil
	})
	finishWait := commandtrace.MeasureOperation(ctx, "preview3d.capture_wait")
	select {
	case <-ctx.Done():
		finishWait()
		return ctx.Err()
	case completed := <-resultCh:
		finishWait()
		if completed.Err != nil {
			return completed.Err
		}
		result, ok := completed.Val.(preview3DFlightResult)
		if !ok {
			return fmt.Errorf("3d preview capture returned unexpected shared result %T", completed.Val)
		}
		commandtrace.MergeOperations(ctx, result.operations)
		if result.leader != callerToken {
			commandtrace.RecordOperation(ctx, "preview3d.capture_shared", 0)
		}
		return result.err
	}
}

func (s *Preview3DService) acquireCapturePermit(ctx context.Context) (func(), error) {
	if s == nil || s.captureSem == nil {
		return func() {
			// No semaphore was configured, so there is no permit to release.
		}, nil
	}
	waitCtx := ctx
	cancel := func() {
		// Replaced below when an acquire timeout creates a child context.
	}
	if s.cfg.CaptureAcquireTimeout > 0 {
		waitCtx, cancel = context.WithTimeout(ctx, s.cfg.CaptureAcquireTimeout)
	}
	finishQueue := commandtrace.MeasureOperation(ctx, "preview3d.capture_queue")
	select {
	case s.captureSem <- struct{}{}:
		finishQueue()
		cancel()
		return func() { <-s.captureSem }, nil
	case <-waitCtx.Done():
		finishQueue()
		cancel()
		return nil, usererror.Wrap(usererror.CodeUnavailable, i18n.M("costume.preview3d.busy"), fmt.Errorf("3d preview capture is busy"))
	}
}

func (s *Preview3DService) captureSelection(ctx context.Context, endpoint preview3DEndpoint, selection preview3DSelection, cacheMode string) error {
	if cacheMode == "" {
		cacheMode = "persistent"
	}
	body := map[string]any{
		"imageId":                 selection.ImageID,
		"roleId":                  selection.RoleID,
		"bodyCostume3dId":         selection.BodyCostume3DID,
		"headCostume3dId":         selection.HeadCostume3DID,
		"hairCostume3dId":         selection.HairCostume3DID,
		"timeoutMs":               int(s.cfg.Timeout / time.Millisecond),
		"headOptionalCostume3dId": nil,
		"cacheMode":               cacheMode,
		"cameraPreset":            s.cfg.CameraPreset,
		"cameraProfile":           s.cfg.CameraProfile,
	}
	if selection.HeadPackagePath != "" {
		body["headPackagePath"] = selection.HeadPackagePath
	}
	if cacheMode == "temporary" && s.cfg.TemporaryCaptureTTL > 0 {
		body["ttlSeconds"] = int((s.cfg.TemporaryCaptureTTL + time.Second - 1) / time.Second)
	}
	if selection.HeadOptionalCostume3DID != nil {
		body["headOptionalCostume3dId"] = *selection.HeadOptionalCostume3DID
	}
	if s.cfg.Width > 0 {
		body["width"] = s.cfg.Width
	}
	if s.cfg.Height > 0 {
		body["height"] = s.cfg.Height
	}
	if s.cfg.Scale > 0 {
		body["scale"] = s.cfg.Scale
	}
	finishEncode := commandtrace.MeasureOperation(ctx, "preview3d.capture_encode")
	payload, err := json.Marshal(body)
	finishEncode()
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url(endpoint, "/capture"), bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("content-type", "application/json")
	finishHTTP := commandtrace.MeasureOperation(ctx, "preview3d.capture_http")
	resp, err := s.client.Do(req)
	if err != nil {
		finishHTTP()
		return fmt.Errorf("3d preview capture request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		message, _ := io.ReadAll(io.LimitReader(resp.Body, preview3DErrorResponseMaxBytes))
		finishHTTP()
		return fmt.Errorf("3d preview capture returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(message)))
	}
	_, err = readPreview3DResponse(resp, preview3DCaptureAckMaxBytes, "3d preview capture")
	finishHTTP()
	if err != nil {
		return fmt.Errorf("3d preview capture response failed: %w", err)
	}
	return nil
}

func (s *Preview3DService) getCapture(ctx context.Context, endpoint preview3DEndpoint, imageID string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.url(endpoint, "/captures/"+imageID+".png"), nil)
	if err != nil {
		return nil, err
	}
	finishHTTP := commandtrace.MeasureOperation(ctx, "preview3d.fetch_http")
	resp, err := s.client.Do(req)
	if err != nil {
		finishHTTP()
		return nil, fmt.Errorf("3d preview capture fetch request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		message, _ := io.ReadAll(io.LimitReader(resp.Body, preview3DErrorResponseMaxBytes))
		finishHTTP()
		return nil, fmt.Errorf("3d preview capture fetch returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(message)))
	}
	data, err := readPreview3DResponse(resp, preview3DCaptureMaxResponseBytes, "3d preview capture fetch")
	finishHTTP()
	if err != nil {
		return nil, err
	}
	return data, nil
}

func readPreview3DResponse(resp *http.Response, maxBytes int64, label string) ([]byte, error) {
	if resp == nil || resp.Body == nil {
		return nil, fmt.Errorf("%s response body is unavailable", label)
	}
	if resp.ContentLength > maxBytes {
		return nil, fmt.Errorf("%s response exceeds %d bytes", label, maxBytes)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%s response read failed: %w", label, err)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%s response exceeds %d bytes", label, maxBytes)
	}
	return data, nil
}

// preview3DStaticTarget is where persistent captures are published: a store
// plus the key prefix the capture file name is joined onto.
type preview3DStaticTarget struct {
	store  storage.Store
	prefix string
}

// resolvePreview3DStaticTarget picks the static capture destination. An
// explicit StaticOutputDir keeps precedence (captures land at
// <dir>/<id>.png exactly as before); otherwise an enabled StaticStore is used
// with keys under StaticRelativeDir. With neither, static publishing is off.
func resolvePreview3DStaticTarget(cfg Preview3DConfig) preview3DStaticTarget {
	if dir := strings.TrimSpace(cfg.StaticOutputDir); dir != "" {
		local, err := storage.NewLocalAt(dir, preview3DCaptureMaxResponseBytes)
		if err != nil {
			costumePreview3DLogger.Warn("3d preview static output dir unusable", "error", err)
			return preview3DStaticTarget{}
		}
		return preview3DStaticTarget{store: local}
	}
	if preview3DStoreEnabled(cfg.StaticStore) {
		return preview3DStaticTarget{store: cfg.StaticStore, prefix: strings.Trim(cfg.StaticRelativeDir, "/")}
	}
	return preview3DStaticTarget{}
}

func preview3DStoreEnabled(store storage.Store) bool {
	return store != nil && store != storage.Disabled()
}

func (t preview3DStaticTarget) key(imageID string) (storage.Key, error) {
	return storage.Join(t.prefix, imageID+".png")
}

// ensureStaticCaptureObject publishes a persistent capture to the static
// store: Stat, then a singleflight that re-Stats, GETs the capture from the
// engine and Puts it.
// removed when the engine uploads itself (C11)
func (s *Preview3DService) ensureStaticCaptureObject(ctx context.Context, endpoint preview3DEndpoint, imageID string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.static.store == nil || strings.TrimSpace(imageID) == "" {
		return nil
	}
	key, err := s.static.key(imageID)
	if err != nil {
		return err
	}
	finishLookup := commandtrace.MeasureOperation(ctx, "preview3d.static_lookup")
	exists, err := s.staticCaptureExists(ctx, key)
	finishLookup()
	if err != nil || exists {
		return err
	}

	callerToken := new(preview3DStaticFlightToken)
	resultCh := s.staticFlight.DoChan(string(key), func() (any, error) {
		sharedBase, cancel := s.staticCaptureSharedContext()
		defer cancel()
		sharedCtx, trace := commandtrace.WithNewTrace(sharedBase)
		complete := func(err error) preview3DStaticFlightResult {
			return preview3DStaticFlightResult{
				err:        err,
				operations: trace.Snapshot().Operations,
				leader:     callerToken,
			}
		}

		// Another process or an earlier waiter may have published the object
		// between the caller-side fast path and this shared worker.
		finishStat := commandtrace.MeasureOperation(sharedCtx, "preview3d.static_stat")
		exists, err := s.staticCaptureExists(sharedCtx, key)
		finishStat()
		if err != nil || exists {
			return complete(err), nil
		}

		// readPreview3DResponse allocates this slice for the shared worker; it
		// never aliases caller-owned memory or escapes to another waiter.
		data, err := s.getCapture(sharedCtx, endpoint, imageID)
		if err != nil {
			return complete(err), nil
		}
		finishStore := commandtrace.MeasureOperation(sharedCtx, "preview3d.store")
		err = s.static.store.Put(sharedCtx, key, data, storage.PutOptions{ContentType: "image/png"})
		finishStore()
		return complete(err), nil
	})

	finishWait := commandtrace.MeasureOperation(ctx, "preview3d.static_wait")
	select {
	case <-ctx.Done():
		finishWait()
		return ctx.Err()
	case completed := <-resultCh:
		finishWait()
		if completed.Err != nil {
			return completed.Err
		}
		result, ok := completed.Val.(preview3DStaticFlightResult)
		if !ok {
			return fmt.Errorf("3d preview static capture returned unexpected shared result %T", completed.Val)
		}
		commandtrace.MergeOperations(ctx, result.operations)
		if result.leader != callerToken {
			commandtrace.RecordOperation(ctx, "preview3d.static_shared", 0)
		}
		return result.err
	}
}

func (s *Preview3DService) staticCaptureExists(ctx context.Context, key storage.Key) (bool, error) {
	_, err := s.static.store.Stat(ctx, key)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, storage.ErrNotExist):
		return false, nil
	default:
		return false, err
	}
}

func (s *Preview3DService) staticCaptureSharedContext() (context.Context, context.CancelFunc) {
	timeout := s.cfg.Timeout + 30*time.Second
	if timeout <= 0 {
		timeout = 45 * time.Second
	}
	// Shared work: the static capture object is published once for every requester.
	shared := logger.WithContextAttrs(context.Background(), slog.Bool("shared_work", true))
	return context.WithTimeout(shared, timeout)
}
