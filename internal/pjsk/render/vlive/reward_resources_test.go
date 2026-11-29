package vlive

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/provider"
)

type rowFakeSource struct {
	*fakeSource
	rows map[string]map[int]map[string]any
}

func (s *rowFakeSource) MasterRows(filename string) (map[int]map[string]any, bool) {
	rows, ok := s.rows[filename]
	return rows, ok
}

func TestBuildRewardItemsResolvesJP700ResourceTypes(t *testing.T) {
	box := map[int]*provider.ResourceBox{
		4: {Details: []provider.ResourceBoxDetail{
			{ResourceType: "stamp", ResourceID: 500, ResourceQuantity: 1},
			{ResourceType: "virtual_item", ResourceID: 222, ResourceQuantity: 1},
			{ResourceType: "honor_background", ResourceID: 10101, ResourceQuantity: 1},
		}},
	}
	jp := &rowFakeSource{
		fakeSource: &fakeSource{defaultRegion: renderregion.JP, resourceBoxes: box},
		rows: map[string]map[int]map[string]any{
			"virtualItems.json":     {222: {"id": 222, "assetbundleName": "fan_ichika"}},
			"honorBackgrounds.json": {10101: {"id": 10101, "assetbundleName": "honor_bg_style_01_01"}},
		},
	}
	controller := NewController(jp, renderregion.JP)
	rewards := controller.buildRewardItems(jp, ResolvedLive{Rewards: []Reward{{ResourceBoxID: 4}}})
	if len(rewards) != 2 || !strings.HasSuffix(rewards[0].ImagePath, "thumbnail/virtual_live_item/fan_ichika.png") ||
		!strings.HasSuffix(rewards[1].ImagePath, "honor_background/honor_bg_style_01_01/degree_sub.png") {
		t.Fatalf("rewards = %+v", rewards)
	}

	// A region without the tables skips the rewards exactly as before.
	old := &fakeSource{defaultRegion: renderregion.EN, resourceBoxes: box}
	if got := NewController(old, renderregion.EN).buildRewardItems(old, ResolvedLive{Rewards: []Reward{{ResourceBoxID: 4}}}); len(got) != 0 {
		t.Fatalf("old region rewards = %+v", got)
	}
}

func TestBuildListRequestIncludesRegionalStampReward(t *testing.T) {
	dir := t.TempDir()
	for filename, content := range map[string]string{
		"virtualLives.json": `[{"id":437,"name":"After Show","startAt":1795158000000,"endAt":1795993200000,
			"virtualLiveRewards":[{"virtualLiveType":"normal","resourceBoxId":741}]}]`,
		"resourceBoxes.json": `[{"id":741,"resourceBoxPurpose":"virtual_live_reward"}]`,
		"resourceBoxDetails.json": `[
			{"resourceBoxId":741,"resourceBoxPurpose":"virtual_live_reward","seq":1,"resourceType":"stamp","resourceId":927,"resourceQuantity":1},
			{"resourceBoxId":741,"resourceBoxPurpose":"virtual_live_reward","seq":2,"resourceType":"stamp","resourceId":928,"resourceQuantity":1},
			{"resourceBoxId":741,"resourceBoxPurpose":"virtual_live_reward","seq":3,"resourceType":"stamp","resourceQuantity":1},
			{"resourceBoxId":741,"resourceBoxPurpose":"virtual_live_reward","seq":4,"resourceType":"jewel","resourceQuantity":300}
		]`,
		"stamps.json": `[{"id":927,"assetbundleName":"stamp0927"}]`,
	} {
		if err := os.WriteFile(filepath.Join(dir, filename), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	controller := NewController(NewProviderAdapter(provider.NewLocalProvider(dir, renderregion.CN)), renderregion.JP).
		WithContext(t.Context())
	req, err := controller.BuildListRequest(ListQuery{Region: "cn", Now: time.UnixMilli(1795500000000)})
	if err != nil {
		t.Fatal(err)
	}
	want := []drawing.VLiveRewardItem{
		{ImagePath: "asset/cn-assets/startapp/stamp/stamp0927/stamp0927.png", Quantity: 1},
		{ImagePath: "asset/jp-assets/startapp/thumbnail/common_material/jewel.png", Quantity: 300},
	}
	if len(req.Lives) != 1 || !slices.Equal(req.Lives[0].Rewards, want) {
		t.Fatalf("lives = %+v, want one live with rewards %+v", req.Lives, want)
	}
}

func TestStampRewardSkipsUnreadableMasterdata(t *testing.T) {
	source := NewProviderAdapter(provider.NewLocalProvider(t.TempDir(), renderregion.EN))
	controller := NewController(source, renderregion.EN)
	if got := controller.masterRewardImagePath(source, "stamp", 927); got != "" {
		t.Fatalf("stamp with missing masterdata resolved to %q", got)
	}
}
