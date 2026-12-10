package sekai

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"haruki-cloud/config"
)

func TestTrackerClientRankProfilesAsksForTheProfileBlock(t *testing.T) {
	var requested string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requested = r.URL.String()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"meta":{"server":"jp","eventId":170,"scope":"total","fetchedAt":1},"ranks":[{"rank":1,"userId":"10001","name":"Tester","score":123,"timestamp":1704067200,"profile":{"cheerfulTeamId":2,"cardId":1404,"cardLevel":60,"cardMasterRank":5,"cardSpecialTrainingStatus":"done","cardDefaultImage":"special_training","profileHonors":[{"seq":1,"profileHonorType":"normal","honorId":95,"honorLevel":9}],"userPlayerFrames":[{"playerFrameId":10001,"playerFrameAttachStatus":"first"}]}},{"rank":2,"userId":"10002","name":"Bare","score":100,"timestamp":1704067200}]}`))
	}))
	defer server.Close()

	client := NewTrackerClient(&config.TrackerConfig{BaseURL: server.URL})
	resp, err := client.GetCloudSKRankProfiles("jp", 170, nil, []int{1, 2})
	if err != nil {
		t.Fatalf("rank profiles: %v", err)
	}
	const want = "/api/v2/cloud/events/jp/170/leaderboards/total/sk/query?includeAdjacent=false&includeProfile=true&interval=3600&rank=1&rank=2&skipMissing=true"
	if requested != want {
		t.Fatalf("requested %q, want %q", requested, want)
	}
	if len(resp.Ranks) != 2 {
		t.Fatalf("unexpected ranks: %+v", resp.Ranks)
	}
	profile := resp.Ranks[0].Profile
	if profile == nil || profile.CardID == nil || *profile.CardID != 1404 {
		t.Fatalf("unexpected profile: %+v", profile)
	}
	if profile.CardDefaultImage == nil || *profile.CardDefaultImage != "special_training" {
		t.Fatalf("unexpected default image: %+v", profile.CardDefaultImage)
	}
	if len(profile.ProfileHonors) != 1 || profile.ProfileHonors[0].HonorID == nil || *profile.ProfileHonors[0].HonorID != 95 {
		t.Fatalf("unexpected honors: %+v", profile.ProfileHonors)
	}
	if len(profile.UserPlayerFrames) != 1 || profile.UserPlayerFrames[0].PlayerFrameID == nil || *profile.UserPlayerFrames[0].PlayerFrameID != 10001 {
		t.Fatalf("unexpected frames: %+v", profile.UserPlayerFrames)
	}
	if resp.Ranks[1].Profile != nil {
		t.Fatalf("a row without a profile block must stay without one: %+v", resp.Ranks[1].Profile)
	}
}
