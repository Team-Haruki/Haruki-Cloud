package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"haruki-cloud/config"
	json "haruki-cloud/internal/jsonutil"
	"haruki-cloud/internal/observability/commandtrace"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
	"github.com/shamaton/msgpack/v3"
)

func BuildResponseMap(status int, message string, data any) fiber.Map {
	return fiber.Map{
		"status":  status,
		"message": message,
		"data":    data,
	}
}

func JSONResponse(c fiber.Ctx, status int, message string, data ...any) error {
	finish := commandtrace.MeasurePhase(c.Context(), "response_encode")
	defer finish()
	var resp fiber.Map
	if len(data) > 0 {
		resp = BuildResponseMap(status, message, data[0])
	} else {
		resp = BuildResponseMap(status, message, nil)
	}
	finishEncode := commandtrace.MeasureOperation(c.Context(), "response.json_encode")
	defer finishEncode()
	return c.Status(status).JSON(resp)
}

// MsgPackResponse writes a MsgPack-encoded response envelope.
// Used when the request arrived through the Noise IK transport layer.
func MsgPackResponse(c fiber.Ctx, status int, message string, data ...any) error {
	finish := commandtrace.MeasurePhase(c.Context(), "response_encode")
	defer finish()
	var resp fiber.Map
	if len(data) > 0 {
		resp = BuildResponseMap(status, message, data[0])
	} else {
		resp = BuildResponseMap(status, message, nil)
	}
	finishEncode := commandtrace.MeasureOperation(c.Context(), "response.msgpack_encode")
	defer finishEncode()
	encoded, err := msgpack.Marshal(resp)
	finishEncode()
	finishBody := commandtrace.MeasureOperation(c.Context(), "response.body_set")
	defer finishBody()
	if err != nil {
		return c.SendStatus(fiber.StatusInternalServerError)
	}
	c.Set("Content-Type", ContentTypeMsgPack)
	return c.Status(status).Send(encoded)
}

func ErrorResponse(c fiber.Ctx, status int, message string) error {
	return JSONResponse(c, status, message)
}

func InternalError(c fiber.Ctx) error {
	return JSONResponse(c, fiber.StatusInternalServerError, ErrInternalServer)
}

func CachedJSONResponse(
	ctx context.Context,
	c fiber.Ctx,
	redisClient *redis.Client,
	ttl time.Duration,
	key string,
	status int,
	message string,
	data any,
) error {
	finish := commandtrace.MeasurePhase(c.Context(), "response_encode")
	defer finish()
	resp := BuildResponseMap(status, message, data)
	finishEncode := commandtrace.MeasureOperation(c.Context(), "response.json_encode")
	defer finishEncode()
	encoded, err := c.App().Config().JSONEncoder(resp)
	finishEncode()
	if err != nil {
		return err
	}
	if redisClient != nil {
		finishWrite := commandtrace.MeasureOperation(ctx, "api.cache_write")
		defer finishWrite()
		_ = redisClient.Set(ctx, key, encoded, ttl).Err() // best-effort cache write
		finishWrite()
	}
	return SendCachedJSON(c, status, encoded)
}

func VerifyAPIAuthorization() fiber.Handler {
	return func(c fiber.Ctx) error {
		expectedAuth := configuredInternalAPIAuthorization()
		expectedUserAgent := strings.TrimSpace(config.Cfg.Backend.AcceptUserAgent)

		// Require at least an Authorization token to be configured.
		// User-Agent alone is not sufficient as it can be trivially forged.
		if expectedAuth == "" && !config.Cfg.Backend.AllowInsecureInternalAPI {
			return JSONResponse(c, fiber.StatusServiceUnavailable, "Internal API authorization is not configured")
		}

		authHeader := strings.TrimSpace(c.Get("Authorization"))
		userAgent := c.Get("User-Agent")

		if expectedAuth != "" && subtle.ConstantTimeCompare([]byte(authHeader), []byte(expectedAuth)) != 1 {
			return JSONResponse(c, fiber.StatusUnauthorized, "Invalid Authorization header")
		}

		if expectedUserAgent != "" && !strings.Contains(userAgent, expectedUserAgent) {
			return JSONResponse(c, fiber.StatusForbidden, "Invalid User-Agent")
		}

		return c.Next()
	}
}

// InternalAPIAuthorization is the Authorization value VerifyAPIAuthorization
// expects, for Cloud's own calls between its roles.
func InternalAPIAuthorization() string {
	return configuredInternalAPIAuthorization()
}

func configuredInternalAPIAuthorization() string {
	if authorization := strings.TrimSpace(config.Cfg.Backend.AcceptAuthorization); authorization != "" {
		return authorization
	}
	token := strings.TrimSpace(config.Cfg.HarukiBotDB.InternalAPIToken)
	if token == "" || strings.HasPrefix(strings.ToLower(token), strings.ToLower(AuthBearerPrefix)) {
		return token
	}
	return AuthBearerPrefix + token
}

// CacheQuery reads the cached response for the matched route and params
// (see CacheKey). It returns the key so a miss can be written back under it.
func CacheQuery(ctx context.Context, c fiber.Ctx, redisClient *redis.Client, namespace string, params url.Values) (string, []byte, bool, error) {
	key := CacheKey(c, namespace, params)
	if redisClient == nil {
		return key, nil, false, nil
	}
	finishRead := commandtrace.MeasureOperation(ctx, "api.cache_read")
	defer finishRead()
	cached, err := redisClient.Get(ctx, key).Bytes()
	finishRead()
	if errors.Is(err, redis.Nil) {
		return key, nil, false, nil
	}
	if err != nil {
		return key, nil, false, err
	}
	finishValidate := commandtrace.MeasureOperation(ctx, "api.cache_validate")
	defer finishValidate()
	trimmed := bytes.TrimSpace(cached)
	if !json.Valid(trimmed) || (trimmed[0] != '{' && !bytes.Equal(trimmed, []byte("null"))) {
		return key, nil, false, fmt.Errorf("invalid cached JSON response")
	}
	return key, cached, true, nil
}

func SendCachedJSON(c fiber.Ctx, status int, encoded []byte) error {
	finishBody := commandtrace.MeasureOperation(c.Context(), "response.body_set")
	defer finishBody()
	c.Set(fiber.HeaderContentType, ContentTypeJSON)
	return c.Status(status).Send(encoded)
}

// WithCache is a convenience wrapper that handles the cache-check boilerplate
// for a route whose response depends on nothing but its route template (no
// path or query parameters). fetchFn receives the cache key and should return
// (data, error). On success the data is written as a cached JSON response; on
// cache hit the handler returns immediately. If fetchFn returns a
// *CacheBypassError the handler returns that error's response directly (for
// 404 / 400 cases).
func WithCache(c fiber.Ctx, redisClient *redis.Client, namespace string, fetchFn func(key string) (any, error)) error {
	return WithCacheOptions(c, redisClient, namespace, CacheOptions{}, fetchFn)
}

// CacheOptions tunes WithCacheOptions.
type CacheOptions struct {
	// TTL of a 200 response; <= 0 uses backend.api_cache_ttl.
	TTL time.Duration
	// NotFoundTTL caches a negative answer (a *CacheableStatusError or an
	// EmptyResult) under the same key, capped at
	// config.MaxAPINegativeCacheTTL; <= 0 sends it uncached.
	NotFoundTTL time.Duration
	// KeyParams are the validated, normalized path and query values that
	// select the response. Only they (plus the route template) form the cache
	// key, so extra query parameters, letter case or a trailing slash in the
	// request path cannot mint new keys.
	KeyParams url.Values
}

// EmptyResult marks a 200 answer that found no rows. WithCacheOptions sends
// Data exactly like any other 200 but caches it only for the negative TTL
// (CacheOptions.NotFoundTTL), so probing arbitrary ids cannot fill Redis with
// long-lived empty entries.
type EmptyResult struct {
	Data any
}

// negativeCacheTTL clamps the TTL of a 404 or empty answer to
// config.MaxAPINegativeCacheTTL; <= 0 means "do not cache".
func negativeCacheTTL(ttl time.Duration) time.Duration {
	if ttl <= 0 {
		return 0
	}
	return min(ttl, config.MaxAPINegativeCacheTTL)
}

// CacheableStatusError is a non-200 answer (typically 404) that
// WithCacheOptions caches for CacheOptions.NotFoundTTL, so a repeated lookup
// of a missing entity does not reach the database again.
type CacheableStatusError struct {
	Status  int
	Message string
}

func (e *CacheableStatusError) Error() string { return e.Message }

// statusEnvelope encodes a cached non-200 answer. Its first key is "status",
// whereas a cached 200 (a fiber.Map, keys sorted) starts with "data", which
// is how a cache hit tells them apart without decoding large bodies.
type statusEnvelope struct {
	Status  int    `json:"status"`
	Message string `json:"message"`
	Data    any    `json:"data"`
}

var statusEnvelopePrefix = []byte(`{"status":`)

func cachedResponseStatus(cached []byte) int {
	trimmed := bytes.TrimSpace(cached)
	if !bytes.HasPrefix(trimmed, statusEnvelopePrefix) {
		return fiber.StatusOK
	}
	var envelope struct {
		Status int `json:"status"`
	}
	if json.Unmarshal(trimmed, &envelope) != nil || envelope.Status < 100 || envelope.Status > 599 {
		return fiber.StatusOK
	}
	return envelope.Status
}

// WithCacheOptions is WithCache with per-namespace TTLs and optional
// caching of *CacheableStatusError answers.
func WithCacheOptions(c fiber.Ctx, redisClient *redis.Client, namespace string, opts CacheOptions, fetchFn func(key string) (any, error)) error {
	ctx := c.Context()
	key, cached, hit, err := CacheQuery(ctx, c, redisClient, namespace, opts.KeyParams)
	if err != nil {
		return InternalError(c)
	}
	if hit {
		return SendCachedJSON(c, cachedResponseStatus(cached), cached)
	}
	finishFetch := commandtrace.MeasureOperation(ctx, "api.data_fetch")
	defer finishFetch()
	data, err := fetchFn(key)
	finishFetch()
	if err != nil {
		var bypass *CacheBypassError
		if errors.As(err, &bypass) {
			return bypass.Response
		}
		var status *CacheableStatusError
		if errors.As(err, &status) {
			return sendStatusResponse(ctx, c, redisClient, key, negativeCacheTTL(opts.NotFoundTTL), status)
		}
		return InternalError(c)
	}
	if empty, ok := data.(EmptyResult); ok {
		ttl := negativeCacheTTL(opts.NotFoundTTL)
		if ttl <= 0 {
			redisClient = nil
		}
		return CachedJSONResponse(ctx, c, redisClient, ttl, key, fiber.StatusOK, ResponseOK, empty.Data)
	}
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = config.Cfg.Backend.APICacheTTL
	}
	return CachedJSONResponse(ctx, c, redisClient, ttl, key, fiber.StatusOK, ResponseOK, data)
}

func sendStatusResponse(ctx context.Context, c fiber.Ctx, redisClient *redis.Client, key string, ttl time.Duration, status *CacheableStatusError) error {
	if ttl <= 0 {
		return JSONResponse(c, status.Status, status.Message)
	}
	encoded, err := json.Marshal(statusEnvelope{Status: status.Status, Message: status.Message})
	if err != nil {
		return JSONResponse(c, status.Status, status.Message)
	}
	if redisClient != nil {
		finishWrite := commandtrace.MeasureOperation(ctx, "api.cache_write")
		_ = redisClient.Set(ctx, key, encoded, ttl).Err() // best-effort cache write
		finishWrite()
	}
	return SendCachedJSON(c, status.Status, encoded)
}

// CacheBypassError wraps a pre-built fiber response for WithCache fetch functions
// that need to return non-200 responses (e.g., 404).
type CacheBypassError struct {
	Response error
}

func (e *CacheBypassError) Error() string { return "cache bypass" }

// ================= User ID Extraction =================

func GetHarukiUserIDFromPath(c fiber.Ctx) int {
	return fiber.Params[int](c, "haruki_user_id", 0)
}

func GetHarukiUserIDFromQuery(c fiber.Ctx) int {
	userIDStr := c.Query("haruki_user_id", "0")
	id, err := strconv.Atoi(userIDStr)
	if err != nil {
		return 0
	}
	return id
}

// ================= Validation Functions =================

func ValidateStringLength(s string, maxLen int) bool {
	return utf8.RuneCountInString(s) <= maxLen
}

func ValidateAlias(alias string) bool {
	if alias == "" {
		return false
	}
	return ValidateStringLength(alias, MaxAliasLength)
}

func ValidateServer(server string) bool {
	if server == "" {
		return false
	}
	return ValidateStringLength(server, MaxServerLength)
}

// CacheKey is the Redis key of a public API response: the namespace, the
// matched route template (for example /api/v2/public/pjsk/alias/:alias_type/
// :alias_type_id) and a digest of params. Raw request paths and query
// strings never enter the key; callers pass only the parameters the
// response depends on, already validated and normalized.
func CacheKey(c fiber.Ctx, namespace string, params url.Values) string {
	route := c.Path()
	if r := c.Route(); r != nil && r.Path != "" {
		route = r.Path
	}
	return BuildCacheKey(namespace, route, params)
}

// BuildCacheKey is CacheKey for a known route template, used to invalidate
// the keys a route writes. The template is lowercased (routing is
// case-insensitive) and loses any trailing slash; params are encoded with
// sorted keys and values and hashed, or "none" when empty.
func BuildCacheKey(namespace, route string, params url.Values) string {
	route = strings.ToLower(route)
	if len(route) > 1 {
		route = strings.TrimRight(route, "/")
	}
	queryHash := "none"
	if canonical := canonicalCacheParams(params); canonical != "" {
		sum := sha256.Sum256([]byte(canonical))
		queryHash = hex.EncodeToString(sum[:])
	}
	return namespace + ":" + route + ":query=" + queryHash
}

func canonicalCacheParams(params url.Values) string {
	if len(params) == 0 {
		return ""
	}
	sorted := make(url.Values, len(params))
	for name, values := range params {
		if len(values) == 0 {
			continue
		}
		sorted[name] = slices.Sorted(slices.Values(values))
	}
	return sorted.Encode()
}

// DeleteCacheKeys drops keys built with BuildCacheKey in one round trip.
// Invalidation is best effort: a nil client or a Redis error leaves the
// entries to expire on their TTL.
func DeleteCacheKeys(ctx context.Context, redisClient *redis.Client, keys ...string) error {
	if redisClient == nil || len(keys) == 0 {
		return nil
	}
	return redisClient.Del(ctx, keys...).Err()
}
