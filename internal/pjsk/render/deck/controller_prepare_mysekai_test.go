package deck

import (
	"bytes"
	stdjson "encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	json "haruki-cloud/internal/jsonutil"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/assets"
	"haruki-cloud/internal/pjsk/render/snapshot"
)

// deckMysekaiUpload is the MySekai part of a deck userdata upload, decoded
// the way the engine reads it (UserData::loadFromJson).
type deckMysekaiUpload struct {
	Canvases []snapshot.RawUserMysekaiCanvas `json:"userMysekaiCanvases"`
	Gates    []snapshot.RawUserMysekaiGate   `json:"userMysekaiGates"`
	Bonuses  []snapshot.RawUserFixtureBonus  `json:"userMysekaiFixtureGameCharacterPerformanceBonuses"`
}

const deckMysekaiSnapshotJSON = `{
	"now": 1700000000000,
	"userGamedata": {"userId": 10001, "name": "Deck User", "deck": 1, "rank": 123},
	"userDecks": [{"deckId": 1, "leader": 1001, "subLeader": 1002, "member1": 1001, "member2": 1002, "member3": 1003, "member4": 1004, "member5": 1005}],
	"userCards": [
		{"cardId": 1001, "level": 50, "skillLevel": 4, "masterRank": 1, "specialTrainingStatus": "not_done", "defaultImage": "normal", "episodes": []},
		{"cardId": 1005, "level": 60, "skillLevel": 4, "masterRank": 5, "specialTrainingStatus": "done", "defaultImage": "special_training", "episodes": []}
	],
	"userAreas": [{"areaItems": [{"areaItemId": 1, "level": 3}]}],
	"userMysekaiCanvases": [{"mysekaiFixtureId": 77, "cardId": 1001, "isSpecialTraining": true, "quantity": 1}],
	"userMysekaiGates": [{"mysekaiGateId": 1, "mysekaiGateSkinId": 3, "mysekaiGateLevel": 2, "visitCount": 9}],
	"userMysekaiFixtureGameCharacterPerformanceBonuses": [{"gameCharacterId": 2, "totalBonusRate": 1.5}]
}`

func useDeckTestSnapshot(t *testing.T, controller *Controller, userJSON string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "user.json")
	if err := os.WriteFile(path, []byte(userJSON), 0o644); err != nil {
		t.Fatalf("write user snapshot: %v", err)
	}
	controller.snapshot = snapshot.NewLocalFileServiceWithContext(t.Context(), nil, assets.NewAssetHelper(dir, nil), snapshot.LocalFileConfig{
		DefaultRegion: renderregion.JP,
		UserJSON:      path,
	})
}

func decodeDeckMysekaiUpload(t *testing.T, encoded []byte) (deckMysekaiUpload, map[string]json.RawMessage) {
	t.Helper()
	var upload deckMysekaiUpload
	if err := json.Unmarshal(encoded, &upload); err != nil {
		t.Fatalf("decode upload: %v", err)
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &members); err != nil {
		t.Fatalf("decode upload members: %v", err)
	}
	return upload, members
}

func assertMaxProfileMysekaiUpload(t *testing.T, raw *snapshot.RawUserData, encoded []byte) {
	t.Helper()
	upload, _ := decodeDeckMysekaiUpload(t, encoded)
	wantGates := []snapshot.RawUserMysekaiGate{
		{MysekaiGateID: 1, MysekaiGateLevel: 40},
		{MysekaiGateID: 2, MysekaiGateLevel: 40},
		{MysekaiGateID: 3, MysekaiGateLevel: 40},
		{MysekaiGateID: 4, MysekaiGateLevel: 40},
		{MysekaiGateID: 5, MysekaiGateLevel: 40},
	}
	if !reflect.DeepEqual(upload.Gates, wantGates) {
		t.Fatalf("uploaded gates = %+v, want %+v", upload.Gates, wantGates)
	}
	wantBonuses := []snapshot.RawUserFixtureBonus{
		{GameCharacterID: 1, TotalBonusRate: 100},
		{GameCharacterID: 5, TotalBonusRate: 42},
	}
	if !reflect.DeepEqual(upload.Bonuses, wantBonuses) {
		t.Fatalf("uploaded fixture bonuses = %+v, want %+v", upload.Bonuses, wantBonuses)
	}
	if len(raw.UserMysekaiCanvases) == 0 || !reflect.DeepEqual(upload.Canvases, raw.UserMysekaiCanvases) {
		t.Fatalf("uploaded canvases = %+v, want the preset's %+v", upload.Canvases, raw.UserMysekaiCanvases)
	}
}

// A max-profile request on a real snapshot uploads the preset's MySekai
// arrays, replacing the user's own ones.
func TestPrepareRecommendUserDataMaxProfileReplacesMysekaiArrays(t *testing.T) {
	controller := newTestDeckController(t, RecommendConfig{})
	useDeckTestSnapshot(t, controller, deckMysekaiSnapshotJSON)

	raw, encoded, err := controller.prepareRecommendUserData(renderregion.JP, "event", AutoQuery{MaxProfile: true}, map[string]any{})
	if err != nil {
		t.Fatalf("prepareRecommendUserData() error = %v", err)
	}
	assertMaxProfileMysekaiUpload(t, raw, encoded)
	if bytes.Contains(encoded, []byte(`"mysekaiFixtureId":77`)) || bytes.Contains(encoded, []byte(`"gameCharacterId":2`)) {
		t.Fatalf("upload kept the user's own MySekai arrays: %s", encoded)
	}
}

// A max-profile request on a snapshot without MySekai data adds the preset's
// arrays.
func TestPrepareRecommendUserDataMaxProfileAddsMysekaiArrays(t *testing.T) {
	controller := newTestDeckController(t, RecommendConfig{})
	if original := controller.snapshot.RawData(); original == nil || len(original.UserMysekaiGates) != 0 || len(original.UserMysekaiCanvases) != 0 {
		t.Fatal("fixture snapshot unexpectedly carries MySekai data")
	}

	raw, encoded, err := controller.prepareRecommendUserData(renderregion.JP, "event", AutoQuery{MaxProfile: true}, map[string]any{})
	if err != nil {
		t.Fatalf("prepareRecommendUserData() error = %v", err)
	}
	assertMaxProfileMysekaiUpload(t, raw, encoded)
}

// Preparation that does not touch MySekai keeps the original bytes of the
// MySekai arrays, fields the typed model does not carry included, and does
// not add arrays the snapshot lacks.
func TestPrepareRecommendUserDataWithoutPresetKeepsMysekaiArrays(t *testing.T) {
	controller := newTestDeckController(t, RecommendConfig{})
	useDeckTestSnapshot(t, controller, deckMysekaiSnapshotJSON)
	level := 10
	query := AutoQuery{ExcludedCards: []int{1005}, AreaItemLevel: &level}

	_, encoded, err := controller.prepareRecommendUserData(renderregion.JP, "event", query, map[string]any{})
	if err != nil {
		t.Fatalf("prepareRecommendUserData() error = %v", err)
	}
	_, members := decodeDeckMysekaiUpload(t, encoded)
	var original map[string]json.RawMessage
	if err := json.Unmarshal([]byte(deckMysekaiSnapshotJSON), &original); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"userMysekaiCanvases", "userMysekaiGates", "userMysekaiFixtureGameCharacterPerformanceBonuses"} {
		got, want := compactJSON(t, members[key]), compactJSON(t, original[key])
		if got != want {
			t.Fatalf("%s = %s, want original %s", key, got, want)
		}
	}

	plain := newTestDeckController(t, RecommendConfig{})
	_, encoded, err = plain.prepareRecommendUserData(renderregion.JP, "event", query, map[string]any{})
	if err != nil {
		t.Fatalf("prepareRecommendUserData() error = %v", err)
	}
	_, members = decodeDeckMysekaiUpload(t, encoded)
	for _, key := range []string{"userMysekaiCanvases", "userMysekaiGates", "userMysekaiFixtureGameCharacterPerformanceBonuses"} {
		if _, ok := members[key]; ok {
			t.Fatalf("upload added %s the snapshot did not have", key)
		}
	}
}

func compactJSON(t *testing.T, value json.RawMessage) string {
	t.Helper()
	var buf bytes.Buffer
	if err := stdjson.Compact(&buf, value); err != nil {
		t.Fatalf("compact %s: %v", value, err)
	}
	return buf.String()
}
