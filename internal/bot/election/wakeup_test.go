package election

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"haruki-cloud/internal/observability/commandtrace"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// pending reports the number of keys with at least one subscribed waiter.
func (w *electionWakeups) pending() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.waiters)
}

// decideCounter counts decide script invocations. Script.Run always issues
// EVALSHA first (EVAL only follows a NOSCRIPT reply), so one EVALSHA is one
// logical decide call.
type decideCounter struct{ calls atomic.Int64 }

func (*decideCounter) DialHook(next redis.DialHook) redis.DialHook { return next }

func (d *decideCounter) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		args := cmd.Args()
		if len(args) > 1 {
			name, _ := args[0].(string)
			sha, _ := args[1].(string)
			if strings.EqualFold(name, "evalsha") && sha == decideResponseElectionScript.Hash() {
				d.calls.Add(1)
			}
		}
		return next(ctx, cmd)
	}
}

func (*decideCounter) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

// newWakeupTestCoordinators returns count coordinators on one miniredis, each
// with its own client and therefore its own local wakeup bus (separate
// processes), running on real time.
func newWakeupTestCoordinators(
	t *testing.T,
	count int,
	window, pollInterval time.Duration,
) (*miniredis.Miniredis, []*Coordinator, *decideCounter) {
	t.Helper()
	server := miniredis.RunT(t)
	counter := &decideCounter{}
	coordinators := make([]*Coordinator, 0, count)
	for range count {
		client := redis.NewClient(&redis.Options{Addr: server.Addr()})
		client.AddHook(counter)
		coordinator := NewCoordinator(context.Background(), client, window, testOptions())
		coordinator.pollInterval = pollInterval
		coordinators = append(coordinators, coordinator)
		t.Cleanup(func() {
			coordinator.Close()
			_ = client.Close()
		})
	}
	return server, coordinators, counter
}

func startWakeupTestCoordinate(
	coordinator *Coordinator,
	request Request,
	botID string,
	execute func(context.Context) Result,
	results chan<- responseElectionTestOutcome,
) {
	go func() {
		ctx, trace := commandtrace.WithTrace(context.Background())
		decision := coordinator.Coordinate(ctx, withBotID(request, botID), execute)
		results <- responseElectionTestOutcome{botID: botID, decision: decision, trace: trace.Snapshot()}
	}()
}

func traceOperationCount(snapshot commandtrace.Snapshot, name string) int {
	for _, operation := range snapshot.Operations {
		if operation.Name == name {
			return operation.Count
		}
	}
	return 0
}

func TestElectionWakeupsBroadcastAndCleanup(t *testing.T) {
	bus := newElectionWakeups()
	if bus.signal("k") != nil {
		t.Fatal("signal without subscribers must be nil")
	}
	bus.notify("k") // no subscribers: no-op, no entry created
	if bus.pending() != 0 {
		t.Fatalf("notify without subscribers created %d entries", bus.pending())
	}

	releaseA := bus.subscribe("k")
	releaseB := bus.subscribe("k")
	first := bus.signal("k")
	bus.notify("other")
	select {
	case <-first:
		t.Fatal("notify of another key woke this key")
	default:
	}
	bus.notify("k")
	select {
	case <-first:
	default:
		t.Fatal("notify did not close the current signal")
	}
	second := bus.signal("k")
	select {
	case <-second:
		t.Fatal("a fresh signal must not be closed")
	default:
	}

	releaseA()
	releaseA() // idempotent
	if bus.pending() != 1 {
		t.Fatalf("pending after one release = %d, want 1", bus.pending())
	}
	releaseB()
	if bus.pending() != 0 {
		t.Fatalf("pending after all releases = %d, want 0", bus.pending())
	}

	var nilBus *electionWakeups
	nilBus.notify("k")
	nilBus.subscribe("k")()
	if nilBus.signal("k") != nil {
		t.Fatal("nil bus signal must be nil")
	}
}

// The executor must not poll decide between the end of the window and its own
// publish: decide can only answer "pending" there. Only the slow fallback
// poll and the post-publish decide remain.
func TestResponseElectionExecutorSkipsDecideBeforePublish(t *testing.T) {
	const execution = 400 * time.Millisecond
	_, coordinators, counter := newWakeupTestCoordinators(t, 1, 20*time.Millisecond, responseElectionPollInterval)
	results := make(chan responseElectionTestOutcome, 1)
	startWakeupTestCoordinate(coordinators[0], responseElectionTestRequest("executor-no-poll"), "bot-a",
		func(ctx context.Context) Result {
			select {
			case <-time.After(execution):
			case <-ctx.Done():
			}
			return responseElectionTestResult("solo", "bot-a", false)
		}, results)

	var outcome responseElectionTestOutcome
	select {
	case outcome = <-results:
	case <-time.After(3 * time.Second):
		t.Fatal("executor decision timed out")
	}
	if !outcome.decision.visible || outcome.decision.reason != "selected" {
		t.Fatalf("executor decision = %+v, want selected", outcome.decision)
	}
	// Polling at 25 ms through a 400 ms execution took ~16 decides; now one
	// fallback poll (250 ms) plus the post-publish consume remain.
	calls := counter.calls.Load()
	t.Logf("decide calls for a %v execution: %d", execution, calls)
	if calls > 3 {
		t.Fatalf("decide calls = %d, want <= 3", calls)
	}
	if traceOperationCount(outcome.trace, "response_election.decide_skipped") != 1 {
		t.Fatalf("decide_skipped not recorded: %+v", outcome.trace.Operations)
	}
	if coordinators[0].wakeups.pending() != 0 {
		t.Fatalf("wakeup entries leaked: %d", coordinators[0].wakeups.pending())
	}
}

// A lost state key is the one non-pending outcome reachable before the
// executor's publish; the slow fallback poll must still observe it.
func TestResponseElectionExecutorFallbackPollSeesLostState(t *testing.T) {
	server, coordinators, _ := newWakeupTestCoordinators(t, 1, 10*time.Millisecond, 2*time.Millisecond)
	request := responseElectionTestRequest("executor-lost-state")
	release := make(chan struct{})
	defer close(release)
	results := make(chan responseElectionTestOutcome, 1)
	startWakeupTestCoordinate(coordinators[0], request, "bot-a", func(ctx context.Context) Result {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return responseElectionTestResult("late", "bot-a", false)
	}, results)

	stateKey := responseElectionStateKey(responseElectionIdentity(request))
	waitForResponseElectionCondition(t, "election state", func() bool { return server.Exists(stateKey) })
	time.Sleep(30 * time.Millisecond) // past the window: the executor is waiting for its publish
	server.Del(stateKey)

	select {
	case outcome := <-results:
		if outcome.decision.visible || outcome.decision.reason != "not_selected" {
			t.Fatalf("decision = %+v, want not_selected", outcome.decision)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("executor never noticed the lost election state")
	}
}

// Same-process followers are woken by the local publish and consume instead
// of their (here deliberately huge) fallback poll.
func TestResponseElectionLocalWakeupWakesSameProcessFollower(t *testing.T) {
	const window = 100 * time.Millisecond
	_, coordinators, _ := newWakeupTestCoordinators(t, 1, window, 2*time.Second)
	coordinator := coordinators[0]
	request := responseElectionTestRequest("local-wakeup")
	candidatesKey := responseElectionCandidatesKey(responseElectionIdentity(request))
	results := make(chan responseElectionTestOutcome, 2)
	startedAt := time.Now()
	var executions atomic.Int32
	execute := func(ctx context.Context) Result {
		executions.Add(1)
		for {
			joined, _ := coordinator.redis.HLen(ctx, candidatesKey).Result()
			if joined == 2 || ctx.Err() != nil {
				break
			}
			time.Sleep(time.Millisecond)
		}
		// Publish after the window so the follower is already waiting.
		time.Sleep(time.Until(startedAt.Add(window + 50*time.Millisecond)))
		return responseElectionTestResult("shared", "", false)
	}
	startWakeupTestCoordinate(coordinator, request, "bot-a", execute, results)
	startWakeupTestCoordinate(coordinator, request, "bot-b", execute, results)

	outcomes := make([]responseElectionTestOutcome, 0, 2)
	for len(outcomes) < 2 {
		select {
		case outcome := <-results:
			outcomes = append(outcomes, outcome)
		case <-time.After(3 * time.Second):
			t.Fatalf("received %d/2 decisions", len(outcomes))
		}
	}
	elapsed := time.Since(startedAt)
	assertSingleVisibleResponseElectionOutcome(t, outcomes)
	if executions.Load() != 1 {
		t.Fatalf("executions = %d, want 1", executions.Load())
	}
	// The fallback poll would first fire 2 s after the window.
	if elapsed > time.Second {
		t.Fatalf("same-process election took %v; local wakeup did not fire", elapsed)
	}
	var wakeups int
	for _, outcome := range outcomes {
		wakeups += traceOperationCount(outcome.trace, "response_election.local_wakeup")
	}
	if wakeups == 0 {
		t.Fatal("no response_election.local_wakeup recorded")
	}
	if coordinator.wakeups.pending() != 0 {
		t.Fatalf("wakeup entries leaked: %d", coordinator.wakeups.pending())
	}
}

// Candidates in different processes share only Redis: the follower must reach
// its outcome through the fallback poll without any local signal.
func TestResponseElectionCrossProcessFollowerUsesFallbackPoll(t *testing.T) {
	const window = 50 * time.Millisecond
	_, coordinators, _ := newWakeupTestCoordinators(t, 2, window, 5*time.Millisecond)
	request := responseElectionTestRequest("cross-process")
	candidatesKey := responseElectionCandidatesKey(responseElectionIdentity(request))
	results := make(chan responseElectionTestOutcome, 2)
	startedAt := time.Now()
	var executions atomic.Int32
	execute := func(ctx context.Context) Result {
		executions.Add(1)
		for {
			joined, _ := coordinators[0].redis.HLen(ctx, candidatesKey).Result()
			if joined == 2 || ctx.Err() != nil {
				break
			}
			time.Sleep(time.Millisecond)
		}
		time.Sleep(time.Until(startedAt.Add(window + 30*time.Millisecond)))
		return responseElectionTestResult("shared", "", false)
	}
	startWakeupTestCoordinate(coordinators[0], request, "bot-a", execute, results)
	waitForResponseElectionCondition(t, "election state", func() bool {
		joined, _ := coordinators[0].redis.HLen(context.Background(), candidatesKey).Result()
		return joined == 1
	})
	startWakeupTestCoordinate(coordinators[1], request, "bot-b", execute, results)

	outcomes := make([]responseElectionTestOutcome, 0, 2)
	for len(outcomes) < 2 {
		select {
		case outcome := <-results:
			outcomes = append(outcomes, outcome)
		case <-time.After(3 * time.Second):
			t.Fatalf("received %d/2 decisions", len(outcomes))
		}
	}
	assertSingleVisibleResponseElectionOutcome(t, outcomes)
	if executions.Load() != 1 {
		t.Fatalf("executions = %d, want 1", executions.Load())
	}
	for _, outcome := range outcomes {
		if outcome.botID == "bot-b" && traceOperationCount(outcome.trace, "response_election.local_wakeup") != 0 {
			t.Fatal("the other process's follower received a local wakeup")
		}
	}
	for _, coordinator := range coordinators {
		if coordinator.wakeups.pending() != 0 {
			t.Fatalf("wakeup entries leaked: %d", coordinator.wakeups.pending())
		}
	}
}
