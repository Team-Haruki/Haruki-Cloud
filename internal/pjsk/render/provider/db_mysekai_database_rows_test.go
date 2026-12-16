package provider

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	sekaiDB "haruki-cloud/database/sekai"
	"haruki-cloud/internal/pjsk/render/cachefill"
	"haruki-cloud/internal/testutil"
)

// mysekaiControllerDatabaseFiles are the master files the MySekai
// controller reads from the database through LoadDatabaseList.
var mysekaiControllerDatabaseFiles = []string{
	"resourceBoxes.json", "boostItems.json", "birthdayParties.json", "birthdayPartyDeliveryTotalRewards.json",
	"mysekaiFixtures.json", "customMusicScoreTags.json", "mysekaiFixtureMainGenres.json", "mysekaiFixtureSubGenres.json",
	"mysekaiBlueprints.json", "mysekaiBlueprintMysekaiMaterialCosts.json", "mysekaiFixtureOnlyDisassembleMaterials.json",
	"mysekaiFixtureTags.json", "mysekaiGateMaterialGroups.json", "mysekaiGateCharacterLotteries.json",
	"mysekaiGateCommonSkins.json", "mysekaiGates.json", "mysekaiGateSkins.json", "mysekaiGateUnitSkins.json",
	"mysekaiHousingCompetitions.json", "mysekaiPhenomenas.json", "mysekaiPhenomenaBackgroundColors.json",
	"mysekaiMusicRecords.json", "mysekaiCharacterTalkConditions.json", "mysekaiCharacterTalkConditionGroups.json",
	"mysekaiCharacterTalks.json", "mysekaiGameCharacterUnitGroups.json", "characterArchiveMysekaiCharacterTalkGroups.json",
	"mysekaiMaterials.json", "mysekaiItems.json", "mysekaiSiteHarvestFixtures.json", "mysekaiCustomFixtures.json",
	"mysekaiRankReleases.json", "mysekaiRankObtainedExps.json", "mysekaiSiteLevels.json", "mysekaiSiteLayouts.json",
	"gameCharacters.json", "gameCharacterUnits.json", "musics.json", "musicTags.json", "limitedTimeMusics.json",
	"mysekaiFixtureGameCharacterGroups.json", "mysekaiFixtureGameCharacterGroupPerformanceBonuses.json",
	"mysekaiMaterialGameCharacterRelations.json", "mysekaiBlueprintTermMysekaiMaterialCosts.json",
	"mysekaiBlueprintTerms.json", "mysekaiShopCosts.json", "mysekaiTools.json", "mysekaiBlueprintShops.json",
	"mysekaiMaterialPossessions.json", "mysekaiShops.json", "mysekaiSiteBulkHarvestTargetGroups.json",
	"mysekaiSiteBulkHarvestTargets.json", "mysekaiSiteBulkHarvests.json",
}

func TestDBMySekaiMapsEveryMySekaiControllerTable(t *testing.T) {
	for _, filename := range mysekaiControllerDatabaseFiles {
		testutil.Check(t, mysekaiFileToTable[filename] != "", "MySekai controller table %s has no database mapping", filename)
	}
}

func TestDBMySekaiLoadDatabaseListReportsWhyATableIsNotServed(t *testing.T) {
	ctx := context.Background()
	var nilProvider *dbMySekaiProvider
	_, err := nilProvider.LoadDatabaseList(ctx, "musics.json")
	testutil.Require(t, errors.Is(err, ErrMySekaiDatabaseUnconfigured), "nil provider error = %v", err)
	_, err = nilProvider.LoadDatabaseMapByID(ctx, "musics.json")
	testutil.Require(t, errors.Is(err, ErrMySekaiDatabaseUnconfigured), "nil provider map error = %v", err)
	testutil.Require(t, !nilProvider.DatabaseConfigured(), "nil provider has no database")

	p := openMasterRowsProvider(t, "database_rows_errors")
	rows := p.mysekai
	testutil.Require(t, rows.DatabaseConfigured(), "provider with a DSN must report its database")

	_, err = rows.LoadDatabaseList(ctx, "mysekaiConvertItems.json")
	testutil.Require(t, errors.Is(err, ErrMySekaiTableUnmapped), "unmapped file error = %v", err)

	// birthdayparties is not in the ent schema: the query fails, the error is
	// returned, nothing is cached and the table backs off.
	clock := testutil.NewFakeClock()
	rows.fill.Now = clock.Now
	_, err = rows.LoadDatabaseList(ctx, "birthdayParties.json")
	testutil.Require(t, err != nil && cachefill.IsMissingTable(err), "missing table error = %v", err)
	_, err = rows.LoadDatabaseMapByID(ctx, "birthdayParties.json")
	testutil.Require(t, errors.Is(err, cachefill.ErrBackoff), "map read during the backoff = %v", err)
	rows.mu.Lock()
	_, cachedList := rows.lists["birthdayParties.json"]
	_, cachedMap := rows.mapsByID["birthdayParties.json"]
	rows.mu.Unlock()
	testutil.Require(t, !cachedList && !cachedMap, "a failed fill was cached: list=%v map=%v", cachedList, cachedMap)

	// The database-only read never consults the local fallback.
	root := t.TempDir()
	writeTestFile(t, root, "birthdayParties.json", `[{"id":1}]`)
	rows.local = &localMySekaiProvider{store: newLocalStore(root)}
	_, err = rows.LoadDatabaseList(ctx, "birthdayParties.json")
	testutil.Require(t, err != nil, "database-only read served the local file")
	testutil.Require(t, len(rows.LoadList("birthdayParties.json")) == 1, "the fallback-aware read must still use the local file")

	// A served but empty table is not an error.
	items, err := rows.LoadDatabaseList(ctx, "musics.json")
	testutil.Require(t, err == nil && len(items) == 0, "empty table = %v, %v", items, err)
}

func TestDBMySekaiDatabaseRowsReloadAfterReset(t *testing.T) {
	ctx := context.Background()
	p := openMasterRowsProvider(t, "database_rows_reset")
	client := p.client
	_, err := client.Mysekaigate.Create().SetGameID(3).SetName("gate3").SetServerRegion("jp").Save(ctx)
	testutil.Require(t, err == nil, "create gate: %v", err)

	byID, err := p.mysekai.LoadDatabaseMapByID(ctx, "mysekaiGates.json")
	testutil.Require(t, err == nil && byID[3] != nil, "gates = %v, %v", byID, err)
	_, err = client.Mysekaigate.Create().SetGameID(4).SetName("gate4").SetServerRegion("jp").Save(ctx)
	testutil.Require(t, err == nil, "create gate: %v", err)
	byID, _ = p.mysekai.LoadDatabaseMapByID(ctx, "mysekaiGates.json")
	testutil.Require(t, byID[4] == nil, "rows changed before the reset: %v", byID)

	p.ResetMasterdataCache()
	byID, err = p.mysekai.LoadDatabaseMapByID(ctx, "mysekaiGates.json")
	testutil.Require(t, err == nil && byID[3] != nil && byID[4] != nil, "gates after the reset = %v, %v", byID, err)
}

func TestDBMySekaiResourceBoxesServeOnlyConverterBoxes(t *testing.T) {
	ctx := context.Background()
	p := openMasterRowsProvider(t, "database_rows_boxes")
	createBox := func(client *sekaiDB.Client, purpose, region string) {
		t.Helper()
		_, err := client.Resourceboxe.Create().SetGameID(1).SetResourceBoxPurpose(purpose).
			SetDetails(json.RawMessage(`[{"resourceType":"coin","resourceQuantity":9007199254740993}]`)).SetServerRegion(region).Save(ctx)
		testutil.Require(t, err == nil, "create resource box: %v", err)
	}
	createBox(p.client, "mysekai_convert_consumption", "jp")
	createBox(p.client, "mysekai_convert_obtain", "jp")
	createBox(p.client, "mysekai_convert_obtain", "en")
	createBox(p.client, "shop_item", "jp")

	items, err := p.mysekai.LoadDatabaseList(ctx, "resourceBoxes.json")
	testutil.Require(t, err == nil && len(items) == 2, "resource boxes = %v, %v", items, err)
	for _, item := range items {
		purpose := item["resourceBoxPurpose"]
		testutil.Require(t, purpose == "mysekai_convert_consumption" || purpose == "mysekai_convert_obtain", "unexpected box %v", item)
	}
	// JSON columns keep integer precision as json.Number.
	details, ok := items[0]["details"].([]any)
	testutil.Require(t, ok && len(details) == 1, "details = %#v", items[0]["details"])
	quantity, ok := details[0].(map[string]any)["resourceQuantity"].(json.Number)
	testutil.Require(t, ok && quantity.String() == "9007199254740993", "quantity = %#v", details[0])
}
