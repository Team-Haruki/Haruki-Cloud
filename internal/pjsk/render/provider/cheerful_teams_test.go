package provider

import (
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/masterdata"
	"testing"
)

func TestCheerfulTeamsFilterRegionAndEvent(t *testing.T) {
	client, _ := openRecordedSekaiClient(t, "cheerful")
	for _, row := range []struct {
		region    string
		event, id int64
	}{
		{"jp", 232, 86}, {"jp", 232, 85}, {"cn", 232, 85}, {"jp", 231, 84},
	} {
		client.Cheerfulcarnivalteam.Create().SetServerRegion(row.region).SetGameID(row.id).SetEventID(row.event).SetTeamName("team").SetAssetbundleName("icon").SaveX(t.Context())
	}
	p := NewDatabaseProvider(client, renderregion.JP)
	teams, err := p.Events().GetCheerfulTeams(t.Context(), 232)
	want := masterdata.CheerfulTeam{ID: 85, EventID: 232, Name: "team", AssetBundleName: "icon"}
	if err != nil || len(teams) != 2 || teams[0] != want || teams[1].ID != 86 {
		t.Fatalf("teams=%+v err=%v", teams, err)
	}
}
