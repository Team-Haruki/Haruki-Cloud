package handler

import (
	"context"
	"errors"
	"strings"
	"testing"

	json "haruki-cloud/internal/jsonutil"
	"haruki-cloud/internal/pjsk/accountdata"
	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	renderdeck "haruki-cloud/internal/pjsk/render/deck"
	"haruki-cloud/internal/pjsk/render/masterdata"
	renderprovider "haruki-cloud/internal/pjsk/render/provider"
	rendersk "haruki-cloud/internal/pjsk/render/sk"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/internal/testutil"
)

func TestSKHandlerFactoriesAndTrackerExecutionBranches(t *testing.T) {
	ctx := HarrukiSekaiHandlerContext{
		PjskHandlerContext: PjskHandlerContext{
			Context:    context.Background(),
			Platform:   "qq",
			UserId:     "100",
			TriggerCmd: "/sk",
			ArgText:    "100",
		},
		region: renderregion.JP,
		flags:  map[string]bool{},
	}
	handlers := []HarukiSekaiCommandHandler{
		(sekaiHandlers{}).SKLineHandle(),
		(sekaiHandlers{}).SKQueryHandle(),
		(sekaiHandlers{}).SKSpeedHandle(),
		(sekaiHandlers{}).SKCheckRoomHandle(),
		(sekaiHandlers{}).SKCheckRoomLiteHandle(),
		(sekaiHandlers{}).SKPlayerTraceHandle(),
		(sekaiHandlers{}).SKRankTraceHandle(),
		(sekaiHandlers{}).SKDailySpeedHandle(),
		(sekaiHandlers{}).SKPredictHandle(),
		(sekaiHandlers{}).SKBoardHandle(),
		(sekaiHandlers{}).CSBHandle(),
		(sekaiHandlers{}).WinratePredictHandle(),
	}
	for _, handler := range handlers {
		testutil.RequireArgs(t, !(handler.handleFunc == nil), "SK handler has nil handle function")

		request, err := handler.handleFunc(ctx)
		testutil.Check(t, !(err != nil || request == nil), "SK handler %v returned request=%v err=%v", handler.Commands, request, err)

	}

	app, _ := newExecutionCoverageApp(t)
	params, err := json.Marshal(rendersk.TrackerRankQuery{Region: "jp", Ranks: []int{100}})
	testutil.RequireArgs(t, !(err != nil), err)

	for _, mode := range []string{"sk-line", "sk-query", "sk-check-room", "sk-csb", "sk-speed", "sk-daily-speed", "sk-player-trace", "sk-rank-trace", "sk-predict"} {
		rc := withAppServices(&RequestContext{
			Ctx: context.Background(),
			Cmd: &CommandRequest{
				Mode:              mode,
				Region:            "jp",
				RequesterPlatform: "qq",
				RequesterUserID:   "100",
				Params:            params,
			},
			App:            app,
			Region:         renderregion.JP,
			RegionStr:      "jp",
			Platform:       "qq",
			PlatformUserID: "100",
		})
		_, _ = executeSKMode(rc, app.SK)
	}
	{

		_, err := skImageResult(drawing.ImageResult{}, errors.New("boom"))
		testutil.RequireArgs(t, !(err == nil), "skImageResult dropped error")
	}

	selfRC := &RequestContext{Cmd: &CommandRequest{RequesterPlatform: "qq", RequesterUserID: "1"}}
	uid := int64(123)
	for _, tt := range []struct {
		req  rendersk.TrackerRankQuery
		want bool
	}{
		{rendersk.TrackerRankQuery{}, true},
		{rendersk.TrackerRankQuery{TargetPlatform: "QQ", TargetUserID: "1"}, true},
		{rendersk.TrackerRankQuery{TargetPlatform: "qq", TargetUserID: "2"}, false},
		{rendersk.TrackerRankQuery{UserID: &uid}, false},
		{rendersk.TrackerRankQuery{Ranks: []int{1}}, false},
	} {
		{
			got := isSKSelfTrackerQuery(selfRC, tt.req)
			testutil.Check(t, !(got != tt.want), "isSKSelfTrackerQuery(%+v) = %v", tt.req, got)
		}

	}
	testutil.RequireArgs(t, !(isSKSelfTrackerQuery(nil, rendersk.TrackerRankQuery{})), "nil context unexpectedly treated as self")
	testutil.RequireArgs(t, !(normalizeSKSelfRankingNotFoundError(false, "jp", sekaiapi.ErrRankingNotFound) != sekaiapi.ErrRankingNotFound), "non-self ranking error changed")
	testutil.RequireArgs(t, !(normalizeSKSelfRankingNotFoundError(true, "jp", nil) != nil), "nil ranking error changed")
	{

		err := normalizeSKSelfRankingNotFoundError(true, "jp", sekaiapi.ErrRankingNotFound)
		{
			testutil.Require(t, !(err == nil), "self ranking error = %v", err)
			testutil.Require(t, strings.Contains(testutil.ErrorDetail(err), "JP"), "self ranking error = %v", err)
		}
	}
	{

		query, ok := trackerRankQueryFromParams(nil)
		{
			testutil.RequireArgs(t, !(ok), "nil tracker params unexpectedly accepted")
			testutil.RequireArgs(t, !(len(query.Ranks) != 0), "nil tracker params unexpectedly accepted")
		}
	}
	{

		query, ok := trackerRankQueryFromParams(&CommandRequest{Params: []byte("bad")})
		{
			testutil.RequireArgs(t, !(ok), "invalid tracker params unexpectedly accepted")
			testutil.RequireArgs(t, !(len(query.Ranks) != 0), "invalid tracker params unexpectedly accepted")
		}
	}

	empty, _ := json.Marshal(rendersk.TrackerRankQuery{})
	{
		_, ok := trackerRankQueryFromParams(&CommandRequest{Params: empty})
		testutil.RequireArgs(t, !(ok), "empty tracker query unexpectedly accepted")
	}

	request := rendersk.TrackerRankQuery{WlCharacterID: drawing.IntPtr(-1)}
	{
		err := resolveTrackerCharacterSelection(context.Background(), nil, &request)
		{
			testutil.Require(t, !(err != nil), "invalid WL id was not cleared: %+v, %v", request, err)
			testutil.Require(t, !(request.WlCharacterID != nil), "invalid WL id was not cleared: %+v, %v", request, err)
		}
	}
	{

		err := resolveTrackerCharacterSelection(context.Background(), nil, nil)
		testutil.Require(t, !(err != nil), "nil tracker selection failed: %v", err)
	}

	chapter := &struct {
		start int64
		end   int64
	}{start: 100, end: 200}
	_ = chapter
	applyTrackerWorldBloomChapterTiming(nil, nil)
	{
		err := resolveTrackerTargetUser(context.Background(), nil, nil, "", "")
		testutil.Require(t, !(err != nil), "nil tracker target failed: %v", err)
	}

	request = rendersk.TrackerRankQuery{UserID: &uid}
	{
		err := resolveTrackerTargetUser(context.Background(), nil, &request, "", "")
		testutil.Require(t, !(err != nil), "resolved tracker target failed: %v", err)
	}

	request = rendersk.TrackerRankQuery{TargetPlatform: "qq", TargetUserID: "1"}
	{
		err := resolveTrackerTargetUser(context.Background(), nil, &request, "", "")
		testutil.Require(t, errors.Is(err, accountdata.ErrBindingServiceUnavailable), "unconfigured binding target error = %v", err)
	}

}

func TestEventPlannerExecutionAndRequestBranches(t *testing.T) {
	ctx := HarrukiSekaiHandlerContext{
		PjskHandlerContext: PjskHandlerContext{Context: context.Background(), TriggerCmd: "/活动规划", ArgText: "pt100w"},
		region:             renderregion.JP,
		flags:              map[string]bool{},
	}
	handler := (sekaiHandlers{}).EventPlannerHandle()
	{
		request, err := handler.handleFunc(ctx)
		{
			testutil.Require(t, !(err != nil), "event planner handler = %+v, %v", request, err)
			testutil.Require(t, !(request == nil), "event planner handler = %+v, %v", request, err)
			testutil.Require(t, !(request.Mode != "event-planner"), "event planner handler = %+v, %v", request, err)
		}
	}

	ctx.flags["is_help"] = true
	{
		request, err := handler.handleFunc(ctx)
		{
			testutil.Require(t, !(err != nil), "event planner help handler = %+v, %v", request, err)
			testutil.Require(t, !(request == nil), "event planner help handler = %+v, %v", request, err)
			testutil.Require(t, !(request.Mode != "event-planner" || !request.IsHelp), "event planner help handler = %+v, %v", request, err)
		}
	}

	rc := &RequestContext{Ctx: context.Background(), Cmd: &CommandRequest{Mode: "event-planner", Region: "jp"}}
	{
		_, err := appFamilies(rc.App).eventPlanner.executeEventPlanner(rc)
		testutil.RequireArgs(t, !(err == nil), "nil planner app unexpectedly succeeded")
	}

	rc.App = &renderapp.App{Decks: &renderdeck.Controller{}}
	withAppServices(rc)
	{
		_, err := appFamilies(rc.App).eventPlanner.executeEventPlanner(rc)
		testutil.RequireArgs(t, !(err == nil), "nil planner music unexpectedly succeeded")
	}

	baseApp, _ := newExecutionCoverageApp(t)
	rc.App = &renderapp.App{Decks: baseApp.Decks, Music: baseApp.Music}
	withAppServices(rc)
	{
		_, err := appFamilies(rc.App).eventPlanner.executeEventPlanner(rc)
		testutil.RequireArgs(t, !(err == nil), "nil planner drawing unexpectedly succeeded")
	}

	rc.App = baseApp
	withAppServices(rc)
	{
		_, err := appFamilies(rc.App).eventPlanner.executeEventPlanner(rc)
		testutil.RequireArgs(t, !(err == nil), "missing planner snapshot unexpectedly succeeded")
	}

	rc.Platform, rc.PlatformUserID = "qq", "1"
	rc.bindingErr = accountdata.ErrNoBinding
	rc.bindingOnce.Do(func() {})
	{
		_, err := appFamilies(rc.App).eventPlanner.executeEventPlanner(rc)
		testutil.RequireArgs(t, !(err == nil), "missing planner binding unexpectedly succeeded")
	}

	rc = withAppServices(&RequestContext{
		Ctx:            context.Background(),
		Cmd:            &CommandRequest{Mode: "event-planner", Region: "jp"},
		App:            baseApp,
		Region:         renderregion.JP,
		RegionStr:      "jp",
		Platform:       "qq",
		PlatformUserID: "1",
		binding:        &accountdata.ResolvedBinding{PJSKUserID: "1234567890", SuiteVisible: false},
	})
	rc.bindingOnce.Do(func() {})
	{
		_, err := appFamilies(rc.App).eventPlanner.executeEventPlanner(rc)
		testutil.RequireArgs(t, !(err == nil), "hidden planner suite unexpectedly succeeded")
	}

	base := buildEventPlannerBaseDeckQuery(renderregion.TW, deckAutoQueryParams{UseCurrentDeck: true})
	{
		testutil.Require(t, base.UseExactCardState, "planner base defaults = %+v", base)
		testutil.Require(t, !(base.Algorithm != "rl"), "planner base defaults = %+v", base)
		testutil.Require(t, !(base.LiveType != "multi"), "planner base defaults = %+v", base)
		testutil.Require(t, !(base.Target != "score"), "planner base defaults = %+v", base)
	}

}

func TestEventPlannerProviderSelection(t *testing.T) {
	events := &bridgeDeckTestEventProvider{events: []*masterdata.Event{{ID: 2, Name: "Current"}}}
	provider := bridgeDeckTestMasterProvider{region: renderregion.JP, events: events}
	app := &renderapp.App{
		Provider: provider,
		Providers: map[renderregion.Value]renderprovider.MasterDataProvider{
			renderregion.JP: provider,
		},
	}
	testutil.RequireArgs(t, appFamilies(nil).eventPlanner.sources(nil, renderregion.JP).Events == nil, "nil request context unexpectedly resolved events")
	testutil.RequireArgs(t, appFamilies(nil).eventPlanner.sources(&RequestContext{}, renderregion.JP).Events == nil, "nil app unexpectedly resolved events")
	{
		got := appFamilies(app).eventPlanner.sources(&RequestContext{}, renderregion.Unknown).Events
		testutil.Require(t, got == events, "default-region planner events = %#v", got)
	}
	{
		got := appFamilies(app).eventPlanner.sources(&RequestContext{}, renderregion.JP).Events
		testutil.Require(t, got == events, "jp planner events = %#v", got)
	}
	{
		// A region without its own provider must not borrow another region's
		// event data, from either the per-region map or the legacy provider.
		got := appFamilies(app).eventPlanner.sources(&RequestContext{}, renderregion.CN).Events
		testutil.Require(t, got == nil, "cn planner events from map borrowed jp = %#v", got)
		got = appFamilies(&renderapp.App{Provider: provider}).eventPlanner.sources(&RequestContext{}, renderregion.CN).Events
		testutil.Require(t, got == nil, "cn planner events from legacy borrowed jp = %#v", got)
		got = appFamilies(&renderapp.App{Provider: provider}).eventPlanner.sources(&RequestContext{}, renderregion.JP).Events
		testutil.Require(t, got == events, "legacy jp planner events = %#v", got)
	}
}
