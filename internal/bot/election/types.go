package election

import (
	"context"

	"haruki-cloud/internal/onebot11"
)

// Request is the identity of one bot command delivery. The election
// identity, the dedup lock and the rate limit are derived from Platform,
// PlatformUserID, PlatformGroupID, MatchedCommand and the text of Message;
// EventTime separates a re-send from a duplicate delivery and BotID names
// the candidate (the bot that observed the delivery).
type Request struct {
	Platform        string
	PlatformUserID  string
	PlatformGroupID string
	MatchedCommand  string
	Message         onebot11.Message
	// EventTime is the platform event timestamp (unix seconds); 0 keeps the
	// legacy short dedup window.
	EventTime int64
	// Policy names the rules the command runs under when they can change its
	// result. Requests with different policies are never the same command. Blank
	// is the ordinary policy.
	Policy string
	// BotID is the candidate bot. Blank runs the command directly, without
	// an election.
	BotID string
}

// EncodedResponse contains plaintext wire representations of one Bot API
// response. Noise encryption, when enabled, remains the responsibility of
// the selected request's secure middleware.
type EncodedResponse struct {
	HTTPStatus  int    `msgpack:"http_status"`
	JSONBody    []byte `msgpack:"json_body"`
	MsgPackBody []byte `msgpack:"msgpack_body"`
}

// Metadata describes the executed command for tracing and telemetry.
type Metadata struct {
	Command       string `msgpack:"command"`
	CommandPath   string `msgpack:"command_path"`
	Module        string `msgpack:"module"`
	Mode          string `msgpack:"mode"`
	Region        string `msgpack:"region"`
	Outcome       string `msgpack:"outcome"`
	ErrorType     string `msgpack:"error_type"`
	ExecutorBotID string `msgpack:"executor_bot_id"`
	// ErrorMessage is the redacted, bounded err.Error() of a failed command
	// (usererror.RedactForLog); empty for successes and rejections.
	ErrorMessage string `msgpack:"error_message,omitempty"`
}

// Operation is one aggregated trace statistic of the shared execution.
type Operation struct {
	Name       string `msgpack:"name"`
	Count      int    `msgpack:"count"`
	TotalNanos int64  `msgpack:"total_nanos"`
	MaxNanos   int64  `msgpack:"max_nanos"`
}

// Result is the shared command result the executor publishes to Redis. Its
// msgpack encoding is part of the frozen dual-run contract.
type Result struct {
	// Response is the reply without parameter echo. EchoResponse, set only
	// for an error reply that differs with echo, is the reply for a client
	// that enabled EnableParamEcho. Both are kept because the bot that
	// delivers a shared result may not be the one that executed it.
	Response      EncodedResponse `msgpack:"response"`
	EchoResponse  EncodedResponse `msgpack:"echo_response,omitempty"`
	Metadata      Metadata        `msgpack:"metadata"`
	Operations    []Operation     `msgpack:"operations,omitempty"`
	ForceExecutor bool            `msgpack:"force_executor"`
}

// Decision is the outcome of one election for one delivery.
type Decision struct {
	visible bool
	result  Result
	reason  string
	// expectedCandidates / windowSkipped surface the roster fast path in the
	// election completion log; both stay zero when the roster is disabled.
	expectedCandidates int
	windowSkipped      bool
	// joinedBots is the candidate set snapshot taken atomically inside the
	// decide script at consumption time; only the selected participant
	// receives it, for roster reconciliation.
	joinedBots []string
}

// NewDecision builds a Decision for an Election implemented outside this
// package (test stubs).
func NewDecision(visible bool, result Result, reason string) Decision {
	return Decision{visible: visible, result: result, reason: reason}
}

// Visible reports whether this delivery answers the user.
func (d Decision) Visible() bool { return d.visible }

// Result is the shared result; set when Visible, and for some invisible
// outcomes of the executor.
func (d Decision) Result() Result { return d.result }

// Reason is the decision outcome label (selected, not_selected, direct,
// guard_selected, publish_unknown, ...).
func (d Decision) Reason() string { return d.reason }

// Election coordinates which delivery of one command answers the user.
type Election interface {
	Coordinate(
		ctx context.Context,
		request Request,
		execute func(context.Context) Result,
	) Decision
	Close()
}

// Options configures command execution inside an election.
type Options struct {
	// LogPanicStack adds the goroutine stack to the log line of a recovered
	// command panic (off in production).
	LogPanicStack bool
	// PanicResult is the result of a command that panicked (the transport's
	// 500 envelope). Nil yields an error result without a response body.
	PanicResult func(context.Context) Result
}

func (o Options) panicResult(ctx context.Context) Result {
	if o.PanicResult != nil {
		return o.PanicResult(ctx)
	}
	return Result{Metadata: Metadata{Outcome: "error", ErrorType: "panic"}}
}
