package sk

import (
	"context"
	"errors"
	"strings"
	"testing"

	"haruki-cloud/internal/jsonutil"
	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/masterdata"
	renderprofile "haruki-cloud/internal/pjsk/render/profile"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
)

// rankProfileTracker answers only the rank-profile read; the embedded
// TrackerSource stays nil because attachRankProfiles uses nothing else.
type rankProfileTracker struct {
	TrackerSource
	resp  *sekaiapi.CloudRankQueryResponse
	err   error
	ranks [][]int
}

func (t *rankProfileTracker) GetCloudSKRankProfiles(_ string, _ int, _ *int, ranks []int) (*sekaiapi.CloudRankQueryResponse, error) {
	t.ranks = append(t.ranks, ranks)
	return t.resp, t.err
}

type recordingProfileBuilder struct {
	players []renderprofile.RankPlayer
	regions []renderregion.Value
}

func (b *recordingProfileBuilder) BuildRankPlayerProfile(_ context.Context, region renderregion.Value, player renderprofile.RankPlayer) *drawing.RankPlayerProfile {
	b.players = append(b.players, player)
	b.regions = append(b.regions, region)
	path := "leader/" + player.UserID
	return &drawing.RankPlayerProfile{LeaderImagePath: &path}
}

func richTestInfo(rank int, userID string, score int) drawing.RankInfo {
	return drawing.RankInfo{Rank: rank, Name: "player", Score: drawing.IntPtr(score), TrackerUserID: userID}
}

func richTestRow(rank int, userID string, score int, cardID int) sekaiapi.CloudRankInfo {
	row := sekaiapi.CloudRankInfo{Rank: rank, Score: score}
	if userID != "" {
		row.UserID = &userID
	}
	if cardID > 0 {
		status, image, training := "first", "special_training", "done"
		honorID, honorLevel, seq, frameID, level, masterRank := 95, 9, 1, 10001, 60, 5
		row.Profile = &sekaiapi.CloudRankProfile{
			CardID:                    &cardID,
			CardLevel:                 &level,
			CardMasterRank:            &masterRank,
			CardSpecialTrainingStatus: &training,
			CardDefaultImage:          &image,
			ProfileHonors:             []sekaiapi.RankingProfileHonor{{Seq: &seq, HonorID: &honorID, HonorLevel: &honorLevel}},
			UserPlayerFrames:          []sekaiapi.CloudRankPlayerFrame{{PlayerFrameID: &frameID, PlayerFrameAttachStatus: &status}, {}},
		}
	}
	return row
}

func TestNormalizeSKLayoutKnowsOnlyTheRichKey(t *testing.T) {
	for input, want := range map[string]string{
		"":        "",
		"classic": "",
		"card":    "",
		"rich":    drawing.SKLayoutRich,
		" Rich ":  drawing.SKLayoutRich,
	} {
		if got := normalizeSKLayout(input); got != want {
			t.Fatalf("normalizeSKLayout(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestAttachRankProfilesKeepsAProfileOnlyForTheSameHolder(t *testing.T) {
	tracker := &rankProfileTracker{resp: &sekaiapi.CloudRankQueryResponse{Ranks: []sekaiapi.CloudRankInfo{
		richTestRow(1, "100", 1300, 1404), // same player
		richTestRow(2, "999", 1200, 1300), // the rank changed hands between the two reads
		richTestRow(3, "", 1100, 1200),    // no user id on the tracker side: same score decides
		richTestRow(4, "", 5000, 1100),    // no user id and another score: not the same row
		richTestRow(5, "500", 900, 0),     // no profile block
	}}}
	builder := &recordingProfileBuilder{}
	controller := &Controller{tracker: tracker, profiles: builder}
	infos := []drawing.RankInfo{
		richTestInfo(1, "100", 1300),
		richTestInfo(2, "200", 1200),
		richTestInfo(3, "", 1100),
		richTestInfo(4, "", 1000),
		richTestInfo(5, "500", 900),
		richTestInfo(6, "600", 800),
		{Rank: 0, Name: "unranked"},
	}

	controller.attachRankProfiles(TrackerRankQuery{Region: "jp", EventID: 170}, infos)

	if len(tracker.ranks) != 1 || len(tracker.ranks[0]) != 6 {
		t.Fatalf("expected one read for the six ranked rows, got %v", tracker.ranks)
	}
	for index, wantProfile := range []bool{true, false, true, false, false, false, false} {
		if got := infos[index].Profile != nil; got != wantProfile {
			t.Fatalf("row %d: profile attached = %v, want %v", index, got, wantProfile)
		}
	}
	if len(builder.players) != 2 {
		t.Fatalf("expected two built profiles, got %+v", builder.players)
	}
	player := builder.players[0]
	if player.UserID != "100" || player.CardID != 1404 || player.CardDefaultImage != "special_training" {
		t.Fatalf("unexpected player: %+v", player)
	}
	if player.CardLevel == nil || *player.CardLevel != 60 || player.CardMasterRank != 5 || player.CardSpecialTrainingStatus != "done" {
		t.Fatalf("unexpected leader card state: %+v", player)
	}
	if len(player.Honors) != 1 || player.Honors[0].HonorID != 95 || player.Honors[0].HonorLevel != 9 || player.Honors[0].Seq != 1 {
		t.Fatalf("unexpected honors: %+v", player.Honors)
	}
	// The frame entry without an id is dropped.
	if len(player.Frames) != 1 || player.Frames[0].PlayerFrameID != 10001 || player.Frames[0].PlayerFrameAttachStatus != "first" {
		t.Fatalf("unexpected frames: %+v", player.Frames)
	}
	if builder.regions[0] != renderregion.JP {
		t.Fatalf("unexpected region: %v", builder.regions[0])
	}
}

func TestAttachRankProfilesLeavesRowsAloneWhenItCannotRead(t *testing.T) {
	infos := func() []drawing.RankInfo { return []drawing.RankInfo{richTestInfo(1, "100", 1300)} }
	query := TrackerRankQuery{Region: "jp", EventID: 170}
	row := richTestRow(1, "100", 1300, 1404)

	failing := &Controller{
		tracker:  &rankProfileTracker{err: errors.New("tracker down")},
		profiles: &recordingProfileBuilder{},
	}
	rows := infos()
	failing.attachRankProfiles(query, rows)
	if rows[0].Profile != nil {
		t.Fatal("a failed read must not attach a profile")
	}

	// A tracker source without the capability (older client, test fake).
	plain := &Controller{tracker: testCloudV2TrackerSource{}, profiles: &recordingProfileBuilder{}}
	rows = infos()
	plain.attachRankProfiles(query, rows)
	if rows[0].Profile != nil {
		t.Fatal("a source without rank profiles must not attach one")
	}

	// No builder wired: the tracker is not even asked.
	tracker := &rankProfileTracker{resp: &sekaiapi.CloudRankQueryResponse{Ranks: []sekaiapi.CloudRankInfo{row}}}
	unwired := &Controller{tracker: tracker}
	rows = infos()
	unwired.attachRankProfiles(query, rows)
	if rows[0].Profile != nil || len(tracker.ranks) != 0 {
		t.Fatalf("expected no read without a builder, got %v", tracker.ranks)
	}

	(*Controller)(nil).attachRankProfiles(query, infos())
}

func TestRankInfoFromCloudV2CarriesTheTrackerUserIDOffThePayload(t *testing.T) {
	userID := " 10001 "
	info := rankInfoFromCloudV2(sekaiapi.CloudRankInfo{Rank: 1, UserID: &userID, Name: "Tester", Score: 5})
	if info.TrackerUserID != "10001" {
		t.Fatalf("unexpected tracker user id: %q", info.TrackerUserID)
	}
}

func TestBuildQueryRequestFromTrackerSendsTheLayoutOnlyWhenRich(t *testing.T) {
	eventInfo := &masterdata.Event{ID: 101, Name: "Tracker Event", StartAt: 111, AggregateAt: 222}
	newController := func() *Controller {
		controller := NewController(nil)
		setTestTrackerIntegration(controller, rankNameFallbackTrackerSource{}, &testEventSource{
			region: renderregion.JP,
			events: []*masterdata.Event{eventInfo},
			byID:   map[int]*masterdata.Event{eventInfo.ID: eventInfo},
		}, nil)
		return controller
	}

	rich, err := newController().BuildQueryRequestFromTracker(TrackerRankQuery{EventID: 101, Region: "jp", Ranks: []int{1}, Layout: " RICH "})
	if err != nil {
		t.Fatalf("build rich query: %v", err)
	}
	if rich.Layout != drawing.SKLayoutRich {
		t.Fatalf("unexpected layout: %q", rich.Layout)
	}

	for _, layout := range []string{"", "classic", "something-else"} {
		classic, err := newController().BuildQueryRequestFromTracker(TrackerRankQuery{EventID: 101, Region: "jp", Ranks: []int{1}, Layout: layout})
		if err != nil {
			t.Fatalf("build %q query: %v", layout, err)
		}
		body, err := jsonutil.Marshal(classic)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		for _, key := range []string{`"layout"`, `"profile"`, "TrackerUserID"} {
			if strings.Contains(string(body), key) {
				t.Fatalf("layout %q: classic payload must not carry %s: %s", layout, key, body)
			}
		}
	}

	room, err := newController().BuildCheckRoomRequestFromTracker(TrackerRankQuery{EventID: 101, Region: "jp", Ranks: []int{1}, Layout: "rich"})
	if err != nil {
		t.Fatalf("build rich check room: %v", err)
	}
	if room.Layout != drawing.SKLayoutRich {
		t.Fatalf("unexpected check-room layout: %q", room.Layout)
	}
}

func TestTracedPlayerProfilesFollowTheTraceOrderAndShareOneRead(t *testing.T) {
	tracker := &rankProfileTracker{resp: &sekaiapi.CloudRankQueryResponse{Ranks: []sekaiapi.CloudRankInfo{
		richTestRow(3, "300", 1100, 1404),
		richTestRow(8, "999", 700, 1300), // rank 8 changed hands since the trace was read
	}}}
	controller := &Controller{tracker: tracker, profiles: &recordingProfileBuilder{}}
	first := []drawing.RankInfo{richTestInfo(5, "300", 900), richTestInfo(3, "300", 1100)}
	second := []drawing.RankInfo{richTestInfo(8, "800", 700)}

	profiles := controller.tracedPlayerProfiles(TrackerRankQuery{Region: "jp", EventID: 170}, first, nil, second)

	if len(profiles) != 3 {
		t.Fatalf("expected one slot per trace, got %d", len(profiles))
	}
	if profiles[0] == nil || *profiles[0].LeaderImagePath != "leader/300" {
		t.Fatalf("the first trace's player ends at rank 3 and keeps it: %+v", profiles[0])
	}
	if profiles[1] != nil || profiles[2] != nil {
		t.Fatalf("an empty trace and a rank held by someone else get no profile: %+v %+v", profiles[1], profiles[2])
	}
	if len(tracker.ranks) != 1 || len(tracker.ranks[0]) != 2 || tracker.ranks[0][0] != 3 || tracker.ranks[0][1] != 8 {
		t.Fatalf("expected one read for the latest ranks [3 8], got %v", tracker.ranks)
	}
}

func TestTracedPlayerProfilesWithoutTracesReadsNothing(t *testing.T) {
	tracker := &rankProfileTracker{}
	controller := &Controller{tracker: tracker, profiles: &recordingProfileBuilder{}}
	if got := controller.tracedPlayerProfiles(TrackerRankQuery{Region: "jp", EventID: 170}, nil); len(got) != 1 || got[0] != nil {
		t.Fatalf("unexpected profiles: %+v", got)
	}
	if len(tracker.ranks) != 0 {
		t.Fatalf("expected no tracker read, got %v", tracker.ranks)
	}
}
