package handler

import (
	"testing"

	"haruki-cloud/internal/jsonutil"
	renderregion "haruki-cloud/internal/pjsk/region"
	rendermusic "haruki-cloud/internal/pjsk/render/music"
)

func TestMusicListPlusFilters(t *testing.T) {
	h := sekaiHandlers{}.MusicListHandle()
	h.Regions = []renderregion.Value{renderregion.JP}
	for _, tc := range []struct {
		args                        string
		exact, min, max             int
		exactPlus, minPlus, maxPlus bool
	}{
		{"29", 29, 0, 0, false, false, false},
		{"29+", 29, 0, 0, true, false, false},
		{"=29＋", 29, 0, 0, true, false, false},
		{"29+-31", 0, 29, 31, false, true, false},
		{"【31＋～29+】", 0, 29, 31, false, true, true},
		{"30+ 至 30", 0, 30, 30, false, false, true},
		{"31 29+", 0, 29, 31, false, true, false},
		{">29", 0, 29, 0, false, true, false},
		{">29+", 0, 30, 0, false, false, false},
		{"<30", 0, 0, 29, false, false, true},
		{"<30+", 0, 0, 30, false, false, false},
		{"<=30+", 0, 0, 30, false, false, true},
	} {
		t.Run(tc.args, func(t *testing.T) {
			request, err := h.Handle(&PjskHandlerContext{Context: t.Context(), TriggerCmd: "/歌曲列表", ArgText: "mas " + tc.args + " 未FC"})
			if err != nil {
				t.Fatal(err)
			}
			var params rendermusic.ListQuery
			if err := jsonutil.Unmarshal(request.Params, &params); err != nil {
				t.Fatal(err)
			}
			if params.Difficulty != "master" || params.ResultFilter != "not_fc" ||
				params.Level != tc.exact || params.LevelPlus != tc.exactPlus ||
				params.LevelMin != tc.min || params.LevelMinPlus != tc.minPlus ||
				params.LevelMax != tc.max || params.LevelMaxPlus != tc.maxPlus {
				t.Fatalf("unexpected query: %+v", params)
			}
		})
	}
	for _, args := range []string{"+", "0+", "29++", "+29", "29+-+", "=+", "29.5"} {
		if _, err := h.Handle(&PjskHandlerContext{Context: t.Context(), TriggerCmd: "/歌曲列表", ArgText: args}); err == nil {
			t.Errorf("accepted invalid level %q", args)
		}
	}
}

func TestMusicBoardParsesPlusFilterBeforeSongNames(t *testing.T) {
	for _, token := range []string{"=29+", "==29＋", ">=31+", "<30+", ">=0", ">00", "<1", "=0", "<=0"} {
		params, err := buildMusicBoardParams("master " + token + " p2")
		if err != nil || params.LevelFilter != token || params.Page != 2 || len(params.SpecQueries) != 0 {
			t.Fatalf("filter %q: params=%+v err=%v", token, params, err)
		}
	}
}
