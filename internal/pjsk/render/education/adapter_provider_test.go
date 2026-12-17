package education

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	sekaienttest "haruki-cloud/database/sekai/enttest"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/provider"

	_ "github.com/mattn/go-sqlite3"
)

type educationAdapterContextKey struct{}

type populatedEducationMasterProvider struct {
	provider.MasterDataProvider
	education provider.EducationProvider
}

func (p populatedEducationMasterProvider) Education() provider.EducationProvider { return p.education }

type populatedEducationProvider struct{}

func (populatedEducationProvider) GetChallengeRewardsByCharacter(context.Context, int) []*provider.ChallengeReward {
	return []*provider.ChallengeReward{{ID: 1, CharacterID: 2, HighScore: 3, ResourceBoxID: 4}}
}
func (populatedEducationProvider) GetResourceBoxByPurpose(context.Context, string, int) *provider.ResourceBox {
	return &provider.ResourceBox{ID: 5}
}
func (populatedEducationProvider) GetResourceBoxesByPurpose(context.Context, string) []*provider.ResourceBox {
	return []*provider.ResourceBox{{ID: 6}}
}
func (populatedEducationProvider) GetAreaItems(context.Context) []*provider.AreaItem {
	return []*provider.AreaItem{{ID: 7}}
}
func (populatedEducationProvider) GetAreaItem(context.Context, int) *provider.AreaItem {
	return &provider.AreaItem{ID: 8}
}
func (populatedEducationProvider) GetAreaItemLevels(context.Context, int) []*provider.AreaItemLevel {
	return []*provider.AreaItemLevel{{AreaItemID: 9, Level: 1}}
}
func (populatedEducationProvider) GetAreaItemLevelRows(context.Context, int, int) []*provider.AreaItemLevel {
	return []*provider.AreaItemLevel{{AreaItemID: 10, Level: 2, TargetUnit: "any"}, {AreaItemID: 10, Level: 2, TargetUnit: "multi_unit"}}
}
func (populatedEducationProvider) GetCharacterLevels(context.Context) []*provider.CharacterLevel {
	return []*provider.CharacterLevel{nil, {Level: 11, TotalExp: 12}}
}
func (populatedEducationProvider) GetCharacterRank(context.Context, int, int) *provider.CharacterRank {
	return &provider.CharacterRank{CharacterID: 13, Rank: 14, Power1BonusRate: 0.15}
}
func (populatedEducationProvider) GetBonds(context.Context) []*provider.Bond {
	return []*provider.Bond{{GroupID: 16, CharacterID1: 17, CharacterID2: 18}}
}
func (populatedEducationProvider) GetBondLevels(context.Context) []*provider.BondLevel {
	return []*provider.BondLevel{{Level: 19, TotalExp: 20}}
}
func (populatedEducationProvider) GetGameCharacterStyle(context.Context, int) *provider.GameCharacterStyle {
	return &provider.GameCharacterStyle{GameID: 21, CharacterID: 22, ColorCode: "#ffffff"}
}
func (populatedEducationProvider) GetCharacterMissions(context.Context, int) ([]*provider.CharacterMission, error) {
	return []*provider.CharacterMission{nil, {ID: 23, CharacterID: 24, CharacterMissionType: "live", ParameterGroupID: 25, IsAchievementMission: true}}, nil
}
func (populatedEducationProvider) GetCharacterMissionParameterGroups(context.Context, int) ([]*provider.CharacterMissionParameterGroup, error) {
	return []*provider.CharacterMissionParameterGroup{nil, {GameID: 26, Seq: 27, Requirement: 28, Exp: 29, Quantity: 30}}, nil
}
func (populatedEducationProvider) GetLeaderMissionRequirements(context.Context) ([]provider.LeaderMissionRequirement, int, error) {
	return []provider.LeaderMissionRequirement{{Seq: 31, Requirement: 32}}, 33, nil
}
func (populatedEducationProvider) GetMysekaiGateLevel(context.Context, int, int) *provider.MysekaiGateLevel {
	return &provider.MysekaiGateLevel{GateID: 34, Level: 35, PowerBonusRate: 0.36}
}
func (populatedEducationProvider) GetMysekaiGateMaxLevels(context.Context) map[int]int {
	return map[int]int{34: 35}
}
func (populatedEducationProvider) GetShopItemByResourceBoxID(context.Context, int) *provider.ShopItem {
	return &provider.ShopItem{ID: 37}
}
func (populatedEducationProvider) GetShopItems(context.Context) []*provider.ShopItem {
	return []*provider.ShopItem{{ID: 38}}
}

func TestProviderAdapterEmptyDatabaseAndContext(t *testing.T) {
	client := sekaienttest.Open(t, "sqlite3", fmt.Sprintf("file:education_adapter_%d?mode=memory&cache=shared&_fk=1", time.Now().UnixNano()))
	source := provider.NewDatabaseProvider(client, renderregion.JP)
	adapter := NewProviderAdapter(source)
	ctx := context.WithValue(context.Background(), educationAdapterContextKey{}, "request")
	withContext := adapter.WithContext(ctx)
	if withContext == nil {
		t.Fatal("WithContext returned nil")
	}
	if (*ProviderAdapter)(nil).WithContext(ctx) != nil {
		t.Fatal("nil adapter WithContext returned a source")
	}
	a := withContext.(*ProviderAdapter)
	if a.Context() != ctx {
		t.Fatal("adapter did not retain the request context")
	}
	assertEmptyEducationCore(t, a)
	assertEmptyEducationProgression(t, a)
	assertEmptyEducationMissions(t, a)
}

func assertEmptyEducationCore(t *testing.T, a *ProviderAdapter) {
	t.Helper()
	if got := a.GetChallengeRewardsByCharacter(1); len(got) != 0 {
		t.Fatalf("challenge rewards = %#v", got)
	}
	if a.GetResourceBoxByPurpose("test", 1) != nil || len(a.GetResourceBoxesByPurpose("test")) != 0 {
		t.Fatal("empty resource boxes returned data")
	}
	if len(a.GetAreaItems()) != 0 || a.GetAreaItem(1) != nil || len(a.GetAreaItemLevels(1)) != 0 || len(a.GetAreaItemLevelRows(1, 1)) != 0 {
		t.Fatal("empty area masterdata returned data")
	}
}

func assertEmptyEducationProgression(t *testing.T, a *ProviderAdapter) {
	t.Helper()
	if len(a.GetCharacterLevels()) != 0 || a.GetCharacterRank(1, 1) != nil {
		t.Fatal("empty character progression returned data")
	}
	if len(a.GetBonds()) != 0 || len(a.GetBondLevels()) != 0 || a.GetGameCharacterStyle(1) != nil {
		t.Fatal("empty bonds masterdata returned data")
	}
}

func assertEmptyEducationMissions(t *testing.T, a *ProviderAdapter) {
	t.Helper()
	missions, missionErr := a.GetCharacterMissions(1)
	groups, groupErr := a.GetCharacterMissionParameterGroups(1)
	if len(missions) != 0 || len(groups) != 0 {
		t.Fatalf("empty character missions returned data (%v, %v)", missionErr, groupErr)
	}
	if requirements, maxPlayLimit, _ := a.GetLeaderMissionRequirements(); len(requirements) != 0 || maxPlayLimit != 0 {
		t.Fatalf("leader requirements = %#v, %d", requirements, maxPlayLimit)
	}
	if a.GetMysekaiGateLevel(1, 1) != nil || a.GetShopItemByResourceBoxID(1) != nil || len(a.GetShopItems()) != 0 {
		t.Fatal("empty MySekai shop masterdata returned data")
	}
}

type cachedAreaItemsProvider struct {
	populatedEducationProvider
	items []*provider.AreaItem
}

func (p cachedAreaItemsProvider) GetAreaItems(context.Context) []*provider.AreaItem { return p.items }

func TestProviderAdapterListsDoNotAliasProviderSlices(t *testing.T) {
	cached := []*provider.AreaItem{{ID: 2}, {ID: 1}}
	adapter := NewProviderAdapter(populatedEducationMasterProvider{education: cachedAreaItemsProvider{items: cached}})
	got := adapter.GetAreaItems()
	if !reflect.DeepEqual(got, cached) || got[0] != cached[0] {
		t.Fatalf("area items = %#v", got)
	}
	// A builder sorting its result must not reorder the provider's cache.
	got[0], got[1] = got[1], got[0]
	if cached[0].ID != 2 {
		t.Fatal("reordering the adapter result reordered the provider slice")
	}
	if empty := cloneList[*AreaItem](nil); empty == nil || len(empty) != 0 {
		t.Fatalf("cloneList(nil) = %#v, want an empty non-nil slice", empty)
	}
}

func TestProviderAdapterPopulatedConversions(t *testing.T) {
	adapter := NewProviderAdapter(populatedEducationMasterProvider{education: populatedEducationProvider{}})
	assertPopulatedEducationCore(t, adapter)
	assertPopulatedEducationProgression(t, adapter)
	assertPopulatedEducationMissions(t, adapter)
}

func assertPopulatedEducationCore(t *testing.T, adapter *ProviderAdapter) {
	t.Helper()
	if got := adapter.GetChallengeRewardsByCharacter(1); len(got) != 1 || got[0].ResourceBoxID != 4 {
		t.Fatalf("challenge rewards = %#v", got)
	}
	if adapter.GetResourceBoxByPurpose("purpose", 1).ID != 5 || adapter.GetResourceBoxesByPurpose("purpose")[0].ID != 6 {
		t.Fatal("resource box conversion failed")
	}
	if adapter.GetAreaItems()[0].ID != 7 || adapter.GetAreaItem(8).ID != 8 ||
		adapter.GetAreaItemLevels(9)[0].AreaItemID != 9 {
		t.Fatal("area conversion failed")
	}
	if rows := adapter.GetAreaItemLevelRows(10, 2); len(rows) != 2 || rows[0].AreaItemID != 10 || rows[0].TargetUnit != "any" || rows[1].TargetUnit != "multi_unit" {
		t.Fatalf("area level rows conversion failed: %+v", rows)
	}
}

func assertPopulatedEducationProgression(t *testing.T, adapter *ProviderAdapter) {
	t.Helper()
	levels := adapter.GetCharacterLevels()
	if len(levels) != 2 || levels[0] != nil || levels[1].TotalExp != 12 || adapter.GetCharacterRank(13, 14).Rank != 14 {
		t.Fatalf("character progression = %#v", levels)
	}
	if adapter.GetBonds()[0].CharacterID2 != 18 || adapter.GetBondLevels()[0].TotalExp != 20 ||
		adapter.GetGameCharacterStyle(21).ColorCode != "#ffffff" {
		t.Fatal("bond conversion failed")
	}
}

func assertPopulatedEducationMissions(t *testing.T, adapter *ProviderAdapter) {
	t.Helper()
	missions, missionErr := adapter.GetCharacterMissions(24)
	groups, groupErr := adapter.GetCharacterMissionParameterGroups(25)
	if missionErr != nil || groupErr != nil {
		t.Fatalf("mission conversion errors = %v, %v", missionErr, groupErr)
	}
	if len(missions) != 2 || missions[0] != nil || missions[1].ParameterGroupID != 25 ||
		len(groups) != 2 || groups[0] != nil || groups[1].Quantity != 30 {
		t.Fatalf("mission conversion = %#v, %#v", missions, groups)
	}
	requirements, maxPlayLimit, err := adapter.GetLeaderMissionRequirements()
	if err != nil || len(requirements) != 1 || requirements[0].Requirement != 32 || maxPlayLimit != 33 {
		t.Fatalf("leader requirements = %#v, %d", requirements, maxPlayLimit)
	}
	if adapter.GetMysekaiGateLevel(34, 35).PowerBonusRate != 0.36 ||
		adapter.GetShopItemByResourceBoxID(37).ID != 37 || adapter.GetShopItems()[0].ID != 38 {
		t.Fatal("MySekai conversion failed")
	}
}
