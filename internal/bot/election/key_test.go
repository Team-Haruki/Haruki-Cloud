package election

import (
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"haruki-cloud/internal/onebot11"

	"github.com/shamaton/msgpack/v3"
)

func TestResponseElectionIdentityIncludesRequestSemantics(t *testing.T) {
	base := responseElectionIdentityTestRequest()
	baseIdentity := responseElectionIdentity(base)
	tests := []struct {
		name   string
		mutate func(*Request)
	}{
		{name: "platform", mutate: func(req *Request) { req.Platform = "discord" }},
		{name: "group", mutate: func(req *Request) { req.PlatformGroupID = "group-2" }},
		{name: "user", mutate: func(req *Request) { req.PlatformUserID = "user-2" }},
		{name: "matched command", mutate: func(req *Request) { req.MatchedCommand = "/另一条指令" }},
		{name: "policy", mutate: func(req *Request) { req.Policy = "enforce" }},
		{name: "arguments", mutate: func(req *Request) { req.Message[0] = onebot11.Text("/查卡 1002") }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			changed := responseElectionIdentityTestRequest()
			test.mutate(&changed)
			if got := responseElectionIdentity(changed); got == baseIdentity {
				t.Fatalf("identity did not change after mutating %s", test.name)
			}
		})
	}
}

func TestResponseElectionIdentityExcludesBotAndEventTime(t *testing.T) {
	first := responseElectionIdentityTestRequest()
	first.BotID = "bot-a"
	first.EventTime = 1700000000
	second := responseElectionIdentityTestRequest()
	second.BotID = "bot-b"
	second.EventTime = 1700000001

	if got, want := responseElectionIdentity(second), responseElectionIdentity(first); got != want {
		t.Fatalf("bot or event time changed event identity: got %s, want %s", got, want)
	}
}

func TestResponseElectionIdentityIgnoresNonTextAdapterSegments(t *testing.T) {
	first := responseElectionIdentityTestRequest()
	first.Message = onebot11.Message{onebot11.At("bot-self-a"), onebot11.Text("/查卡 1001")}
	second := responseElectionIdentityTestRequest()
	second.Message = onebot11.Message{onebot11.Image("adapter.png", ""), onebot11.Text("/查卡 1001"), onebot11.At("different-user")}

	if got, want := responseElectionIdentity(second), responseElectionIdentity(first); got != want {
		t.Fatalf("non-text adapter segments changed identity: got %s, want %s", got, want)
	}
	second.Message[1] = onebot11.Text("/查卡 1002")
	if got, same := responseElectionIdentity(second), responseElectionIdentity(first); got == same {
		t.Fatalf("changed command arguments did not change identity: %s", got)
	}
}

func TestResponseElectionIdentityNormalizesCommandWhitespaceAndCase(t *testing.T) {
	first := responseElectionIdentityTestRequest()
	first.MatchedCommand = "/CARD"
	first.Message = onebot11.Message{onebot11.Text(" /CARD   +662 ")}
	second := responseElectionIdentityTestRequest()
	second.MatchedCommand = "/card"
	second.Message = onebot11.Message{onebot11.Text("/card "), onebot11.Text("+662")}

	if got, want := responseElectionIdentity(second), responseElectionIdentity(first); got != want {
		t.Fatalf("equivalent command arguments changed identity: got %s, want %s", got, want)
	}
}

func TestResponseElectionIdentityIsJSONMsgPackEquivalent(t *testing.T) {
	original := responseElectionIdentityTestRequest()
	original.Message = append(original.Message, onebot11.Segment{
		Type: "meta",
		Data: map[string]any{
			"count":  7,
			"nested": map[string]any{"enabled": true, "label": "same"},
		},
	})

	// The transport decodes Message from JSON or MsgPack; segment data then
	// differs in its dynamic types but must yield the same identity.
	jsonPayload, err := json.Marshal(original.Message)
	if err != nil {
		t.Fatalf("json marshal: %v", err)
	}
	fromJSON := original
	fromJSON.Message = nil
	if err := json.Unmarshal(jsonPayload, &fromJSON.Message); err != nil {
		t.Fatalf("json unmarshal: %v", err)
	}

	msgpackPayload, err := msgpack.Marshal(original.Message)
	if err != nil {
		t.Fatalf("msgpack marshal: %v", err)
	}
	fromMsgPack := original
	fromMsgPack.Message = nil
	if err := msgpack.Unmarshal(msgpackPayload, &fromMsgPack.Message); err != nil {
		t.Fatalf("msgpack unmarshal: %v", err)
	}

	if got, want := responseElectionIdentity(fromMsgPack), responseElectionIdentity(fromJSON); got != want {
		t.Fatalf("transport changed identity:\nmsgpack=%s\njson=%s", got, want)
	}
}

func TestResponseElectionIdentityUsesLengthPrefixes(t *testing.T) {
	first := responseElectionIdentityTestRequest()
	first.Platform = "a|b"
	first.PlatformGroupID = "c"
	second := responseElectionIdentityTestRequest()
	second.Platform = "a"
	second.PlatformGroupID = "b|c"

	if got, other := responseElectionIdentity(first), responseElectionIdentity(second); got == other {
		t.Fatalf("field-boundary collision produced identity %s", got)
	}
}

func TestResponseElectionIdentityAndRedisKeys(t *testing.T) {
	request := responseElectionIdentityTestRequest()
	identity := responseElectionIdentity(request)
	if len(identity) != sha256HexLength {
		t.Fatalf("identity length = %d, want %d", len(identity), sha256HexLength)
	}
	if _, err := hex.DecodeString(identity); err != nil {
		t.Fatalf("identity is not hex: %v", err)
	}

	stateKey := responseElectionStateKey(identity)
	candidatesKey := responseElectionCandidatesKey(identity)
	wantSlot := "{" + identity + "}"
	if !strings.Contains(stateKey, wantSlot) || !strings.Contains(candidatesKey, wantSlot) {
		t.Fatalf("keys do not share Redis hash tag: state=%q candidates=%q", stateKey, candidatesKey)
	}
	if want := "haruki:bot:response-election:" + wantSlot + ":state"; stateKey != want {
		t.Fatalf("state key = %q, want %q", stateKey, want)
	}
	if want := "haruki:bot:response-election:" + wantSlot + ":candidates"; candidatesKey != want {
		t.Fatalf("candidates key = %q, want %q", candidatesKey, want)
	}
	if want := "haruki:bot:dedup:" + identity; dedupKey(request) != want {
		t.Fatalf("dedup key = %q, want %q", dedupKey(request), want)
	}
}

const sha256HexLength = 64

func responseElectionIdentityTestRequest() Request {
	return Request{
		Platform:        "qq",
		PlatformUserID:  "user-1",
		PlatformGroupID: "group-1",
		MatchedCommand:  "/查卡",
		Message: onebot11.Message{
			onebot11.Text("/查卡 1001"),
			onebot11.At("123456"),
			onebot11.Image("image.png", "https://example.invalid/image.png"),
		},
	}
}
