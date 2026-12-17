package deck

import (
	"bytes"
	"crypto/sha256"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	json "haruki-cloud/internal/jsonutil"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/pjsk/render/snapshot"
)

// The members deck-service's UserData::loadFromJson reads
// (deck-service _cpp_src/src/data-provider/user-data.cpp:39-51, the same as
// USER_DATA_KEYS in _cpp_src/npm/haruki-sekai-deck-recommend-cpp/index.js)
// and the userGamedata fields UserGameData::fromJson reads
// (_cpp_src/src/user-data/user-gamedata.h). Changing either list is a
// contract change with deck-service: update this fixture only together with
// a deck-service change.
var (
	deckServiceUserdataKeysFixture = []string{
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
	deckServiceUserGamedataFieldsFixture = []string{
		"coin", "customProfileId", "deck", "exp", "rank", "totalExp", "userId", "virtualCoin",
	}
)

func TestDeckUserdataKeysMatchDeckService(t *testing.T) {
	if got := deckUserdataKeys[:]; !slices.Equal(got, deckServiceUserdataKeysFixture) {
		t.Fatalf("deckUserdataKeys = %v, want %v", got, deckServiceUserdataKeysFixture)
	}
	if got := deckUserGamedataFields[:]; !slices.Equal(got, deckServiceUserGamedataFieldsFixture) {
		t.Fatalf("deckUserGamedataFields = %v, want %v", got, deckServiceUserGamedataFieldsFixture)
	}
	// The payload writes keys in list order; sorted keeps it canonical.
	if !slices.IsSorted(deckServiceUserdataKeysFixture) || !slices.IsSorted(deckServiceUserGamedataFieldsFixture) {
		t.Fatal("deck userdata lists must be sorted")
	}
}

const fullUserdataFixture = `{
	"upload_time": 1700000000,
	"now": 1700000000000,
	"userGamedata": {"userId": 7, "name": "someone", "deck": 3, "rank": 250, "exp": 1, "totalExp": 2, "coin": 3, "virtualCoin": 4, "customProfileId": 5, "chargedCurrency": {"paid": 9}},
	"userProfile": {"word": "hi"},
	"userAreas": [{"areaId": 1, "areaItems": [{"areaItemId": 1, "level": 10}]}],
	"userCards": [{"cardId": 1001, "level": 60, "episodes": [{"cardEpisodeId": 1, "scenarioStatus": "already_read"}]}],
	"userChallengeLiveSoloDecks": [{"characterId": 1, "leader": 1001}],
	"userChallengeLiveSoloResults": [{"characterId": 1, "highScore": 1}],
	"userCharacters": [{"characterId": 1, "characterRank": 50}],
	"userDecks": [{"deckId": 1, "leader": 1001}],
	"userHonors": [{"honorId": 1, "level": 1}],
	"userProfileHonors": [{"seq": 1, "honorId": 1}],
	"userMusics": [{"musicId": 1}],
	"userMusicResults": [{"musicId": 1, "highScore": 1}],
	"userMysekaiCanvases": [{"cardId": 1001}],
	"userMysekaiFixtureGameCharacterPerformanceBonuses": [{"gameCharacterId": 1, "totalBonusRate": 10}],
	"userMysekaiGates": [{"mysekaiGateId": 1, "mysekaiGateLevel": 3}],
	"userMysekaiHarvestMaps": [{"mysekaiSiteId": 1}],
	"userWorldBloomSupportDecks": [{"gameCharacterId": 1}]
}`

func projectFixture(t *testing.T, data string) []byte {
	t.Helper()
	index, err := snapshot.IndexJSONObject([]byte(data))
	if err != nil {
		t.Fatalf("IndexJSONObject() error = %v", err)
	}
	out, err := projectDeckUserdata(index)
	if err != nil {
		t.Fatalf("projectDeckUserdata() error = %v", err)
	}
	return out
}

func TestProjectDeckUserdataKeepsExactlyTheDeckServiceMembers(t *testing.T) {
	out := projectFixture(t, fullUserdataFixture)
	var members map[string]json.RawMessage
	if err := json.Unmarshal(out, &members); err != nil {
		t.Fatalf("projection is not a JSON object: %v: %s", err, out)
	}
	keys := make([]string, 0, len(members))
	for key := range members {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	if !slices.Equal(keys, deckServiceUserdataKeysFixture) {
		t.Fatalf("projected keys = %v, want %v", keys, deckServiceUserdataKeysFixture)
	}
	// Values other than userGamedata are the original bytes.
	source, _ := snapshot.IndexJSONObject([]byte(fullUserdataFixture))
	for _, key := range deckServiceUserdataKeysFixture {
		if key == "userGamedata" {
			continue
		}
		if !bytes.Equal(members[key], source[key]) {
			t.Fatalf("%s = %s, want original %s", key, members[key], source[key])
		}
	}
	var gamedata map[string]any
	if err := json.Unmarshal(members["userGamedata"], &gamedata); err != nil {
		t.Fatalf("userGamedata: %v", err)
	}
	fields := make([]string, 0, len(gamedata))
	for field := range gamedata {
		fields = append(fields, field)
	}
	slices.Sort(fields)
	if !slices.Equal(fields, deckServiceUserGamedataFieldsFixture) {
		t.Fatalf("userGamedata fields = %v, want %v", fields, deckServiceUserGamedataFieldsFixture)
	}
}

// Equal deck content gives equal bytes (and so one deck-service hash), no
// matter upload_time, unrelated members or member order.
func TestProjectDeckUserdataIsDeterministic(t *testing.T) {
	first := projectFixture(t, fullUserdataFixture)
	reordered := `{
		"userMysekaiGates": [{"mysekaiGateId": 1, "mysekaiGateLevel": 3}],
		"userDecks": [{"deckId": 1, "leader": 1001}],
		"upload_time": 1800000000,
		"now": 1800000000000,
		"userMusics": [{"musicId": 2}],
		"brandNewSuiteKey": {"x": 1},
		"userHonors": [{"honorId": 1, "level": 1}],
		"userGamedata": {"virtualCoin": 4, "coin": 3, "name": "renamed", "totalExp": 2, "exp": 1, "rank": 250, "deck": 3, "userId": 7, "customProfileId": 5},
		"userCharacters": [{"characterId": 1, "characterRank": 50}],
		"userChallengeLiveSoloDecks": [{"characterId": 1, "leader": 1001}],
		"userCards": [{"cardId": 1001, "level": 60, "episodes": [{"cardEpisodeId": 1, "scenarioStatus": "already_read"}]}],
		"userAreas": [{"areaId": 1, "areaItems": [{"areaItemId": 1, "level": 10}]}],
		"userMysekaiCanvases": [{"cardId": 1001}],
		"userMysekaiFixtureGameCharacterPerformanceBonuses": [{"gameCharacterId": 1, "totalBonusRate": 10}]
	}`
	second := projectFixture(t, reordered)
	if !bytes.Equal(first, second) || sha256.Sum256(first) != sha256.Sum256(second) {
		t.Fatalf("equal deck content projected differently:\n%s\n%s", first, second)
	}
	changed := projectFixture(t, strings.Replace(reordered, `"characterRank": 50`, `"characterRank": 51`, 1))
	if bytes.Equal(first, changed) {
		t.Fatal("a deck-relevant change did not change the payload")
	}
}

func TestProjectDeckUserdataKeepsAbsenceAndNonObjectGamedata(t *testing.T) {
	out := projectFixture(t, `{"userCards": [], "userGamedata": null, "upload_time": 1}`)
	if string(out) != `{"userCards":[],"userGamedata":null}` {
		t.Fatalf("projection = %s", out)
	}
	if out := projectFixture(t, `{}`); string(out) != `{}` {
		t.Fatalf("empty projection = %s", out)
	}
	if _, err := projectDeckUserdata(map[string]json.RawMessage{"userGamedata": json.RawMessage(`{"userId":`)}); err == nil {
		t.Fatal("malformed userGamedata accepted")
	}
}

// The controller sends the projection: the bytes deck-service receives hold
// only the members it reads, and the trace records the projection.
func TestBuildAutoRecommendRequestUploadsProjectedUserdata(t *testing.T) {
	var uploaded map[string]json.RawMessage
	server := newUserDataCaptureServer(t, userDataCaptureServerConfig{hash: "projected-hash", rawPayload: &uploaded})
	defer server.Close()
	masterdataRoot := t.TempDir()
	if err := os.Mkdir(filepath.Join(masterdataRoot, "jp"), 0o755); err != nil {
		t.Fatalf("mkdir jp masterdata dir: %v", err)
	}
	ctx, trace := commandtrace.WithTrace(t.Context())
	controller := newTestDeckControllerWithMeta(t, RecommendConfig{
		Enabled:        true,
		ServiceBaseURL: server.URL,
		MasterdataDir:  masterdataRoot,
		DefaultAlgs:    []string{"ga"},
	}, &testMusicMetaSource{
		data: []byte(`[{"music_id":10000,"difficulty":"master","music_time":100,"event_rate":120,"base_score":1,"base_score_auto":1,"skill_score_solo":[1,1,1,1,1,1],"skill_score_auto":[1,1,1,1,1,1],"skill_score_multi":[1,1,1,1,1,1],"fever_score":1,"fever_end_time":1,"tap_count":100}]`),
	}).WithContext(ctx)

	if _, err := controller.BuildAutoRecommendRequest(AutoQuery{Region: "jp", RecommendType: "no_event", Algorithm: "ga"}); err != nil {
		t.Fatalf("BuildAutoRecommendRequest() error = %v", err)
	}
	keys := make([]string, 0, len(uploaded))
	for key := range uploaded {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	want := []string{"userAreas", "userCards", "userChallengeLiveSoloDecks", "userDecks", "userGamedata"}
	if !slices.Equal(keys, want) {
		t.Fatalf("uploaded keys = %v, want %v", keys, want)
	}
	if string(uploaded["userGamedata"]) != `{"deck":1,"rank":123,"userId":10001}` {
		t.Fatalf("uploaded userGamedata = %s", uploaded["userGamedata"])
	}
	for _, op := range []string{"deck.userdata_project", "deck.userdata_miss_new", "deck.userdata_upload"} {
		if stats, ok := traceOperation(trace.Snapshot(), op); !ok || stats.Count != 1 {
			t.Fatalf("%s = %+v, want one", op, stats)
		}
	}
}
