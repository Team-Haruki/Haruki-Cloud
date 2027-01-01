package sekai

import (
	"context"
	"fmt"
	"haruki-cloud/internal/pjsk/drawsite"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"haruki-cloud/config"
	"haruki-cloud/internal/core/chatapp"
	"haruki-cloud/internal/core/upstreamerr"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/version"

	"github.com/go-resty/resty/v2"
	json "haruki-cloud/internal/jsonutil"
)

type HarukiToolboxClient struct {
	http     *resty.Client
	config   *config.ToolboxConfig
	decoders toolboxDecoderPool
}

const (
	toolboxMaxResponseBytes             = 64 << 20
	toolboxMaxDecompressedResponseBytes = 256 << 20
)

type MysekaiBirthdayMonitorUpsertRequest struct {
	SubscriptionID      string   `json:"subscription_id"`
	SubscriptionVersion string   `json:"subscription_version"`
	Region              string   `json:"region"`
	UID                 string   `json:"uid"`
	Materials           []string `json:"materials"`
	MaterialIDs         []int    `json:"material_ids"`
	ExpiresAt           int64    `json:"expires_at"`
	NotifyEmpty         bool     `json:"notify_empty"`
}

type MysekaiBirthdayEventLookupRequest struct {
	EventID             string `json:"event_id"`
	SubscriptionID      string `json:"subscription_id"`
	SubscriptionVersion string `json:"subscription_version"`
}

type MysekaiBirthdayEvent struct {
	EventID             string          `json:"event_id"`
	SubscriptionID      string          `json:"subscription_id"`
	SubscriptionVersion string          `json:"subscription_version"`
	PayloadRef          string          `json:"payload_ref,omitempty"`
	Region              string          `json:"region"`
	UID                 string          `json:"uid"`
	MatchedMaterialIDs  []int           `json:"matched_material_ids"`
	EmptyResult         bool            `json:"empty_result"`
	FilteredPayload     json.RawMessage `json:"filtered_payload,omitempty"`
	UploadTime          int64           `json:"upload_time"`
	CreatedAt           int64           `json:"created_at"`
}

// NewToolboxClient constructs a HarukiToolboxClient bound to the supplied config.
// Callers own the returned client; pass it via dependency injection rather than
// reaching for a package-level singleton.
func NewToolboxClient(cfg *config.ToolboxConfig) *HarukiToolboxClient {
	return &HarukiToolboxClient{
		http: newRestyClient(toolboxRetryConfig(cfg)).
			SetTimeout(toolboxTimeout(cfg)).
			SetResponseBodyLimit(toolboxMaxResponseBytes),
		config: cfg,
	}
}

// toolboxTimeout is toolbox.timeout, or config.DefaultToolboxTimeout when
// unset.
func toolboxTimeout(cfg *config.ToolboxConfig) time.Duration {
	if cfg != nil && cfg.Timeout > 0 {
		return cfg.Timeout
	}
	return config.DefaultToolboxTimeout
}

func (c *HarukiToolboxClient) userAgent() string {
	if c != nil && c.config != nil {
		if ua := strings.TrimSpace(c.config.UserAgent); ua != "" {
			return ua
		}
	}
	return version.UserAgent()
}

func (c *HarukiToolboxClient) internalRequest(ctx context.Context) (*resty.Request, error) {
	if c == nil || c.config == nil || strings.TrimSpace(c.config.BaseURL) == "" {
		return nil, ErrClientNotConfigured
	}
	if ctx == nil {
		ctx = context.Background()
	}
	req := c.http.R().
		SetContext(ctx).
		SetHeader("Authorization", c.config.APIToken).
		SetHeader("User-Agent", c.userAgent())
	return req, nil
}

func (c *HarukiToolboxClient) UpsertMysekaiBirthdayMonitor(ctx context.Context, req MysekaiBirthdayMonitorUpsertRequest) error {
	r, err := c.internalRequest(ctx)
	if err != nil {
		return err
	}
	subscriptionSegment, err := numericPathSegment(upstreamerr.ServiceToolbox, "subscription_id", req.SubscriptionID)
	if err != nil {
		return err
	}
	endpoint := strings.TrimRight(c.config.BaseURL, "/") + "/internal/mysekai-birthday-monitors/" + subscriptionSegment
	finishHTTP := commandtrace.MeasureOperation(ctx, toolboxHTTPStage)
	resp, err := r.SetBody(req).Put(endpoint)
	finishHTTP()
	if err != nil {
		if ctx != nil && ctx.Err() != nil {
			return requestContextError(upstreamerr.ServiceToolbox, ctx.Err())
		}
		return sanitizeNetworkError(upstreamerr.ServiceToolbox, "toolbox: birthday monitor upsert failed", err)
	}
	if resp.StatusCode() < 200 || resp.StatusCode() >= 300 {
		return &ToolboxAPIError{StatusCode: resp.StatusCode(), Message: parseMessage(resp.Body())}
	}
	return nil
}

func (c *HarukiToolboxClient) DeleteMysekaiBirthdayMonitor(ctx context.Context, subscriptionID string, subscriptionVersion string) error {
	r, err := c.internalRequest(ctx)
	if err != nil {
		return err
	}
	subscriptionSegment, err := numericPathSegment(upstreamerr.ServiceToolbox, "subscription_id", subscriptionID)
	if err != nil {
		return err
	}
	endpoint := strings.TrimRight(c.config.BaseURL, "/") + "/internal/mysekai-birthday-monitors/" + subscriptionSegment
	finishHTTP := commandtrace.MeasureOperation(ctx, toolboxHTTPStage)
	resp, err := r.SetQueryParam("subscription_version", subscriptionVersion).Delete(endpoint)
	finishHTTP()
	if err != nil {
		if ctx != nil && ctx.Err() != nil {
			return requestContextError(upstreamerr.ServiceToolbox, ctx.Err())
		}
		return sanitizeNetworkError(upstreamerr.ServiceToolbox, "toolbox: birthday monitor delete failed", err)
	}
	if resp.StatusCode() < 200 || resp.StatusCode() >= 300 {
		return &ToolboxAPIError{StatusCode: resp.StatusCode(), Message: parseMessage(resp.Body())}
	}
	return nil
}

func (c *HarukiToolboxClient) GetMysekaiBirthdayEvent(ctx context.Context, req MysekaiBirthdayEventLookupRequest) (*MysekaiBirthdayEvent, error) {
	r, err := c.internalRequest(ctx)
	if err != nil {
		return nil, err
	}
	eventSegment, err := tokenPathSegment(upstreamerr.ServiceToolbox, "event_id", req.EventID)
	if err != nil {
		return nil, err
	}
	endpoint := strings.TrimRight(c.config.BaseURL, "/") + "/internal/mysekai-birthday-events/" + eventSegment
	finishHTTP := commandtrace.MeasureOperation(ctx, toolboxHTTPStage)
	resp, err := r.SetQueryParams(map[string]string{
		"subscription_id":      req.SubscriptionID,
		"subscription_version": req.SubscriptionVersion,
	}).Get(endpoint)
	finishHTTP()
	if err != nil {
		if ctx != nil && ctx.Err() != nil {
			return nil, requestContextError(upstreamerr.ServiceToolbox, ctx.Err())
		}
		return nil, sanitizeNetworkError(upstreamerr.ServiceToolbox, "toolbox: birthday event fetch failed", err)
	}
	if resp.StatusCode() < 200 || resp.StatusCode() >= 300 {
		return nil, &ToolboxAPIError{StatusCode: resp.StatusCode(), Message: parseMessage(resp.Body())}
	}
	var event MysekaiBirthdayEvent
	finishDecode := commandtrace.MeasureOperation(ctx, "toolbox.decode")
	decodeErr := json.Unmarshal(resp.Body(), &event)
	finishDecode()
	if decodeErr != nil {
		return nil, upstreamerr.Tag(upstreamerr.ServiceToolbox, upstreamerr.KindBadResponse, "", fmt.Errorf("toolbox: failed to parse birthday event response: %w", decodeErr))
	}
	return &event, nil
}

func (c *HarukiToolboxClient) AckMysekaiBirthdayEvent(ctx context.Context, req MysekaiBirthdayEventLookupRequest) error {
	r, err := c.internalRequest(ctx)
	if err != nil {
		return err
	}
	eventSegment, err := tokenPathSegment(upstreamerr.ServiceToolbox, "event_id", req.EventID)
	if err != nil {
		return err
	}
	endpoint := strings.TrimRight(c.config.BaseURL, "/") + "/internal/mysekai-birthday-events/" + eventSegment + "/ack"
	finishHTTP := commandtrace.MeasureOperation(ctx, toolboxHTTPStage)
	resp, err := r.SetBody(req).Post(endpoint)
	finishHTTP()
	if err != nil {
		if ctx != nil && ctx.Err() != nil {
			return requestContextError(upstreamerr.ServiceToolbox, ctx.Err())
		}
		return sanitizeNetworkError(upstreamerr.ServiceToolbox, "toolbox: birthday event ack failed", err)
	}
	if resp.StatusCode() < 200 || resp.StatusCode() >= 300 {
		return &ToolboxAPIError{StatusCode: resp.StatusCode(), Message: parseMessage(resp.Body())}
	}
	return nil
}

// privateGameDataURL is the Toolbox private game-data URL
// "{base}/api/private/game-data/{server}/{dataType}/{userID}", with server
// checked against the game regions and every segment escaped.
func (c *HarukiToolboxClient) privateGameDataURL(server string, dataType ToolboxDataType, userID int64) (string, error) {
	serverSegment, err := serverPathSegment(upstreamerr.ServiceToolbox, server)
	if err != nil {
		return "", err
	}
	if userID <= 0 {
		return "", invalidPathParam(upstreamerr.ServiceToolbox, "user_id")
	}
	return c.config.BaseURL + "/api/private/game-data/" + serverSegment + "/" + url.PathEscape(string(dataType)) + "/" + strconv.FormatInt(userID, 10), nil
}

// GetPrivateDataContext fetches private game-data snapshots from the
// Toolbox API, with request cancellation and tracing.
//
// On success it returns the raw (decompressed) JSON body.
//
// Typed errors that callers should handle:
//   - ErrAccountBindingNotFound — user has not bound a game account on the suite
//   - ErrGameDataNotFound       — user has not uploaded any data yet
//   - ErrInvalidPlatformUser    — platform/user combo not authorised for this data
//   - ErrAccountOwnerBanned     — game account owner is banned
//   - *ToolboxAPIError          — any other unexpected non-2xx status
func (c *HarukiToolboxClient) GetPrivateDataContext(ctx context.Context, server string, dataType ToolboxDataType, userID int64, platform, platformUserID string) ([]byte, error) {
	data, _, err := c.getPrivateData(ctx, server, dataType, userID, platform, platformUserID, 0)
	return data, err
}

// GetPrivateDataConditionalContext fetches a private-data snapshot unless the
// caller's known upload_time still matches upstream, in which case it returns
// (nil, true, nil) without transferring the payload.
//
// When toolbox.conditional_fetch is enabled the check rides the data request
// itself via ?known_upload_time (the Toolbox answers 304 Not Modified after
// running its full authorization). When disabled — for Toolbox deployments
// without conditional read support — the same contract is emulated with the
// legacy two-hop flow: an authorized key=upload_time probe followed by a full
// fetch when the value differs. The two modes are equivalent except for the
// upstream same-second guard, which only conditional mode inherits: a snapshot
// replaced within the same second as its upload_time is re-sent (200) there,
// while the emulation — like the legacy flow it preserves — sees an equal
// timestamp and reports notModified. A knownUploadTime of 0 always performs a
// plain full fetch.
//
// It always reads the whole document; whole-Suite reads that should carry the
// configured Suite profile go through GetSuiteDataConditionalContext.
func (c *HarukiToolboxClient) GetPrivateDataConditionalContext(ctx context.Context, server string, dataType ToolboxDataType, userID int64, platform, platformUserID string, knownUploadTime int64) ([]byte, bool, error) {
	return c.getPrivateDataConditionalContext(ctx, server, dataType, userID, platform, platformUserID, knownUploadTime, privateDataQuery{})
}

// GetSuiteDataFieldsConditionalContext reads a Suite projection. Fields must be
// top-level keys and include upload_time so a 200 body owns its cache version.
// The snapshot provider supplies a normalized field set, including userGamedata.
func (c *HarukiToolboxClient) GetSuiteDataFieldsConditionalContext(ctx context.Context, server string, userID int64, platform, platformUserID string, knownUploadTime int64, fields []string) ([]byte, bool, error) {
	return c.getPrivateDataConditionalContext(ctx, server, ToolboxDataTypeSuite, userID, platform, platformUserID, knownUploadTime, privateDataQuery{key: strings.Join(fields, ",")})
}

// privateDataQuery selects the shape of a private game-data read: a ?key=
// projection, a server-defined ?profile= view of the whole Suite, or (both
// empty) the whole document. Toolbox refuses a profile combined with a key or
// on MySekai, so callers set at most one, and profile only for Suite.
type privateDataQuery struct {
	key     string
	profile string
}

// SuiteProfile is the Toolbox profile whole-Suite reads request
// (toolbox.suite_profile), or "" for the whole document. Callers that cache
// Suite bodies keep it in the cache key: bodies of different profiles are not
// interchangeable even at the same upload_time.
func (c *HarukiToolboxClient) SuiteProfile() string {
	if c == nil {
		return ""
	}
	return c.config.ResolvedSuiteProfile()
}

func (c *HarukiToolboxClient) getPrivateDataConditionalContext(ctx context.Context, server string, dataType ToolboxDataType, userID int64, platform, platformUserID string, knownUploadTime int64, query privateDataQuery) ([]byte, bool, error) {
	body, notModified, err := c.getPrivateDataBodyConditionalContext(ctx, server, dataType, userID, platform, platformUserID, knownUploadTime, query)
	return body.Data, notModified, err
}

func (c *HarukiToolboxClient) getPrivateDataBodyConditionalContext(ctx context.Context, server string, dataType ToolboxDataType, userID int64, platform, platformUserID string, knownUploadTime int64, query privateDataQuery) (PrivateDataBody, bool, error) {
	if knownUploadTime > 0 && c != nil && c.config != nil && c.config.ConditionalFetch {
		body, notModified, err := c.getPrivateDataBody(ctx, server, dataType, userID, platform, platformUserID, knownUploadTime, query)
		if err == nil {
			if notModified {
				commandtrace.RecordOperation(ctx, "toolbox.conditional_not_modified", 0)
			} else {
				commandtrace.RecordOperation(ctx, "toolbox.conditional_changed", 0)
			}
		}
		return body, notModified, err
	}
	if knownUploadTime > 0 {
		raw, err := c.GetUploadTimeContext(ctx, server, dataType, userID, platform, platformUserID)
		if err != nil {
			return PrivateDataBody{}, false, err
		}
		current, err := parseUploadTimeBytes(raw)
		if err != nil {
			return PrivateDataBody{}, false, err
		}
		if current == knownUploadTime {
			return PrivateDataBody{}, true, nil
		}
	}
	body, _, err := c.getPrivateDataBody(ctx, server, dataType, userID, platform, platformUserID, 0, query)
	return body, false, err
}

// GetSuiteDataConditionalContext is the conditional form of GetSuiteDataContext
// for the whole Suite in the configured profile (see SuiteProfile). The
// profile changes only which keys the body carries; authorization, the 304
// answer to known_upload_time and the upload_time it reports are the same as
// for the whole document.
func (c *HarukiToolboxClient) GetSuiteDataConditionalContext(ctx context.Context, server string, userID int64, platform, platformUserID string, knownUploadTime int64) ([]byte, bool, error) {
	return c.getPrivateDataConditionalContext(ctx, server, ToolboxDataTypeSuite, userID, platform, platformUserID, knownUploadTime, privateDataQuery{profile: c.SuiteProfile()})
}

// GetMySekaiDataConditionalContext is the conditional form of GetMySekaiDataContext.
func (c *HarukiToolboxClient) GetMySekaiDataConditionalContext(ctx context.Context, server string, userID int64, platform, platformUserID string, knownUploadTime int64) ([]byte, bool, error) {
	return c.GetPrivateDataConditionalContext(ctx, server, ToolboxDataTypeMySekai, userID, platform, platformUserID, knownUploadTime)
}

// PrivateDataBody is one private game-data response body. Data is the decoded
// JSON. Packed, when non-nil, is the zstd-encoded body exactly as Toolbox sent
// it, so a cache can retain the compressed form without encoding it again; it
// is nil for a response that was not zstd-encoded. Both slices are owned by
// the caller and never modified by the client afterwards.
type PrivateDataBody struct {
	Data   []byte
	Packed []byte
}

// GetSuiteDataBodyConditionalContext is GetSuiteDataConditionalContext that
// also hands over the compressed body as received.
func (c *HarukiToolboxClient) GetSuiteDataBodyConditionalContext(ctx context.Context, server string, userID int64, platform, platformUserID string, knownUploadTime int64) (PrivateDataBody, bool, error) {
	return c.getPrivateDataBodyConditionalContext(ctx, server, ToolboxDataTypeSuite, userID, platform, platformUserID, knownUploadTime, privateDataQuery{profile: c.SuiteProfile()})
}

// GetSuiteDataFieldsBodyConditionalContext is
// GetSuiteDataFieldsConditionalContext that also hands over the compressed
// body as received.
func (c *HarukiToolboxClient) GetSuiteDataFieldsBodyConditionalContext(ctx context.Context, server string, userID int64, platform, platformUserID string, knownUploadTime int64, fields []string) (PrivateDataBody, bool, error) {
	return c.getPrivateDataBodyConditionalContext(ctx, server, ToolboxDataTypeSuite, userID, platform, platformUserID, knownUploadTime, privateDataQuery{key: strings.Join(fields, ",")})
}

// GetMySekaiDataBodyConditionalContext is GetMySekaiDataConditionalContext
// that also hands over the compressed body as received.
func (c *HarukiToolboxClient) GetMySekaiDataBodyConditionalContext(ctx context.Context, server string, userID int64, platform, platformUserID string, knownUploadTime int64) (PrivateDataBody, bool, error) {
	return c.getPrivateDataBodyConditionalContext(ctx, server, ToolboxDataTypeMySekai, userID, platform, platformUserID, knownUploadTime, privateDataQuery{})
}

// getPrivateData performs one private game-data read. A positive
// knownUploadTime is forwarded as the known_upload_time query parameter, in
// which case a 304 response reports notModified=true with no payload.
func (c *HarukiToolboxClient) getPrivateData(ctx context.Context, server string, dataType ToolboxDataType, userID int64, platform, platformUserID string, knownUploadTime int64) ([]byte, bool, error) {
	return c.getPrivateDataWithKey(ctx, server, dataType, userID, platform, platformUserID, knownUploadTime, privateDataQuery{})
}

func (c *HarukiToolboxClient) getPrivateDataWithKey(ctx context.Context, server string, dataType ToolboxDataType, userID int64, platform, platformUserID string, knownUploadTime int64, query privateDataQuery) ([]byte, bool, error) {
	body, notModified, err := c.getPrivateDataBody(ctx, server, dataType, userID, platform, platformUserID, knownUploadTime, query)
	return body.Data, notModified, err
}

func (c *HarukiToolboxClient) getPrivateDataBody(ctx context.Context, server string, dataType ToolboxDataType, userID int64, platform, platformUserID string, knownUploadTime int64, query privateDataQuery) (PrivateDataBody, bool, error) {
	if err := chatapp.CheckIdentity(ctx, platform, platformUserID); err != nil {
		return PrivateDataBody{}, false, err
	}
	r, err := c.internalRequest(ctx)
	if err != nil {
		return PrivateDataBody{}, false, err
	}
	url, err := c.privateGameDataURL(server, dataType, userID)
	if err != nil {
		return PrivateDataBody{}, false, err
	}
	params := map[string]string{
		"platform":         platform,
		"platform_user_id": platformUserID,
	}
	if knownUploadTime > 0 {
		params["known_upload_time"] = strconv.FormatInt(knownUploadTime, 10)
	}
	switch {
	case query.key != "":
		params["key"] = query.key
	case query.profile != "" && dataType == ToolboxDataTypeSuite:
		params["profile"] = query.profile
	}

	finishHTTP := commandtrace.MeasureOperation(ctx, toolboxHTTPStage)
	resp, err := r.
		SetHeader(acceptEncodingHeader, "zstd").
		SetQueryParams(params).
		Get(url)
	finishHTTP()
	if err != nil {
		if ctx != nil && ctx.Err() != nil {
			return PrivateDataBody{}, false, requestContextError(upstreamerr.ServiceToolbox, ctx.Err())
		}
		return PrivateDataBody{}, false, sanitizeNetworkError(upstreamerr.ServiceToolbox, "toolbox: request failed after retries", err)
	}

	if status := resp.StatusCode(); status == http.StatusOK || status == http.StatusNotModified {
		noteLegacyGrant(ctx, resp.Header(), platform, platformUserID)
		drawsite.NoteCapturedRead(ctx, resp.Header())
	}
	switch resp.StatusCode() {
	case http.StatusOK:
		data, err := c.decompressContext(ctx, resp)
		if err != nil {
			return PrivateDataBody{}, false, err
		}
		body := PrivateDataBody{Data: data}
		if resp.Header().Get("Content-Encoding") == "zstd" {
			body.Packed = resp.Body()
		}
		return body, false, nil
	case http.StatusNotModified:
		if knownUploadTime <= 0 {
			return PrivateDataBody{}, false, &ToolboxAPIError{StatusCode: http.StatusNotModified, Message: "unexpected 304 without known_upload_time"}
		}
		return PrivateDataBody{}, true, nil
	default:
		return PrivateDataBody{}, false, c.mapPrivateDataStatusError(ctx, resp)
	}
}

// mapPrivateDataStatusError converts a non-2xx private game-data response into
// the package's typed errors, mirroring the Toolbox API's error vocabulary.
func (c *HarukiToolboxClient) mapPrivateDataStatusError(ctx context.Context, resp *resty.Response) error {
	switch resp.StatusCode() {
	case http.StatusForbidden:
		body := c.toolboxResponseBodyContext(ctx, resp)
		if err := c.refusalOf(body); err != nil {
			return err
		}
		msg := parseMessage(body)
		switch upstreamerr.MatchMessage(upstreamerr.ServiceToolbox, msg) {
		case upstreamerr.KindAccessDenied:
			return ErrInvalidPlatformUser
		case upstreamerr.KindOwnerBanned:
			return ErrAccountOwnerBanned
		default:
			return &ToolboxAPIError{StatusCode: http.StatusForbidden, Message: msg}
		}

	case http.StatusNotFound:
		msg := parseMessage(c.toolboxResponseBodyContext(ctx, resp))
		switch upstreamerr.MatchMessage(upstreamerr.ServiceToolbox, msg) {
		case upstreamerr.KindAccountNotBound:
			return ErrAccountBindingNotFound
		case upstreamerr.KindDataNotUploaded:
			return ErrGameDataNotFound
		default:
			return &ToolboxAPIError{StatusCode: http.StatusNotFound, Message: msg}
		}

	case http.StatusServiceUnavailable:
		return &ToolboxAPIError{StatusCode: http.StatusServiceUnavailable, Message: c.parseToolboxErrorMessageContext(ctx, resp, upstreamerr.ToolboxMessageServiceDown)}

	default:
		return &ToolboxAPIError{StatusCode: resp.StatusCode(), Message: parseMessage(c.toolboxResponseBodyContext(ctx, resp))}
	}
}

// GetSuiteDataContext fetches the user game-data snapshot (suite) from the
// Toolbox. The returned JSON is the raw payload equivalent to user.json, fed
// into userdata.Service for rendering.
func (c *HarukiToolboxClient) GetSuiteDataContext(ctx context.Context, server string, userID int64, platform, platformUserID string) ([]byte, error) {
	return c.GetPrivateDataContext(ctx, server, ToolboxDataTypeSuite, userID, platform, platformUserID)
}

// GetMySekaiDataContext fetches the MySekai world snapshot from the Toolbox.
// The returned JSON is the raw payload equivalent to mysekai.json, fed into
// the mysekai render controller.
func (c *HarukiToolboxClient) GetMySekaiDataContext(ctx context.Context, server string, userID int64, platform, platformUserID string) ([]byte, error) {
	return c.GetPrivateDataContext(ctx, server, ToolboxDataTypeMySekai, userID, platform, platformUserID)
}

// GetPrivateDataValueContext queries a single top-level key from a private data snapshot.
//
// The server returns the raw value (e.g. a number or string) rather than the full JSON payload.
// This is efficient for lightweight lookups such as reading upload_time without fetching the
// entire snapshot.
//
//	GET /api/private/{server}/{dataType}/{userID}?platform=...&platform_user_id=...&key={key}
func (c *HarukiToolboxClient) GetPrivateDataValueContext(ctx context.Context, server string, dataType ToolboxDataType, userID int64, platform, platformUserID, key string) ([]byte, error) {
	if err := chatapp.CheckIdentity(ctx, platform, platformUserID); err != nil {
		return nil, err
	}
	r, err := c.internalRequest(ctx)
	if err != nil {
		return nil, err
	}
	url, err := c.privateGameDataURL(server, dataType, userID)
	if err != nil {
		return nil, err
	}

	finishHTTP := commandtrace.MeasureOperation(ctx, toolboxHTTPStage)
	resp, err := r.
		SetHeader(acceptEncodingHeader, "zstd").
		SetQueryParams(map[string]string{
			"platform":         platform,
			"platform_user_id": platformUserID,
			"key":              key,
		}).
		Get(url)
	finishHTTP()
	if err != nil {
		if ctx != nil && ctx.Err() != nil {
			return nil, requestContextError(upstreamerr.ServiceToolbox, ctx.Err())
		}
		return nil, sanitizeNetworkError(upstreamerr.ServiceToolbox, "toolbox: request failed after retries", err)
	}

	if resp.StatusCode() == http.StatusOK {
		noteLegacyGrant(ctx, resp.Header(), platform, platformUserID)
		drawsite.NoteCapturedRead(ctx, resp.Header())
		return c.decompressContext(ctx, resp)
	}
	return nil, c.mapPrivateDataStatusError(ctx, resp)
}

// GetPrivateDataValuesContext queries multiple top-level keys from a private
// data snapshot.
//
// The server returns a JSON object mapping each key to its value.
// Multiple keys are joined with commas: e.g. key=upload_time,version
func (c *HarukiToolboxClient) GetPrivateDataValuesContext(ctx context.Context, server string, dataType ToolboxDataType, userID int64, platform, platformUserID string, keys ...string) ([]byte, error) {
	return c.GetPrivateDataValueContext(ctx, server, dataType, userID, platform, platformUserID, strings.Join(keys, ","))
}

// GetUploadTimeContext fetches the upload_time timestamp (seconds) for a
// given data type snapshot. Returns the raw bytes of the integer value, e.g.
// []byte("1774339266").
func (c *HarukiToolboxClient) GetUploadTimeContext(ctx context.Context, server string, dataType ToolboxDataType, userID int64, platform, platformUserID string) ([]byte, error) {
	return c.GetPrivateDataValueContext(ctx, server, dataType, userID, platform, platformUserID, "upload_time")
}

// parseUploadTimeBytes parses the raw upload_time value (a bare integer in
// seconds, e.g. []byte("1774339266")) returned by the key=upload_time query.
func parseUploadTimeBytes(raw []byte) (int64, error) {
	ts, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	if err != nil {
		return 0, upstreamerr.Tag(upstreamerr.ServiceToolbox, upstreamerr.KindBadResponse, "", fmt.Errorf("toolbox: invalid upload_time value: %w", err))
	}
	return ts, nil
}

// GetSuiteUploadTimeContext returns the parsed suite upload_time (seconds).
// This is authorized identically to GetSuiteDataContext (same platform /
// platform_user_id gate), so a successful result confirms the caller is
// authorized for this account's suite data — it is a cheap freshness/authorization
// probe that avoids transferring the full snapshot.
func (c *HarukiToolboxClient) GetSuiteUploadTimeContext(ctx context.Context, server string, userID int64, platform, platformUserID string) (int64, error) {
	raw, err := c.GetUploadTimeContext(ctx, server, ToolboxDataTypeSuite, userID, platform, platformUserID)
	if err != nil {
		return 0, err
	}
	return parseUploadTimeBytes(raw)
}

// GetMySekaiUploadTimeContext returns the parsed mysekai upload_time (seconds).
// Authorized identically to GetMySekaiDataContext.
func (c *HarukiToolboxClient) GetMySekaiUploadTimeContext(ctx context.Context, server string, userID int64, platform, platformUserID string) (int64, error) {
	raw, err := c.GetUploadTimeContext(ctx, server, ToolboxDataTypeMySekai, userID, platform, platformUserID)
	if err != nil {
		return 0, err
	}
	return parseUploadTimeBytes(raw)
}

// UserGameBinding represents a single game account binding returned by the toolbox
// fast-verification endpoint.
type UserGameBinding struct {
	Server     string `json:"server"`
	GameUserID string `json:"gameUserId"`
	// IsDefault marks the default account of its Toolbox user.
	IsDefault bool `json:"isDefault"`
	// Source says how the identity got access to the account, "" from a
	// Toolbox that does not know connections. See ConfirmedByIdentity.
	Source string `json:"source"`
}

// Sources of a UserGameBinding the identity itself confirmed.
const (
	BindingSourceLinkCode = "link_code"
	BindingSourceQQMail   = "qq_mail"
)

// ConfirmedByIdentity reports whether the chat identity itself agreed to see
// the account. Anyone can enter someone else's QQ number or QID, so accounts of
// every other source may belong to a stranger and are never bound without the
// user asking for them.
func (b UserGameBinding) ConfirmedByIdentity() bool {
	return b.Source == BindingSourceLinkCode || b.Source == BindingSourceQQMail
}

// GetToolboxUserFastVerificationGameAccountBindings returns all game account bindings
// associated with the given platform identity via the fast-verification path.
//
// The endpoint queries authorize_social_platform_infos where
// allow_fast_verification=true for the supplied platform/platform_user_id, then
// returns a deduplicated flat list of every game account bound to those users.
//
// Return value semantics:
//
//   - Empty slice (no error) — platform/user found but no associated game bindings exist.
//
//   - ErrAccountOwnerBanned  — the platform user's associated toolbox account is banned (HTTP 403).
//     This is distinct from "no bindings": a banned user returns 403, not an empty list.
//
//   - ErrInvalidPlatformUser — platform/user combo not found or not authorised (HTTP 403).
//
//   - *ToolboxAPIError       — any other unexpected non-2xx status.
//
//     GET /api/private/game-binding?platform=...&platform_user_id=...
func (c *HarukiToolboxClient) GetToolboxUserFastVerificationGameAccountBindings(platform, platformUserID string) ([]UserGameBinding, error) {
	// Interface adapter: accountdata.FastVerificationProvider has no context.
	return c.GetToolboxUserFastVerificationGameAccountBindingsContext(context.Background(), platform, platformUserID)
}

// GetToolboxUserFastVerificationGameAccountBindingsContext is the cancellable,
// traced form of GetToolboxUserFastVerificationGameAccountBindings.
func (c *HarukiToolboxClient) GetToolboxUserFastVerificationGameAccountBindingsContext(ctx context.Context, platform, platformUserID string) ([]UserGameBinding, error) {
	if err := chatapp.CheckIdentity(ctx, platform, platformUserID); err != nil {
		return nil, err
	}
	request, err := c.internalRequest(ctx)
	if err != nil {
		return nil, err
	}
	url := fmt.Sprintf("%s/api/private/game-binding", c.config.BaseURL)

	finishHTTP := commandtrace.MeasureOperation(ctx, toolboxHTTPStage)
	resp, err := request.
		SetHeader(acceptEncodingHeader, "zstd").
		SetQueryParams(map[string]string{
			"platform":         platform,
			"platform_user_id": platformUserID,
		}).
		Get(url)
	finishHTTP()
	if err != nil {
		if ctx != nil && ctx.Err() != nil {
			return nil, requestContextError(upstreamerr.ServiceToolbox, ctx.Err())
		}
		return nil, sanitizeNetworkError(upstreamerr.ServiceToolbox, "toolbox: request failed after retries", err)
	}

	switch resp.StatusCode() {
	case http.StatusOK:
		var bindings []UserGameBinding
		body, err := c.decompressContext(ctx, resp)
		if err != nil {
			return nil, err
		}
		finishDecode := commandtrace.MeasureOperation(ctx, "toolbox.decode")
		if err := json.Unmarshal(body, &bindings); err != nil {
			finishDecode()
			return nil, upstreamerr.Tag(upstreamerr.ServiceToolbox, upstreamerr.KindBadResponse, "", fmt.Errorf("toolbox: failed to parse game bindings response: %w", err))
		}
		finishDecode()
		return bindings, nil

	case http.StatusForbidden:
		body := c.toolboxResponseBodyContext(ctx, resp)
		if err := c.refusalOf(body); err != nil {
			return nil, err
		}
		msg := parseMessage(body)
		switch upstreamerr.MatchMessage(upstreamerr.ServiceToolbox, msg) {
		case upstreamerr.KindAccessDenied:
			return nil, ErrInvalidPlatformUser
		case upstreamerr.KindOwnerBanned:
			return nil, ErrAccountOwnerBanned
		default:
			return nil, &ToolboxAPIError{StatusCode: http.StatusForbidden, Message: msg}
		}

	case http.StatusNotFound:
		msg := parseMessage(c.toolboxResponseBodyContext(ctx, resp))
		if upstreamerr.MatchMessage(upstreamerr.ServiceToolbox, msg) == upstreamerr.KindAccountNotBound {
			return nil, ErrAccountBindingNotFound
		}
		return nil, &ToolboxAPIError{StatusCode: http.StatusNotFound, Message: msg}

	case http.StatusServiceUnavailable:
		return nil, &ToolboxAPIError{StatusCode: http.StatusServiceUnavailable, Message: c.parseToolboxErrorMessageContext(ctx, resp, upstreamerr.ToolboxMessageServiceDown)}

	default:
		msg := parseMessage(c.toolboxResponseBodyContext(ctx, resp))
		return nil, &ToolboxAPIError{StatusCode: resp.StatusCode(), Message: msg}
	}
}

func (c *HarukiToolboxClient) toolboxResponseBodyContext(ctx context.Context, resp *resty.Response) []byte {
	body, err := c.decompressContext(ctx, resp)
	if err != nil {
		return resp.Body()
	}
	return body
}

func (c *HarukiToolboxClient) parseToolboxErrorMessageContext(ctx context.Context, resp *resty.Response, fallback string) string {
	msg := strings.TrimSpace(parseMessage(c.toolboxResponseBodyContext(ctx, resp)))
	if msg == "" {
		return fallback
	}
	return msg
}
