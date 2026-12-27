package music

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/provider"
	"haruki-cloud/internal/pjsk/render/snapshot"
	"haruki-cloud/utils/usererror"
)

// Exercise the regional JSON adapter, including CN's separate resource box
// details file. The permanent collaboration and the timed one share a level.
func collectionController(t *testing.T, suite string) *Controller {
	t.Helper()
	dir := t.TempDir()
	for name, content := range map[string]string{
		"musics": `[
			{"id":1,"releaseConditionId":1,"title":"Starter"},
			{"id":2,"releaseConditionId":5,"title":"Shop"},
			{"id":3,"releaseConditionId":10,"title":"Gift"},
			{"id":4,"releaseConditionId":5,"title":"Permanent collaboration","musicCollaborationId":6},
			{"id":5,"releaseConditionId":5,"title":"Future","publishedAt":4102444800000},
			{"id":241,"title":"Hidden"},
			{"id":388,"title":"Expired"},
			{"id":707,"title":"Active collaboration","musicCollaborationId":12},
			{"id":708,"title":"Upcoming window"}
		]`,
		"musicDifficulties": `[
			{"musicId":1,"musicDifficulty":"master","playLevel":29},
			{"musicId":2,"musicDifficulty":"master","playLevel":29,"isPlus":true},
			{"musicId":3,"musicDifficulty":"master","playLevel":30},
			{"musicId":4,"musicDifficulty":"master","playLevel":30},
			{"musicId":4,"musicDifficulty":"append","playLevel":32},
			{"musicId":5,"musicDifficulty":"master","playLevel":30},
			{"musicId":241,"musicDifficulty":"master","playLevel":30},
			{"musicId":388,"musicDifficulty":"master","playLevel":30},
			{"musicId":707,"musicDifficulty":"master","playLevel":30},
			{"musicId":707,"musicDifficulty":"append","playLevel":32},
			{"musicId":708,"musicDifficulty":"master","playLevel":30}
		]`,
		"limitedTimeMusics": `[
			{"musicId":388,"startAt":1,"endAt":2},
			{"musicId":707,"collaborationModeId":1,"startAt":1,"endAt":4102444800000},
			{"musicId":708,"startAt":4102444800000,"endAt":4202444800000}
		]`,
		"shopItems": `[
			{"id":901,"resourceBoxId":101,"costs":[{"cost":{"resourceType":"material","resourceId":13,"quantity":10}}]},
			{"id":902,"resourceBoxId":102,"costs":[{"cost":{"resourceType":"material","resourceId":13,"quantity":15}}]},
			{"id":903,"resourceBoxId":103,"costs":[{"cost":{"resourceType":"material","resourceId":13,"quantity":10}}]}
		]`,
		"resourceBoxes": `[
			{"id":101,"resourceBoxPurpose":"shop_item"},
			{"id":102,"resourceBoxPurpose":"shop_item"},
			{"id":103,"resourceBoxPurpose":"shop_item"}
		]`,
		"resourceBoxDetails": `[
			{"resourceBoxId":101,"resourceBoxPurpose":"shop_item","resourceType":"music","resourceId":2,"resourceQuantity":1},
			{"resourceBoxId":102,"resourceBoxPurpose":"shop_item","resourceType":"music","resourceId":4,"resourceQuantity":1},
			{"resourceBoxId":103,"resourceBoxPurpose":"shop_item","resourceType":"music","resourceId":707,"resourceQuantity":1}
		]`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name+".json"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	snap, err := snapshot.NewDefaultSnapshotFactory(nil, nil).Build(t.Context(), snapshot.BuildInput{
		Region: renderregion.CN, SuiteJSON: []byte(suite),
	})
	if err != nil {
		t.Fatal(err)
	}
	return NewController(NewProviderAdapter(provider.NewLocalProvider(dir, renderregion.CN)), nil, nil, snap, nil).WithContext(t.Context())
}

func TestMusicCollectionUsesHoldingsAndOnlyChargesForFilteredOffers(t *testing.T) {
	controller := collectionController(t, `{
		"userGamedata":{"userId":123},
		"userMusics":[{"musicId":1},{"musicId":1},{"musicId":4},{"musicId":707}],
		"userMusicResults":[{"musicId":2,"musicDifficulty":"master","playResult":"full_combo","fullComboFlg":true}]
	}`)
	for _, tc := range []struct {
		name    string
		query   ListQuery
		want    map[int]bool
		summary *drawing.MusicCollectionSummary
	}{
		{"list", ListQuery{}, map[int]bool{1: true, 2: false, 3: false, 4: true},
			&drawing.MusicCollectionSummary{Owned: 2, Total: 4, Exchangeable: 1, MusicCards: 10}},
		{"played but not purchased", ListQuery{Owned: new(false), ResultFilter: "fc", Level: 29, LevelPlus: true},
			map[int]bool{2: false}, &drawing.MusicCollectionSummary{Total: 1, Exchangeable: 1, MusicCards: 10}},
		{"unclaimed gift", ListQuery{Owned: new(false), Level: 30},
			map[int]bool{3: false}, &drawing.MusicCollectionSummary{Total: 1}},
		{"owned unplayed", ListQuery{Owned: new(true), ResultFilter: "not_clear"}, map[int]bool{1: true, 4: true},
			&drawing.MusicCollectionSummary{Owned: 2, Total: 2}},
		{"complete append", ListQuery{Difficulty: "append"}, map[int]bool{4: true},
			&drawing.MusicCollectionSummary{Owned: 1, Total: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.query.Region = "cn"
			req, err := controller.BuildMusicListRequest(tc.query)
			if err != nil {
				t.Fatal(err)
			}
			got := map[int]bool{}
			for _, row := range req.MusicList {
				got[row["id"].(int)] = row["is_owned"].(bool)
			}
			if !reflect.DeepEqual(got, tc.want) || !reflect.DeepEqual(req.Collection, tc.summary) {
				t.Fatalf("ownership=%v summary=%+v, want %v %+v", got, req.Collection, tc.want, tc.summary)
			}
			if _, exists := got[2]; exists && req.UserResults[2] != "fc" {
				t.Fatalf("missing result for unowned music: %v", req.UserResults)
			}
			for id := range req.UserResults {
				if _, visible := got[id]; !visible {
					t.Fatalf("sent a score for filtered-out song %d", id)
				}
			}
		})
	}
}

func TestMusicCollectionEmptyMissingAndPublic(t *testing.T) {
	controller := collectionController(t, `{"userGamedata":{"userId":123},"userMusics":[]}`)
	req, err := controller.BuildMusicListRequest(ListQuery{Region: "cn"})
	if err != nil || req.Collection == nil || *req.Collection != (drawing.MusicCollectionSummary{Total: 4, Exchangeable: 2, MusicCards: 25}) {
		t.Fatalf("empty collection = %+v, %v", req, err)
	}
	if _, err := controller.BuildMusicListRequest(ListQuery{Region: "cn", Owned: new(true)}); usererror.CodeOf(err) != usererror.CodeNotFound {
		t.Fatalf("empty owned filter = %v", err)
	}
	missing := collectionController(t, `{"userGamedata":{"userId":123},"userMusicResults":[{"musicId":2,"musicDifficulty":"master","playResult":"clear"}]}`)
	for _, q := range []ListQuery{{Owned: new(false)}, {Owned: new(true)}} {
		q.Region = "cn"
		if _, err := missing.BuildMusicListRequest(q); usererror.CodeOf(err) != usererror.CodeSetup {
			t.Fatalf("missing ownership data, query=%+v error=%v", q, err)
		}
	}
	for _, full := range []bool{false, true} {
		c := missing
		if full {
			c = controller
		}
		req, err := c.BuildMusicListRequest(ListQuery{Region: "cn", Full: full})
		if err != nil {
			t.Fatal(err)
		}
		if req.Collection != nil || (full && (req.Profile != nil || len(req.UserResults) > 0)) || (!full && req.UserResults[2] != "clear") {
			t.Fatalf("unexpected personal data for full=%v: %+v", full, req)
		}
		for _, entry := range req.MusicList {
			if _, exists := entry["is_owned"]; exists {
				t.Fatalf("assumed ownership for full=%v: %v", full, entry)
			}
		}
	}
}

func TestMusicCollectionNeedsPricesOnlyForMissingSongs(t *testing.T) {
	source := NewProviderAdapter(provider.NewLocalProvider(t.TempDir(), renderregion.CN))
	ids := slices.Values([]int{1})
	summary := musicCollectionSummary(source, ids, map[int]bool{1: true})
	if summary.Owned != 1 || summary.MusicCards != 0 || summary.PricesUnavailable {
		t.Fatalf("complete collection = %+v", summary)
	}
	summary = musicCollectionSummary(source, slices.Values([]int{1, 2, 3}), map[int]bool{2: true})
	if !summary.PricesUnavailable || summary.Total != 3 || summary.Owned != 1 {
		t.Fatalf("missing prices should preserve counts without claiming a zero cost: %+v", summary)
	}
}

func TestMusicCardCostsOnlyUseAvailableMusicCardOffers(t *testing.T) {
	cards := func(price int) []provider.ShopItemCost {
		return []provider.ShopItemCost{{ResourceType: "material", ResourceID: 13, Quantity: price}}
	}
	got := musicCardCosts([]*provider.ShopItem{
		nil, {ResourceBoxID: 1, Costs: cards(20)}, {ResourceBoxID: 1, Costs: cards(10), StartAt: 100},
		{ResourceBoxID: 1, Costs: cards(1), StartAt: 101}, {ResourceBoxID: 2, Costs: cards(20)},
		{ResourceBoxID: 3, Costs: []provider.ShopItemCost{{ResourceType: "material", ResourceID: 14, Quantity: 10}}},
		{ResourceBoxID: 3, Costs: []provider.ShopItemCost{{ResourceType: "coin", ResourceID: 13, Quantity: 10}}},
	}, []*provider.ResourceBox{
		nil, {ID: 1, Details: []provider.ResourceBoxDetail{{ResourceType: "music", ResourceID: 99}}},
		{ID: 2, Details: []provider.ResourceBoxDetail{{ResourceType: "music_vocal", ResourceID: 9}}},
		{ID: 3, Details: []provider.ResourceBoxDetail{{ResourceType: "music", ResourceID: 8}}},
	}, 100)
	if !reflect.DeepEqual(got, map[int]int{99: 10}) {
		t.Fatalf("prices=%v", got)
	}
}

func TestLimitedSongsNeverCountTowardProgressOrRewards(t *testing.T) {
	controller := collectionController(t, `{"userGamedata":{"userId":123},"userMusicResults":[
		{"musicId":707,"musicDifficulty":"master","fullPerfectFlg":true},
		{"musicId":4,"musicDifficulty":"master","fullComboFlg":true}
	]}`)
	progress, err := controller.BuildMusicProgressRequest(ProgressQuery{Region: "cn"})
	if err != nil {
		t.Fatal(err)
	}
	want := []drawing.PlayProgressCount{
		{Level: 29, Total: 1, NotClear: 1},
		{Level: 29, IsPlus: true, Total: 1, NotClear: 1},
		{Level: 30, Total: 2, Clear: 1, Fc: 1, NotClear: 1},
	}
	if !reflect.DeepEqual(progress.Counts, want) {
		t.Fatalf("progress=%+v, want %+v", progress.Counts, want)
	}
	rewards, err := controller.BuildMusicRewardsDetailRequestFromAchievements(RewardsDetailQuery{Region: "cn"}, []byte(`[{"musicId":707,"musicAchievementId":1}]`))
	if err != nil {
		t.Fatal(err)
	}
	if rewards.RankRewards != 440 || len(rewards.ComboRewards["master"]) != 3 ||
		rewards.ComboRewards["master"][2].Reward != 140 || len(rewards.ComboRewards["append"]) != 1 ||
		rewards.ComboRewards["append"][0].Reward != 15 {
		t.Fatalf("limited songs affected rank, combo or append rewards: %+v", rewards)
	}
}
