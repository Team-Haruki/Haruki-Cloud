package event

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/masterdata"
	"haruki-cloud/internal/pjsk/render/provider"
	rendersnapshot "haruki-cloud/internal/pjsk/render/snapshot"
	"haruki-cloud/internal/testutil"
	"haruki-cloud/utils/usererror"
)

func TestEventRecordPureEdgeBranches(t *testing.T) {
	if HasRecordHistorySource(nil) || HasRecordHistorySource(&rendersnapshot.RawUserData{}) {
		t.Fatal("empty snapshot unexpectedly has event history")
	}
	if !HasRecordHistorySource(&rendersnapshot.RawUserData{UserEventResults: []rendersnapshot.RawUserEventResult{{EventID: 1}}}) {
		t.Fatal("event result should count as history")
	}

	if eventRecordRankBoundaries(json.RawMessage("{")) != nil {
		t.Fatal("invalid rank ranges should return nil")
	}
	rawRanges := json.RawMessage(`[
		{"fromRank":1,"toRank":10},
		{"fromRank":20,"toRank":0}
	]`)
	boundaries := eventRecordRankBoundaries(rawRanges)
	for _, rank := range []int{1, 10, 19, 20} {
		if _, ok := boundaries[rank]; !ok {
			t.Fatalf("missing rank boundary %d: %#v", rank, boundaries)
		}
	}

	if eventRecordHonorTiers(json.RawMessage("{"), nil) != nil {
		t.Fatal("invalid honor tiers should return nil")
	}
	honorRanges := json.RawMessage(`[
		{"toRank":0,"eventRankingRewardDetails":[{"resourceType":"honor","resourceId":1}]},
		{"toRank":100,"eventRankingRewardDetails":[{"resourceType":"honor","resourceId":0},{"resource_type":"HONOR","resource_id":7}]},
		{"toRank":50,"event_ranking_rewards":[{"resource_box_id":9}]}
	]`)
	tiers := eventRecordHonorTiers(honorRanges, map[int][]int{9: {7, 8}})
	if tiers[7] != 50 || tiers[8] != 50 {
		t.Fatalf("honor tiers = %#v", tiers)
	}

	ids := eventRecordHonorIDsFromRewardRange(eventRecordRankingRewardRange{
		EventRankingRewardDetails2: []eventRecordRankingRewardDetail{{ResourceType2: "honor", ResourceID2: 3}},
		EventRankingRewards:        []eventRecordRankingReward{{ResourceBoxID: 0, ResourceBoxID2: 4}, {ResourceBoxID: 0}},
	}, map[int][]int{4: {5}})
	if !reflect.DeepEqual(ids, []int{3, 5}) {
		t.Fatalf("reward honor ids = %#v", ids)
	}

	if eventRecordResourceBoxHonorIDs(context.Background(), nil, "x") != nil {
		t.Fatal("unconfigured resource-box source should return nil")
	}
	if buildEventRecordWorldBloomChapterHonorRankDisplays(context.Background(), RecordSource{}, nil, nil) != nil {
		t.Fatal("nil world-bloom data should return nil")
	}
}

func TestEventRecordHonorAndTimingBranches(t *testing.T) {
	userHonors := map[int]struct{}{7: {}}
	if eventRecordUserHasAnyHonor(userHonors, []int{0, 8}) || !eventRecordUserHasAnyHonor(userHonors, []int{0, 7}) {
		t.Fatal("honor membership mismatch")
	}
	if eventRecordWorldBloomChapterClosed(nil, 10) {
		t.Fatal("nil chapter should not be closed")
	}
	characterID := 1
	chapter := &masterdata.WorldBloom{GameCharacterID: &characterID, AggregateAt: 10}
	if eventRecordWorldBloomChapterClosed(chapter, 9) || !eventRecordWorldBloomChapterClosed(chapter, 10) {
		t.Fatal("aggregate fallback close time mismatch")
	}

	out := map[int][]int{}
	eventRecordAddHonorDetails(out, 0, []eventRecordRankingRewardDetail{{ResourceType: "honor", ResourceID: 1}})
	eventRecordAddHonorDetails(out, 2, []eventRecordRankingRewardDetail{
		{ResourceType: "material", ResourceID: 9},
		{ResourceType2: " HONOR ", ResourceID2: 7},
	})
	if !reflect.DeepEqual(out[2], []int{7}) {
		t.Fatalf("added honor details = %#v", out)
	}
	if eventRecordDetailResourceType(eventRecordRankingRewardDetail{ResourceType2: " HONOR "}) != "honor" ||
		eventRecordDetailResourceID(eventRecordRankingRewardDetail{ResourceID2: 4}) != 4 {
		t.Fatal("legacy reward detail fallback mismatch")
	}

	if buildEventRecordHonorRankDisplays(nil, nil, nil) != nil {
		t.Fatal("nil honor rank display input should return nil")
	}
	raw := &rendersnapshot.RawUserData{
		Now:               100,
		UserHonors:        []rendersnapshot.RawUserHonor{{HonorID: 7}, {HonorID: 0}},
		UserProfileHonors: []rendersnapshot.RawUserProfileHonor{{HonorID: 8, HonorId2: 9}, {HonorID: 0, HonorId2: 0}},
	}
	displays := buildEventRecordHonorRankDisplays(raw,
		map[int]eventMasterEntry{1: {"aggregateAt": int64(90)}, 2: {"closedAt": float64(200)}},
		map[int]map[int]int{1: {7: 100, 8: 50, 99: 0}, 2: {7: 1}},
	)
	if displays[1].tier != 50 {
		t.Fatalf("rank displays = %#v", displays)
	}
	if collectEventRecordUserHonorIDs(nil) != nil {
		t.Fatal("nil user honors should return nil")
	}
	if eventRecordRankingSettled(map[string]any{"closedAt": json.Number("9")}, 9) != true {
		t.Fatal("closedAt fallback should be settled")
	}
	if recordRankNote(renderregion.JP) != nil || recordRankNote(renderregion.CN) == nil {
		t.Fatal("rank note region classification mismatch")
	}
}

func TestEventRecordSortingAndConversionEdges(t *testing.T) {
	ranks := map[int]int{1: 999, 2: 1000, 3: 2000}
	dropUntrustedEventRecordSnapshotRanks(renderregion.CN, ranks, map[int]map[int]struct{}{
		2: {1000: {}}, 3: {1999: {}},
	})
	if _, ok := ranks[2]; ok || ranks[1] != 999 || ranks[3] != 2000 {
		t.Fatalf("filtered ranks = %#v", ranks)
	}
	dropUntrustedEventRecordSnapshotRanks(renderregion.JP, ranks, map[int]map[int]struct{}{3: {2000: {}}})
	if ranks[3] != 2000 {
		t.Fatal("JP ranks should remain trusted")
	}

	if buildEventHistoryFromMaster(nil, 1, nil, nil, "jp") != nil {
		t.Fatal("empty event master should return nil")
	}
	rankDisplay := "T20"
	rankTier := 10
	point := 5
	items := []drawing.EventHistory{
		{ID: 1, RankDisplay: &rankDisplay, EventPoint: &point, StartAt: float64(1)},
		{ID: 2, RankTier: &rankTier, StartAt: float64(2)},
		{ID: 3, EventPoint: nil, StartAt: float64(3)},
	}
	sortEventHistory(items)
	if items[0].ID != 2 || eventHistoryPoint(items[2]) != 0 {
		t.Fatalf("sorted event history = %#v", items)
	}
	for _, text := range []string{"", "rank1", "T0", "Tbad"} {
		if _, ok := eventHistorySortRankDisplay(text); ok {
			t.Fatalf("invalid rank display %q accepted", text)
		}
	}
	if rank, ok := eventHistorySortRankDisplay(" t12 "); !ok || rank != 12 {
		t.Fatalf("rank display parse = %d, %v", rank, ok)
	}

	if stringVal(map[string]any{"x": 1}, "x") != "" || intVal(map[string]any{"x": json.Number("4")}, "x") != 4 ||
		int64Val(map[string]any{"x": json.Number("5")}, "x") != 5 || int64Val(map[string]any{"x": "bad"}, "x") != 0 {
		t.Fatal("event master conversion mismatch")
	}
}

func TestSortEventHistoryUsesRankDisplayTier(t *testing.T) {
	items := []drawing.EventHistory{
		{ID: 1, RankDisplay: drawing.StringPtr("T5000"), EventPoint: drawing.IntPtr(10)},
		{ID: 2, Rank: drawing.IntPtr(8000), EventPoint: drawing.IntPtr(999999)},
		{ID: 3, EventPoint: drawing.IntPtr(1000000)},
		{ID: 4, Rank: drawing.IntPtr(3000), EventPoint: drawing.IntPtr(1)},
	}

	sortEventHistory(items)

	got := []int{items[0].ID.(int), items[1].ID.(int), items[2].ID.(int), items[3].ID.(int)}
	want := []int{4, 1, 2, 3}
	for i := range want {
		testutil.Require(t, !(got[i] != want[i]), "expected T5000 to sort as 5000, got order %v", got)

	}
}

type recordTestEvents struct {
	provider.EventProvider
	records []*masterdata.EventRankingRecord
	err     error
}

func (e recordTestEvents) GetRankingRecords(context.Context) ([]*masterdata.EventRankingRecord, error) {
	return e.records, e.err
}

func TestBuildRecordHistoriesGuards(t *testing.T) {
	ctx := context.Background()
	raw := &rendersnapshot.RawUserData{UserEvents: []rendersnapshot.RawUserEvent{{EventID: 1, EventPoint: 10}}}

	_, err := BuildRecordHistories(ctx, RecordSource{}, renderregion.JP, raw, nil)
	testutil.Require(t, usererror.CodeOf(err) == usererror.CodeMisconfigured, "missing events source = %v", err)

	_, err = BuildRecordHistories(ctx, RecordSource{Events: recordTestEvents{}}, renderregion.JP, &rendersnapshot.RawUserData{}, nil)
	testutil.Require(t, errors.Is(err, errNoRecordHistory), "empty snapshot = %v", err)

	cause := errors.New("db down")
	_, err = BuildRecordHistories(ctx, RecordSource{Events: recordTestEvents{err: cause}}, renderregion.JP, raw, nil)
	testutil.Require(t, usererror.CodeOf(err) == usererror.CodeUnavailable && errors.Is(err, cause), "query failure = %v", err)

	_, err = BuildRecordHistories(ctx, RecordSource{Events: recordTestEvents{}}, renderregion.JP, raw, nil)
	testutil.Require(t, err != nil && strings.Contains(err.Error(), "event master data not available"), "no records = %v", err)

	_, err = BuildRecordHistories(ctx, RecordSource{Events: recordTestEvents{records: []*masterdata.EventRankingRecord{nil, {ID: 2}}}}, renderregion.JP, raw, nil)
	testutil.Require(t, errors.Is(err, errNoRecordHistory), "no matching rows = %v", err)
}

func TestBuildRecordHistoriesFromLocalProvider(t *testing.T) {
	root := t.TempDir()
	data := `[{"id":7,"eventType":"marathon","name":"local","assetbundleName":"ev_7","startAt":1,"aggregateAt":2,"rankingAnnounceAt":3,"closedAt":4,
		"eventRankingRewardRanges":[{"fromRank":1,"toRank":100,"eventRankingRewardDetails":[{"resourceType":"honor","resourceId":70}]}]}]`
	testutil.Require(t, os.WriteFile(filepath.Join(root, "events.json"), []byte(data), 0o644) == nil, "write events.json")
	source := provider.NewLocalProvider(root, renderregion.CN)
	raw := &rendersnapshot.RawUserData{
		Now:        10,
		UserEvents: []rendersnapshot.RawUserEvent{{EventID: 7, EventPoint: 500}},
		UserHonors: []rendersnapshot.RawUserHonor{{HonorID: 70}},
	}
	histories, err := BuildRecordHistories(context.Background(), RecordSource{Events: source.Events(), Education: source.Education()}, renderregion.CN, raw, nil)
	testutil.Require(t, err == nil && len(histories.Events) == 1 && len(histories.WorldBlooms) == 0, "histories = %+v, %v", histories, err)
	row := histories.Events[0]
	testutil.Require(t, row.ID == 7 && row.EventName == "local" && row.RankTier != nil && *row.RankTier == 100, "row = %+v", row)
	testutil.Require(t, histories.RankNote != nil, "CN rank note missing")
}
