package provider

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	sekaienttest "haruki-cloud/database/sekai/enttest"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/masterdata"
	"haruki-cloud/internal/testutil"
)

func TestMatchCharacterIDsUsesEveryNameForm(t *testing.T) {
	characters := []*masterdata.Character{
		nil,
		{ID: 0, FirstName: "ignored"},
		{ID: 2, FirstName: "天马", GivenName: "咲希", FirstNameEnglish: "Tenma", GivenNameEnglish: "Saki"},
		{ID: 2, FirstName: "天马", GivenName: "咲希"},
		{ID: 3, FirstName: "望月", GivenName: "穗波", FirstNameEnglish: "Mochizuki", GivenNameEnglish: "Honami"},
	}
	for _, query := range []string{"天马咲希", "天马 咲希", "TENMASAKI", " Saki ", "tenma saki"} {
		ids := MatchCharacterIDs(characters, query)
		testutil.Require(t, len(ids) == 1 && ids[0] == 2, "match %q = %v", query, ids)
	}
	testutil.Require(t, MatchCharacterIDs(characters, "missing") == nil, "missing name matched")
	testutil.Require(t, MatchCharacterIDs(characters, " ") == nil, "blank query matched")

	names := CharacterNames(&masterdata.Character{FirstName: "Miku", GivenName: "Miku", FirstNameEnglish: "miku"})
	testutil.Require(t, len(names) == 3, "deduplicated character names = %#v", names)
	testutil.Require(t, CharacterNames(nil) == nil && CharacterFullNames(nil) == nil, "nil character has names")
	full := CharacterFullNames(&masterdata.Character{FirstNameEnglish: "Hatsune", GivenNameEnglish: "Miku"})
	testutil.Require(t, full[0] == "" && full[2] == "HatsuneMiku" && full[3] == "Hatsune Miku", "full names = %#v", full)
	testutil.Require(t, NormalizeCharacterName("  Hatsune   Miku ") == "hatsunemiku", "normalized name mismatch")
}

func TestLookupCharacterIDsPrefersRegionThenFallsBackToAllRegions(t *testing.T) {
	ctx := context.Background()
	client := sekaienttest.Open(t, "sqlite3", fmt.Sprintf("file:provider_character_lookup_%d?mode=memory&cache=shared&_fk=1", time.Now().UnixNano()))
	t.Cleanup(func() { _ = client.Close() })
	for _, row := range []struct {
		region string
		id     int64
		first  string
		given  string
		en     string
	}{
		{"jp", 2, "Local", "Hero", "LocalEn"},
		{"jp", 6, "Shared", "Name", ""},
		{"en", 3, "Remote", "Hero", ""},
		{"en", 4, "Shared", "Name", ""},
		{"tw", 5, "Shared", "Name", ""},
	} {
		_, err := client.Gamecharacter.Create().SetServerRegion(row.region).SetGameID(row.id).
			SetFirstName(row.first).SetGivenName(row.given).SetFirstNameEnglish(row.en).Save(ctx)
		testutil.Require(t, err == nil, "create game character: %v", err)
	}
	jp := NewDatabaseProvider(client, renderregion.JP)
	all := []MasterDataProvider{jp, NewDatabaseProvider(client, renderregion.TW), NewDatabaseProvider(client, renderregion.EN)}

	listed, err := jp.Characters().List(ctx)
	testutil.Require(t, err == nil && len(listed) == 2 && listed[0].ID == 2 && listed[0].FirstNameEnglish == "LocalEn", "jp characters = %+v, %v", listed, err)

	ids, err := LookupCharacterIDs(ctx, jp, all, "local hero")
	testutil.Require(t, err == nil && len(ids) == 1 && ids[0] == 2, "regional lookup = %v, %v", ids, err)
	ids, err = LookupCharacterIDs(ctx, jp, all, "SharedName")
	testutil.Require(t, err == nil && len(ids) == 1 && ids[0] == 6, "the region's own match must win: %v, %v", ids, err)
	ids, err = LookupCharacterIDs(ctx, jp, all, "RemoteHero")
	testutil.Require(t, err == nil && len(ids) == 1 && ids[0] == 3, "fallback lookup = %v, %v", ids, err)
	ids, err = LookupCharacterIDs(ctx, NewDatabaseProvider(client, renderregion.KR), all, "SharedName")
	testutil.Require(t, err == nil && len(ids) == 3, "ambiguous fallback lookup = %v, %v", ids, err)
	ids, err = LookupCharacterIDs(ctx, nil, nil, "SharedName")
	testutil.Require(t, err == nil && ids == nil, "lookup without providers = %v, %v", ids, err)

	failing := fakeCharacterListProvider{MasterDataProvider: jp, err: errors.New("boom")}
	_, err = LookupCharacterIDs(ctx, failing, nil, "LocalHero")
	testutil.Require(t, err != nil, "a failing region list must fail the lookup")
	_, err = LookupCharacterIDs(ctx, nil, []MasterDataProvider{failing}, "LocalHero")
	testutil.Require(t, err != nil, "a failing fallback list must fail the lookup")
}

func TestLocalCharacterProviderListSortsAndClones(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "gameCharacters.json", `[
		{"id":21,"firstName":"初音","givenName":"ミク","firstNameEnglish":"Hatsune","givenNameEnglish":"Miku"},
		{"id":1,"firstName":"星乃","givenName":"一歌"}
	]`)
	provider := &localCharacterProvider{store: newLocalStore(root)}
	listed, err := provider.List(context.Background())
	testutil.Require(t, err == nil && len(listed) == 2 && listed[0].ID == 1 && listed[1].GivenNameEnglish == "Miku", "local characters = %+v, %v", listed, err)
	listed[1].FirstName = "mutated"
	again, err := provider.List(context.Background())
	testutil.Require(t, err == nil && again[1].FirstName == "初音", "list returned shared characters: %+v", again[1])
}

type fakeCharacterListProvider struct {
	MasterDataProvider
	err error
}

func (p fakeCharacterListProvider) Characters() CharacterProvider {
	return fakeCharacterList{err: p.err}
}

type fakeCharacterList struct {
	err error
}

func (fakeCharacterList) GetByID(context.Context, int) (*masterdata.Character, error) {
	return nil, errors.New("not found")
}
func (l fakeCharacterList) List(context.Context) ([]*masterdata.Character, error) { return nil, l.err }
func (fakeCharacterList) GetColorCode(context.Context, int) (string, bool)        { return "", false }
func (fakeCharacterList) GetGameCharacterUnit(context.Context, int) (*masterdata.GameCharacterUnit, error) {
	return nil, errors.New("not found")
}
