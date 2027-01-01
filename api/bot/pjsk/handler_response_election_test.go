package pjsk

import (
	"context"
	"reflect"
	"testing"
	"time"

	botelection "haruki-cloud/internal/bot/election"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/onebot11"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestDisabledResponseElectionFallsBackToRequestGuard(t *testing.T) {
	t.Parallel()

	t.Run("selected request executes and completes guard", func(t *testing.T) {
		guard := &birthdayMonitorTestGuard{allow: true}
		coordinator := botelection.NewGuardElection(guard, botelection.Options{})
		executions := 0
		decision := coordinator.Coordinate(
			context.Background(),
			electionTestRequest("bot-a"),
			func(context.Context) botelection.Result {
				executions++
				return electionTestResult("guard-result", "bot-a")
			},
		)
		if !decision.Visible() || decision.Reason() != "guard_selected" {
			t.Fatalf("decision = %+v, want visible guard selection", decision)
		}
		if executions != 1 || guard.acquired != 1 || guard.completed != 1 {
			t.Fatalf("executions/acquired/completed = %d/%d/%d, want 1/1/1", executions, guard.acquired, guard.completed)
		}
	})

	t.Run("rejected duplicate does not execute or complete", func(t *testing.T) {
		guard := &birthdayMonitorTestGuard{}
		coordinator := botelection.NewGuardElection(guard, botelection.Options{})
		executions := 0
		decision := coordinator.Coordinate(
			context.Background(),
			electionTestRequest("bot-b"),
			func(context.Context) botelection.Result {
				executions++
				return botelection.Result{}
			},
		)
		if decision.Visible() || decision.Reason() != "guard_rejected" {
			t.Fatalf("decision = %+v, want invisible guard rejection", decision)
		}
		if executions != 0 || guard.acquired != 1 || guard.completed != 0 {
			t.Fatalf("executions/acquired/completed = %d/%d/%d, want 0/1/0", executions, guard.acquired, guard.completed)
		}
	})
}

func TestSynchronousResponseElectionPathsIsolateCommandPhases(t *testing.T) {
	t.Run("direct", func(t *testing.T) {
		assertSynchronousResponseElectionTraceIsolation(t, func(
			ctx context.Context,
			execute func(context.Context) botelection.Result,
		) botelection.Decision {
			return botelection.Coordinate(ctx, nil, botelection.Request{}, execute, botelection.Options{PanicResult: sharedCommandPanicResult})
		}, "direct")
	})

	t.Run("legacy guard", func(t *testing.T) {
		coordinator := botelection.NewGuardElection(&birthdayMonitorTestGuard{allow: true}, botelection.Options{})
		assertSynchronousResponseElectionTraceIsolation(t, func(
			ctx context.Context,
			execute func(context.Context) botelection.Result,
		) botelection.Decision {
			return coordinator.Coordinate(ctx, electionTestRequest(""), execute)
		}, "guard_selected")
	})

	t.Run("Redis admission fail-open", func(t *testing.T) {
		server := miniredis.RunT(t)
		client := redis.NewClient(&redis.Options{
			Addr:         server.Addr(),
			DialTimeout:  10 * time.Millisecond,
			ReadTimeout:  10 * time.Millisecond,
			WriteTimeout: 10 * time.Millisecond,
			MaxRetries:   -1,
		})
		coordinator := botelection.NewCoordinator(context.Background(), client, time.Second, botelection.Options{LogPanicStack: true})
		t.Cleanup(func() {
			coordinator.Close()
			_ = client.Close()
		})
		server.Close()

		assertSynchronousResponseElectionTraceIsolation(t, func(
			ctx context.Context,
			execute func(context.Context) botelection.Result,
		) botelection.Decision {
			return coordinator.Coordinate(ctx, electionTestRequest("bot-a"), execute)
		}, "admission_fail_open")
	})
}

func assertSynchronousResponseElectionTraceIsolation(
	t *testing.T,
	coordinate func(context.Context, func(context.Context) botelection.Result) botelection.Decision,
	wantReason string,
) {
	t.Helper()
	ctx, trace := commandtrace.WithTrace(context.Background())
	finishElection := commandtrace.MeasurePhase(ctx, "response_election")
	decision := coordinate(ctx, func(executionCtx context.Context) botelection.Result {
		finishExecute := commandtrace.MeasurePhase(executionCtx, "command_execute")
		finishNested := commandtrace.MeasureOperation(executionCtx, "nested_operation")
		finishNested()
		finishExecute()
		return electionTestResult("result", "bot-a")
	})
	finishElection()
	botelection.MergeOperations(ctx, decision.Result().Operations)

	if !decision.Visible() || decision.Reason() != wantReason {
		t.Fatalf("decision = %+v, want visible reason %q", decision, wantReason)
	}
	snapshot := trace.Snapshot()
	for _, phase := range snapshot.Phases {
		if phase.Name == "command_execute" {
			t.Fatalf("command_execute leaked into top-level phases: %+v", snapshot.Phases)
		}
	}
	assertSharedTraceOperation(t, snapshot, "command.shared.phase.command_execute")
	assertSharedTraceOperation(t, snapshot, "command.shared.operation.nested_operation")
}

// electionTestRequest is a group command delivery observed by botID.
func electionTestRequest(botID string) botelection.Request {
	request := electionRequest(BotCommandRequest{
		Platform:        "qq",
		PlatformUserID:  "user-1",
		PlatformGroupID: "group-1",
		MatchedCommand:  "/查卡",
		Message:         onebot11.Message{onebot11.Text("/查卡 1001")},
	})
	request.BotID = botID
	return request
}

func electionTestResult(marker, executorBotID string) botelection.Result {
	return botelection.Result{
		Response: botelection.EncodedResponse{HTTPStatus: 200, JSONBody: []byte(marker), MsgPackBody: []byte(marker)},
		Metadata: botelection.Metadata{Outcome: "ok", ExecutorBotID: executorBotID},
	}
}

func assertSharedTraceOperation(t *testing.T, snapshot commandtrace.Snapshot, name string) {
	t.Helper()
	for _, operation := range snapshot.Operations {
		if operation.Name == name && operation.Count > 0 {
			return
		}
	}
	t.Fatalf("trace operation %q missing: %+v", name, snapshot.Operations)
}

// The election identity must not depend on bot-specific or client-side
// fields: every bot observing one group message has to join the same
// election, whatever its adapter, configuration or replay nonce.
func TestElectionRequestCarriesOnlyIdentityFields(t *testing.T) {
	base := BotCommandRequest{
		Platform:        "qq",
		PlatformUserID:  "user-1",
		PlatformGroupID: "group-1",
		MatchedCommand:  "/查卡",
		Message:         onebot11.Message{onebot11.Text("/查卡 1001")},
		EventTime:       1700000000,
	}
	want := botelection.Request{
		Platform:        "qq",
		PlatformUserID:  "user-1",
		PlatformGroupID: "group-1",
		MatchedCommand:  "/查卡",
		Message:         onebot11.Message{onebot11.Text("/查卡 1001")},
		EventTime:       1700000000,
	}
	if got := electionRequest(base); !reflect.DeepEqual(got, want) {
		t.Fatalf("electionRequest = %+v, want %+v", got, want)
	}

	changed := base
	changed.SelfID = "bot-self-b"
	changed.Server = "cn"
	changed.NotifyEmpty = true
	changed.EnableParamEcho = true
	changed.EventID = "event-b"
	changed.RenderRegion = "overseas"
	changed.Timestamp = 1700000001
	changed.Nonce = "nonce-b"
	changed.SessionToken = "session-b"
	if got := electionRequest(changed); !reflect.DeepEqual(got, want) {
		t.Fatalf("bot-specific or client fields reached the election request: %+v", got)
	}
}
