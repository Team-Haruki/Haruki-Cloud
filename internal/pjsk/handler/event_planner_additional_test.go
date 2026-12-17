package handler

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"haruki-cloud/config"
	"haruki-cloud/internal/pjsk/accountdata"
	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	renderdeck "haruki-cloud/internal/pjsk/render/deck"
	"haruki-cloud/internal/pjsk/render/masterdata"
	rendermusic "haruki-cloud/internal/pjsk/render/music"
	renderprovider "haruki-cloud/internal/pjsk/render/provider"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
)

func TestEventPlannerHumanNumberVariants(t *testing.T) {
	tests := []struct {
		raw     string
		want    int64
		wantErr bool
	}{
		{raw: "1.5w", want: 15_000},
		{raw: "2亿", want: 200_000_000},
		{raw: "2億", want: 200_000_000},
		{raw: "3k", want: 3_000},
		{raw: "12,345", want: 12_345},
		{raw: "", wantErr: true},
		{raw: "oops", wantErr: true},
		{raw: "-1", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.raw, func(t *testing.T) {
			got, err := parseEventPlannerHumanNumber(tt.raw)
			if (err != nil) != tt.wantErr {
				t.Fatalf("parseEventPlannerHumanNumber(%q) error = %v", tt.raw, err)
			}
			if got != tt.want {
				t.Fatalf("parseEventPlannerHumanNumber(%q) = %d, want %d", tt.raw, got, tt.want)
			}
		})
	}
}

func TestEventPlannerPrimitiveParsers(t *testing.T) {
	if got := parseEventPlannerRank("target t123"); got != 123 {
		t.Fatalf("parse rank = %d", got)
	}
	if got := parseEventPlannerRank("456名"); got != 456 {
		t.Fatalf("parse localized rank = %d", got)
	}
	if got := parseEventPlannerRank("none"); got != 0 {
		t.Fatalf("unexpected rank = %d", got)
	}

	target, remaining := parseEventPlannerBareTargetPoint("1200w event202 #12345 23456")
	if target != 12_000_000 || !strings.Contains(remaining, "event202") || !strings.Contains(remaining, "#12345") {
		t.Fatalf("bare target = %d, remaining = %q", target, remaining)
	}
	target, remaining = parseEventPlannerBareTargetPoint("9999 5火 t100")
	if target != 0 || remaining != "9999 5火 t100" {
		t.Fatalf("small number should remain: %d %q", target, remaining)
	}

	boosts, rest, err := parseEventPlannerBoosts("歌 虾 3火 3火 10火", []int{5})
	if err != nil || !reflect.DeepEqual(boosts, []int{3, 10}) || strings.Contains(rest, "火") {
		t.Fatalf("boosts = %v, rest = %q, err = %v", boosts, rest, err)
	}
	boosts, rest, err = parseEventPlannerBoosts("歌 虾", []int{5, 10})
	if err != nil || !reflect.DeepEqual(boosts, []int{5, 10}) || rest != "歌 虾" {
		t.Fatalf("fallback boosts = %v, rest = %q, err = %v", boosts, rest, err)
	}
	if _, _, err := parseEventPlannerBoosts("0火 11火", nil); err == nil {
		t.Fatal("expected invalid boost error")
	}
}

func TestEventPlannerSongParsingVariants(t *testing.T) {
	testEventPlannerSongMarkerAndSelections(t)
	testEventPlannerSongTokenClassification(t)
	testEventPlannerDifficultyAndDigits(t)
}

func testEventPlannerSongMarkerAndSelections(t *testing.T) {
	prefix, after, ok := eventPlannerAfterSongMarker("pt100w 歌 虾ex 龙hd 5火")
	if !ok || prefix != "pt100w" || after != "虾ex 龙hd 5火" {
		t.Fatalf("marker = %q %q %v", prefix, after, ok)
	}
	if _, _, ok := eventPlannerAfterSongMarker("pt100w"); ok {
		t.Fatal("unexpected marker")
	}

	songs, remaining := eventPlannerSongSelectionsFromText("虾ex / 龙hd | #123 5火 当前")
	if len(songs) != 2 || songs[0].Query != "虾" || songs[0].Difficulty != "expert" || songs[1].Difficulty != "hard" {
		t.Fatalf("songs = %+v", songs)
	}
	if !strings.Contains(remaining, "#123") || !strings.Contains(remaining, "5火") || !strings.Contains(remaining, "当前") {
		t.Fatalf("remaining = %q", remaining)
	}

}

func testEventPlannerSongTokenClassification(t *testing.T) {
	tests := []struct {
		token string
		want  bool
	}{
		{"虾ex", true},
		{"", false},
		{"#123", false},
		{"5火", false},
		{"event2", false},
		{"pt100w", false},
		{"solo", false},
		{"t100", false},
		{"当前", false},
		{"10000", false},
	}
	for _, tt := range tests {
		if got := eventPlannerLooksLikeSongToken(tt.token); got != tt.want {
			t.Errorf("eventPlannerLooksLikeSongToken(%q) = %v", tt.token, got)
		}
	}

}

func testEventPlannerDifficultyAndDigits(t *testing.T) {
	query, diff := splitEventPlannerDifficulty("野车append")
	if query != "野车" || diff != "append" {
		t.Fatalf("split = %q %q", query, diff)
	}
	query, diff = splitEventPlannerDifficulty("普通歌")
	if query != "普通歌" || diff != "" {
		t.Fatalf("unsuffixed split = %q %q", query, diff)
	}
	if !eventPlannerIsDigits("123") || eventPlannerIsDigits("") || eventPlannerIsDigits("12x") {
		t.Fatal("digit classification mismatch")
	}
}

func TestEventPlannerBaseDeckQueryKeepsExplicitOptions(t *testing.T) {
	eventID := 12
	params := deckAutoQueryParams{
		EventID:        &eventID,
		UseCurrentDeck: true,
		FixedCards:     []int{1, 2},
		Algorithm:      "dfs",
		LiveType:       "solo",
		Target:         "power",
	}
	query := buildEventPlannerBaseDeckQuery(renderregion.EN, params)
	if query.Region != "en" || !query.UseExactCardState || query.Algorithm != "dfs" || query.LiveType != "solo" || query.Target != "power" {
		t.Fatalf("query = %+v", query)
	}
	params.FixedCards[0] = 99
	if query.FixedCards[0] != 1 {
		t.Fatal("fixed cards were not cloned")
	}
}

func TestEventPlannerInputCarriesParsedCommand(t *testing.T) {
	params := eventPlannerCommandParams{
		TargetPoint: 1, TargetRank: 2, CurrentPoint: 3, CurrentPointSet: true, TotalRanking: true,
		Songs:  []eventPlannerSongSelection{{Query: "虾", Difficulty: "expert"}},
		Boosts: []int{5},
	}
	query := renderdeck.AutoQuery{Region: "cn", EventID: drawing.IntPtr(7)}
	input := eventPlannerInput(renderregion.CN, query, params, &accountdata.ResolvedBinding{PJSKUserID: "123"})
	want := renderdeck.EventPlannerInput{
		Region: renderregion.CN, Query: query,
		TargetPoint: 1, TargetRank: 2, CurrentPoint: 3, CurrentPointSet: true, TotalRanking: true,
		Songs: params.Songs, Boosts: params.Boosts, UserID: "123",
	}
	if !reflect.DeepEqual(input, want) {
		t.Fatalf("planner input = %+v, want %+v", input, want)
	}
	if input := eventPlannerInput(renderregion.CN, query, params, nil); input.UserID != "" {
		t.Fatalf("input without binding has user ID %q", input.UserID)
	}
}

func TestEventPlannerSourcesBindRegionProviderAndTracker(t *testing.T) {
	if sources := NewRuntime(&renderapp.App{}).families.eventPlanner.sources(nil, renderregion.JP); sources.Events != nil || sources.Tracker != nil || sources.ResolveMusic != nil {
		t.Fatalf("nil request sources = %+v", sources)
	}
	if sources := NewRuntime(nil).families.eventPlanner.sources(newTestRequestContext(context.Background(), nil), renderregion.JP); sources.Events != nil || sources.Tracker != nil || sources.ResolveMusic != nil {
		t.Fatalf("unconfigured sources = %+v", sources)
	}
	bareRuntime := NewRuntime(&renderapp.App{})
	bare := bareRuntime.families.eventPlanner.sources(bareRuntime.NewRequestContext(context.Background(), &CommandRequest{}), renderregion.JP)
	if bare.Events != nil || bare.Tracker != nil || bare.ResolveMusic == nil {
		t.Fatalf("sources without provider or tracker = %+v", bare)
	}
	if err := bare.ResolveMusic(&renderdeck.AutoQuery{MusicQuery: "song"}); err == nil {
		t.Fatal("song resolver without a music controller succeeded")
	}

	events := &bridgeDeckTestEventProvider{events: []*masterdata.Event{{ID: 5, Name: "Five"}}}
	provider := bridgeDeckTestMasterProvider{region: renderregion.JP, events: events}
	app := &renderapp.App{
		Providers: map[renderregion.Value]renderprovider.MasterDataProvider{renderregion.JP: provider},
		Tracker:   sekaiapi.NewTrackerClient(&config.TrackerConfig{BaseURL: "http://tracker.invalid"}),
	}
	rt := NewRuntime(app)
	sources := rt.families.eventPlanner.sources(rt.NewRequestContext(context.Background(), &CommandRequest{}), renderregion.JP)
	if sources.Events == nil || sources.Tracker == nil {
		t.Fatalf("configured sources = %+v", sources)
	}
	if got, err := sources.Events.GetByID(context.Background(), 5); err != nil || got == nil || got.Name != "Five" {
		t.Fatalf("event through sources = %+v, %v", got, err)
	}
}

func TestEventPlannerExecuteDependencyGuards(t *testing.T) {
	cmd := &CommandRequest{}
	for _, app := range []*renderapp.App{
		nil,
		{Decks: &renderdeck.Controller{}},
		{Decks: &renderdeck.Controller{}, Music: &rendermusic.Controller{}},
	} {
		rt := NewRuntime(app)
		if _, err := rt.families.eventPlanner.executeEventPlanner(rt.NewRequestContext(context.Background(), cmd)); err == nil {
			t.Fatal("expected dependency guard error")
		}
	}
}

func TestEventPlannerHandleBindingSelectors(t *testing.T) {
	for _, tc := range []struct{ args, selector string }{
		{"u1 pt1000w", "u1"},
		{"pt1000w 歌 虾ex 龙hd u2", "u2"},
		{"pt1000w", ""},
	} {
		t.Run(tc.args, func(t *testing.T) {
			h := sekaiHandlers{}.EventPlannerHandle()
			cmd, err := h.Handle(&PjskHandlerContext{
				Context: context.Background(), Platform: "qq", UserId: "42",
				TriggerCmd: "/活动规划", ArgText: tc.args,
			})
			if err != nil {
				t.Fatal(err)
			}
			var params eventPlannerCommandParams
			mergeParams(cmd.Params, &params)
			if params.Selector != tc.selector || params.TargetPoint != 10_000_000 {
				t.Fatalf("unexpected params: %+v", params)
			}
			rc := NewRuntime(nil).NewRequestContext(context.Background(), cmd)
			if got := rc.requestScopedSelfQuery().Selector; got != tc.selector {
				t.Fatalf("runtime selector = %q, want %q", got, tc.selector)
			}
		})
	}
}
