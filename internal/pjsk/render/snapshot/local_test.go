package snapshot

import (
	json "haruki-cloud/internal/jsonutil"
	"os"
	"path/filepath"
	"strings"
	"testing"

	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/assets"
)

func TestNewLocalFileServiceSupportsExtendedJSONExport(t *testing.T) {
	tempDir := t.TempDir()
	userJSONPath := filepath.Join(tempDir, "collections.suite.json")
	userJSON := `[{
		"_id": {"$numberLong": "1000000001"},
		"server": "jp",
		"now": {"$numberLong": "1774852453796"},
		"userGamedata": {
			"userId": {"$numberLong": "1000000001"},
			"name": "Deck User",
			"deck": 1,
			"rank": 123
		},
		"userProfile": {"profileImageType": "default"},
		"userDecks": [{"deckId": 1, "leader": 1001, "subLeader": 0, "member1": 0, "member2": 0, "member3": 0, "member4": 0, "member5": 0}],
		"userCards": [{"cardId": 1001, "level": 50, "masterRank": 1, "specialTrainingStatus": "not_done", "defaultImage": "normal", "episodes": []}],
		"userAreas": [],
		"userCharacters": [],
		"userHonors": []
	}]`
	if err := os.WriteFile(userJSONPath, []byte(userJSON), 0o644); err != nil {
		t.Fatalf("write user snapshot: %v", err)
	}

	service := NewLocalFileServiceWithContext(t.Context(), nil, assets.NewAssetHelper(tempDir, nil), LocalFileConfig{
		DefaultRegion: renderregion.JP,
		UserJSON:      userJSONPath,
	})
	if err := service.Require(); err != nil {
		t.Fatalf("Require returned error: %v", err)
	}

	raw := service.RawData()
	if raw == nil {
		t.Fatal("expected raw data")
	}
	if raw.UserGamedata.UserID != 1000000001 {
		t.Fatalf("unexpected user id: %d", raw.UserGamedata.UserID)
	}
	if raw.Now != 1774852453796 {
		t.Fatalf("unexpected now timestamp: %d", raw.Now)
	}
	if strings.TrimSpace(service.RawFilePath()) == "" {
		t.Fatalf("expected normalized raw file path")
	}

	rawBytes, err := service.RawBytes()
	if err != nil {
		t.Fatalf("RawBytes returned error: %v", err)
	}
	if strings.Contains(string(rawBytes), "$numberLong") {
		t.Fatalf("expected normalized raw bytes, got: %s", string(rawBytes))
	}

	var payload map[string]any
	if err := json.Unmarshal(rawBytes, &payload); err != nil {
		t.Fatalf("decode normalized raw bytes: %v", err)
	}
	if _, ok := payload["userGamedata"].(map[string]any); !ok {
		t.Fatalf("unexpected normalized payload: %+v", payload["userGamedata"])
	}

	frameBytes, err := service.RawValue("userDecks")
	if err != nil {
		t.Fatalf("RawValue returned error: %v", err)
	}

	var decks []map[string]any
	if err := json.Unmarshal(frameBytes, &decks); err != nil {
		t.Fatalf("decode raw value: %v", err)
	}
	if len(decks) != 1 {
		t.Fatalf("unexpected deck count: %d", len(decks))
	}
}

func TestMergeMySekaiDataPreservesSuiteUserGamedata(t *testing.T) {
	suiteJSON := []byte(`{
		"now": 1710000000,
		"userGamedata": {"userId": 12345004, "name": "Suite User", "deck": 1, "rank": 100, "coin": 0},
		"userProfile": {"profileImageType": "default"},
		"userDecks": [{"deckId": 1, "leader": 1001, "subLeader": 0, "member1": 0, "member2": 0, "member3": 0, "member4": 0, "member5": 0}],
		"userCards": [{"cardId": 1001, "level": 50, "masterRank": 1, "specialTrainingStatus": "not_done", "defaultImage": "normal", "episodes": []}]
	}`)
	mysekaiJSON := []byte(`{
		"now": 1710000100,
		"upload_time": 1710000200,
		"source": "toolbox_live",
		"userGamedata": {"userId": 12345000, "name": "Wrong User", "deck": 9, "rank": 1, "coin": 999},
		"updatedResources": {
			"userMysekaiGamedata": {"mysekaiRank": 12}
		}
	}`)

	merged, err := mergeMySekaiData(suiteJSON, mysekaiJSON)
	if err != nil {
		t.Fatalf("mergeMySekaiData() error = %v", err)
	}

	service, err := NewFromBytesWithContext(t.Context(), nil, assets.NewAssetHelper("", nil), renderregion.JP, suiteJSON, mysekaiJSON, nil)
	if err != nil {
		t.Fatalf("NewFromBytesWithContext() error = %v", err)
	}

	raw := service.RawData()
	if raw == nil {
		t.Fatal("expected merged raw data")
	}
	if raw.UserGamedata.UserID != 12345004 {
		t.Fatalf("expected suite user id to be preserved, got %d", raw.UserGamedata.UserID)
	}
	if raw.UserGamedata.Name != "Suite User" {
		t.Fatalf("expected suite user name to be preserved, got %q", raw.UserGamedata.Name)
	}
	if !strings.Contains(string(merged), `"upload_time":1710000200`) {
		t.Fatalf("expected mysekai metadata to be merged, got %s", string(merged))
	}
}

func TestMergeMySekaiDataPreservesSuiteUserGamedataFromUpdatedResources(t *testing.T) {
	suiteJSON := []byte(`{
		"now": 1710000000,
		"userGamedata": {"userId": 470000000000024, "name": "Suite User", "deck": 1, "rank": 100, "coin": 0},
		"userProfile": {"profileImageType": "default"},
		"userDecks": [{"deckId": 1, "leader": 1001, "subLeader": 0, "member1": 0, "member2": 0, "member3": 0, "member4": 0, "member5": 0}],
		"userCards": [{"cardId": 1001, "level": 50, "masterRank": 1, "specialTrainingStatus": "not_done", "defaultImage": "normal", "episodes": []}]
	}`)
	mysekaiJSON := []byte(`{
		"now": 1710000100,
		"upload_time": 1710000200,
		"source": "toolbox_live",
		"updatedResources": {
			"userGamedata": {"userId": 470000000758000, "name": "Wrong User", "deck": 9, "rank": 1, "coin": 999},
			"userMysekaiGamedata": {"mysekaiRank": 12}
		}
	}`)

	service, err := NewFromBytesWithContext(t.Context(), nil, assets.NewAssetHelper("", nil), renderregion.EN, suiteJSON, mysekaiJSON, nil)
	if err != nil {
		t.Fatalf("NewFromBytesWithContext() error = %v", err)
	}

	raw := service.RawData()
	if raw == nil {
		t.Fatal("expected merged raw data")
	}
	if raw.UserGamedata.UserID != 470000000000024 {
		t.Fatalf("expected suite user id to be preserved, got %d", raw.UserGamedata.UserID)
	}
	if raw.UserGamedata.Name != "Suite User" {
		t.Fatalf("expected suite user name to be preserved, got %q", raw.UserGamedata.Name)
	}

	card := service.ProfileCard(renderregion.EN)
	if card == nil || card.Profile == nil {
		t.Fatalf("expected profile card, got %+v", card)
	}
	if card.Profile.ID != "470000000000024" {
		t.Fatalf("expected profile card id to use suite user id, got %q", card.Profile.ID)
	}
	if card.MysekaiLevel != nil {
		t.Fatalf("expected plain suite profile card to not set mysekai level, got %+v", card.MysekaiLevel)
	}
}

func TestMergeMySekaiDataPreservesSuiteCharacterTalkReads(t *testing.T) {
	suiteJSON := []byte(`{
		"now": 1710000000,
		"userGamedata": {"userId": 12345004, "name": "Suite User", "deck": 1, "rank": 100, "coin": 0},
		"userProfile": {"profileImageType": "default"},
		"userDecks": [{"deckId": 1, "leader": 1001, "subLeader": 0, "member1": 0, "member2": 0, "member3": 0, "member4": 0, "member5": 0}],
		"userCards": [{"cardId": 1001, "level": 50, "masterRank": 1, "specialTrainingStatus": "not_done", "defaultImage": "normal", "episodes": []}],
		"userMysekaiCharacterTalks": [{"mysekaiCharacterTalkId": 33, "isRead": true}]
	}`)
	mysekaiJSON := []byte(`{
		"now": 1710000100,
		"upload_time": 1710000200,
		"source": "toolbox_live",
		"updatedResources": {
			"userMysekaiCharacterTalks": [{"mysekaiCharacterTalkId": 33, "isRead": false}],
			"userMysekaiGamedata": {"mysekaiRank": 12}
		}
	}`)

	merged, err := mergeMySekaiData(suiteJSON, mysekaiJSON)
	if err != nil {
		t.Fatalf("mergeMySekaiData() error = %v", err)
	}

	var payload map[string]any
	if err := json.Unmarshal(merged, &payload); err != nil {
		t.Fatalf("decode merged payload: %v", err)
	}
	records, ok := payload["userMysekaiCharacterTalks"].([]any)
	if !ok || len(records) != 1 {
		t.Fatalf("expected suite talk records to be preserved, got %+v", payload["userMysekaiCharacterTalks"])
	}
	record, ok := records[0].(map[string]any)
	if !ok || record["isRead"] != true {
		t.Fatalf("expected suite read state to win, got %+v", records[0])
	}
	if _, ok := payload["userMysekaiGamedata"].(map[string]any); !ok {
		t.Fatalf("expected mysekai gamedata to still be merged, got %+v", payload["userMysekaiGamedata"])
	}
}

func TestMergeMySekaiDataPrefersUpdatedResourcesOverTopLevelMysekaiSnapshot(t *testing.T) {
	suiteJSON := []byte(`{
		"now": 1710000000,
		"userGamedata": {"userId": 7057130168569158401, "name": "Suite User", "deck": 1, "rank": 100, "coin": 0},
		"userProfile": {"profileImageType": "default"},
		"userDecks": [{"deckId": 1, "leader": 1001, "subLeader": 0, "member1": 0, "member2": 0, "member3": 0, "member4": 0, "member5": 0}],
		"userCards": [{"cardId": 1001, "level": 50, "masterRank": 1, "specialTrainingStatus": "not_done", "defaultImage": "normal", "episodes": []}],
		"userMysekaiGates": [{"mysekaiGateId": 1, "mysekaiGateLevel": 14}],
		"userMysekaiFixtureGameCharacterPerformanceBonuses": [{"gameCharacterId": 5, "totalBonusRate": 20}]
	}`)
	mysekaiJSON := []byte(`{
		"now": 1710000100,
		"updatedResources": {
			"now": 1710000200,
			"userMysekaiGates": [{"mysekaiGateId": 1, "mysekaiGateLevel": 40}]
		},
		"userMysekaiGates": [{"mysekaiGateId": 1, "mysekaiGateLevel": 2}],
		"userMysekaiFixtureGameCharacterPerformanceBonuses": []
	}`)

	merged, err := mergeMySekaiData(suiteJSON, mysekaiJSON)
	if err != nil {
		t.Fatalf("mergeMySekaiData() error = %v", err)
	}

	var raw RawUserData
	if err := json.Unmarshal(merged, &raw); err != nil {
		t.Fatalf("decode merged payload: %v", err)
	}
	if raw.Now != 1710000200 {
		t.Fatalf("expected updatedResources now to win over stale top-level now, got %d", raw.Now)
	}
	if len(raw.UserMysekaiGates) != 1 || raw.UserMysekaiGates[0].MysekaiGateLevel != 40 {
		t.Fatalf("expected updatedResources gate level to win, got %+v", raw.UserMysekaiGates)
	}
	if len(raw.UserMysekaiFixtureGameCharacterPerformanceBonuses) != 1 ||
		raw.UserMysekaiFixtureGameCharacterPerformanceBonuses[0].GameCharacterID != 5 ||
		raw.UserMysekaiFixtureGameCharacterPerformanceBonuses[0].TotalBonusRate != 20 {
		t.Fatalf("expected suite fixture bonus to survive empty top-level mysekai field, got %+v", raw.UserMysekaiFixtureGameCharacterPerformanceBonuses)
	}
}
