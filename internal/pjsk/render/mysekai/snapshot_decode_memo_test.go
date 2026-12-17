package mysekai

import (
	"crypto/sha256"
	stdjson "encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/snapshot"
)

const decodeMemoMySekaiJSON = `{
  "upload_time": 1776000000,
  "now": 1776000000000,
  "updatedResources": {
    "now": 1776000000000,
    "userMysekaiGamedata": {"mysekaiRank": 8},
    "userMysekaiHarvestMaps": [
      {
        "mysekaiSiteId": 5,
        "userMysekaiSiteHarvestFixtures": [
          {"mysekaiSiteHarvestFixtureId": 1001, "userMysekaiSiteHarvestFixtureStatus": "spawned", "positionX": 1, "positionZ": 2}
        ],
        "userMysekaiSiteHarvestResourceDrops": [
          {"resourceType": "mysekai_material", "resourceId": 179, "mysekaiSiteHarvestResourceDropStatus": "before_drop", "positionX": 1, "positionZ": 2, "quantity": 20},
          {"resourceType": "mysekai_item", "resourceId": 501, "mysekaiSiteHarvestResourceDropStatus": "before_drop", "positionX": 1, "positionZ": 2, "quantity": 2},
          {"resourceType": "mysekai_item", "resourceId": 501, "mysekaiSiteHarvestResourceDropStatus": "before_drop", "positionX": 1, "positionZ": 2, "quantity": 1}
        ]
      }
    ],
    "userMysekaiFixtures": [{"mysekaiFixtureId": 2, "obtainedAt": 1}],
    "userMysekaiBlueprints": [{"mysekaiBlueprintId": 3}, {"mysekaiBlueprintId": 1}],
    "userMysekaiMaterials": [{"mysekaiMaterialId": 179, "quantity": 7}],
    "userMysekaiGates": [{"mysekaiGateId": 1, "mysekaiGateLevel": 3}],
    "userMysekaiMusicRecords": [{"mysekaiMusicRecordId": 9}],
    "userMysekaiCharacterTalks": [{"mysekaiCharacterTalkId": 4, "isRead": true}],
    "userMysekaiPhotos": [{"imagePath": "photo/1", "obtainedAt": 1776000000000}],
    "userMysekaiCanvases": []
  }
}`

// fingerprintDecoded hashes the decoded document; encoding/json sorts map keys,
// so equal structures hash equally.
func fingerprintDecoded(t *testing.T, merged map[string]any) [32]byte {
	t.Helper()
	encoded, err := stdjson.Marshal(merged)
	if err != nil {
		t.Fatalf("marshal decoded snapshot: %v", err)
	}
	return sha256.Sum256(encoded)
}

// The decoded document is shared by every builder of a request, so no
// builder may modify it (or anything reachable from it).
func TestMySekaiDecodeMemoIsSharedAndNeverMutated(t *testing.T) {
	root := t.TempDir()
	masterdataDir := filepath.Join(root, "masterdata")
	writeTestJSON(t, filepath.Join(masterdataDir, "mysekaiSiteHarvestFixtures.json"), []map[string]any{
		{"id": 1001, "assetbundleName": "mdl_site_wood_common_fieldtree01", "mysekaiSiteHarvestFixtureType": "wood", "mysekaiSiteHarvestFixtureRarityType": "rarity_1"},
	})
	writeTestJSON(t, filepath.Join(masterdataDir, "mysekaiMaterials.json"), []map[string]any{
		{"id": 179, "name": "wood", "iconAssetbundleName": "item_wood_1", "mysekaiMaterialRarityType": "rarity_1"},
	})
	writeTestJSON(t, filepath.Join(masterdataDir, "mysekaiItems.json"), []map[string]any{
		{"id": 501, "iconAssetbundleName": "side_drop_501"},
	})
	writeTestJSON(t, filepath.Join(masterdataDir, "mysekaiFixtures.json"), []map[string]any{
		{"id": 2, "name": "chair", "mysekaiFixtureMainGenreId": 1, "mysekaiFixtureSubGenreId": 1, "assetbundleName": "chair"},
	})
	writeTestJSON(t, filepath.Join(masterdataDir, "mysekaiBlueprints.json"), []map[string]any{
		{"id": 1, "craftTargetId": 2, "mysekaiCraftType": "mysekai_fixture"},
		{"id": 3, "craftTargetId": 2, "mysekaiCraftType": "mysekai_fixture"},
	})
	writeTestJSON(t, filepath.Join(masterdataDir, "gameCharacters.json"), []map[string]any{{"id": 1, "givenNameEnglish": "Ichika"}})
	writeTestJSON(t, filepath.Join(masterdataDir, "mysekaiMusicRecords.json"), []map[string]any{})
	writeTestJSON(t, filepath.Join(masterdataDir, "musics.json"), []map[string]any{})

	ctx, trace := commandtrace.WithTrace(t.Context())
	base := NewController(nil, nil, renderregion.JP, nil, MasterdataOptions{LocalDir: masterdataDir, AllowFallback: true})
	controller := base.WithMySekaiData([]byte(decodeMemoMySekaiJSON)).WithContext(ctx)
	merged, _, err := controller.decodeSnapshot("jp")
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	before := fingerprintDecoded(t, merged)

	showAll := true
	profile := &drawing.ProfileCardRequest{}
	builders := map[string]func() error{
		"map": func() error {
			_, err := controller.BuildMapRequest(MapQuery{Region: "jp", MapIDs: []int{5}})
			return err
		},
		"resource": func() error {
			_, err := controller.BuildResourceRequest(ResourceQuery{Region: "jp", Profile: profile})
			return err
		},
		"fixture_list": func() error { _, err := controller.BuildFixtureListRequest(FixtureListQuery{Region: "jp"}); return err },
		"fixture_detail": func() error {
			_, err := controller.BuildFixtureDetailRequests(FixtureDetailQuery{Region: "jp", Query: "2", WithUserData: true})
			return err
		},
		"door_upgrade": func() error {
			_, err := controller.BuildDoorUpgradeRequest(DoorUpgradeQuery{Region: "jp", ShowAll: &showAll, Profile: profile})
			return err
		},
		"first_craft": func() error { _, err := controller.BuildFirstCraftList(FirstCraftListQuery{Region: "jp"}); return err },
		"music_record": func() error {
			_, err := controller.BuildMusicRecordRequest(MusicRecordQuery{Region: "jp", Profile: profile})
			return err
		},
		"talk_list": func() error {
			_, err := controller.BuildTalkListRequest(TalkListQuery{Region: "jp", Query: "ick", ShowAllTalks: &showAll, Profile: profile})
			return err
		},
		"info_panel": func() error {
			_, err := controller.BuildInfoPanelRequest(InfoPanelQuery{Region: "jp", Profile: profile})
			return err
		},
		"shop": func() error { _, err := controller.BuildShopRequest(ShopQuery{Region: "jp"}); return err },
		"blueprint_term": func() error {
			_, err := controller.BuildBlueprintTermRequest(BlueprintTermQuery{Region: "jp"})
			return err
		},
		"convert_recipe": func() error {
			_, err := controller.BuildConvertRecipeRequest(ConvertRecipeQuery{Region: "jp"})
			return err
		},
		"photo": func() error { _, err := controller.ResolvePhoto(PhotoQuery{Region: "jp", Seq: 1}); return err },
	}
	for name, build := range builders {
		// Builders may legitimately fail on this sparse masterdata; only the
		// shared document's integrity matters here.
		if err := build(); err != nil {
			t.Logf("%s: %v", name, err)
		}
		if got := fingerprintDecoded(t, merged); got != before {
			t.Fatalf("builder %s mutated the shared decoded snapshot", name)
		}
	}

	again, _, err := controller.withRegion("jp").decodeSnapshot("jp")
	if err != nil {
		t.Fatalf("decode again: %v", err)
	}
	if fingerprintDecoded(t, again) != before {
		t.Fatal("memoized document differs from the first decode")
	}
	counts := map[string]int{}
	for _, operation := range trace.Snapshot().Operations {
		counts[operation.Name] = operation.Count
	}
	if counts["mysekai.snapshot_decode"] != 1 {
		t.Fatalf("mysekai.snapshot_decode = %d, want 1 per request", counts["mysekai.snapshot_decode"])
	}
	if counts["mysekai.snapshot_decode_reused"] == 0 {
		t.Fatal("mysekai.snapshot_decode_reused not recorded")
	}
}

// Each document gets its own memo: a new request (new WithMySekaiData /
// WithSnapshot) never sees another request's decode.
func TestMySekaiDecodeMemoIsPerDocument(t *testing.T) {
	base := NewController(nil, nil, renderregion.JP, nil, MasterdataOptions{})
	first := base.WithMySekaiData([]byte(`{"updatedResources":{"marker":"first"}}`))
	second := base.WithMySekaiData([]byte(`{"updatedResources":{"marker":"second"}}`))
	for _, tc := range []struct {
		controller *Controller
		want       string
	}{{first, "first"}, {second, "second"}, {first.WithContext(t.Context()), "first"}} {
		merged, _, err := tc.controller.decodeSnapshot("jp")
		if err != nil {
			t.Fatal(err)
		}
		if merged["marker"] != tc.want {
			t.Fatalf("marker = %v, want %s", merged["marker"], tc.want)
		}
	}
	if base.decoded != nil {
		t.Fatal("base controller must not carry a memo")
	}
	suite := base.WithSnapshot(snapshotTimerBytes{data: []byte(`{"marker":"suite"}`)})
	if suite.decoded == nil || suite.decoded == first.decoded {
		t.Fatal("WithSnapshot must install its own memo")
	}
}

// A failed decode is not memoized: the next builder retries.
func TestMySekaiDecodeMemoRetriesFailures(t *testing.T) {
	flaky := &flakySnapshot{err: errors.New("transient"), data: []byte(`{"marker":"ok"}`)}
	controller := NewController(nil, nil, renderregion.JP, nil, MasterdataOptions{}).WithSnapshot(flaky)
	if _, _, err := controller.decodeSnapshot("jp"); err == nil {
		t.Fatal("first decode should fail")
	}
	flaky.err = nil
	merged, _, err := controller.decodeSnapshot("jp")
	if err != nil || merged["marker"] != "ok" {
		t.Fatalf("retry = %v, %v", merged, err)
	}
	if _, _, err := controller.decodeSnapshot("jp"); err != nil || flaky.reads != 2 {
		t.Fatalf("reads = %d (err %v), want 2", flaky.reads, err)
	}
}

type flakySnapshot struct {
	snapshot.Snapshot
	err   error
	data  []byte
	reads int
}

func (s *flakySnapshot) RawBytes() ([]byte, error) {
	s.reads++
	if s.err != nil {
		return nil, s.err
	}
	return append([]byte(nil), s.data...), nil
}
