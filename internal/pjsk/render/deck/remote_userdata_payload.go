package deck

import (
	"bytes"
	"fmt"
	"strconv"

	json "haruki-cloud/internal/jsonutil"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/pjsk/render/snapshot"
)

// deckUserdataKeys are the top-level userdata members deck-service reads, in
// the (sorted) order the payload writes them. Everything else in the merged
// suite + MySekai snapshot (upload_time, now, music results, missions,
// MySekai harvest maps, ...) is never read, so it is not uploaded: it only
// cost bytes, hashing and compression, and changed the hash for nothing.
//
// Source (deck-service): the Rust side never parses userdata. handlers.rs
// cache_userdata stores the uploaded string as is (userdata_cache.rs) and
// ensure_userdata_hash replays those bytes into the engine. The C++ engine
// parses it only in UserData::loadFromJson
// (_cpp_src/src/data-provider/user-data.cpp:39-51), reached from
// cache_userdata and the legacy user_data_str path
// (cpp_bridge/deck_recommend_c.cpp). The npm wrapper projects to the same
// list (_cpp_src/npm/haruki-sekai-deck-recommend-cpp/index.js
// USER_DATA_KEYS). userGamedata, userAreas, userCards, userCharacters and
// userHonors are required there ("user data key not found"); the others are
// optional. userWorldBloomSupportDecks is declared on UserData but never
// loaded. Re-check this list when deck-service's loadFromJson changes.
var deckUserdataKeys = [...]string{
	"userAreas",
	"userCards",
	"userChallengeLiveSoloDecks",
	"userCharacters",
	"userDecks",
	"userGamedata",
	"userHonors",
	"userMysekaiCanvases",
	"userMysekaiFixtureGameCharacterPerformanceBonuses",
	"userMysekaiGates",
}

// deckUserGamedataFields are the userGamedata fields deck-service parses
// (UserGameData::fromJson, _cpp_src/src/user-data/user-gamedata.h:17-26),
// sorted. Name, profile and the other fields are dropped.
var deckUserGamedataFields = [...]string{
	"coin",
	"customProfileId",
	"deck",
	"exp",
	"rank",
	"totalExp",
	"userId",
	"virtualCoin",
}

// deckUserdataPayload is the userdata sent to deck-service for the
// controller's snapshot: the deck-service members only (see
// projectDeckUserdata). The result is a new buffer the caller owns.
func (c *Controller) deckUserdataPayload() ([]byte, error) {
	ctx := c.contextOrBackground()
	finish := commandtrace.MeasureOperation(ctx, "deck.userdata_project")
	defer finish()
	index, err := snapshot.RawTopLevelView(c.snapshot)
	if err != nil {
		return nil, fmt.Errorf("decode raw user snapshot: %w", err)
	}
	payload, err := projectDeckUserdata(index)
	if err != nil {
		return nil, err
	}
	if c.logger != nil {
		full := 0
		if raw, err := snapshot.RawBytesView(c.snapshot); err == nil {
			full = len(raw)
		}
		c.logger.DebugContext(ctx, "deck userdata projected",
			"snapshot_bytes", full, "userdata_bytes", len(payload))
	}
	return payload, nil
}

// projectDeckUserdata writes the deck-service members of a top-level userdata
// index (deckUserdataKeys, userGamedata reduced to deckUserGamedataFields) as
// one JSON object in a fixed key order. Values keep their original bytes and
// absent members stay absent, so equal deck-relevant content gives equal
// bytes, and so the same deck-service hash, whatever else the snapshot holds.
func projectDeckUserdata(index map[string]json.RawMessage) ([]byte, error) {
	size := 2
	for _, key := range deckUserdataKeys {
		if value, ok := index[key]; ok {
			size += len(key) + len(value) + 4
		}
	}
	out := bytes.NewBuffer(make([]byte, 0, size))
	out.WriteByte('{')
	first := true
	for _, key := range deckUserdataKeys {
		value, ok := index[key]
		if !ok {
			continue
		}
		if key == "userGamedata" {
			projected, err := projectJSONObjectFields(value, deckUserGamedataFields[:])
			if err != nil {
				return nil, fmt.Errorf("decode raw user snapshot userGamedata: %w", err)
			}
			value = projected
		}
		if !first {
			out.WriteByte(',')
		}
		first = false
		writeJSONMember(out, key, value)
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}

// projectJSONObjectFields keeps the listed members of a JSON object, in the
// listed order. A value that is not an object (null included) is returned as
// is: the engine treats it the way it did before.
func projectJSONObjectFields(value json.RawMessage, fields []string) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(value)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return value, nil
	}
	members, err := snapshot.IndexJSONObject(trimmed)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	out.WriteByte('{')
	first := true
	for _, field := range fields {
		member, ok := members[field]
		if !ok {
			continue
		}
		if !first {
			out.WriteByte(',')
		}
		first = false
		writeJSONMember(&out, field, member)
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}

// writeJSONMember writes "key":value. Keys are fixed ASCII identifiers.
func writeJSONMember(out *bytes.Buffer, key string, value []byte) {
	out.WriteString(strconv.Quote(key))
	out.WriteByte(':')
	out.Write(value)
}
