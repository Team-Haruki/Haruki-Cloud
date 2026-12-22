package music

import (
	"slices"
	"testing"

	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/masterdata"
)

func plusTestSource() *lookupTestSource {
	return &lookupTestSource{
		musics: map[int]*masterdata.Music{
			1: {ID: 1, Seq: 3, PublishedAt: 1000, Title: "Plain"},
			2: {ID: 2, Seq: 2, PublishedAt: 1000, Title: "Plus"},
			3: {ID: 3, Seq: 1, PublishedAt: 1000, Title: "Higher"},
		},
		difficulties: map[int][]*masterdata.MusicDifficulty{
			1: {{MusicID: 1, MusicDifficulty: "master", PlayLevel: 29}},
			2: {
				{MusicID: 2, MusicDifficulty: "append", PlayLevel: 32, IsPlus: true, TotalNoteCount: 1501},
				{MusicID: 2, MusicDifficulty: "master", PlayLevel: 29, IsPlus: true, TotalNoteCount: 1201},
				{MusicID: 2, MusicDifficulty: "expert", PlayLevel: 25, TotalNoteCount: 900},
			},
			3: {{MusicID: 3, MusicDifficulty: "master", PlayLevel: 30}},
		},
	}
}

func TestLevelPlusDetailBriefChartAndNoteCount(t *testing.T) {
	source := plusTestSource()
	b := NewBuilder(source, nil, nil)
	req, err := b.BuildMusicDetailRequest(source.musics[2], renderregion.JP)
	if err != nil {
		t.Fatal(err)
	}
	info := req.Difficulty
	if !slices.Equal(info.IsPlus, []bool{false, false, false, false, true, true}) ||
		!slices.Equal(info.Level, []int{0, 0, 0, 25, 29, 32}) || info.NoteCount[4] != 1201 {
		t.Fatalf("unaligned levels: %+v", info)
	}
	brief, err := b.BuildMusicBriefListRequestFromItems([]BriefListItemQuery{{MusicID: 2}, {MusicID: 2, Difficulty: "master"}}, renderregion.JP)
	if err != nil || len(brief.MusicList) != 2 || !brief.MusicList[0].IsPlus || brief.MusicList[0].Level != 32 ||
		!slices.Equal(brief.MusicList[1].Difficulty.IsPlus, []bool{true}) {
		t.Fatalf("brief=%+v err=%v", brief, err)
	}
	for id, want := range map[int]any{1: 29, 2: "29+", 3: 30} {
		chart, err := b.BuildMusicChartRequest(ChartQuery{Difficulty: "master"}, source.musics[id], renderregion.JP)
		if err != nil || chart.PlayLevel != want {
			t.Fatalf("music %d: chart=%+v err=%v", id, chart, err)
		}
	}
	matches, err := findMusicChartsByNoteCount(source, 1201, "master")
	if err != nil || len(matches) != 1 || !matches[0].IsPlus || matches[0].PlayLevel != 29 {
		t.Fatalf("matches=%+v err=%v", matches, err)
	}
}

func TestLevelPlusListOrderAndGroups(t *testing.T) {
	source := plusTestSource()
	c := NewController(source, nil, nil, nil, nil)
	for _, tc := range []struct {
		query ListQuery
		ids   []int
	}{
		{ListQuery{}, []int{1, 2, 3}},
		{ListQuery{Level: 29}, []int{1}},
		{ListQuery{Level: 29, LevelPlus: true}, []int{2}},
		{ListQuery{LevelMin: 30, LevelMax: 29, LevelMaxPlus: true}, []int{2, 3}},
		{ListQuery{LevelMin: 29, LevelMax: 29, LevelMaxPlus: true}, []int{1, 2}},
		{ListQuery{Items: []ListItemQuery{{MusicID: 2, Level: 29, IsPlus: true}, {MusicID: 1}}}, []int{1, 2}},
	} {
		tc.query.Region, tc.query.Difficulty = "jp", "master"
		list, err := c.BuildMusicListRequest(tc.query)
		if err != nil {
			t.Fatal(err)
		}
		var ids []int
		for _, item := range list.MusicList {
			id := item["id"].(int)
			ids = append(ids, id)
			if (item["is_plus"] == true) != (id == 2) {
				t.Fatalf("wrong level flag on %+v", item)
			}
		}
		if !slices.Equal(ids, tc.ids) {
			t.Errorf("query %+v: got %v, want %v", tc.query, ids, tc.ids)
		}
	}

	progress, err := c.BuildMusicProgressRequest(ProgressQuery{Region: "jp", Difficulty: "master", UserResults: map[int]string{1: "clear", 2: "ap"}})
	if err != nil || len(progress.Counts) != 3 || progress.Counts[0].IsPlus || !progress.Counts[1].IsPlus ||
		progress.Counts[0].Ap != 0 || progress.Counts[1].Ap != 1 || progress.Counts[1].Total != 1 {
		t.Fatalf("progress=%+v err=%v", progress, err)
	}
	_, totals := calculateMissingMusicRewards(map[int]struct{}{1: {}, 2: {}, 3: {}}, nil, NewBuilder(source, nil, nil))
	rewards := formatDetailComboRewards(totals)["master"]
	if len(rewards) != 3 || rewards[0].IsPlus || !rewards[1].IsPlus || rewards[1].Level != 29 ||
		rewards[0].Reward != rewards[1].Reward || rewards[1].Reward != rewards[2].Reward {
		t.Fatalf("rewards=%+v", rewards)
	}
}

func TestLevelPlusBoardFiltersWithoutChangingScore(t *testing.T) {
	source := plusTestSource()
	builder := NewBuilder(source, nil, nil)
	query := musicBoardResolvedQuery{Skills: []float64{1, 1, 1, 1, 1}, Power: 100, PlayInterval: 5}
	meta := drawing.MusicMetaInfo{Difficulty: "master", BaseScore: 1, MusicTime: 100}
	var rows []musicBoardRow
	for id := 1; id <= 3; id++ {
		row, ok := buildMusicBoardMetaRow(builder, source.musics[id], id, meta, query, query.Skills)
		if !ok {
			t.Fatal(id)
		}
		rows = append(rows, row)
	}
	if *rows[0].SoloScore != *rows[1].SoloScore {
		t.Fatal("the plus affected scoring")
	}
	for token, ids := range map[string][]int{
		"=29": {1}, "=29+": {2}, ">29": {2, 3}, ">=29＋": {2, 3},
		"<30": {1, 2}, ">29+": {3}, "<=29": {1},
		">=0": {1, 2, 3}, ">00": {1, 2, 3},
		"<1": {}, "<0": {}, "<=0": {}, "==0": {}, "=00": {},
	} {
		query.LevelFilter = token
		items := musicBoardDrawingItems(filterMusicBoardRows(rows, nil, query), "solo")
		var got []int
		for _, item := range items {
			got = append(got, item.MusicID)
			if item.IsPlus != (item.MusicID == 2) {
				t.Fatalf("wrong flag: %+v", item)
			}
		}
		if !slices.Equal(got, ids) {
			t.Fatalf("%s got %v want %v", token, got, ids)
		}
	}
}
