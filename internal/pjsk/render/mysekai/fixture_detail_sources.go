package mysekai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"haruki-cloud/internal/core/upstream"
	"haruki-cloud/internal/observability/commandtrace"
	renderregion "haruki-cloud/internal/pjsk/region"
	renderassets "haruki-cloud/internal/pjsk/render/assets"
	"haruki-cloud/utils/logger"

	"golang.org/x/sync/singleflight"
)

// Defaults of the third-party fixture friend-code source
// (pjsk_render.mysekai_fixture_friendcodes).
const (
	DefaultFixtureFriendcodeURL        = "https://pjsk-static.8823.eu.org/api/fixtures/"
	DefaultFixtureFriendcodeLabel      = "sekai.8823.eu.org"
	DefaultFixtureFriendcodeTTL        = 3 * time.Hour
	DefaultFixtureFriendcodeFailureTTL = 5 * time.Minute
	DefaultFixtureFriendcodeTimeout    = 10 * time.Second
)

var (
	fixtureFriendcodeRowRE = regexp.MustCompile(`(?is)<tr[^>]*>.*?</tr>`)
	fixtureFriendcodeTdRE  = regexp.MustCompile(`(?is)<td[^>]*>(.*?)</td>`)
	fixtureFriendcodeTagRE = regexp.MustCompile(`(?is)<[^>]+>`)
)

const fixtureFriendcodeMaxResponseBytes int64 = 2 << 20

var (
	errFixtureFriendcodeResponseTooLarge = errors.New("fixture friendcodes: response exceeds size limit")
	errFixtureFriendcodeInvalidResponse  = errors.New("fixture friendcodes: invalid JSON response")
)

// FixtureFriendcodeConfig configures the third-party fixture friend-code
// source. Zero fields select the Default* values; Disabled skips the remote
// source (the local my.sekai.run export still answers).
type FixtureFriendcodeConfig struct {
	Disabled bool
	URL      string
	// Label names the source on the rendered fixture card.
	Label string
	// TTL keeps a successful response; FailureTTL suppresses refetches after
	// a failed one, so an outage costs one timeout per FailureTTL instead of
	// one per request. Timeout bounds one fetch.
	TTL        time.Duration
	FailureTTL time.Duration
	Timeout    time.Duration
	// Transport is the HTTP transport; nil builds a tuned upstream transport.
	Transport http.RoundTripper
}

// fixtureFriendcodeSource is the Controller-owned cache of the remote
// friend-code index and the local my.sekai.run export index. Request-scoped
// controller clones share one instance.
type fixtureFriendcodeSource struct {
	disabled   bool
	url        string
	label      string
	ttl        time.Duration
	failureTTL time.Duration
	timeout    time.Duration
	client     *http.Client

	mu          sync.Mutex
	fetchedAt   time.Time
	byID        map[int][]string
	failedUntil time.Time
	flight      singleflight.Group

	localIndex sync.Map
}

func newFixtureFriendcodeSource(cfg FixtureFriendcodeConfig) *fixtureFriendcodeSource {
	source := &fixtureFriendcodeSource{
		disabled:   cfg.Disabled,
		url:        strings.TrimSpace(cfg.URL),
		label:      strings.TrimSpace(cfg.Label),
		ttl:        cfg.TTL,
		failureTTL: cfg.FailureTTL,
		timeout:    cfg.Timeout,
	}
	if source.url == "" {
		source.url = DefaultFixtureFriendcodeURL
	}
	if source.label == "" {
		source.label = DefaultFixtureFriendcodeLabel
	}
	if source.ttl <= 0 {
		source.ttl = DefaultFixtureFriendcodeTTL
	}
	if source.failureTTL <= 0 {
		source.failureTTL = DefaultFixtureFriendcodeFailureTTL
	}
	if source.timeout <= 0 {
		source.timeout = DefaultFixtureFriendcodeTimeout
	}
	transport := cfg.Transport
	if transport == nil {
		transport = upstream.NewTunedTransport(upstream.TunedTransportConfig{MaxIdleConnsPerHost: 2})
	}
	source.client = &http.Client{Timeout: source.timeout, Transport: transport}
	return source
}

type fixtureFriendcodePayload struct {
	Fixtures []struct {
		ID          int      `json:"id"`
		FriendCodes []string `json:"friendCodes"`
	} `json:"fixtures"`
}

type fixtureFriendcodeFlightResult struct {
	cache      map[int][]string
	operations []commandtrace.Stats
	leader     *fixtureFriendcodeFlightToken
}

type fixtureFriendcodeFlightToken byte

type mysekaiRunFixtureCodeCacheEntry struct {
	signature string
	index     map[string][]string
}

func (c *Controller) loadFixtureReactionObject(region renderregion.Value, target any) bool {
	paths := []string{
		"mysekai/system/fixture_reaction_data/fixture_reaction_data.json",
		"mysekai/system/fixture_reaction_data_rip/fixture_reaction_data.asset",
	}
	for _, path := range paths {
		if c.masterdata != nil && c.masterdata.loadObject(path, target) {
			return true
		}
		if c.loadLocalMasterdataObject(region, path, target) {
			return true
		}
		if c.loadLocalAssetObject(region, path, target) {
			return true
		}
	}
	return false
}

func (c *Controller) loadLocalMasterdataObject(region renderregion.Value, filename string, target any) bool {
	for _, dir := range c.localMasterdataDirs(region) {
		data, err := os.ReadFile(filepath.Join(dir, filepath.Clean(filename)))
		if err != nil {
			continue
		}
		return decodeJSONUseNumber(data, target) == nil
	}
	return false
}

func (c *Controller) loadLocalAssetObject(region renderregion.Value, relPath string, target any) bool {
	if c == nil || c.assetReader == nil {
		return false
	}
	regionName := strings.ToLower(strings.TrimSpace(renderregion.WithDefault(region).String()))
	if regionName == "" {
		return false
	}
	candidate := path.Join(regionName+"-assets", renderassets.RegionAssetOnDemand, relPath)
	data, _, err := c.assetReader.ReadFirst(c.requestCtx, candidate)
	if err != nil {
		return false
	}
	return decodeJSONUseNumber(data, target) == nil
}

func (c *Controller) localMasterdataDirs(region renderregion.Value) []string {
	if c == nil || c.resolver == nil || !c.resolver.allowFallback {
		return nil
	}
	base := strings.TrimSpace(c.resolver.localDir)
	if base == "" {
		return nil
	}
	base = filepath.Clean(base)
	seen := make(map[string]struct{}, 2)
	dirs := make([]string, 0, 2)
	if resolved := renderregion.WithDefault(region).String(); strings.TrimSpace(resolved) != "" {
		regionDir := filepath.Join(base, resolved)
		if _, ok := seen[regionDir]; !ok {
			seen[regionDir] = struct{}{}
			dirs = append(dirs, regionDir)
		}
	}
	if _, ok := seen[base]; !ok {
		dirs = append(dirs, base)
	}
	return dirs
}

func (c *Controller) fixtureFriendcodes(region renderregion.Value, fixtureID int, fixtureName string, sketchable bool) ([]string, string) {
	if !sketchable || fixtureID <= 0 || !strings.EqualFold(renderregion.WithDefault(region).String(), renderregion.JP.String()) {
		return nil, ""
	}
	if codes := c.friendcodes.load(c.requestCtx, fixtureID); len(codes) > 0 {
		return codes, c.friendcodes.label
	}
	if codes := c.loadMySekaiRunFixtureFriendcodes(region, fixtureName); len(codes) > 0 {
		return codes, "my.sekai.run"
	}
	return nil, ""
}

// cachedLocked returns the fresh remote index. While a recent failure
// suppresses refetches it returns the last good (stale) index, nil when
// there is none. Callers hold s.mu.
func (s *fixtureFriendcodeSource) cachedLocked(now time.Time) (map[int][]string, bool) {
	if s.byID != nil && now.Before(s.fetchedAt.Add(s.ttl)) {
		return s.byID, true
	}
	if now.Before(s.failedUntil) {
		return s.byID, true
	}
	return nil, false
}

// load returns up to four friend codes of fixtureID from the remote source.
// It is nil-receiver safe and returns nil when the source is disabled or
// lists no codes. A failed fetch is negatively cached for failureTTL, during
// which the last good index (if any) keeps answering.
func (s *fixtureFriendcodeSource) load(ctx context.Context, fixtureID int) []string {
	if s == nil || s.disabled {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	finishLookup := commandtrace.MeasureOperation(ctx, "fixture_friendcodes.cache_lookup")
	s.mu.Lock()
	cache, ok := s.cachedLocked(time.Now())
	s.mu.Unlock()
	finishLookup()
	if ok {
		return limitFixtureFriendcodes(cache[fixtureID])
	}

	finishWait := commandtrace.MeasureOperation(ctx, "fixture_friendcodes.wait")
	callerToken := new(fixtureFriendcodeFlightToken)
	resultCh := s.flight.DoChan("all", func() (any, error) {
		return s.fetch(ctx, callerToken), nil
	})
	select {
	case <-ctx.Done():
		finishWait()
		return nil
	case completed := <-resultCh:
		finishWait()
		result, ok := completed.Val.(fixtureFriendcodeFlightResult)
		if !ok {
			return nil
		}
		commandtrace.MergeOperations(ctx, result.operations)
		if result.leader != callerToken {
			commandtrace.RecordOperation(ctx, "fixture_friendcodes.shared", 0)
		}
		return limitFixtureFriendcodes(result.cache[fixtureID])
	}
}

// fetch downloads the remote index detached from the caller, bounded by the
// source timeout. A failure is remembered for failureTTL.
func (s *fixtureFriendcodeSource) fetch(parent context.Context, callerToken *fixtureFriendcodeFlightToken) fixtureFriendcodeFlightResult {
	detached := logger.WithContextAttrs(logger.DetachedContext(parent), slog.Bool("shared_work", true))
	sharedBase, cancel := context.WithTimeout(detached, s.timeout)
	defer cancel()
	sharedCtx, trace := commandtrace.WithNewTrace(sharedBase)
	complete := func(cache map[int][]string) fixtureFriendcodeFlightResult {
		return fixtureFriendcodeFlightResult{cache: cache, operations: trace.Snapshot().Operations, leader: callerToken}
	}

	s.mu.Lock()
	if cache, ok := s.cachedLocked(time.Now()); ok {
		s.mu.Unlock()
		return complete(cache)
	}
	s.mu.Unlock()

	cache, err := s.download(sharedCtx)
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		// Keep serving the last good index, if any, for the failure window.
		s.failedUntil = now.Add(s.failureTTL)
		commandtrace.RecordOperation(sharedCtx, "fixture_friendcodes.failed", 0)
		logger.DebugContext(sharedCtx, "fixture friendcode source unavailable", "error_type", fmt.Sprintf("%T", err))
		return complete(s.byID)
	}
	s.byID = cache
	s.fetchedAt = now
	s.failedUntil = time.Time{}
	return complete(cache)
}

func (s *fixtureFriendcodeSource) download(ctx context.Context) (map[int][]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.url, nil)
	if err != nil {
		return nil, err
	}
	finishHTTP := commandtrace.MeasureOperation(ctx, "fixture_friendcodes.http")
	resp, err := s.client.Do(req)
	finishHTTP()
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fixture friendcodes: status %d", resp.StatusCode)
	}
	finishDecode := commandtrace.MeasureOperation(ctx, "fixture_friendcodes.decode")
	payload, err := decodeFixtureFriendcodePayload(resp.Body)
	finishDecode()
	if err != nil {
		return nil, err
	}
	cache := make(map[int][]string, len(payload.Fixtures))
	for _, item := range payload.Fixtures {
		cache[item.ID] = normalizeFixtureFriendcodes(item.FriendCodes)
	}
	return cache, nil
}

func decodeFixtureFriendcodePayload(reader io.Reader) (fixtureFriendcodePayload, error) {
	limited := &io.LimitedReader{R: reader, N: fixtureFriendcodeMaxResponseBytes + 1}
	decoder := json.NewDecoder(limited)
	var payload fixtureFriendcodePayload
	if err := decoder.Decode(&payload); err != nil {
		if limited.N == 0 {
			return fixtureFriendcodePayload{}, errFixtureFriendcodeResponseTooLarge
		}
		return fixtureFriendcodePayload{}, errFixtureFriendcodeInvalidResponse
	}

	var trailing any
	err := decoder.Decode(&trailing)
	if limited.N == 0 {
		return fixtureFriendcodePayload{}, errFixtureFriendcodeResponseTooLarge
	}
	if !errors.Is(err, io.EOF) {
		return fixtureFriendcodePayload{}, errFixtureFriendcodeInvalidResponse
	}
	return payload, nil
}

func (c *Controller) loadMySekaiRunFixtureFriendcodes(region renderregion.Value, fixtureName string) []string {
	fixtureName = strings.TrimSpace(fixtureName)
	if fixtureName == "" {
		return nil
	}
	filename := filepath.Join("mysekairun", strings.ToLower(strings.TrimSpace(renderregion.WithDefault(region).String()))+".html")
	for _, dir := range c.localMasterdataDirs(region) {
		fullPath := filepath.Join(dir, filename)
		finishLookup := commandtrace.MeasureOperation(c.requestCtx, "fixture_friendcodes.local_lookup")
		info, statErr := os.Stat(fullPath)
		signature := ""
		if statErr == nil {
			signature = info.ModTime().UTC().Format(time.RFC3339Nano) + "|" + fmt.Sprint(info.Size())
			if cached, ok := c.friendcodes.localIndexFor(fullPath); ok {
				entry, _ := cached.(mysekaiRunFixtureCodeCacheEntry)
				if entry.signature == signature && entry.index != nil {
					finishLookup()
					return limitFixtureFriendcodes(entry.index[fixtureName])
				}
			}
		}
		finishLookup()
		finishRead := commandtrace.MeasureOperation(c.requestCtx, "fixture_friendcodes.local_read")
		data, err := os.ReadFile(fullPath)
		finishRead()
		if err != nil {
			continue
		}
		finishParse := commandtrace.MeasureOperation(c.requestCtx, "fixture_friendcodes.local_parse")
		index := indexFixtureFriendcodesFromHTML(string(data))
		finishParse()
		if signature != "" && c.friendcodes != nil {
			c.friendcodes.localIndex.Store(fullPath, mysekaiRunFixtureCodeCacheEntry{
				signature: signature,
				index:     index,
			})
		}
		return limitFixtureFriendcodes(index[fixtureName])
	}
	return nil
}

func (s *fixtureFriendcodeSource) localIndexFor(path string) (any, bool) {
	if s == nil {
		return nil, false
	}
	return s.localIndex.Load(path)
}

func indexFixtureFriendcodesFromHTML(content string) map[string][]string {
	result := make(map[string][]string)
	rows := fixtureFriendcodeRowRE.FindAllString(content, -1)
	for _, row := range rows {
		cols := fixtureFriendcodeTdRE.FindAllStringSubmatch(row, -1)
		if len(cols) < 3 {
			continue
		}
		name := cleanFixtureFriendcodeHTML(cols[1][1])
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		cell := cols[2][1]
		cell = strings.ReplaceAll(cell, "<br/>", "\n")
		cell = strings.ReplaceAll(cell, "<br />", "\n")
		cell = strings.ReplaceAll(cell, "<br>", "\n")
		raw := cleanFixtureFriendcodeHTML(cell)
		if _, exists := result[name]; !exists {
			result[name] = normalizeFixtureFriendcodes(strings.Fields(raw))
		}
	}
	return result
}

func cleanFixtureFriendcodeHTML(raw string) string {
	clean := fixtureFriendcodeTagRE.ReplaceAllString(raw, " ")
	clean = html.UnescapeString(clean)
	return strings.Join(strings.Fields(clean), " ")
}

func normalizeFixtureFriendcodes(codes []string) []string {
	seen := make(map[string]struct{}, len(codes))
	result := make([]string, 0, len(codes))
	for _, code := range codes {
		code = strings.TrimSpace(code)
		if code == "" {
			continue
		}
		if _, ok := seen[code]; ok {
			continue
		}
		seen[code] = struct{}{}
		result = append(result, code)
	}
	return result
}

func limitFixtureFriendcodes(codes []string) []string {
	codes = normalizeFixtureFriendcodes(codes)
	if len(codes) > 4 {
		return append([]string(nil), codes[:4]...)
	}
	return append([]string(nil), codes...)
}
