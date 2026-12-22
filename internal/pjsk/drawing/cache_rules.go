package drawing

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"haruki-cloud/internal/pjsk/displaytime"
)

type renderCacheRule struct {
	Enabled bool
	TTL     time.Duration
	// Infinite (TTL 0 on the wire, a render index row that never expires)
	// is set by no rule: every render must age out, because a Drawing
	// release changes the renderer epoch in every key and orphans the old
	// generation. Rows older binaries wrote this way are dropped by GC once
	// unused for gc_object_retention_days.
	Infinite         bool
	IgnoreFieldNames map[string]struct{}
	IgnorePaths      map[string]struct{}
	BucketFieldNames map[string]time.Duration
	BucketPaths      map[string]time.Duration
}

var (
	renderCacheTTLHalfDay  = 12 * time.Hour
	renderCacheTTLOneDay   = 24 * time.Hour
	renderCacheTTLTwoHour  = 2 * time.Hour
	renderCacheTTLSevenDay = 7 * 24 * time.Hour

	renderCacheWindowTTLBuffer = 30 * time.Minute
	renderCacheWindowTTLMin    = 10 * time.Minute
	renderCacheWindowTTLMax    = 14 * 24 * time.Hour

	renderCacheBirthdayTTLMin = 10 * time.Minute

	renderCacheEventListPhaseTTLMin = time.Minute
	// The event list carries a generation timestamp that a cache hit replays,
	// so keep a cached list at most an hour old.
	renderCacheEventListPhaseTTLMax = time.Hour

	defaultRenderCacheRule = renderCacheRule{
		Enabled:          true,
		TTL:              renderCacheTTLOneDay,
		IgnoreFieldNames: renderCacheStringSet("dt"),
	}

	renderCacheDisabledEndpoints = map[string]struct{}{
		"/api/pjsk/event/detail": {},
	}

	skRenderCacheBucketJPAndCN = 10 * time.Second
	skRenderCacheBucketTW      = 30 * time.Second
	skRenderCacheBucketENAndKR = time.Minute

	renderCacheRules = map[string]renderCacheRule{
		"/api/pjsk/deck/recommend": {
			Enabled:     true,
			TTL:         renderCacheTTLHalfDay,
			IgnorePaths: renderCacheStringSet("model_name", "cost_times", "wait_times", profileUpdateTimePath),
		},
		"/api/pjsk/card/detail": {
			Enabled: true,
			TTL:     renderCacheTTLSevenDay,
		},
		"/api/pjsk/card/list": {
			Enabled:     true,
			TTL:         renderCacheTTLSevenDay,
			IgnorePaths: renderCacheStringSet(userInfoUpdateTimePath),
		},
		"/api/pjsk/card/box": {
			Enabled:     true,
			IgnorePaths: renderCacheStringSet(userInfoUpdateTimePath),
		},
		"/api/pjsk/profile": {
			Enabled:     true,
			IgnorePaths: renderCacheStringSet("update_time"),
		},
		"/api/pjsk/profile/custom-profile-card": {
			Enabled: true,
			TTL:     renderCacheTTLSevenDay,
		},
		// The watermark DT is the render time and the card shows each source's
		// relative age, so a cached panel is only reused within the same minute.
		InfoPanelEndpoint: {
			Enabled:          true,
			TTL:              renderCacheTTLTwoHour,
			BucketFieldNames: renderCacheBucketSet(time.Minute, "dt"),
		},
		"/api/pjsk/costume/detail": {
			Enabled: true,
			TTL:     renderCacheTTLSevenDay,
		},
		"/api/pjsk/costume/list": {
			Enabled: true,
			TTL:     renderCacheTTLOneDay,
		},
		// A hit extends an entry's expiry, so the hour cap alone bounds idle
		// time only; bucketing the generation time bounds the content's age.
		"/api/pjsk/event/list": {
			Enabled:          true,
			TTL:              renderCacheEventListPhaseTTLMax,
			BucketFieldNames: renderCacheBucketSet(renderCacheEventListPhaseTTLMax, "dt"),
		},
		"/api/pjsk/vlive/list": {
			Enabled:          true,
			TTL:              renderCacheTTLTwoHour,
			BucketFieldNames: renderCacheBucketSet(time.Minute, "dt"),
		},
		"/api/pjsk/misc/alias-list": {
			Enabled: true,
			TTL:     renderCacheTTLSevenDay,
		},
		"/api/pjsk/help/render": {
			Enabled:          true,
			TTL:              renderCacheTTLSevenDay,
			IgnoreFieldNames: renderCacheStringSet("dt", "timezone"),
		},
		"/api/pjsk/event/record": {
			Enabled:     true,
			IgnorePaths: renderCacheStringSet(userInfoUpdateTimePath),
		},
		"/api/pjsk/music/list": {
			Enabled:     true,
			IgnorePaths: renderCacheStringSet(profileUpdateTimePath),
		},
		"/api/pjsk/music/progress": {
			Enabled:     true,
			IgnorePaths: renderCacheStringSet(profileDataSourceUpdateTimePath),
		},
		"/api/pjsk/music/rewards/detail": {
			Enabled:     true,
			TTL:         renderCacheTTLHalfDay,
			IgnorePaths: renderCacheStringSet(profileDataSourceUpdateTimePath),
		},
		"/api/pjsk/music/rewards/basic": {
			Enabled:     true,
			TTL:         renderCacheTTLHalfDay,
			IgnorePaths: renderCacheStringSet(profileDataSourceUpdateTimePath),
		},
		"/api/pjsk/education/challenge-live": {
			Enabled:     true,
			IgnorePaths: renderCacheStringSet(profileUpdateTimePath, profileDataSourceUpdateTimePath),
		},
		"/api/pjsk/education/power-bonus": {
			Enabled:     true,
			IgnorePaths: renderCacheStringSet(profileUpdateTimePath, profileDataSourceUpdateTimePath),
		},
		"/api/pjsk/education/area-item": {
			Enabled:     true,
			IgnorePaths: renderCacheStringSet(profileUpdateTimePath, profileDataSourceUpdateTimePath),
		},
		"/api/pjsk/education/bonds": {
			Enabled:     true,
			IgnorePaths: renderCacheStringSet(profileUpdateTimePath, profileDataSourceUpdateTimePath),
		},
		"/api/pjsk/education/leader-count": {
			Enabled:     true,
			IgnorePaths: renderCacheStringSet(profileUpdateTimePath, profileDataSourceUpdateTimePath),
		},
		"/api/pjsk/inventory/list": {
			Enabled:     true,
			TTL:         renderCacheTTLHalfDay,
			IgnorePaths: renderCacheStringSet(profileUpdateTimePath, profileDataSourceUpdateTimePath),
		},
		"/api/pjsk/mysekai/resource": {
			Enabled:     true,
			TTL:         renderCacheTTLHalfDay,
			IgnorePaths: renderCacheStringSet(profileDataSourceUpdateTimePath),
		},
		"/api/pjsk/mysekai/map": {
			Enabled: true,
			TTL:     renderCacheTTLHalfDay,
		},
		"/api/pjsk/mysekai/fixture-list": {
			Enabled:     true,
			TTL:         renderCacheTTLSevenDay,
			IgnorePaths: renderCacheStringSet(profileDataSourceUpdateTimePath),
		},
		"/api/pjsk/mysekai/fixture-detail": {
			Enabled: true,
			TTL:     renderCacheTTLSevenDay,
		},
		"/api/pjsk/mysekai/door-upgrade": {
			Enabled:     true,
			IgnorePaths: renderCacheStringSet(profileDataSourceUpdateTimePath),
		},
		"/api/pjsk/mysekai/music-record": {
			Enabled:     true,
			IgnorePaths: renderCacheStringSet(profileDataSourceUpdateTimePath),
		},
		"/api/pjsk/mysekai/talk-list": {
			Enabled:     true,
			TTL:         renderCacheTTLHalfDay,
			IgnorePaths: renderCacheStringSet(profileDataSourceUpdateTimePath),
		},
		"/api/pjsk/sk/line": {
			Enabled: true,
			TTL:     renderCacheTTLHalfDay,
		},
		"/api/pjsk/sk/query": {
			Enabled: true,
			TTL:     renderCacheTTLHalfDay,
		},
		"/api/pjsk/sk/check-room": {
			Enabled: true,
			TTL:     renderCacheTTLHalfDay,
		},
		"/api/pjsk/sk/csb": {
			Enabled: true,
			TTL:     renderCacheTTLHalfDay,
		},
		"/api/pjsk/sk/speed": {
			Enabled: true,
			TTL:     renderCacheTTLHalfDay,
		},
		"/api/pjsk/sk/player-trace": {
			Enabled: true,
			TTL:     renderCacheTTLHalfDay,
		},
		"/api/pjsk/sk/rank-trace": {
			Enabled: true,
			TTL:     renderCacheTTLHalfDay,
		},
		"/api/pjsk/sk/winrate": {
			Enabled:          true,
			TTL:              skRenderCacheBucketJPAndCN,
			BucketFieldNames: renderCacheBucketSet(skRenderCacheBucketJPAndCN, "dt", "updated_at", "event_aggregate_at"),
		},
		"/api/pjsk/chart": {
			Enabled: true,
			TTL:     renderCacheTTLSevenDay,
		},
	}
)

func resolveRenderCacheRule(endpointPath string) renderCacheRule {
	if _, disabled := renderCacheDisabledEndpoints[strings.TrimSpace(endpointPath)]; disabled {
		return renderCacheRule{Enabled: false}
	}
	rule := cloneRenderCacheRule(defaultRenderCacheRule)
	if specific, ok := renderCacheRules[strings.TrimSpace(endpointPath)]; ok {
		rule = mergeRenderCacheRule(rule, specific)
	}
	if !rule.Enabled {
		rule.Enabled = true
	}
	return rule
}

func cloneRenderCacheRule(rule renderCacheRule) renderCacheRule {
	return renderCacheRule{
		Enabled:          rule.Enabled,
		TTL:              rule.TTL,
		Infinite:         rule.Infinite,
		IgnoreFieldNames: cloneRenderCacheStringSet(rule.IgnoreFieldNames),
		IgnorePaths:      cloneRenderCacheStringSet(rule.IgnorePaths),
		BucketFieldNames: cloneRenderCacheBucketMap(rule.BucketFieldNames),
		BucketPaths:      cloneRenderCacheBucketMap(rule.BucketPaths),
	}
}

func mergeRenderCacheRule(base renderCacheRule, override renderCacheRule) renderCacheRule {
	merged := cloneRenderCacheRule(base)
	if override.Enabled {
		merged.Enabled = true
	}
	if override.Infinite {
		merged.Infinite = true
		merged.TTL = 0
	}
	if override.TTL > 0 {
		merged.TTL = override.TTL
		merged.Infinite = false
	}
	for key := range override.IgnoreFieldNames {
		merged.IgnoreFieldNames[key] = struct{}{}
	}
	for key := range override.IgnorePaths {
		merged.IgnorePaths[key] = struct{}{}
	}
	for key, bucket := range override.BucketFieldNames {
		merged.BucketFieldNames[key] = bucket
		delete(merged.IgnoreFieldNames, key)
	}
	for key, bucket := range override.BucketPaths {
		merged.BucketPaths[key] = bucket
		delete(merged.IgnorePaths, key)
	}
	return merged
}

func cloneRenderCacheStringSet(input map[string]struct{}) map[string]struct{} {
	if len(input) == 0 {
		return map[string]struct{}{}
	}
	cloned := make(map[string]struct{}, len(input))
	for key := range input {
		cloned[key] = struct{}{}
	}
	return cloned
}

func cloneRenderCacheBucketMap(input map[string]time.Duration) map[string]time.Duration {
	if len(input) == 0 {
		return map[string]time.Duration{}
	}
	cloned := make(map[string]time.Duration, len(input))
	for key, value := range input {
		cloned[key] = value
	}
	return cloned
}

func renderCacheStringSet(values ...string) map[string]struct{} {
	set := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		set[value] = struct{}{}
	}
	return set
}

func renderCacheBucketSet(bucket time.Duration, values ...string) map[string]time.Duration {
	set := make(map[string]time.Duration, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		set[value] = bucket
	}
	return set
}

func sanitizeRenderCachePayload(endpointPath string, payload any) renderCacheRule {
	rule := adjustRenderCacheRuleForPayload(endpointPath, payload, resolveRenderCacheRule(endpointPath))
	if !rule.Enabled {
		return rule
	}
	var path [16]string
	normalizeRenderCacheNode(payload, path[:0], rule)
	return rule
}

func adjustRenderCacheRuleForPayload(endpointPath string, payload any, rule renderCacheRule) renderCacheRule {
	if ttl, ok := resolveRenderCacheWindowTTL(endpointPath, payload); ok {
		rule.TTL = ttl
		rule.Infinite = false
	}

	if !strings.HasPrefix(strings.TrimSpace(endpointPath), "/api/pjsk/sk/") {
		return rule
	}

	bucket := resolveSKRenderCacheBucket(payload)
	if bucket <= 0 {
		return rule
	}

	if rule.TTL > 0 && (len(rule.BucketFieldNames) > 0 || len(rule.BucketPaths) > 0) {
		rule.TTL = bucket
	}
	for key := range rule.BucketFieldNames {
		rule.BucketFieldNames[key] = bucket
	}
	for key := range rule.BucketPaths {
		rule.BucketPaths[key] = bucket
	}
	return rule
}

func resolveRenderCacheWindowTTL(endpointPath string, payload any) (time.Duration, bool) {
	switch strings.TrimSpace(endpointPath) {
	case "/api/pjsk/event/list":
		root := mapAt(payload)
		if root == nil {
			return 0, false
		}
		return resolveEventListPhaseCacheTTL(root)
	case "/api/pjsk/misc/chara-birthday":
		root := mapAt(payload)
		if root == nil {
			return 0, false
		}
		return resolveBirthdayDayBoundaryCacheTTL(root)
	case "/api/pjsk/vlive/list":
		root := mapAt(payload)
		if root == nil {
			return 0, false
		}
		return resolveVirtualLiveWindowCacheTTL(root)
	}
	return 0, false
}

func resolveVirtualLiveWindowCacheTTL(root map[string]any) (time.Duration, bool) {
	nowMs := renderCacheNowMillis(root)
	if nowMs <= 0 {
		return 0, false
	}
	maxEnd := int64(0)
	for _, item := range sliceAt(root, "lives") {
		endMs, ok := renderCacheMillis(valueAt(item, "end_at"))
		if ok && endMs > maxEnd {
			maxEnd = endMs
		}
	}
	if maxEnd <= 0 {
		return 0, false
	}
	return clampRenderCacheWindowTTL(maxEnd - nowMs), true
}

func resolveEventListPhaseCacheTTL(root map[string]any) (time.Duration, bool) {
	nowMs := renderCacheNowMillis(root)
	if nowMs <= 0 {
		return 0, false
	}
	nextBoundaryMs := int64(0)
	for _, item := range sliceAt(root, "event_info") {
		for _, field := range []string{"start_at", "end_at"} {
			boundaryMs, ok := renderCacheMillis(valueAt(item, field))
			if !ok || boundaryMs <= nowMs {
				continue
			}
			if nextBoundaryMs == 0 || boundaryMs < nextBoundaryMs {
				nextBoundaryMs = boundaryMs
			}
		}
	}
	if nextBoundaryMs <= 0 {
		return 0, false
	}
	return clampEventListPhaseCacheTTL(nextBoundaryMs - nowMs), true
}

func resolveBirthdayDayBoundaryCacheTTL(root map[string]any) (time.Duration, bool) {
	nowMs := renderCacheNowMillis(root)
	if nowMs <= 0 {
		return 0, false
	}
	loc, _ := displaytime.LoadLocation(scalarString(root["timezone"]))
	now := time.UnixMilli(nowMs).In(loc)
	nextDay := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, loc)
	return clampBirthdayDayBoundaryCacheTTL(nextDay.Sub(now)), true
}

func renderCacheNowMillis(root map[string]any) int64 {
	if root == nil {
		return 0
	}
	if dt, ok := renderCacheMillis(root["dt"]); ok && dt > 0 {
		return dt
	}
	return time.Now().UnixMilli()
}

func renderCacheMillis(value any) (int64, bool) {
	switch typed := value.(type) {
	case nil:
		return 0, false
	case int64:
		return positiveRenderCacheMillis(typed)
	case int:
		return positiveRenderCacheMillis(int64(typed))
	case float64:
		return positiveRenderCacheMillis(int64(typed))
	case float32:
		return positiveRenderCacheMillis(int64(typed))
	case json.Number:
		return parsePositiveRenderCacheMillis(string(typed))
	case string:
		return parsePositiveRenderCacheMillis(typed)
	}
	return 0, false
}

func positiveRenderCacheMillis(value int64) (int64, bool) {
	if value <= 0 {
		return 0, false
	}
	return value, true
}

func parsePositiveRenderCacheMillis(value string) (int64, bool) {
	text := strings.TrimSpace(value)
	if text == "" {
		return 0, false
	}
	parsed, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return 0, false
	}
	return positiveRenderCacheMillis(parsed)
}

func clampRenderCacheWindowTTL(remainingMs int64) time.Duration {
	ttl := time.Duration(remainingMs)*time.Millisecond + renderCacheWindowTTLBuffer
	if ttl < renderCacheWindowTTLMin {
		return renderCacheWindowTTLMin
	}
	if ttl > renderCacheWindowTTLMax {
		return renderCacheWindowTTLMax
	}
	return ttl
}

func clampEventListPhaseCacheTTL(remainingMs int64) time.Duration {
	ttl := time.Duration(remainingMs) * time.Millisecond
	if ttl < renderCacheEventListPhaseTTLMin {
		return renderCacheEventListPhaseTTLMin
	}
	if ttl > renderCacheEventListPhaseTTLMax {
		return renderCacheEventListPhaseTTLMax
	}
	return ttl
}

func clampBirthdayDayBoundaryCacheTTL(ttl time.Duration) time.Duration {
	if ttl < renderCacheBirthdayTTLMin {
		return renderCacheBirthdayTTLMin
	}
	if ttl > renderCacheTTLOneDay {
		return renderCacheTTLOneDay
	}
	return ttl
}

func resolveSKRenderCacheBucket(payload any) time.Duration {
	switch strings.ToUpper(strings.TrimSpace(extractRenderCacheRegion(payload))) {
	case "TW":
		return skRenderCacheBucketTW
	case "KR", "EN":
		return skRenderCacheBucketENAndKR
	case "JP", "CN":
		return skRenderCacheBucketJPAndCN
	default:
		return skRenderCacheBucketJPAndCN
	}
}

func extractRenderCacheRegion(payload any) string {
	root := mapAt(payload)
	if root == nil {
		return ""
	}
	return scalarString(root["region"])
}

func normalizeRenderCacheNode(node any, path []string, rule renderCacheRule) any {
	switch value := node.(type) {
	case map[string]any:
		for key, child := range value {
			childPath := append(path, key)
			if shouldIgnoreRenderCachePath(rule, childPath) {
				delete(value, key)
				continue
			}
			value[key] = normalizeRenderCacheNode(child, childPath, rule)
		}
		return value
	case []any:
		for idx, child := range value {
			value[idx] = normalizeRenderCacheNode(child, append(path, "*"), rule)
		}
		return value
	default:
		if bucket := renderCacheBucketFor(rule, path); bucket > 0 {
			if bucketed, ok := bucketRenderCacheValue(value, bucket); ok {
				return bucketed
			}
		}
		return value
	}
}

func shouldIgnoreRenderCachePath(rule renderCacheRule, path []string) bool {
	if len(rule.BucketPaths) > 0 || len(rule.IgnorePaths) > 0 {
		pathKey := renderCachePathKey(path)
		if _, ok := rule.BucketPaths[pathKey]; ok {
			return false
		}
		if _, ok := rule.IgnorePaths[pathKey]; ok {
			return true
		}
	}
	fieldName := renderCacheFieldName(path)
	if _, ok := rule.BucketFieldNames[fieldName]; ok {
		return false
	}
	_, ok := rule.IgnoreFieldNames[fieldName]
	return ok
}

func renderCacheBucketFor(rule renderCacheRule, path []string) time.Duration {
	if len(rule.BucketPaths) > 0 {
		if bucket, ok := rule.BucketPaths[renderCachePathKey(path)]; ok {
			return bucket
		}
	}
	return rule.BucketFieldNames[renderCacheFieldName(path)]
}

func renderCachePathKey(path []string) string {
	if len(path) == 0 {
		return ""
	}
	return strings.Join(path, ".")
}

func renderCacheFieldName(path []string) string {
	for idx := len(path) - 1; idx >= 0; idx-- {
		if path[idx] != "*" {
			return path[idx]
		}
	}
	return ""
}

func bucketRenderCacheValue(value any, bucket time.Duration) (any, bool) {
	if bucket <= 0 {
		return nil, false
	}

	normalized := normalizeDrawingUpdateTime(value, 0)
	if normalized <= 0 {
		return nil, false
	}

	bucketMs := bucket.Milliseconds()
	if bucketMs <= 0 {
		return nil, false
	}

	bucketed := (normalized / bucketMs) * bucketMs
	switch value.(type) {
	case string:
		return strconv.FormatInt(bucketed, 10), true
	default:
		return bucketed, true
	}
}
