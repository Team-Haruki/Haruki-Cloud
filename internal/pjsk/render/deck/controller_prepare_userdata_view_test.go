package deck

import (
	"bytes"
	"fmt"
	"reflect"
	"strings"
	"testing"

	json "haruki-cloud/internal/jsonutil"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/snapshot"
)

// testJSONArrayObjects splits a decoded JSON array into its object elements.
func testJSONArrayObjects(value any) []map[string]any {
	items, _ := value.([]any)
	result := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if object, ok := item.(map[string]any); ok {
			result = append(result, object)
		}
	}
	return result
}

func TestPrepareRecommendUserDataLeavesSharedSnapshotUntouched(t *testing.T) {
	controller := newTestDeckController(t, RecommendConfig{})
	service, ok := controller.snapshot.(*snapshot.Service)
	if !ok {
		t.Fatalf("test snapshot type = %T, want *snapshot.Service", controller.snapshot)
	}
	beforeBytes, err := service.RawBytes()
	if err != nil {
		t.Fatalf("RawBytes() error = %v", err)
	}
	beforeData, err := snapshot.CloneRawUserData(service.RawData())
	if err != nil {
		t.Fatalf("CloneRawUserData() error = %v", err)
	}

	view, err := service.RawBytesView()
	if err != nil || len(view) == 0 {
		t.Fatalf("RawBytesView() = %d bytes, %v", len(view), err)
	}

	// Fast path: no option needs preparation, so the typed snapshot is lent
	// and the payload is the deck projection in a buffer of its own.
	raw, encoded, err := controller.prepareRecommendUserData(renderregion.JP, "no_event", AutoQuery{}, map[string]any{})
	if err != nil {
		t.Fatalf("fast path error = %v", err)
	}
	if raw != service.RawData() || &encoded[0] == &view[0] || len(encoded) >= len(view) {
		t.Fatalf("fast path payload = %d bytes (snapshot %d), lent raw = %v", len(encoded), len(view), raw == service.RawData())
	}
	for i := range encoded {
		encoded[i] = 'x'
	}

	level := 10
	raw, encoded, err = controller.prepareRecommendUserData(renderregion.JP, "no_event", AutoQuery{ExcludedCards: []int{1005}, AreaItemLevel: &level}, map[string]any{})
	if err != nil {
		t.Fatalf("prepared path error = %v", err)
	}
	if raw == service.RawData() || len(raw.UserCards) != 4 {
		t.Fatalf("prepared raw = %p with %d cards", raw, len(raw.UserCards))
	}
	// Mutate everything the caller received; the cached snapshot must not move.
	raw.UserCards[0].Level = 999
	raw.UserCards[0].Episodes = append(raw.UserCards[0].Episodes, snapshot.RawUserCardEpisode{CardEpisodeID: 9})
	if len(raw.UserAreas) > 0 && len(raw.UserAreas[0].AreaItems) > 0 {
		raw.UserAreas[0].AreaItems[0].Level = 99
	}
	raw.UserDecks[0].Leader = 4242
	for i := range encoded {
		encoded[i] = 'x'
	}

	afterBytes, err := service.RawBytes()
	if err != nil {
		t.Fatalf("RawBytes() error = %v", err)
	}
	if !bytes.Equal(beforeBytes, afterBytes) {
		t.Fatal("preparing user data changed the shared raw JSON")
	}
	if !reflect.DeepEqual(beforeData, service.RawData()) {
		t.Fatal("preparing user data changed the shared typed snapshot")
	}
}

func TestEncodePreparedRecommendUserDataPatchesOnlyPreparedMembers(t *testing.T) {
	original := &snapshot.RawUserData{
		UserCards: []snapshot.RawUserCard{
			{CardID: 1, Level: 10, SpecialTrainingStatus: "none", DefaultImage: "normal"},
			{CardID: 2, Level: 20, SpecialTrainingStatus: "none", DefaultImage: "normal"},
		},
	}
	raw, err := snapshot.CloneRawUserData(original)
	if err != nil {
		t.Fatalf("CloneRawUserData() error = %v", err)
	}
	raw.UserCards[1].Level = 60
	raw.UserAreas = []snapshot.RawUserArea{{AreaItems: []snapshot.RawUserAreaItem{{AreaItemID: 7, Level: 4}}}}

	originalJSON := []byte(`{
		"userCards": [
			{"cardId": 1, "level": 10, "specialTrainingStatus": "none", "defaultImage": "normal", "note": "café", "big": 9007199254740993, "episodes": null},
			{"cardId": 2, "level": 20, "specialTrainingStatus": "none", "defaultImage": "normal", "keep": {"deep": [1, 2.50]}}
		],
		"userAreas": [{"areaId": 5, "areaItems": [{"areaItemId": 7, "level": 1, "legacy": true}], "userAreaStatus": null}],
		"userMusics": [{"musicId": 1, "score": 1.250}],
		"dup": 1,
		"dup": 2
	}`)
	encoded, err := encodePreparedRecommendUserData(originalJSON, original, raw)
	if err != nil {
		t.Fatalf("encodePreparedRecommendUserData() error = %v", err)
	}

	// Untouched fields keep their original bytes (compacted).
	for _, fragment := range []string{
		`"note":"café"`,
		`"big":9007199254740993`,
		`"keep":{"deep":[1,2.50]}`,
		`"legacy":true`,
		`"userAreaStatus":{}`,
		`"userHonors":[]`,
	} {
		if !strings.Contains(string(encoded), fragment) {
			t.Fatalf("encoded snapshot lacks %s: %s", fragment, encoded)
		}
	}
	// Members deck-service does not read are not sent.
	for _, dropped := range []string{`"userMusics"`, `"dup"`, `"userProfileHonors"`} {
		if strings.Contains(string(encoded), dropped) {
			t.Fatalf("encoded snapshot kept %s: %s", dropped, encoded)
		}
	}
	if strings.Contains(string(encoded), `"episodes":null`) {
		t.Fatalf("null episodes survived: %s", encoded)
	}

	var decoded struct {
		UserCards []map[string]any `json:"userCards"`
		UserAreas []struct {
			AreaID    int              `json:"areaId"`
			AreaItems []map[string]any `json:"areaItems"`
		} `json:"userAreas"`
	}
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("decode encoded snapshot: %v", err)
	}
	if len(decoded.UserCards) != 2 || decoded.UserCards[0]["level"] != float64(10) || decoded.UserCards[1]["level"] != float64(60) {
		t.Fatalf("encoded cards = %#v", decoded.UserCards)
	}
	if len(decoded.UserAreas) != 1 || decoded.UserAreas[0].AreaID != 5 || len(decoded.UserAreas[0].AreaItems) != 1 || decoded.UserAreas[0].AreaItems[0]["level"] != float64(4) {
		t.Fatalf("encoded areas = %#v", decoded.UserAreas)
	}
}

func TestMergePreparedUserCardsUsesFirstTypedMatch(t *testing.T) {
	// FindUserCard semantics: with a duplicated card ID the first typed entry
	// decides whether the original JSON object can be reused unchanged.
	originalCards := []snapshot.RawUserCard{{CardID: 1, Level: 10}, {CardID: 1, Level: 20}}
	merged, err := mergePreparedUserCards(json.RawMessage(`[{"cardId":1,"level":10,"extra":"x"}]`), originalCards, []snapshot.RawUserCard{{CardID: 1, Level: 10}})
	if err != nil || len(merged) != 1 {
		t.Fatalf("merged = %#v, %v", merged, err)
	}
	if string(merged[0]["extra"]) != `"x"` || string(merged[0]["level"]) != "10" {
		t.Fatalf("unchanged card not reused: %#v", merged[0])
	}
}

func BenchmarkEncodePreparedRecommendUserData(b *testing.B) {
	const cardCount = 1500
	original := &snapshot.RawUserData{UserCards: make([]snapshot.RawUserCard, cardCount)}
	var doc strings.Builder
	doc.WriteString(`{"userGamedata":{"userId":1},"userCards":[`)
	for i := range cardCount {
		original.UserCards[i] = snapshot.RawUserCard{CardID: i + 1, Level: 50, MasterRank: 5, SpecialTrainingStatus: "done", DefaultImage: "special_training"}
		if i > 0 {
			doc.WriteByte(',')
		}
		fmt.Fprintf(&doc, `{"cardId":%d,"level":50,"masterRank":5,"specialTrainingStatus":"done","defaultImage":"special_training","exp":123,"createdAt":1700000000000}`, i+1)
	}
	doc.WriteString(`],"userMusics":[`)
	for i := range 600 {
		if i > 0 {
			doc.WriteByte(',')
		}
		fmt.Fprintf(&doc, `{"musicId":%d,"userMusicDifficultyStatuses":[{"musicDifficulty":"master","userMusicResults":[{"playResult":"full_combo","highScore":1234567}]}]}`, i+1)
	}
	doc.WriteString(`]}`)
	originalJSON := []byte(doc.String())
	raw, err := snapshot.CloneRawUserData(original)
	if err != nil {
		b.Fatal(err)
	}
	for i := range raw.UserCards {
		if i%3 == 0 {
			raw.UserCards[i].Level = 60
		}
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(originalJSON)))
	for b.Loop() {
		if _, err := encodePreparedRecommendUserData(originalJSON, original, raw); err != nil {
			b.Fatal(err)
		}
	}
}
