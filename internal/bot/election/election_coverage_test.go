//lint:file-ignore SA1012 Coverage tests intentionally exercise nil-context fallback behavior.

package election

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/testutil"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

type responseElectionCoverageStub struct {
	decision Decision
	called   int
	closed   int
}

func (s *responseElectionCoverageStub) Coordinate(context.Context, Request, func(context.Context) Result) Decision {
	s.called++
	return s.decision
}

func (s *responseElectionCoverageStub) Close() { s.closed++ }

func TestResponseElectionDirectGuardAndConstructorBranches(t *testing.T) {
	request := withBotID(responseElectionTestRequest("coverage"), "bot")
	execute := func(context.Context) Result { return responseElectionTestResult("result", "bot", false) }

	guard := &testGuard{allow: false}
	legacy := &GuardElection{guard: guard}
	{
		decision := legacy.Coordinate(context.Background(), request, nil)
		testutil.Require(t, !(decision.reason != "missing_executor"), "missing legacy executor decision = %+v", decision)
	}
	{

		decision := legacy.Coordinate(context.Background(), request, execute)
		{
			testutil.Require(t, !(decision.reason != "guard_rejected"), "rejected legacy decision = %+v", decision)
			testutil.Require(t, !(decision.visible), "rejected legacy decision = %+v", decision)
		}
	}

	guard.allow = true
	{
		decision := legacy.Coordinate(context.Background(), request, execute)
		{
			testutil.Require(t, !(decision.reason != "guard_selected"), "selected legacy decision = %+v", decision)
			testutil.Require(t, decision.visible, "selected legacy decision = %+v", decision)
			testutil.Require(t, !(string(decision.result.Response.JSONBody) != "result"), "selected legacy decision = %+v", decision)
		}
	}

	legacy.Close()
	{

		decision := Coordinate(context.Background(), nil, request, nil, Options{})
		testutil.Require(t, !(decision.reason != "missing_executor"), "missing direct executor decision = %+v", decision)
	}
	{

		decision := Coordinate(context.Background(), nil, request, execute, Options{})
		{
			testutil.Require(t, !(decision.reason != "direct"), "direct decision = %+v", decision)
			testutil.Require(t, decision.visible, "direct decision = %+v", decision)
		}
	}

	stub := &responseElectionCoverageStub{decision: Decision{reason: "stub"}}
	{
		decision := Coordinate(context.Background(), stub, request, execute, Options{})
		{
			testutil.Require(t, !(decision.reason != "stub"), "stub decision = %+v, calls=%d", decision, stub.called)
			testutil.Require(t, !(stub.called != 1), "stub decision = %+v, calls=%d", decision, stub.called)
		}
	}

	stub.Close()
	testutil.Require(t, !(stub.closed != 1), "stub close count = %d", stub.closed)
	testutil.RequireArgs(t, !(NewCoordinator(context.Background(), nil, time.Second, testOptions()) != nil), "nil Redis client produced a coordinator")

	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	testutil.RequireArgs(t, !(NewCoordinator(context.Background(), client, -time.Second, testOptions()) != nil), "negative election window produced a coordinator")

	defaulted := NewCoordinator(nil, client, 0, testOptions())
	{
		testutil.Require(t, !(defaulted == nil), "default coordinator window = %+v", defaulted)
		testutil.Require(t, !(defaulted.window != defaultResponseElectionWindow), "default coordinator window = %+v", defaulted)
	}

	defaulted.Close()
	clamped := NewCoordinator(context.Background(), client, time.Nanosecond, testOptions())
	{
		testutil.Require(t, !(clamped.window != time.Millisecond), "clamped/roster coordinator = %+v", clamped)
		testutil.Require(t, !((*Coordinator)(nil).WithRoster(nil) != nil), "clamped/roster coordinator = %+v", clamped)
		testutil.Require(t, !(clamped.WithRoster(nil) != clamped), "clamped/roster coordinator = %+v", clamped)
	}
	{

		decision := clamped.Coordinate(context.Background(), request, nil)
		testutil.Require(t, !(decision.reason != "missing_executor"), "missing coordinator executor decision = %+v", decision)
	}
	{

		decision := clamped.Coordinate(nil, withBotID(request, ""), execute)
		{
			testutil.Require(t, !(decision.reason != "direct"), "empty bot direct decision = %+v", decision)
			testutil.Require(t, decision.visible, "empty bot direct decision = %+v", decision)
		}
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	{
		decision := clamped.Coordinate(canceledCtx, request, execute)
		testutil.Require(t, !(decision.reason != "canceled"), "canceled request decision = %+v", decision)
	}

	clamped.cancel()
	{
		decision := clamped.Coordinate(context.Background(), request, execute)
		testutil.Require(t, !(decision.reason != "canceled"), "shutdown worker decision = %+v", decision)
	}

	clamped.Close()

	var nilCoordinator *Coordinator
	{
		decision := nilCoordinator.Coordinate(context.Background(), request, execute)
		{
			testutil.Require(t, !(decision.reason != "direct"), "nil coordinator decision = %+v", decision)
			testutil.Require(t, decision.visible, "nil coordinator decision = %+v", decision)
		}
	}

	nilCoordinator.Close()
}

func TestResponseElectionAdmissionFailOpenAndClosingExecutor(t *testing.T) {
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", DialTimeout: time.Millisecond, ReadTimeout: time.Millisecond, WriteTimeout: time.Millisecond, MaxRetries: 0})
	t.Cleanup(func() { _ = client.Close() })
	coordinator := NewCoordinator(context.Background(), client, time.Millisecond, testOptions())
	executions := 0
	decision := coordinator.Coordinate(context.Background(), withBotID(responseElectionTestRequest("fail-open"), "bot"), func(context.Context) Result {
		executions++
		return responseElectionTestResult("fallback", "bot", false)
	})
	{
		testutil.Require(t, !(decision.reason != "admission_fail_open"), "admission fail-open decision = %+v, executions=%d", decision, executions)
		testutil.Require(t, decision.visible, "admission fail-open decision = %+v, executions=%d", decision, executions)
		testutil.Require(t, !(executions != 1), "admission fail-open decision = %+v, executions=%d", decision, executions)
	}

	coordinator.Close()

	server := miniredis.RunT(t)
	workingClient := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = workingClient.Close() })
	closing := NewCoordinator(context.Background(), workingClient, time.Millisecond, testOptions())
	closing.workersMu.Lock()
	closing.closing = true
	closing.workersMu.Unlock()
	result := <-closing.startExecutor(context.Background(), responseElectionLease{}, func(context.Context) Result {
		t.Fatal("executor ran while coordinator was closing")
		return Result{}
	})
	testutil.Require(t, errors.Is(result.err, context.Canceled), "closing executor error = %v", result.err)

	closing.Close()
}

func TestSharedCommandPanicAndTraceBranches(t *testing.T) {
	result := executeSharedCommandSafely(context.Background(), func(context.Context) Result {
		panic("boom")
	}, testOptions())
	{
		testutil.Require(t, !(result.Metadata.Outcome != "error"), "panic result = %+v", result)
		testutil.Require(t, !(result.Metadata.ErrorType != "panic"), "panic result = %+v", result)
		testutil.Require(t, !(result.Response.HTTPStatus != 500), "panic result = %+v", result)
		testutil.Require(t, !(len(result.Response.JSONBody) == 0), "panic result = %+v", result)
	}
	{
		// Without an injected panic result the panic still yields an error
		// result, without a response body.
		fallback := executeSharedCommandSafely(context.Background(), func(context.Context) Result {
			panic("boom")
		}, Options{})
		testutil.Require(t, fallback.Metadata.Outcome == "error" && fallback.Metadata.ErrorType == "panic", "fallback panic result = %+v", fallback)
		testutil.Require(t, len(fallback.Response.JSONBody) == 0 && fallback.Response.HTTPStatus == 0, "fallback panic result = %+v", fallback)
	}

	nowValues := []time.Time{time.Unix(10, 0), time.Unix(10, 25)}
	nowIndex := 0
	withTrace := executeSharedCommandWithTrace(context.Background(), func(ctx context.Context) Result {
		finishPhase := commandtrace.MeasurePhase(ctx, "phase")
		finishPhase()
		finishOperation := commandtrace.MeasureOperation(ctx, "operation")
		finishOperation()
		return responseElectionTestResult("trace", "bot", false)
	}, func() time.Time {
		value := nowValues[nowIndex]
		nowIndex++
		return value
	}, Options{})
	{
		testutil.Require(t, hasResponseElectionSharedOperation(withTrace.Operations, "command.shared.phase.phase"), "shared trace operations = %+v", withTrace.Operations)
		testutil.Require(t, hasResponseElectionSharedOperation(withTrace.Operations, "command.shared.operation.operation"), "shared trace operations = %+v", withTrace.Operations)
		testutil.Require(t, hasResponseElectionSharedOperation(withTrace.Operations, "command.shared_total"), "shared trace operations = %+v", withTrace.Operations)
	}

	withDefaultClock := executeSharedCommandWithTrace(context.Background(), func(context.Context) Result { return Result{} }, nil, Options{})
	testutil.Require(t, hasResponseElectionSharedOperation(withDefaultClock.Operations, "command.shared_total"), "default-clock operations = %+v", withDefaultClock.Operations)

	traceCtx, trace := commandtrace.WithNewTrace(context.Background())
	MergeOperations(traceCtx, []Operation{{Name: "merged", Count: 2, TotalNanos: 3, MaxNanos: 2}})
	snapshot := trace.Snapshot()
	{
		testutil.Require(t, !(len(snapshot.Operations) != 1), "merged trace snapshot = %+v", snapshot)
		testutil.Require(t, !(snapshot.Operations[0].Name != "merged"), "merged trace snapshot = %+v", snapshot)
		testutil.Require(t, !(snapshot.Operations[0].Count != 2), "merged trace snapshot = %+v", snapshot)
	}

}

func TestResponseElectionFailureDecisionConversionAndTTLBranches(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	coordinator := NewCoordinator(context.Background(), client, time.Millisecond, testOptions())
	t.Cleanup(func() {
		coordinator.Close()
		_ = client.Close()
	})
	result := responseElectionTestResult("result", "bot", false)
	{
		decision := coordinator.executorPublishFailureDecision(responseElectionExecutorResult{result: result, err: errResponseElectionAborted})
		{
			testutil.Require(t, !(decision.reason != "publish_fail_open"), "aborted publish decision = %+v", decision)
			testutil.Require(t, decision.visible, "aborted publish decision = %+v", decision)
		}
	}
	{

		decision := coordinator.executorPublishFailureDecision(responseElectionExecutorResult{result: result, err: errors.New("unknown")})
		{
			testutil.Require(t, !(decision.reason != "publish_unknown"), "unknown publish decision = %+v", decision)
			testutil.Require(t, !(decision.visible), "unknown publish decision = %+v", decision)
		}
	}
	{

		decision := coordinator.executorPublishFailureDecision(responseElectionExecutorResult{result: result, err: context.Canceled})
		testutil.Require(t, !(decision.reason != "shutdown"), "canceled publish decision = %+v", decision)
	}

	coordinator.cancel()
	{
		decision := coordinator.executorPublishFailureDecision(responseElectionExecutorResult{result: result, err: errors.New("unknown")})
		testutil.Require(t, !(decision.reason != "shutdown"), "worker-shutdown publish decision = %+v", decision)
	}
	{

		got := responseElectionTTL(time.Second, time.Second, time.Second)
		testutil.Require(t, !(got != 2*time.Second), "normal response-election TTL = %v", got)
	}

	maxDuration := time.Duration(1<<63 - 1)
	{
		got := responseElectionTTL(time.Second, maxDuration, time.Second)
		testutil.Require(t, !(got != maxDuration), "overflow response-election TTL = %v", got)
	}

	intCases := []struct {
		value any
		want  int64
		ok    bool
	}{{int64(1), 1, true}, {"2", 2, true}, {[]byte("3"), 3, true}, {"bad", 0, false}, {1, 0, false}}
	for _, tc := range intCases {
		got, err := responseElectionInt64(tc.value)
		{
			testutil.Require(t, !(got != tc.want), "responseElectionInt64(%#v) = %d, %v", tc.value, got, err)
			testutil.Require(t, !((err == nil) != tc.ok), "responseElectionInt64(%#v) = %d, %v", tc.value, got, err)
		}

	}
	{
		got, err := responseElectionBytes("value")
		{
			testutil.Require(t, !(err != nil), "string bytes = %q, %v", got, err)
			testutil.Require(t, !(string(got) != "value"), "string bytes = %q, %v", got, err)
		}
	}

	original := []byte("bytes")
	{
		got, err := responseElectionBytes(original)
		{
			testutil.Require(t, !(err != nil), "raw bytes = %q, %v", got, err)
			testutil.Require(t, reflect.DeepEqual(got, original), "raw bytes = %q, %v", got, err)
		}
	}
	{

		_, err := responseElectionBytes(1)
		testutil.RequireArgs(t, !(err == nil), "unexpected byte type succeeded")
	}

	coordinator.leave(responseElectionLease{})
	(*Coordinator)(nil).leave(responseElectionLease{token: "token", botID: "bot"})
	closedServer := miniredis.RunT(t)
	closedClient := redis.NewClient(&redis.Options{Addr: closedServer.Addr()})
	closedCoordinator := NewCoordinator(context.Background(), closedClient, time.Millisecond, testOptions())
	_ = closedClient.Close()
	closedCoordinator.leave(responseElectionLease{stateKey: "state", candidatesKey: "candidates", token: "token", botID: "bot"})
	closedCoordinator.Close()
}

func TestResponseElectionPublishAndReconcileFailureBranches(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	coordinator := NewCoordinator(context.Background(), client, time.Millisecond, testOptions())
	t.Cleanup(func() {
		coordinator.Close()
		_ = client.Close()
	})
	lease := responseElectionLease{
		stateKey: "missing-state", candidatesKey: "missing-candidates", rateKey: "missing-rate", legacyLockKey: "missing-lock",
		token: "owner", botID: "bot",
	}
	err := coordinator.publish(context.Background(), lease, responseElectionTestResult("result", "bot", true))
	testutil.Require(t, errors.Is(err, errResponseElectionUnknown), "missing-owner publish error = %v", err)
	{

		err := coordinator.reconcileFailedPublish(lease, errors.New("publish"))
		testutil.Require(t, errors.Is(err, errResponseElectionUnknown), "missing-state reconciliation error = %v", err)
	}

	closedServer := miniredis.RunT(t)
	closedClient := redis.NewClient(&redis.Options{Addr: closedServer.Addr()})
	closedCoordinator := NewCoordinator(context.Background(), closedClient, time.Millisecond, testOptions())
	_ = closedClient.Close()
	{
		err := closedCoordinator.reconcileFailedPublish(lease, errors.New("publish"))
		testutil.Require(t, errors.Is(err, errResponseElectionUnknown), "closed-Redis reconciliation error = %v", err)
	}
	{

		_, _, err := closedCoordinator.decide(context.Background(), lease)
		testutil.RequireArgs(t, !(err == nil), "closed-Redis decide succeeded")
	}

	closedCoordinator.Close()
}

// TestCoordinateTypedNilCoordinatorUsesDirectOptions pins that a typed-nil
// *Coordinator stored in an Election takes the direct path with the caller's
// direct Options, so a panicking command still answers with the panic
// envelope instead of a bodiless 0-status result.
func TestCoordinateTypedNilCoordinatorUsesDirectOptions(t *testing.T) {
	var typedNil *Coordinator
	var coordinator Election = typedNil
	decision := Coordinate(context.Background(), coordinator, Request{}, func(context.Context) Result {
		panic("boom")
	}, Options{PanicResult: testPanicResult})
	testutil.Require(t, decision.reason == "direct", "typed-nil coordinator decision = %+v", decision)
	testutil.Require(t, decision.visible, "typed-nil coordinator decision = %+v", decision)
	want := testPanicResult(context.Background()).Response
	got := decision.Result().Response
	testutil.Require(t, got.HTTPStatus == want.HTTPStatus, "typed-nil coordinator status = %d, want %d", got.HTTPStatus, want.HTTPStatus)
	testutil.Require(t, string(got.JSONBody) == string(want.JSONBody), "typed-nil coordinator json body = %q", got.JSONBody)
	testutil.Require(t, string(got.MsgPackBody) == string(want.MsgPackBody), "typed-nil coordinator msgpack body = %x", got.MsgPackBody)
}
