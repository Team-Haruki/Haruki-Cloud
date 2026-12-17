package sekai

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"strings"

	"haruki-cloud/config"
	"haruki-cloud/internal/core/upstreamerr"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/utils/logger"
	"haruki-cloud/version"

	"github.com/go-resty/resty/v2"
	"golang.org/x/sync/singleflight"
	json "haruki-cloud/internal/jsonutil"
)

type TrackerClient struct {
	http       *resty.Client
	config     *config.TrackerConfig
	requestCtx context.Context
	flight     *singleflight.Group
}

type trackerRawResult struct {
	body       []byte
	err        error
	operations []commandtrace.Stats
	leader     *trackerFlightToken
}

type trackerFlightToken byte

// NewTrackerClient constructs a TrackerClient bound to the supplied config.
// Callers own the returned client; pass it via dependency injection rather than
// reaching for a package-level singleton.
func NewTrackerClient(cfg *config.TrackerConfig) *TrackerClient {
	timeout := config.TrackerHTTPClientTimeout
	if cfg != nil && cfg.Timeout > 0 {
		timeout = cfg.Timeout
	}
	return &TrackerClient{
		http:   newRestyClient(trackerRetryConfig(cfg)).SetTimeout(timeout),
		config: cfg,
		flight: &singleflight.Group{},
	}
}

func (c *TrackerClient) WithContext(ctx context.Context) *TrackerClient {
	if c == nil {
		return nil
	}
	clone := *c
	clone.requestCtx = ctx
	clone.flight = c.flight
	return &clone
}

func (c *TrackerClient) requestContext() context.Context {
	if c != nil && c.requestCtx != nil {
		return c.requestCtx
	}
	return context.Background()
}

func (c *TrackerClient) userAgent() string {
	if c != nil && c.config != nil {
		if ua := strings.TrimSpace(c.config.UserAgent); ua != "" {
			return ua
		}
	}
	return version.UserAgent()
}

// token returns the bearer for the tracker's cloud group; empty means the
// tracker is deployed without cloud_api.tokens and no header is sent.
func (c *TrackerClient) token() string {
	if c != nil && c.config != nil {
		return strings.TrimSpace(c.config.Token)
	}
	return ""
}

func (c *TrackerClient) baseURL() (string, error) {
	if c == nil || c.config == nil {
		return "", ErrClientNotConfigured
	}
	baseURL := strings.TrimRight(strings.TrimSpace(c.config.BaseURL), "/")
	if baseURL == "" {
		return "", upstreamerr.Tag(upstreamerr.ServiceRanking, upstreamerr.KindNotConfigured, "tracker: base_url is empty", nil)
	}
	return baseURL, nil
}

func (c *TrackerClient) GetEventStatus(server string, eventID int) (*EventStatusResponse, error) {
	prefix, err := trackerEventPathPrefix(server, eventID)
	if err != nil {
		return nil, err
	}
	return c.getAs[EventStatusResponse](prefix + "/leaderboards/total/sk/status")
}

func (c *TrackerClient) GetCloudSKQuery(server string, eventID int, characterID *int, ranks []int, userID *int64, includeAdjacent, skipMissing bool, intervalSeconds int64) (*CloudRankQueryResponse, error) {
	values := cloudSKValues(ranks, userID, intervalSeconds)
	values.Set("includeAdjacent", strconv.FormatBool(includeAdjacent))
	values.Set("skipMissing", strconv.FormatBool(skipMissing))
	prefix, err := trackerEventPathPrefix(server, eventID)
	if err != nil {
		return nil, err
	}
	return c.getAs[CloudRankQueryResponse](prefix + "/leaderboards/" + trackerLeaderboardScope(characterID) + "/sk/query?" + values.Encode())
}

// GetCloudSKRankProfiles reads the current holders of ranks together with
// their display profile. Ranks the tracker has no row for are left out.
func (c *TrackerClient) GetCloudSKRankProfiles(server string, eventID int, characterID *int, ranks []int) (*CloudRankQueryResponse, error) {
	values := cloudSKValues(ranks, nil, 3600)
	values.Set("includeAdjacent", "false")
	values.Set("skipMissing", "true")
	values.Set("includeProfile", "true")
	prefix, err := trackerEventPathPrefix(server, eventID)
	if err != nil {
		return nil, err
	}
	return c.getAs[CloudRankQueryResponse](prefix + "/leaderboards/" + trackerLeaderboardScope(characterID) + "/sk/query?" + values.Encode())
}

func (c *TrackerClient) GetCloudSKCheckRoom(server string, eventID int, characterID *int, ranks []int, userID *int64, skipMissing bool, intervalSeconds int64) (*CloudCheckRoomResponse, error) {
	values := cloudSKValues(ranks, userID, intervalSeconds)
	values.Set("includeAdjacent", "true")
	values.Set("skipMissing", strconv.FormatBool(skipMissing))
	prefix, err := trackerEventPathPrefix(server, eventID)
	if err != nil {
		return nil, err
	}
	return c.getAs[CloudCheckRoomResponse](prefix + "/leaderboards/" + trackerLeaderboardScope(characterID) + "/sk/check-room?" + values.Encode())
}

func (c *TrackerClient) GetCloudSKLine(server string, eventID int, characterID *int, ranks []int, userID *int64, skipMissing bool, intervalSeconds int64) (*CloudLineResponse, error) {
	values := cloudSKValues(ranks, userID, intervalSeconds)
	values.Set("skipMissing", strconv.FormatBool(skipMissing))
	prefix, err := trackerEventPathPrefix(server, eventID)
	if err != nil {
		return nil, err
	}
	return c.getAs[CloudLineResponse](prefix + "/leaderboards/" + trackerLeaderboardScope(characterID) + "/sk/line?" + values.Encode())
}

func (c *TrackerClient) GetCloudSKSpeed(server string, eventID int, characterID *int, ranks []int, intervalSeconds, unitSeconds int64, skipMissing bool) (*CloudSpeedResponse, error) {
	values := cloudSKValues(ranks, nil, intervalSeconds)
	values.Set("unitSeconds", strconv.FormatInt(unitSeconds, 10))
	values.Set("skipMissing", strconv.FormatBool(skipMissing))
	prefix, err := trackerEventPathPrefix(server, eventID)
	if err != nil {
		return nil, err
	}
	return c.getAs[CloudSpeedResponse](prefix + "/leaderboards/" + trackerLeaderboardScope(characterID) + "/sk/speed?" + values.Encode())
}

func (c *TrackerClient) GetCloudSKTrace(server string, eventID int, characterID *int, subjectType string, subject string, limit int) (*CloudTraceResponse, error) {
	values := url.Values{}
	values.Set("subjectType", subjectType)
	values.Set("subject", subject)
	if limit > 0 {
		values.Set("limit", strconv.Itoa(limit))
	}
	prefix, err := trackerEventPathPrefix(server, eventID)
	if err != nil {
		return nil, err
	}
	return c.getAs[CloudTraceResponse](prefix + "/leaderboards/" + trackerLeaderboardScope(characterID) + "/sk/trace?" + values.Encode())
}

// trackerEventPathPrefix is "/api/v2/cloud/events/{server}/{eventID}" with
// server checked against the game regions.
func trackerEventPathPrefix(server string, eventID int) (string, error) {
	serverSegment, err := serverPathSegment(upstreamerr.ServiceRanking, server)
	if err != nil {
		return "", err
	}
	return "/api/v2/cloud/events/" + serverSegment + "/" + strconv.Itoa(eventID), nil
}

func cloudSKValues(ranks []int, userID *int64, intervalSeconds int64) url.Values {
	values := url.Values{}
	for _, rank := range ranks {
		if rank > 0 {
			values.Add("rank", strconv.Itoa(rank))
		}
	}
	if userID != nil && *userID > 0 {
		values.Set("userId", strconv.FormatInt(*userID, 10))
	}
	if intervalSeconds > 0 {
		values.Set("interval", strconv.FormatInt(intervalSeconds, 10))
	}
	return values
}

func trackerLeaderboardScope(characterID *int) string {
	if characterID != nil && *characterID > 0 {
		return fmt.Sprintf("world-bloom/%d", *characterID)
	}
	return "total"
}

// getAs executes a GET and unmarshals the JSON body into T.
func (c *TrackerClient) getAs[T any](path string) (*T, error) {
	body, err := c.getRaw(path)
	if err != nil {
		return nil, err
	}
	finishDecode := commandtrace.MeasureOperation(c.requestContext(), "tracker.decode")
	var result T
	if err := json.Unmarshal(body, &result); err != nil {
		finishDecode()
		return nil, upstreamerr.Tag(upstreamerr.ServiceRanking, upstreamerr.KindBadResponse, "", fmt.Errorf("tracker: failed to unmarshal response: %w", err))
	}
	finishDecode()
	return &result, nil
}

// getRaw executes a GET request and returns the raw body, mapping HTTP errors
// to typed errors.
func (c *TrackerClient) getRaw(path string) ([]byte, error) {
	if c == nil {
		return nil, ErrClientNotConfigured
	}
	baseURL, err := c.baseURL()
	if err != nil {
		return nil, err
	}
	flight := c.flight
	if flight == nil {
		// Constructor-created clients share a group across request-scoped clones.
		// Keep zero-value/literal clients race-safe without mutating shared state.
		flight = &singleflight.Group{}
	}
	key := baseURL + path
	requestCtx := c.requestContext()
	callerToken := new(trackerFlightToken)
	resultCh := flight.DoChan(key, func() (any, error) {
		timeout := config.TrackerHTTPClientTimeout
		if c.config != nil && c.config.Timeout > 0 {
			timeout = c.config.Timeout
		}
		// Shared work: one singleflight fetch serves every waiting requester.
		detached := context.Background()
		detached = logger.WithContextAttrs(detached, slog.Bool("shared_work", true))
		sharedBase, cancel := context.WithTimeout(detached, timeout)
		defer cancel()
		sharedCtx, trace := commandtrace.WithNewTrace(sharedBase)
		complete := func(result trackerRawResult) trackerRawResult {
			result.operations = trace.Snapshot().Operations
			return result
		}
		url := baseURL + path
		finishHTTP := commandtrace.MeasureOperation(sharedCtx, "tracker.http")
		req := c.http.R().
			SetContext(sharedCtx).
			SetHeader("User-Agent", c.userAgent())
		if token := c.token(); token != "" {
			req.SetHeader("Authorization", "Bearer "+token)
		}
		resp, err := req.Get(url)
		finishHTTP()
		result := trackerRawResult{leader: callerToken}
		if err != nil {
			result.err = sanitizeNetworkError(upstreamerr.ServiceRanking, "tracker: request failed after retries", err)
			return complete(result), nil
		}

		switch resp.StatusCode() {
		case 200:
			result.body = append([]byte(nil), resp.Body()...)
		case 404:
			result.err = ErrRankingNotFound
		case 429:
			result.err = &TrackerAPIError{StatusCode: 429, Message: upstreamerr.RankingMessageRateLimited}
		case 503:
			result.err = ErrServerMaintenance
		default:
			msg := parseMessage(resp.Body())
			result.err = &TrackerAPIError{StatusCode: resp.StatusCode(), Message: msg}
		}
		return complete(result), nil
	})
	finishWait := commandtrace.MeasureOperation(requestCtx, "tracker.wait")
	var flightResult singleflight.Result
	select {
	case <-requestCtx.Done():
		finishWait()
		return nil, requestCtx.Err()
	case flightResult = <-resultCh:
		finishWait()
	}
	if flightResult.Err != nil {
		return nil, flightResult.Err
	}
	result, ok := flightResult.Val.(trackerRawResult)
	if !ok {
		return nil, fmt.Errorf("tracker: unexpected shared response type %T", flightResult.Val)
	}
	commandtrace.MergeOperations(requestCtx, result.operations)
	if result.leader != callerToken {
		commandtrace.RecordOperation(requestCtx, "tracker.shared", 0)
	}
	if result.err != nil {
		return nil, result.err
	}
	return append([]byte(nil), result.body...), nil
}
