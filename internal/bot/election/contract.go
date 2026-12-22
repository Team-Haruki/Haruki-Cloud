package election

import (
	"fmt"
	"strings"
	"time"
)

// ContractParts returns the Redis-facing parts of the election and request
// guard contract (script hashes, key shapes, hash-identity version, TTLs)
// under stable labels. The bot transport package merges in its replay parts
// and pins the fingerprint of the whole set: two Cloud generations share one
// Redis during the dual-run, so none of these may change until cut-over.
func ContractParts() map[string]string {
	return map[string]string{
		"script.request_guard.acquire":    acquireRequestGuardScript.Hash(),
		"script.request_guard.complete":   completeRequestGuardScript.Hash(),
		"script.election.join":            joinResponseElectionScript.Hash(),
		"script.election.publish":         publishResponseElectionScript.Hash(),
		"script.election.abort":           abortResponseElectionScript.Hash(),
		"script.election.decide":          decideResponseElectionScript.Hash(),
		"script.election.leave":           leaveResponseElectionScript.Hash(),
		"key.dedup":                       dedupKey(Request{}),
		"key.ratelimit.prefix":            strings.SplitAfter(rateLimitKey(Request{}), ":ratelimit:")[0],
		"key.election.prefix":             responseElectionRedisKeyPrefix,
		"key.election.state":              responseElectionStateKey("ID"),
		"key.election.candidates":         responseElectionCandidatesKey("ID"),
		"key.election.roster":             rosterKey("qq", "group"),
		"identity.empty_request":          responseElectionIdentity(Request{}),
		"ttl.dedup_in_flight":             dedupInFlightTTL.String(),
		"ttl.rate_limit":                  rateLimitTTL.String(),
		"ttl.election.result":             responseElectionResultTTL.String(),
		"ttl.election.completed":          responseElectionCompletedTTL.String(),
		"ttl.election.state":              responseElectionStateTTL.String(),
		"ttl.election.event_time_skew":    responseElectionEventTimeSkewMax.String(),
		"ttl.election.default_window":     defaultResponseElectionWindow.String(),
		"ttl.roster":                      rosterTTL.String(),
		"roster.miss_threshold":           fmt.Sprint(rosterMissThreshold),
		"roster.miss_field_prefix":        rosterMissFieldPrefix,
		"election.winner_claim":           responseElectionWinnerClaim.String(),
		"election.publish_budget":         responseElectionPublishBudget.String(),
		"election.post_close_grace_hint":  (3 * time.Second).String(), // ARGV[7] of join = rateLimitTTL
		"election.completed_keep_is_long": fmt.Sprint(responseElectionCompletedTTL > rateLimitTTL),
	}
}
