package election

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/utils/logger"

	"github.com/redis/go-redis/v9"
	"github.com/shamaton/msgpack/v3"
)

const (
	defaultResponseElectionWindow = 200 * time.Millisecond
	responseElectionPollInterval  = 25 * time.Millisecond
	responseElectionRedisTimeout  = 500 * time.Millisecond
	responseElectionResultTTL     = 30 * time.Second
	// responseElectionCompletedTTL is how long a consumed election that carries
	// a platform event time is retained. Late deliveries of the same event are
	// rejected by event-time generation compare for this whole window; a user
	// re-send carries a newer event time and tears the state down immediately,
	// so — unlike the legacy content-only dedup — a long window cannot swallow
	// legitimate repeats. Elections without an event time keep the short
	// rateLimitTTL retention instead.
	responseElectionCompletedTTL = 120 * time.Second
	// responseElectionEventTimeSkewMax bounds how far a reported event time may
	// deviate from server time before it is distrusted and treated as absent: a
	// client with a broken clock source must not poison group dedup.
	responseElectionEventTimeSkewMax = 10 * time.Minute
	responseElectionStateTTL         = dedupInFlightTTL + responseElectionResultTTL
	responseElectionPublishBudget    = 3 * time.Second
	responseElectionMaxAttempts      = 3
	responseElectionRetryDelay       = 25 * time.Millisecond
	responseElectionWinnerClaim      = time.Second
	responseElectionCloseTimeout     = 5 * time.Second
)

const (
	// responseElectionPollBackoffMax caps a waiter's exponential decide
	// backoff, as a multiple of the poll interval (25 ms -> 100 ms). Waiters in
	// the publishing or consuming process are woken locally; the backoff only
	// bounds how late a candidate in another process notices a state change.
	responseElectionPollBackoffMax = 4
	// responseElectionExecutorFallbackPolls is the executor's decide interval,
	// as a multiple of the poll interval (25 ms -> 250 ms), between the end of
	// the window and its own publish. Before that publish decide can only
	// report "pending" to the executor (ready is 0, so neither a winner nor a
	// no-winner close is possible, and abort is owner-only) unless the state
	// key itself disappears (TTL expiry under a hung command, eviction); the
	// slow fallback poll keeps that outcome reachable.
	responseElectionExecutorFallbackPolls = 10
)

var (
	responseElectionLogger        = logger.NewLoggerFromGlobal("ResponseElection")
	responseElectionFailureLogger = logger.NewLoggerWithCommandWriter("ResponseElection", "WARN")
	errResponseElectionAborted    = errors.New("response election publication aborted")
	errResponseElectionUnknown    = errors.New("response election publication state unknown")
)

var joinResponseElectionScript = redis.NewScript(`
local time_parts = redis.call("TIME")
local now_ms = (tonumber(time_parts[1]) * 1000) + math.floor(tonumber(time_parts[2]) / 1000)
local my_et = tonumber(ARGV[6] or "0")

local function create_election()
    if redis.call("EXISTS", KEYS[3]) ~= 0 then
        return {0, 0}
    end
    if not redis.call("SET", KEYS[4], ARGV[1], "PX", ARGV[4], "NX") then
        return {0, 0}
    end

    -- ARGV[5] is the roster-informed expected candidate count (0 = unknown).
    -- A single expected candidate needs no window: the creator is the only
    -- bot that will ever observe this event, so it can respond immediately.
    local window_ms = tonumber(ARGV[3])
    if tonumber(ARGV[5] or "0") == 1 then
        window_ms = 0
    end
    local deadline_ms = now_ms + window_ms
    redis.call("HSET", KEYS[1],
        "owner", ARGV[1],
        "executor_bot", ARGV[2],
        "seed", ARGV[1],
        "deadline_ms", deadline_ms,
        "event_time", my_et,
        "ready", "0",
        "closed", "0",
        "consumed", "0")
    redis.call("HSET", KEYS[2], ARGV[2], ARGV[1])
    redis.call("PEXPIRE", KEYS[1], ARGV[4])
    redis.call("PEXPIRE", KEYS[2], ARGV[4])
    return {1, window_ms}
end

if redis.call("EXISTS", KEYS[1]) == 0 then
    return create_election()
end

-- A closed election from an OLDER event generation is history, not a
-- duplicate: the platform event timestamp is identical across every bot
-- observing one message, so a strictly newer timestamp proves the user sent
-- the command again. Elections without an event time (legacy clients) fall
-- back to a short post-close grace, matching the pre-generation behavior.
if redis.call("HGET", KEYS[1], "closed") == "1" then
    local stored_et = tonumber(redis.call("HGET", KEYS[1], "event_time") or "0")
    local closed_at = tonumber(redis.call("HGET", KEYS[1], "closed_at_ms") or "0")
    local grace_over = closed_at == 0 or (now_ms - closed_at) >= tonumber(ARGV[7] or "3000")
    local new_generation
    if my_et > 0 and stored_et > 0 then
        new_generation = my_et > stored_et
    else
        new_generation = grace_over
    end
    if not new_generation then
        return {0, 0}
    end
    if redis.call("EXISTS", KEYS[3]) ~= 0 then
        return {0, 0}
    end
    redis.call("DEL", KEYS[1], KEYS[2])
    return create_election()
end

local deadline_ms = tonumber(redis.call("HGET", KEYS[1], "deadline_ms") or "0")
local existing_token = redis.call("HGET", KEYS[2], ARGV[2])
if existing_token then
    if existing_token ~= ARGV[1] then
        return {0, math.max(0, deadline_ms - now_ms)}
    end
    if redis.call("HGET", KEYS[1], "owner") == ARGV[1] then
        return {1, math.max(0, deadline_ms - now_ms)}
    end
    return {2, math.max(0, deadline_ms - now_ms)}
end
if now_ms >= deadline_ms then
    return {0, 0}
end
-- A creator without an event time may be joined by an updated client that has
-- one: adopt it so this election's completed state gains the long retention.
if my_et > 0 and tonumber(redis.call("HGET", KEYS[1], "event_time") or "0") == 0 then
    redis.call("HSET", KEYS[1], "event_time", my_et)
end
redis.call("HSET", KEYS[2], ARGV[2], ARGV[1])
return {2, deadline_ms - now_ms}
`)

var publishResponseElectionScript = redis.NewScript(`
if redis.call("HGET", KEYS[1], "owner") ~= ARGV[1] then
    return 0
end
if redis.call("HGET", KEYS[1], "ready") == "1" then
    return 1
end
if redis.call("HGET", KEYS[1], "closed") == "1" then
    return 0
end

redis.call("HSET", KEYS[1],
    "ready", "1",
    "force_executor", ARGV[2],
    "result", ARGV[3],
    "result_serialize_nanos", ARGV[5])
redis.call("PEXPIRE", KEYS[1], ARGV[4])
redis.call("PEXPIRE", KEYS[2], ARGV[4])
redis.call("PEXPIRE", KEYS[3], ARGV[4])
return 1
`)

var abortResponseElectionScript = redis.NewScript(`
if redis.call("HGET", KEYS[1], "owner") ~= ARGV[1] then
    return 0
end
if redis.call("HGET", KEYS[1], "ready") == "1" then
    return 2
end
if redis.call("HGET", KEYS[1], "closed") ~= "1" then
    local time_parts = redis.call("TIME")
    local now_ms = (tonumber(time_parts[1]) * 1000) + math.floor(tonumber(time_parts[2]) / 1000)
    -- Aborted elections keep the short retention (ARGV[3]) on purpose: a late
    -- duplicate re-executing is the recovery path for a lost publish.
    redis.call("HSET", KEYS[1], "closed", "1", "aborted", "1", "closed_at_ms", now_ms)
    redis.call("HDEL", KEYS[1], "result")
    redis.call("SET", KEYS[3], "1", "PX", ARGV[2])
    if redis.call("GET", KEYS[4]) == ARGV[1] then
        redis.call("DEL", KEYS[4])
    end
    redis.call("PEXPIRE", KEYS[1], ARGV[3])
    redis.call("PEXPIRE", KEYS[2], ARGV[3])
end
return 1
`)

var decideResponseElectionScript = redis.NewScript(`
if redis.call("EXISTS", KEYS[1]) == 0 then
    return {-1}
end
local function release_legacy_lock()
    local owner = redis.call("HGET", KEYS[1], "owner")
    if owner and redis.call("GET", KEYS[4]) == owner then
        redis.call("DEL", KEYS[4])
    end
end
if redis.call("HGET", KEYS[1], "closed") == "1" then
    if redis.call("HGET", KEYS[1], "consumed_token") == ARGV[1] and
       redis.call("HGET", KEYS[1], "consumed_bot") == ARGV[2] then
        local consumed_result = redis.call("HGET", KEYS[1], "result")
        if consumed_result then
            return {1, consumed_result, redis.call("HGET", KEYS[1], "result_serialize_nanos") or "0"}
        end
    end
    return {0}
end

local time_parts = redis.call("TIME")
local now_ms = (tonumber(time_parts[1]) * 1000) + math.floor(tonumber(time_parts[2]) / 1000)
local deadline_ms = tonumber(redis.call("HGET", KEYS[1], "deadline_ms") or "0")
if now_ms < deadline_ms or redis.call("HGET", KEYS[1], "ready") ~= "1" then
    return {2}
end

local winner_bot = redis.call("HGET", KEYS[1], "winner_bot")
local winner_token = redis.call("HGET", KEYS[1], "winner_token")
if winner_token then
    local claim_deadline_ms = tonumber(redis.call("HGET", KEYS[1], "winner_claim_deadline_ms") or "0")
    if claim_deadline_ms > 0 and now_ms >= claim_deadline_ms then
        redis.call("HDEL", KEYS[2], winner_bot)
        redis.call("HDEL", KEYS[1], "winner_bot", "winner_token", "winner_claim_deadline_ms")
        winner_bot = nil
        winner_token = nil
    end
end
if not winner_token then
    if redis.call("HGET", KEYS[1], "force_executor") == "1" then
        winner_bot = redis.call("HGET", KEYS[1], "executor_bot")
        winner_token = redis.call("HGET", KEYS[2], winner_bot)
    else
        local seed = redis.call("HGET", KEYS[1], "seed") or ""
        local candidates = redis.call("HGETALL", KEYS[2])
        local best_score = nil
        for index = 1, #candidates, 2 do
            local candidate_bot = candidates[index]
            local candidate_token = candidates[index + 1]
            local score = redis.sha1hex(seed .. "|" .. candidate_bot)
            if not best_score or score < best_score or (score == best_score and candidate_bot < winner_bot) then
                best_score = score
                winner_bot = candidate_bot
                winner_token = candidate_token
            end
        end
    end

    if not winner_token then
        -- No candidate claimed the result: close with the SHORT retention so a
        -- late duplicate can re-execute and the user still gets an answer.
        redis.call("HSET", KEYS[1], "closed", "1", "closed_at_ms", now_ms)
        redis.call("SET", KEYS[3], "1", "PX", ARGV[3])
        release_legacy_lock()
        redis.call("PEXPIRE", KEYS[1], ARGV[4])
        redis.call("PEXPIRE", KEYS[2], ARGV[4])
        return {0}
    end
    redis.call("HSET", KEYS[1],
        "winner_bot", winner_bot,
        "winner_token", winner_token,
        "winner_claim_deadline_ms", now_ms + tonumber(ARGV[5]))
end

if winner_token ~= ARGV[1] or winner_bot ~= ARGV[2] then
    return {2}
end

local result = redis.call("HGET", KEYS[1], "result")
if not result then
    return {2}
end
redis.call("HSET", KEYS[1],
    "consumed", "1",
    "consumed_bot", ARGV[2],
    "consumed_token", ARGV[1],
    "closed", "1",
    "closed_at_ms", now_ms)
redis.call("SET", KEYS[3], "1", "PX", ARGV[3])
release_legacy_lock()
-- Elections carrying a platform event time keep their consumed state for the
-- long retention window: any later delivery of the same event is rejected by
-- generation compare, while a genuine re-send carries a newer event time and
-- tears this state down. Legacy elections keep the short window so repeated
-- commands from old clients are not swallowed.
local keep_ms = ARGV[4]
if tonumber(redis.call("HGET", KEYS[1], "event_time") or "0") > 0 then
    keep_ms = ARGV[6]
end
redis.call("PEXPIRE", KEYS[1], keep_ms)
redis.call("PEXPIRE", KEYS[2], keep_ms)
-- Snapshot the joined candidate set atomically at consumption time so the
-- winner can reconcile the group roster without racing follower cleanup.
local joined = {}
local candidate_fields = redis.call("HGETALL", KEYS[2])
for index = 1, #candidate_fields, 2 do
    joined[#joined + 1] = candidate_fields[index]
end
return {1, result, redis.call("HGET", KEYS[1], "result_serialize_nanos") or "0", table.concat(joined, ",")}
`)

var leaveResponseElectionScript = redis.NewScript(`
if redis.call("HGET", KEYS[2], ARGV[1]) ~= ARGV[2] then
    return 0
end
redis.call("HDEL", KEYS[2], ARGV[1])
if redis.call("HGET", KEYS[1], "closed") ~= "1" and
   redis.call("HGET", KEYS[1], "winner_token") == ARGV[2] then
    redis.call("HDEL", KEYS[1], "winner_bot", "winner_token", "winner_claim_deadline_ms")
end
return 1
`)

type responseElectionRole uint8

const (
	responseElectionRejected responseElectionRole = iota
	responseElectionExecutor
	responseElectionFollower
	responseElectionDirect
)

type responseElectionLease struct {
	role          responseElectionRole
	stateKey      string
	candidatesKey string
	rateKey       string
	legacyLockKey string
	token         string
	botID         string
	deadline      time.Time
	// expectedCandidates is the roster-informed candidate count passed to the
	// join script (0 = roster unknown); windowSkipped reports whether the
	// single-candidate fast path zeroed the window for this election.
	expectedCandidates int
	windowSkipped      bool
}

// GuardElection preserves the existing first-arrival behavior
// when response election is explicitly disabled. The legacy guard still owns
// event deduplication and the post-response cooldown in that mode.
type GuardElection struct {
	guard RequestGuard
	opts  Options
}

// NewGuardElection returns the election used when response election is
// disabled: the request guard admits the first arrival, which executes
// directly.
func NewGuardElection(guard RequestGuard, opts Options) *GuardElection {
	return &GuardElection{guard: guard, opts: opts}
}

// Options returns the execution options the election was built with.
func (e *GuardElection) Options() Options {
	if e == nil {
		return Options{}
	}
	return e.opts
}

// Coordinate executes request when the guard admits it.
func (e *GuardElection) Coordinate(
	ctx context.Context,
	request Request,
	execute func(context.Context) Result,
) Decision {
	if execute == nil {
		return Decision{reason: "missing_executor"}
	}
	lease := AcquireGuard(ctx, e.guard, request)
	if !lease.Proceed {
		return Decision{reason: "guard_rejected"}
	}
	defer MarkGuardComplete(ctx, e.guard, request, lease)
	return Decision{
		visible: true,
		result:  executeSharedCommandWithTrace(ctx, execute, time.Now, e.opts),
		reason:  "guard_selected",
	}
}

// Close is a no-op.
func (*GuardElection) Close() {
	// The legacy request guard owns no background workers or other resources.
}

// Coordinator is the Redis-backed response election: every bot that observes
// the same command delivery joins one election, one candidate executes, and
// exactly one candidate answers the user.
type Coordinator struct {
	redis        *redis.Client
	window       time.Duration
	roster       *Roster
	worker       context.Context
	cancel       context.CancelFunc
	workers      sync.WaitGroup
	workersMu    sync.Mutex
	closing      bool
	closeOnce    sync.Once
	shutdownDone chan struct{}
	now          func() time.Time
	after        func(time.Duration) <-chan time.Time
	pollInterval time.Duration
	wakeups      *electionWakeups
	opts         Options
}

// NewCoordinator returns the Redis-backed response election, or nil when
// client is nil or window < 0 (election disabled). opts configures command
// execution: the composition root enables LogPanicStack outside the
// production profile and supplies the transport's panic envelope.
func NewCoordinator(parent context.Context, client *redis.Client, window time.Duration, opts Options) *Coordinator {
	if client == nil || window < 0 {
		return nil
	}
	if parent == nil {
		parent = context.Background()
	}
	if window == 0 {
		window = defaultResponseElectionWindow
	}
	if window < time.Millisecond {
		window = time.Millisecond
	}
	worker, cancel := context.WithCancel(parent)
	return &Coordinator{
		redis:        client,
		window:       window,
		worker:       worker,
		cancel:       cancel,
		shutdownDone: make(chan struct{}),
		now:          time.Now,
		after:        time.After,
		pollInterval: responseElectionPollInterval,
		wakeups:      newElectionWakeups(),
		opts:         opts,
	}
}

// WithRoster enables the learned per-group roster fast path. Nil-safe on both
// sides so the roster remains an optional, config-gated dependency.
func (c *Coordinator) WithRoster(roster *Roster) *Coordinator {
	if c == nil {
		return nil
	}
	c.roster = roster
	return c
}

// Window is the candidate window of the election.
func (c *Coordinator) Window() time.Duration {
	if c == nil {
		return 0
	}
	return c.window
}

// RosterEnabled reports whether the learned per-group roster is in use.
func (c *Coordinator) RosterEnabled() bool {
	return c != nil && c.roster != nil
}

// Options returns the execution options the coordinator was built with.
func (c *Coordinator) Options() Options {
	if c == nil {
		return Options{}
	}
	return c.opts
}

// Coordinate runs execute through coordinator, or directly when coordinator
// is nil (no Redis: unit tests). A typed-nil *Coordinator counts as nil, so
// its direct path also uses direct and answers a panic with the transport's
// envelope. direct configures that direct execution; callers leave its
// LogPanicStack unset, so the panic log omits the stack.
func Coordinate(
	ctx context.Context,
	coordinator Election,
	request Request,
	execute func(context.Context) Result,
	direct Options,
) Decision {
	if execute == nil {
		return Decision{reason: "missing_executor"}
	}
	if typed, ok := coordinator.(*Coordinator); ok && typed == nil {
		coordinator = nil
	}
	if coordinator == nil {
		return Decision{
			visible: true,
			result:  executeSharedCommandWithTrace(ctx, execute, time.Now, direct),
			reason:  "direct",
		}
	}
	return coordinator.Coordinate(ctx, request, execute)
}

// Coordinate joins the election for request and returns whether this
// delivery answers the user. It runs execute only on the executor.
//
// A nil receiver executes directly with zero Options: a panicking command
// then yields an error Result without a response body. Transport callers
// must go through the package-level Coordinate, which routes a nil
// coordinator to its direct Options (the panic envelope) instead.
func (c *Coordinator) Coordinate(
	ctx context.Context,
	request Request,
	execute func(context.Context) Result,
) Decision {
	if execute == nil {
		return Decision{reason: "missing_executor"}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if c == nil || c.redis == nil {
		return Decision{
			visible: true,
			result:  executeSharedCommandWithTrace(ctx, execute, time.Now, c.Options()),
			reason:  "direct",
		}
	}
	if ctx.Err() != nil || c.worker.Err() != nil {
		return Decision{reason: "canceled"}
	}

	lease, err := c.join(ctx, request)
	if err != nil {
		if ctx.Err() != nil || c.worker.Err() != nil {
			return Decision{reason: "canceled"}
		}
		responseElectionFailureLogger.Warn("response election admission failed open",
			"event", "response_election_join",
			"outcome", "error",
			"error_type", fmt.Sprintf("%T", err),
		)
		return Decision{
			visible: true,
			result:  executeSharedCommandWithTrace(ctx, execute, c.now, c.opts),
			reason:  "admission_fail_open",
		}
	}
	if lease.role == responseElectionRejected {
		return Decision{reason: "rejected"}
	}
	if lease.role == responseElectionDirect {
		return Decision{
			visible: true,
			result:  executeSharedCommandWithTrace(ctx, execute, c.now, c.opts),
			reason:  "direct",
		}
	}
	defer c.leave(lease)

	var executorResult <-chan responseElectionExecutorResult
	if lease.role == responseElectionExecutor {
		executorResult = c.startExecutor(ctx, lease, execute)
	}
	decision := c.await(ctx, lease, executorResult)
	decision.expectedCandidates = lease.expectedCandidates
	decision.windowSkipped = lease.windowSkipped
	if decision.reason == "selected" && !lease.windowSkipped && len(decision.joinedBots) > 0 {
		// Only full-window elections carry demotion evidence: an absent roster
		// member had the whole window to join and did not. The joined set was
		// snapshotted atomically at consumption, so follower cleanup cannot
		// race it. Zero-window elections skip reconciliation entirely, and so
		// do consumed-replay decides (retry after a committed-but-lost reply):
		// those return no snapshot, and a genuine fresh consume always
		// includes at least the winner itself, so an empty joined set proves
		// a replay whose reconciliation evidence is unreliable.
		c.roster.reconcile(
			c.worker,
			request.Platform,
			request.PlatformGroupID,
			decision.joinedBots,
			lease.botID,
		)
	}
	return decision
}

type responseElectionExecutorResult struct {
	result Result
	err    error
}

// Execution ownership is intentionally not transferred before a result is
// published: some commands mutate bindings or settings, so replaying after an
// executor crash would trade a bounded lease wait for duplicate side effects.
// Only response consumption is re-elected because it is read-only.
func (c *Coordinator) startExecutor(
	parent context.Context,
	lease responseElectionLease,
	execute func(context.Context) Result,
) <-chan responseElectionExecutorResult {
	completed := make(chan responseElectionExecutorResult, 1)
	c.workersMu.Lock()
	if c.closing {
		c.workersMu.Unlock()
		completed <- responseElectionExecutorResult{err: context.Canceled}
		close(completed)
		return completed
	}
	c.workers.Add(1)
	c.workersMu.Unlock()
	go func() {
		defer c.workers.Done()
		detached := logger.DetachedContext(parent)
		executionCtx, cancel := context.WithTimeout(detached, dedupInFlightTTL)
		stopWorkerCancel := context.AfterFunc(c.worker, cancel)
		defer func() {
			stopWorkerCancel()
			cancel()
		}()
		result := executeSharedCommandWithTrace(executionCtx, execute, c.now, c.opts)
		publishCtx, cancelPublish := context.WithTimeout(detached, responseElectionPublishBudget)
		stopPublishOnShutdown := context.AfterFunc(c.worker, cancelPublish)
		err := c.publish(publishCtx, lease, result)
		stopPublishOnShutdown()
		cancelPublish()
		// Published or aborted, the election state just changed: wake this
		// process's followers instead of leaving them to their backoff poll.
		c.wakeups.notify(lease.stateKey)
		completed <- responseElectionExecutorResult{result: result, err: err}
		close(completed)
	}()
	return completed
}

// executeSharedCommandWithTrace keeps command phases out of the request's
// top-level phase trace. This is required not only for the normal shared-work
// path, but also for direct, disabled, and Redis fail-open execution where the
// command runs synchronously inside the response_election phase.
func executeSharedCommandWithTrace(
	ctx context.Context,
	execute func(context.Context) Result,
	now func() time.Time,
	opts Options,
) Result {
	if now == nil {
		now = time.Now
	}
	startedAt := now()
	executionCtx, trace := commandtrace.WithNewTrace(ctx)
	result := executeSharedCommandSafely(executionCtx, execute, opts)
	result.Operations = append(result.Operations, sharedCommandTraceOperations(trace.Snapshot())...)
	total := now().Sub(startedAt)
	result.Operations = append(result.Operations, Operation{
		Name:       "command.shared_total",
		Count:      1,
		TotalNanos: total.Nanoseconds(),
		MaxNanos:   total.Nanoseconds(),
	})
	return result
}

func executeSharedCommandSafely(ctx context.Context, execute func(context.Context) Result, opts Options) (result Result) {
	defer func() {
		if recovered := recover(); recovered != nil {
			commandtrace.SetErrorType(ctx, "panic")
			attrs := []any{
				"event", "response_election_execute",
				"outcome", "panic",
				"panic_type", fmt.Sprintf("%T", recovered),
			}
			if opts.LogPanicStack {
				attrs = append(attrs, "stack", string(debug.Stack()))
			}
			logger.ErrorContext(ctx, "shared command execution panicked", attrs...)
			result = opts.panicResult(ctx)
		}
	}()
	return execute(ctx)
}

func sharedCommandTraceOperations(snapshot commandtrace.Snapshot) []Operation {
	operations := make([]Operation, 0, len(snapshot.Phases)+len(snapshot.Operations))
	appendStats := func(prefix string, stats []commandtrace.Stats) {
		for _, stat := range stats {
			operations = append(operations, Operation{
				Name:       prefix + stat.Name,
				Count:      stat.Count,
				TotalNanos: stat.Total.Nanoseconds(),
				MaxNanos:   stat.Max.Nanoseconds(),
			})
		}
	}
	appendStats("command.shared.phase.", snapshot.Phases)
	appendStats("command.shared.operation.", snapshot.Operations)
	return operations
}

// MergeOperations merges the shared execution statistics of a result into
// the request trace of ctx.
func MergeOperations(ctx context.Context, operations []Operation) {
	stats := make([]commandtrace.Stats, 0, len(operations))
	for _, operation := range operations {
		stats = append(stats, commandtrace.Stats{
			Name:  operation.Name,
			Count: operation.Count,
			Total: time.Duration(operation.TotalNanos),
			Max:   time.Duration(operation.MaxNanos),
		})
	}
	commandtrace.MergeOperations(ctx, stats)
}

func (c *Coordinator) join(ctx context.Context, request Request) (responseElectionLease, error) {
	botID := strings.TrimSpace(request.BotID)
	if botID == "" {
		return responseElectionLease{role: responseElectionDirect}, nil
	}
	token, err := newRequestGuardToken()
	if err != nil {
		return responseElectionLease{role: responseElectionDirect}, nil
	}
	identity := responseElectionIdentity(request)
	stateKey := responseElectionStateKey(identity)
	candidatesKey := responseElectionCandidatesKey(identity)
	rateKey := rateLimitKey(request)
	legacyLockKey := dedupKey(request)
	expected := c.roster.expectedCandidates(c.worker, request.Platform, request.PlatformGroupID, botID)

	operationCtx, cancel := context.WithTimeout(ctx, responseElectionRedisTimeout)
	finishJoin := commandtrace.MeasureOperation(ctx, "response_election.redis_join")
	result, err := joinResponseElectionScript.Run(
		operationCtx,
		c.redis,
		[]string{stateKey, candidatesKey, rateKey, legacyLockKey},
		token,
		botID,
		c.window.Milliseconds(),
		c.inFlightTTL().Milliseconds(),
		expected,
		sanitizeEventTime(request.EventTime, c.now()),
		rateLimitTTL.Milliseconds(),
	).Slice()
	finishJoin()
	cancel()
	if err != nil {
		return responseElectionLease{}, err
	}
	// Every observed delivery proves this bot serves the group, including
	// late joins the election rejected — recording those is how a newly added
	// bot becomes part of the expected candidate set.
	c.roster.recordJoin(c.worker, request.Platform, request.PlatformGroupID, botID)
	if len(result) < 2 {
		return responseElectionLease{}, fmt.Errorf("unexpected response election join result")
	}
	status, err := responseElectionInt64(result[0])
	if err != nil {
		return responseElectionLease{}, err
	}
	remainingMS, err := responseElectionInt64(result[1])
	if err != nil {
		return responseElectionLease{}, err
	}
	lease := responseElectionLease{
		stateKey:           stateKey,
		candidatesKey:      candidatesKey,
		rateKey:            rateKey,
		legacyLockKey:      legacyLockKey,
		token:              token,
		botID:              botID,
		deadline:           c.now().Add(time.Duration(remainingMS) * time.Millisecond),
		expectedCandidates: expected,
		// windowSkipped must reflect the election's ACTUAL window, not this
		// joiner's local expectation: only the creator applies ARGV[5], so a
		// stale-roster follower joining a full-window election must not carry
		// the flag (it gates reconciliation and the rollout metric).
		windowSkipped: status == 1 && expected == 1 && remainingMS == 0,
	}
	switch status {
	case 1:
		lease.role = responseElectionExecutor
	case 2:
		lease.role = responseElectionFollower
	default:
		lease.role = responseElectionRejected
	}
	return lease, nil
}

func (c *Coordinator) publish(ctx context.Context, lease responseElectionLease, result Result) error {
	serializeStartedAt := time.Now()
	payload, err := msgpack.Marshal(result)
	serializeDuration := time.Since(serializeStartedAt)
	if err != nil {
		return c.reconcileFailedPublish(lease, err)
	}
	forceExecutor := "0"
	if result.ForceExecutor {
		forceExecutor = "1"
	}
	var lastErr error
	publishStartedAt := time.Now()
	attempts := 0

publishAttempts:
	for attempt := 1; attempt <= responseElectionMaxAttempts; attempt++ {
		attempts = attempt
		operationCtx, cancel := context.WithTimeout(ctx, responseElectionRedisTimeout)
		published, publishErr := publishResponseElectionScript.Run(
			operationCtx,
			c.redis,
			[]string{lease.stateKey, lease.candidatesKey, lease.legacyLockKey},
			lease.token,
			forceExecutor,
			payload,
			c.readyTTL().Milliseconds(),
			serializeDuration.Nanoseconds(),
		).Int64()
		cancel()
		if publishErr == nil && published == 1 {
			responseElectionLogger.InfoContext(ctx, "response election result published",
				"event", "response_election_publish",
				"outcome", "ok",
				"attempts", attempts,
				"result_serialize_ms", commandtrace.Milliseconds(serializeDuration),
				"redis_publish_ms", commandtrace.Milliseconds(time.Since(publishStartedAt)),
			)
			return nil
		}
		if publishErr == nil {
			publishErr = errors.New("response election owner changed before publish")
		}
		lastErr = publishErr
		if attempt == responseElectionMaxAttempts || ctx.Err() != nil || c.worker.Err() != nil {
			break
		}
		retry := time.NewTimer(time.Duration(attempt) * responseElectionRetryDelay)
		select {
		case <-retry.C:
		case <-ctx.Done():
			retry.Stop()
			lastErr = ctx.Err()
			break publishAttempts
		case <-c.worker.Done():
			retry.Stop()
			lastErr = c.worker.Err()
			break publishAttempts
		}
	}
	responseElectionFailureLogger.WarnContext(ctx, "response election publish failed",
		"event", "response_election_publish",
		"outcome", "error",
		"attempts", attempts,
		"result_serialize_ms", commandtrace.Milliseconds(serializeDuration),
		"redis_publish_ms", commandtrace.Milliseconds(time.Since(publishStartedAt)),
		"error_type", fmt.Sprintf("%T", lastErr),
	)
	return c.reconcileFailedPublish(lease, lastErr)
}

func (c *Coordinator) reconcileFailedPublish(lease responseElectionLease, publishErr error) error {
	// Election cleanup (frozen contract): detached so it still runs after the request is cancelled.
	ctx, cancel := context.WithTimeout(context.Background(), responseElectionRedisTimeout)
	status, err := abortResponseElectionScript.Run(
		ctx,
		c.redis,
		[]string{lease.stateKey, lease.candidatesKey, lease.rateKey, lease.legacyLockKey},
		lease.token,
		rateLimitTTL.Milliseconds(),
		rateLimitTTL.Milliseconds(),
	).Int64()
	cancel()
	if err != nil {
		responseElectionFailureLogger.Warn("response election publish reconciliation failed",
			"event", "response_election_publish_reconcile",
			"outcome", "error",
			"error_type", fmt.Sprintf("%T", err),
		)
		return errors.Join(errResponseElectionUnknown, publishErr)
	}
	if status == 2 {
		return nil
	}
	if status == 1 {
		responseElectionLogger.Info("response election aborted after publish failure",
			"event", "response_election_publish_reconcile",
			"outcome", "aborted",
		)
		return errors.Join(errResponseElectionAborted, publishErr)
	}
	return errors.Join(errResponseElectionUnknown, publishErr)
}

func (c *Coordinator) await(
	ctx context.Context,
	lease responseElectionLease,
	executorResult <-chan responseElectionExecutorResult,
) Decision {
	waitCtx, cancel := context.WithTimeout(ctx, c.inFlightTTL())
	defer cancel()

	if wait := lease.deadline.Sub(c.now()); wait > 0 {
		var decision Decision
		var done bool
		executorResult, decision, done = c.waitForElectionWindow(waitCtx, wait, executorResult)
		if done {
			return decision
		}
	}
	return c.pollElectionDecision(waitCtx, lease, executorResult)
}

func (c *Coordinator) waitForElectionWindow(
	ctx context.Context,
	wait time.Duration,
	executorResult <-chan responseElectionExecutorResult,
) (<-chan responseElectionExecutorResult, Decision, bool) {
	finishWindowWait := commandtrace.MeasureOperation(ctx, "response_election.window_wait")
	defer finishWindowWait()
	windowReady := c.after(wait)
	for {
		select {
		case <-windowReady:
			return executorResult, Decision{}, false
		case outcome, ok := <-executorResult:
			if ok && outcome.err != nil {
				return nil, c.executorPublishFailureDecision(outcome), true
			}
			executorResult = nil
		case <-ctx.Done():
			return nil, Decision{reason: "canceled"}, true
		case <-c.worker.Done():
			return nil, Decision{reason: "shutdown"}, true
		}
	}
}

func (c *Coordinator) pollElectionDecision(
	ctx context.Context,
	lease responseElectionLease,
	executorResult <-chan responseElectionExecutorResult,
) Decision {
	finishResultWait := commandtrace.MeasureOperation(ctx, "response_election.result_wait")
	defer finishResultWait()
	if executorResult != nil {
		if decision, done := c.waitForOwnPublish(ctx, lease, executorResult); done {
			return decision
		}
	}
	release := c.wakeups.subscribe(lease.stateKey)
	defer release()
	interval := c.pollInterval
	maxInterval := c.pollInterval * responseElectionPollBackoffMax
	timer := time.NewTimer(interval)
	defer timer.Stop()
	for {
		wake := c.wakeups.signal(lease.stateKey)
		decision, waiting, err := c.decide(ctx, lease)
		if err == nil && !waiting {
			return decision
		}
		c.logDecideRetry(ctx, err)
		timer.Reset(interval)
		select {
		case <-wake:
			commandtrace.RecordOperation(ctx, "response_election.local_wakeup", 0)
			interval = c.pollInterval
		case <-timer.C:
			interval = min(interval*2, maxInterval)
		case <-ctx.Done():
			return Decision{reason: "canceled"}
		case <-c.worker.Done():
			return Decision{reason: "shutdown"}
		}
	}
}

// waitForOwnPublish is the executor's wait between the end of the window and
// its own publish. decide cannot select anyone before that publish, so the
// executor waits on its execution result and only falls back to a slow decide
// poll that notices the state disappearing. It returns done=false once the
// result is published; the caller then decides immediately, as before.
func (c *Coordinator) waitForOwnPublish(
	ctx context.Context,
	lease responseElectionLease,
	executorResult <-chan responseElectionExecutorResult,
) (Decision, bool) {
	finishSkipped := commandtrace.MeasureOperation(ctx, "response_election.decide_skipped")
	defer finishSkipped()
	ticker := time.NewTicker(c.pollInterval * responseElectionExecutorFallbackPolls)
	defer ticker.Stop()
	for {
		select {
		case outcome, ok := <-executorResult:
			if ok && outcome.err != nil {
				return c.executorPublishFailureDecision(outcome), true
			}
			return Decision{}, false
		case <-ticker.C:
			decision, waiting, err := c.decide(ctx, lease)
			if err == nil && !waiting {
				return decision, true
			}
			c.logDecideRetry(ctx, err)
		case <-ctx.Done():
			return Decision{reason: "canceled"}, true
		case <-c.worker.Done():
			return Decision{reason: "shutdown"}, true
		}
	}
}

func (c *Coordinator) logDecideRetry(ctx context.Context, err error) {
	if err != nil && ctx.Err() == nil && c.worker.Err() == nil {
		responseElectionFailureLogger.Warn("response election wait failed",
			"event", "response_election_wait",
			"outcome", "retry",
			"error_type", fmt.Sprintf("%T", err),
		)
	}
}

func (c *Coordinator) executorPublishFailureDecision(outcome responseElectionExecutorResult) Decision {
	if c.worker.Err() != nil || errors.Is(outcome.err, context.Canceled) {
		return Decision{result: outcome.result, reason: "shutdown"}
	}
	if errors.Is(outcome.err, errResponseElectionAborted) {
		return Decision{visible: true, result: outcome.result, reason: "publish_fail_open"}
	}
	return Decision{result: outcome.result, reason: "publish_unknown"}
}

func (c *Coordinator) decide(ctx context.Context, lease responseElectionLease) (Decision, bool, error) {
	operationCtx, cancel := context.WithTimeout(ctx, responseElectionRedisTimeout)
	finishDecide := commandtrace.MeasureOperation(ctx, "response_election.redis_decide")
	result, err := decideResponseElectionScript.Run(
		operationCtx,
		c.redis,
		[]string{lease.stateKey, lease.candidatesKey, lease.rateKey, lease.legacyLockKey},
		lease.token,
		lease.botID,
		rateLimitTTL.Milliseconds(),
		rateLimitTTL.Milliseconds(),
		responseElectionWinnerClaim.Milliseconds(),
		responseElectionCompletedTTL.Milliseconds(),
	).Slice()
	finishDecide()
	cancel()
	if err != nil {
		return Decision{}, true, err
	}
	if len(result) == 0 {
		return Decision{}, true, fmt.Errorf("empty response election decision")
	}
	status, err := responseElectionInt64(result[0])
	if err != nil {
		return Decision{}, true, err
	}
	switch status {
	case 1:
		if len(result) < 2 {
			return Decision{}, true, fmt.Errorf("response election winner result missing payload")
		}
		payload, err := responseElectionBytes(result[1])
		if err != nil {
			return Decision{}, true, err
		}
		var shared Result
		finishDeserialize := commandtrace.MeasureOperation(ctx, "response_election.result_deserialize")
		err = msgpack.Unmarshal(payload, &shared)
		finishDeserialize()
		if err != nil {
			return Decision{}, true, err
		}
		if len(result) >= 3 {
			serializeNanos, err := responseElectionInt64(result[2])
			if err != nil {
				return Decision{}, true, err
			}
			shared.Operations = append(shared.Operations, Operation{
				Name:       "response_election.result_serialize",
				Count:      1,
				TotalNanos: serializeNanos,
				MaxNanos:   serializeNanos,
			})
		}
		var joinedBots []string
		if len(result) >= 4 {
			if joined, err := responseElectionBytes(result[3]); err == nil && len(joined) > 0 {
				joinedBots = strings.Split(string(joined), ",")
			}
		}
		// Consumed: the election is closed, so this process's other waiters
		// can learn they were not selected right away.
		c.wakeups.notify(lease.stateKey)
		return Decision{visible: true, result: shared, reason: "selected", joinedBots: joinedBots}, false, nil
	case 0, -1:
		c.wakeups.notify(lease.stateKey)
		return Decision{reason: "not_selected"}, false, nil
	default:
		return Decision{}, true, nil
	}
}

func (c *Coordinator) inFlightTTL() time.Duration {
	return responseElectionTTL(
		responseElectionStateTTL,
		c.window,
		responseElectionWinnerClaim+responseElectionPublishBudget,
	)
}

func (c *Coordinator) readyTTL() time.Duration {
	return responseElectionTTL(
		responseElectionResultTTL,
		c.window,
		responseElectionWinnerClaim+responseElectionRedisTimeout,
	)
}

func responseElectionTTL(base, window, margin time.Duration) time.Duration {
	const maxDuration = time.Duration(1<<63 - 1)
	if window > maxDuration-margin {
		return maxDuration
	}
	return max(base, window+margin)
}

func (c *Coordinator) leave(lease responseElectionLease) {
	if c == nil || c.redis == nil || lease.token == "" || lease.botID == "" {
		return
	}
	// Election cleanup (frozen contract): detached so it still runs after the request is cancelled.
	ctx, cancel := context.WithTimeout(context.Background(), responseElectionRedisTimeout)
	left, err := leaveResponseElectionScript.Run(
		ctx,
		c.redis,
		[]string{lease.stateKey, lease.candidatesKey},
		lease.botID,
		lease.token,
	).Int64()
	cancel()
	if err == nil && left == 1 {
		// Any removed candidate wakes local waiters. Only a departing claimed
		// winner changes the outcome (its claim is freed for re-election); for
		// other candidates the extra decide is a harmless no-op.
		c.wakeups.notify(lease.stateKey)
	}
	if err != nil {
		responseElectionFailureLogger.Warn("response election candidate cleanup failed",
			"event", "response_election_leave",
			"outcome", "error",
			"error_type", fmt.Sprintf("%T", err),
		)
	}
}

// sanitizeEventTime returns the platform event timestamp (unix seconds) when
// it is plausible, or 0 — which selects the legacy short-dedup behavior — when
// it is absent or deviates from server time by more than the allowed skew.
func sanitizeEventTime(eventTime int64, now time.Time) int64 {
	if eventTime <= 0 {
		return 0
	}
	skew := now.Unix() - eventTime
	if skew < 0 {
		skew = -skew
	}
	if skew > int64(responseElectionEventTimeSkewMax.Seconds()) {
		return 0
	}
	return eventTime
}

func responseElectionInt64(value any) (int64, error) {
	switch typed := value.(type) {
	case int64:
		return typed, nil
	case string:
		return strconv.ParseInt(typed, 10, 64)
	case []byte:
		return strconv.ParseInt(string(typed), 10, 64)
	default:
		return 0, fmt.Errorf("unexpected Redis integer type %T", value)
	}
}

func responseElectionBytes(value any) ([]byte, error) {
	switch typed := value.(type) {
	case string:
		return []byte(typed), nil
	case []byte:
		return typed, nil
	default:
		return nil, fmt.Errorf("unexpected Redis bytes type %T", value)
	}
}

// Close cancels the election workers and waits, bounded, for in-flight
// executors to finish publishing.
func (c *Coordinator) Close() {
	if c == nil {
		return
	}
	c.closeOnce.Do(func() {
		c.workersMu.Lock()
		c.closing = true
		c.cancel()
		c.workersMu.Unlock()
		go func() {
			c.workers.Wait()
			close(c.shutdownDone)
		}()
	})
	select {
	case <-c.shutdownDone:
	case <-time.After(responseElectionCloseTimeout):
		responseElectionFailureLogger.Warn("response election shutdown timed out",
			"event", "response_election_shutdown",
			"outcome", "timeout",
		)
	}
}

// LogDecision logs the completion of one election for request.
func LogDecision(ctx context.Context, request Request, decision Decision) {
	attrs := []any{
		"event", "response_election",
		"outcome", decision.reason,
		"bot_id", request.BotID,
		"selected", decision.visible,
	}
	if decision.result.Metadata.ExecutorBotID != "" {
		attrs = append(attrs, slog.String("executor_bot_id", decision.result.Metadata.ExecutorBotID))
	}
	if decision.expectedCandidates > 0 {
		attrs = append(attrs,
			slog.Int("expected_candidates", decision.expectedCandidates),
			slog.Bool("window_skipped", decision.windowSkipped),
		)
	}
	responseElectionLogger.InfoContext(ctx, "response election completed", attrs...)
}
