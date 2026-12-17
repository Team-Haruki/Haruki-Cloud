package election

import (
	"encoding/hex"
	"testing"

	"haruki-cloud/internal/onebot11"

	"github.com/shamaton/msgpack/v3"
)

// goldenElectionRequest is a fully populated request; EventTime and BotID
// do not feed the keys.
func goldenElectionRequest() Request {
	return Request{
		Platform:        "QQ ",
		PlatformUserID:  " 12345",
		PlatformGroupID: "67890 ",
		MatchedCommand:  " /SK  ",
		Message: onebot11.Message{
			onebot11.Text("/sk  123"),
			{Type: onebot11.TypeText, Data: map[string]any{onebot11.KeyText: "tail"}},
		},
		EventTime: 1700000000,
		BotID:     "bot-a",
	}
}

func goldenElectionResult() Result {
	return Result{
		Response: EncodedResponse{
			HTTPStatus:  200,
			JSONBody:    []byte(`{"status":200}`),
			MsgPackBody: []byte{0x81, 0xa6, 's', 't', 'a', 't', 'u', 's', 0xcc, 0xc8},
		},
		EchoResponse: EncodedResponse{
			HTTPStatus:  400,
			JSONBody:    []byte(`{"status":400}`),
			MsgPackBody: []byte{0x81, 0xa6, 's', 't', 'a', 't', 'u', 's', 0xcd, 0x01, 0x90},
		},
		Metadata: Metadata{
			Command:       "/sk",
			CommandPath:   "sk/query",
			Module:        "pjsk",
			Mode:          "query",
			Region:        "jp",
			Outcome:       "error",
			ErrorType:     "*errors.errorString",
			ExecutorBotID: "bot-a",
			ErrorMessage:  "boom",
		},
		Operations: []Operation{
			{Name: "command.shared.phase.command_execute", Count: 1, TotalNanos: 1500, MaxNanos: 1500},
			{Name: "command.shared.operation.response.json_encode", Count: 2, TotalNanos: 30, MaxNanos: 20},
		},
		ForceExecutor: true,
	}
}

// The msgpack payload is published to Redis and decoded by every Cloud of
// the dual-run; its bytes must not change.
const goldenElectionResultHex = "85a8726573706f6e736583ab687474705f737461747573ccc8a96a736f6e5f626f6479c40e7b22737461747573223a3230307dac6d73677061636b5f626f6479c40a81a6737461747573ccc8ad6563686f5f726573706f6e736583ab687474705f737461747573cd0190a96a736f6e5f626f6479c40e7b22737461747573223a3430307dac6d73677061636b5f626f6479c40b81a6737461747573cd0190a86d6574616461746189a7636f6d6d616e64a32f736bac636f6d6d616e645f70617468a8736b2f7175657279a66d6f64756c65a4706a736ba46d6f6465a57175657279a6726567696f6ea26a70a76f7574636f6d65a56572726f72aa6572726f725f74797065b32a6572726f72732e6572726f72537472696e67af6578656375746f725f626f745f6964a5626f742d61ad6572726f725f6d657373616765a4626f6f6daa6f7065726174696f6e739284a46e616d65d924636f6d6d616e642e7368617265642e70686173652e636f6d6d616e645f65786563757465a5636f756e7401ab746f74616c5f6e616e6f73cd05dca96d61785f6e616e6f73cd05dc84a46e616d65d92d636f6d6d616e642e7368617265642e6f7065726174696f6e2e726573706f6e73652e6a736f6e5f656e636f6465a5636f756e7402ab746f74616c5f6e616e6f731ea96d61785f6e616e6f7314ae666f7263655f6578656375746f72c3"

func TestElectionResultMsgpackGolden(t *testing.T) {
	encoded, err := msgpack.Marshal(goldenElectionResult())
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if got := hex.EncodeToString(encoded); got != goldenElectionResultHex {
		t.Fatalf("shared result msgpack changed:\n got %s\nwant %s", got, goldenElectionResultHex)
	}
	var decoded Result
	if err := msgpack.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	again, err := msgpack.Marshal(decoded)
	if err != nil || hex.EncodeToString(again) != goldenElectionResultHex {
		t.Fatalf("round trip changed the payload: %v", err)
	}
}

func TestElectionKeysGolden(t *testing.T) {
	req := goldenElectionRequest()
	identity := responseElectionIdentity(req)
	for name, c := range map[string]struct{ got, want string }{
		"identity":   {identity, "5e3da01e08de4647d79fb339a398ccd736a7801f59afc112862374de8923fae9"},
		"state":      {responseElectionStateKey(identity), "haruki:bot:response-election:{5e3da01e08de4647d79fb339a398ccd736a7801f59afc112862374de8923fae9}:state"},
		"candidates": {responseElectionCandidatesKey(identity), "haruki:bot:response-election:{5e3da01e08de4647d79fb339a398ccd736a7801f59afc112862374de8923fae9}:candidates"},
		"roster":     {rosterKey(req.Platform, req.PlatformGroupID), "haruki:bot:response-election:roster:{9db39024f3acda3b2d1b02ccd04392749a1bad028183d2ecb03eae788a87f78b}"},
		"dedup":      {dedupKey(req), "haruki:bot:dedup:5e3da01e08de4647d79fb339a398ccd736a7801f59afc112862374de8923fae9"},
		"ratelimit":  {rateLimitKey(req), "haruki:bot:ratelimit:6540f9e528c0edb1b1b82c1f768b941061cd9760e14c0e9219d8f09fa20aa924"},
	} {
		if c.got != c.want {
			t.Errorf("%s = %q, want %q", name, c.got, c.want)
		}
	}
}
