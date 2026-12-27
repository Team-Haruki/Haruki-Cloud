package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"

	sekaienttest "haruki-cloud/database/sekai/enttest"
	"haruki-cloud/internal/jsonutil"
	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	"haruki-cloud/internal/pjsk/render/music"
	"haruki-cloud/internal/pjsk/render/provider"
	"haruki-cloud/internal/pjsk/render/snapshot"
	"haruki-cloud/utils/imagecache"
	"haruki-cloud/utils/usererror"
)

func TestMusicListOwnershipFilters(t *testing.T) {
	for _, tc := range []struct {
		input string
		owned bool
	}{
		{"/cn歌曲列表 29+-31 已购 ex 未FC u2", true},
		{"/cn歌曲列表 未购 ex 未FC 29+-31 u2", false},
		{"/cn难度排行 已购买 29+-31 ex 未FC u2", true},
		{"/cn乐曲列表 29+-31 未FC 未收集 ex u2", false},
	} {
		t.Run(tc.input, func(t *testing.T) {
			match := Commands().Match(tc.input)
			h, ok := match.Handler.(*HarukiSekaiCommandHandler)
			if !ok {
				t.Fatalf("not a registered command: %+v", match)
			}
			cmd, err := h.Handle(&PjskHandlerContext{Context: t.Context(), TriggerCmd: match.Command, ArgText: string(match.ArgText)})
			if err != nil {
				t.Fatal(err)
			}
			var params struct {
				music.ListQuery
				Selector string `json:"selector"`
			}
			if err := jsonutil.Unmarshal(cmd.Params, &params); err != nil {
				t.Fatal(err)
			}
			if cmd.Mode != "music-list" || cmd.Region != "cn" || cmd.Query != "" || params.Selector != "u2" ||
				params.Owned == nil || *params.Owned != tc.owned || params.ResultFilter != "not_fc" ||
				params.LevelMin != 29 || !params.LevelMinPlus || params.LevelMax != 31 || params.Difficulty != "expert" {
				t.Fatalf("command=%+v params=%+v", cmd, params)
			}
		})
	}
}

func TestMusicListOwnershipRejectsConflictsAndOtherAccounts(t *testing.T) {
	h := sekaiHandlers{}.MusicListHandle()
	for _, arg := range []string{"已购 未购", "已收集 已购", "未购 music1", "未购买 30 失效", "全部 未购", "已购 full"} {
		if cmd, err := h.Handle(&PjskHandlerContext{Context: t.Context(), TriggerCmd: h.Commands[0], ArgText: arg}); cmd != nil || usererror.CodeOf(err) != usererror.CodeUsage {
			t.Fatalf("%s %s returned %+v, %v", h.Commands[0], arg, cmd, err)
		}
	}
	if cmd, err := h.Handle(&PjskHandlerContext{Context: t.Context(), TriggerCmd: h.Commands[0], AtIds: []string{"42"}}); cmd != nil || usererror.CodeOf(err) != usererror.CodeForbidden {
		t.Fatalf("%s accepted mention: %+v, %v", h.Commands[0], cmd, err)
	}
}

func TestExecuteMusicListIncludesCollectionSummary(t *testing.T) {
	ctx := t.Context()
	bindings := newHandlerTestBindingService(t)
	if _, err := bindings.Bind(ctx, "qq", "42", "12345678901234"); err != nil {
		t.Fatal(err)
	}

	var captured struct {
		drawing.MusicListRequest
		Labels map[string]string `json:"labels"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/pjsk/music/list" || r.URL.Query().Get("show_leak") != "false" {
			t.Errorf("unexpected endpoint: %s", r.URL)
		}
		if err := jsonutil.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("png"))
	}))
	defer server.Close()

	db := sekaienttest.Open(t, "sqlite3", "file:handler_music_collection?mode=memory&cache=shared&_fk=1")
	defer db.Close()
	for _, id := range []int64{1, 2, 707} {
		db.Music.Create().SetGameID(id).SetServerRegion("jp").ExecX(ctx)
		db.Musicdifficultie.Create().SetGameID(id).SetMusicID(id).SetMusicDifficulty("master").
			SetPlayLevel(30).SetServerRegion("jp").ExecX(ctx)
	}
	db.Limitedtimemusic.Create().SetGameID(1).SetMusicID(707).SetStartAt(1).SetEndAt(4102444800000).
		SetServerRegion("jp").ExecX(ctx)
	db.Shopitem.Create().SetGameID(1).SetResourceBoxID(42).SetServerRegion("jp").
		SetCosts(jsonutil.RawMessage(`[{"cost":{"resourceType":"material","resourceId":13,"quantity":10}}]`)).ExecX(ctx)
	db.Resourceboxe.Create().SetGameID(42).SetResourceBoxPurpose("shop_item").SetServerRegion("jp").
		SetDetails(jsonutil.RawMessage(`[{"resourceType":"music","resourceId":2,"resourceQuantity":1}]`)).ExecX(ctx)
	source := music.NewProviderAdapter(provider.NewDatabaseProvider(db, renderregion.JP))
	rt := NewRuntime(&renderapp.App{
		Config:   renderapp.Config{UserSnapshot: renderapp.UserSnapshotConfig{AllowFallback: true}},
		Bindings: bindings,
		Music:    music.NewController(source, drawing.NewHarukiDrawingClient(server.URL), nil, nil, nil),
		Snapshots: snapshot.NewStaticSnapshotProvider(&runtimeSnapshotStub{
			raw:          &snapshot.RawUserData{UserMusics: []snapshot.RawUserMusic{{MusicID: 1}}},
			detail:       &drawing.DetailedProfileCardRequest{Nickname: "CollectionUser", UserCards: []any{}},
			musicResults: map[string]map[int]string{"master": {2: "ap"}},
		}),
		ImageCache: imagecache.New("https://image-cache.test", t.TempDir()),
	})
	match := Commands().Match("/jp歌曲列表 30")
	h := match.Handler.(*HarukiSekaiCommandHandler)
	cmd, err := h.Handle(&PjskHandlerContext{Context: ctx, TriggerCmd: match.Command, ArgText: string(match.ArgText), Platform: "qq", UserId: "42"})
	if err != nil {
		t.Fatal(err)
	}
	msg, err := rt.Execute(ctx, cmd)
	if err != nil {
		t.Fatal(err)
	}
	if len(msg) != 1 || msg[0].Type != "image" || len(captured.MusicList) != 2 || captured.MusicList[1]["is_owned"] != false || captured.UserResults[2] != "ap" {
		t.Fatalf("unexpected response: %+v, request: %+v", msg, captured)
	}
	if captured.Profile == nil || captured.Profile.Nickname != "CollectionUser" || captured.Collection == nil ||
		*captured.Collection != (drawing.MusicCollectionSummary{Total: 2, Owned: 1, Exchangeable: 1, MusicCards: 10}) ||
		captured.Labels["music.collection.cards"] != "所需音乐卡" {
		t.Fatalf("missing collection or localized labels: %+v", captured)
	}
}
