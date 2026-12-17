package election

import "context"

// withBotID returns req as observed by botID.
func withBotID(req Request, botID string) Request {
	req.BotID = botID
	return req
}

// testGuard is a RequestGuard that admits when allow is set and records its
// calls.
type testGuard struct {
	allow     bool
	acquired  int
	completed int
	request   Request
}

func (g *testGuard) Acquire(_ context.Context, req Request) Lease {
	g.acquired++
	g.request = req
	return Lease{Proceed: g.allow, token: "test-owner"}
}

func (g *testGuard) MarkComplete(context.Context, Request, Lease) {
	g.completed++
}

// testOptions logs panic stacks and answers a panic with a recognizable 500
// result, standing in for the transport's panic envelope.
func testOptions() Options {
	return Options{LogPanicStack: true, PanicResult: testPanicResult}
}

func testPanicResult(context.Context) Result {
	return Result{
		Response: EncodedResponse{HTTPStatus: 500, JSONBody: []byte(`{"status":500}`), MsgPackBody: []byte{0x81}},
		Metadata: Metadata{Outcome: "error", ErrorType: "panic"},
	}
}
