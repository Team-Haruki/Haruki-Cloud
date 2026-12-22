package handler

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	renderdeck "haruki-cloud/internal/pjsk/render/deck"
	"haruki-cloud/internal/pjsk/render/masterdata"
	"haruki-cloud/internal/testutil"
)

func TestDeckWorldBloomFinaleSimulationHelpers(t *testing.T) {
	turn := 3
	{
		err := prepareDeckWorldBloomFinaleSimulation(nil, 3)
		testutil.Require(t, !(err != nil), "nil finale query = %v", err)
	}

	query := &renderdeck.AutoQuery{}
	{
		err := prepareDeckWorldBloomFinaleSimulation(query, 3)
		testutil.RequireArgs(t, !(err == nil), "expected missing leader error")
	}

	leader := 21
	query = &renderdeck.AutoQuery{ForcedLeaderCharacterID: &leader, WorldBloomFinaleTurn: &turn}
	{
		err := prepareDeckWorldBloomFinaleSimulation(query, 3)
		testutil.Require(t, !(err != nil), "ID finale simulation = %v", err)
	}
	{

		testutil.Require(t, !(query.EventID != nil), "ID finale query = %+v", query)
		testutil.Require(t, !(query.WorldBloomFinaleTurn == nil), "ID finale query = %+v", query)
		testutil.Require(t, !(*query.WorldBloomFinaleTurn != 3), "ID finale query = %+v", query)
		testutil.Require(t, !(query.WorldBloomEventTurn != nil), "ID finale query = %+v", query)
		testutil.Require(t, !(query.WorldBloomCharacterID != nil), "ID finale query = %+v", query)
		testutil.Require(t, !(query.WorldBloomCharacterQuery != ""), "ID finale query = %+v", query)
		testutil.Require(t, !(query.EventUnit != ""), "ID finale query = %+v", query)
		testutil.Require(t, !(query.EventAttr != ""), "ID finale query = %+v", query)
		testutil.Require(t, query.MetadataWorldBloomFinale, "ID finale query = %+v", query)
	}

	query = &renderdeck.AutoQuery{ForcedLeaderCharacterQuery: "miku"}
	{
		err := prepareDeckWorldBloomFinaleSimulation(query, 4)
		testutil.Require(t, !(err != nil), "query finale simulation = %v", err)
	}
	{

		testutil.Require(t, !(query.WorldBloomCharacterID != nil), "query finale = %+v", query)
		testutil.Require(t, !(query.WorldBloomCharacterQuery != ""), "query finale = %+v", query)
		testutil.Require(t, !(query.WorldBloomEventTurn != nil), "query finale = %+v", query)
		testutil.Require(t, !(query.WorldBloomFinaleTurn == nil), "query finale = %+v", query)
		testutil.Require(t, !(*query.WorldBloomFinaleTurn != 4), "query finale = %+v", query)
		testutil.Require(t, !(query.ForcedLeaderCharacterQuery != "miku"), "query finale = %+v", query)
	}

}

func TestDeckWorldBloomSelectionNormalization(t *testing.T) {
	ctx := context.Background()
	{
		err := resolveDeckEventAndWorldBloomSelection(ctx, nil, nil, renderregion.JP)
		testutil.Require(t, !(err != nil), "nil query selection = %v", err)
	}

	query := &renderdeck.AutoQuery{RecommendType: "event"}
	{
		err := resolveDeckEventAndWorldBloomSelection(ctx, query, nil, renderregion.JP)
		testutil.Require(t, !(err != nil), "nil app selection = %v", err)
	}

	worldBloomCharacter := 21
	query = &renderdeck.AutoQuery{
		EventID:                  drawing.IntPtr(180),
		WorldBloomCharacterID:    &worldBloomCharacter,
		WorldBloomCharacterQuery: "miku",
		WorldBloomEventTurn:      drawing.IntPtr(2),
		WorldBloomFinaleTurn:     drawing.IntPtr(2),
		EventUnit:                "piapro",
	}
	testutil.RequireArgs(t, isResolvedDeckWorldBloomFinale(query), "event 180 should be finale")

	normalizeDeckWorldBloomFinaleSelection(query)
	{
		testutil.Require(t, query.MetadataWorldBloomFinale, "normalized finale = %+v", query)
		testutil.Require(t, !(query.ForcedLeaderCharacterID == nil), "normalized finale = %+v", query)
		testutil.Require(t, !(*query.ForcedLeaderCharacterID != 21), "normalized finale = %+v", query)
		testutil.Require(t, !(query.WorldBloomCharacterID != nil), "normalized finale = %+v", query)
		testutil.Require(t, !(query.WorldBloomCharacterQuery != ""), "normalized finale = %+v", query)
		testutil.Require(t, !(query.EventUnit != ""), "normalized finale = %+v", query)
	}

	normalizeDeckWorldBloomFinaleSelection(nil)
	testutil.RequireArgs(t, !(isResolvedDeckWorldBloomFinale(nil)), "nil query resolved as finale")

	query = &renderdeck.AutoQuery{MetadataWorldBloomFinale: true, WorldBloomCharacterQuery: "miku"}
	normalizeDeckWorldBloomFinaleSelection(query)
	testutil.Require(t, !(query.ForcedLeaderCharacterQuery != "miku"), "finale character query = %+v", query)

	query = &renderdeck.AutoQuery{MetadataWorldBloomFinale: true, WorldBloomCharacterQuery: "wl2"}
	normalizeDeckWorldBloomFinaleSelection(query)
	testutil.Require(t, !(query.ForcedLeaderCharacterQuery != ""), "selector query leaked into leader = %+v", query)

}

func TestDeckWorldBloomPendingAndCandidateHelpers(t *testing.T) {
	testutil.RequireArgs(t, !(hasPendingDeckWorldBloomSelection(nil)), "nil pending selection")

	turn := 1
	character := 21
	for _, query := range []*renderdeck.AutoQuery{
		{WorldBloomEventTurn: &turn},
		{WorldBloomCharacterID: &character},
		{WorldBloomCharacterQuery: "miku"},
	} {
		testutil.Check(t, hasPendingDeckWorldBloomSelection(query), "pending selection not detected: %+v", query)

	}
	testutil.RequireArgs(t, !(hasPendingDeckWorldBloomSelection(&renderdeck.AutoQuery{})), "empty selection reported pending")

	for _, query := range []*renderdeck.AutoQuery{nil, {}} {
		{
			err := resolveDeckWorldBloomTurnCharacterSelection(context.Background(), query, nil, renderregion.JP)
			testutil.Require(t, !(err != nil), "guarded character selection = %v", err)
		}

	}
	query := &renderdeck.AutoQuery{WorldBloomCharacterID: &character}
	{
		err := resolveDeckWorldBloomTurnCharacterSelection(context.Background(), query, appCharacters(&renderapp.App{}), renderregion.JP)
		testutil.Require(t, !(err != nil), "resolved character selection = %v", err)
	}

	query = &renderdeck.AutoQuery{WorldBloomCharacterQuery: "wl2"}
	{
		err := resolveDeckWorldBloomTurnCharacterSelection(context.Background(), query, appCharacters(&renderapp.App{}), renderregion.JP)
		testutil.Require(t, !(err != nil), "selector character selection = %v", err)
	}

	chapters := []*masterdata.WorldBloom{{GameCharacterID: drawing.IntPtr(21)}}
	{
		err := tryResolveDeckMusicQueryAsWorldBloomCharacter(context.Background(), nil, nil, renderregion.JP, chapters)
		testutil.Require(t, !(err != nil), "nil music character query = %v", err)
	}

	query = &renderdeck.AutoQuery{}
	{
		err := tryResolveDeckMusicQueryAsWorldBloomCharacter(context.Background(), query, appCharacters(&renderapp.App{}), renderregion.JP, chapters)
		testutil.Require(t, !(err != nil), "empty music character query = %v", err)
	}

	query = &renderdeck.AutoQuery{MusicQuery: "miku"}
	{
		err := tryResolveDeckMusicQueryAsWorldBloomCharacter(context.Background(), query, appCharacters(&renderapp.App{}), renderregion.JP, chapters)
		testutil.RequireArgs(t, !(err == nil), "expected missing character resolver error")
	}

	query = &renderdeck.AutoQuery{MusicQuery: "onlyone"}
	{
		err := tryResolveDeckMusicQueryPrefixAsWorldBloomCharacter(context.Background(), query, appCharacters(&renderapp.App{}), renderregion.JP, chapters)
		{
			testutil.Require(t, !(err != nil), "single-token prefix query = %+v, %v", query, err)
			testutil.Require(t, !(query.WorldBloomCharacterID != nil), "single-token prefix query = %+v, %v", query, err)
		}
	}

	query = &renderdeck.AutoQuery{MusicQuery: "miku song"}
	{
		err := tryResolveDeckMusicQueryPrefixAsWorldBloomCharacter(context.Background(), query, appCharacters(&renderapp.App{}), renderregion.JP, chapters)
		testutil.RequireArgs(t, !(err == nil), "expected missing prefix character resolver error")
	}

	query = &renderdeck.AutoQuery{MusicCompare: true, MusicCompareQueries: []string{"miku", "song"}}
	{
		err := tryResolveDeckMusicCompareQueryAsWorldBloomCharacter(context.Background(), query, nil, renderregion.JP, chapters)
		testutil.Require(t, !(err != nil), "compare character query = %v", err)
	}
	{

		testutil.Require(t, !(query.WorldBloomCharacterID == nil), "compare character query = %+v", query)
		testutil.Require(t, !(*query.WorldBloomCharacterID != 21), "compare character query = %+v", query)
		testutil.Require(t, reflect.DeepEqual(query.MusicCompareQueries, []string{"song"}), "compare character query = %+v", query)
	}

	for _, query := range []*renderdeck.AutoQuery{nil, {}, {MusicCompare: true, MusicCompareQueries: []string{" ", ""}}} {
		{
			err := tryResolveDeckMusicCompareQueryAsWorldBloomCharacter(context.Background(), query, nil, renderregion.JP, chapters)
			testutil.Require(t, !(err != nil), "guarded compare query = %v", err)
		}

	}
	{

		id, err := resolveDeckWorldBloomCharacterCandidateID(context.Background(), nil, renderregion.JP, "miku")
		{
			testutil.Require(t, !(err != nil), "nickname candidate = %d, %v", id, err)
			testutil.Require(t, !(id != 21), "nickname candidate = %d, %v", id, err)
		}
	}
	{

		id, err := resolveDeckWorldBloomCharacterCandidateID(context.Background(), nil, renderregion.JP, "unknown")
		{
			testutil.Require(t, !(err != nil), "unknown candidate = %d, %v", id, err)
			testutil.Require(t, !(id != 0), "unknown candidate = %d, %v", id, err)
		}
	}

}

func TestDeckEventSelectionGuardAndTimeHelpers(t *testing.T) {
	for _, value := range []string{"event", "BONUS", " mysekai "} {
		testutil.Check(t, shouldResolveDeckEventByRecommendType(value), "recommend type %q not resolved", value)

	}
	testutil.RequireArgs(t, !(shouldResolveDeckEventByRecommendType("no_event")), "no-event type should not resolve")
	{
		_, err := appCharacters(nil).eventSelector(renderregion.JP).PickAutoEvent(context.Background(), "event")
		testutil.RequireArgs(t, !(err == nil), "expected nil app event error")
	}
}

func TestDeckWorldBloomErrorAndClearingHelpers(t *testing.T) {
	for _, query := range []string{"wl", "wl2", "WL future"} {
		testutil.Check(t, isDeckWorldBloomSelectorQuery(query), "selector %q not recognized", query)

	}
	testutil.RequireArgs(t, !(isDeckWorldBloomSelectorQuery("miku")), "character name recognized as selector")
	{
		testutil.RequireArgs(t, !(shouldFallbackDeckEventRecommendToNoEvent(nil)), "fallback recommendation classification mismatch")
		testutil.RequireArgs(t, shouldFallbackDeckEventRecommendToNoEvent(&renderdeck.AutoQuery{RecommendType: "EVENT"}), "fallback recommendation classification mismatch")
		testutil.RequireArgs(t, !(shouldFallbackDeckEventRecommendToNoEvent(&renderdeck.AutoQuery{RecommendType: "bonus"})), "fallback recommendation classification mismatch")
	}

	clearDeckAutoEventSelection(nil)
	query := &renderdeck.AutoQuery{
		EventID:                  drawing.IntPtr(1),
		EventUnit:                "piapro",
		EventAttr:                "cool",
		WorldBloomEventTurn:      drawing.IntPtr(1),
		WorldBloomFinaleTurn:     drawing.IntPtr(2),
		MetadataWorldBloomFinale: true,
		WorldBloomCharacterID:    drawing.IntPtr(21),
		WorldBloomCharacterQuery: "miku",
	}
	clearDeckAutoEventSelection(query)
	{
		testutil.Require(t, !(query.EventID != nil), "cleared selection = %+v", query)
		testutil.Require(t, !(query.EventUnit != ""), "cleared selection = %+v", query)
		testutil.Require(t, !(query.EventAttr != ""), "cleared selection = %+v", query)
		testutil.Require(t, !(query.WorldBloomEventTurn != nil), "cleared selection = %+v", query)
		testutil.Require(t, !(query.MetadataWorldBloomFinale), "cleared selection = %+v", query)
		testutil.Require(t, !(query.WorldBloomCharacterID != nil), "cleared selection = %+v", query)
		testutil.Require(t, !(query.WorldBloomCharacterQuery != ""), "cleared selection = %+v", query)
	}
	{

		got := missingDeckWorldBloomChapterError(&renderdeck.AutoQuery{RecommendType: "mysekai"}, 10).Error()
		testutil.Require(t, strings.Contains(got, "烤森组卡"), "MySekai missing chapter = %q", got)
	}
	{

		got := missingDeckWorldBloomChapterError(&renderdeck.AutoQuery{}, 10).Error()
		testutil.Require(t, !(strings.Contains(got, "烤森组卡")), "normal missing chapter = %q", got)
	}
	{
		testutil.RequireArgs(t, !(shouldKeepDeckWorldBloomSimulationSelection(nil)), "simulation retention mismatch")
		testutil.RequireArgs(t, shouldKeepDeckWorldBloomSimulationSelection(&renderdeck.AutoQuery{RecommendType: "event"}), "simulation retention mismatch")
		testutil.RequireArgs(t, !(shouldKeepDeckWorldBloomSimulationSelection(&renderdeck.AutoQuery{RecommendType: "bonus"})), "simulation retention mismatch")
	}

}

func TestDeckWorldBloomTurnMetadataGuards(t *testing.T) {
	ctx := context.Background()
	events := appCharacters(nil).eventSelector(renderregion.JP)

	query := &renderdeck.AutoQuery{}
	ensureDeckWorldBloomEventTurnMetadata(ctx, events, nil, nil, nil)
	ensureDeckWorldBloomEventTurnMetadata(ctx, events, nil, nil, query)
	ensureDeckWorldBloomEventTurnMetadata(ctx, events, &masterdata.Event{}, nil, query)
	testutil.Require(t, !(query.MetadataWorldBloomEventTurn != nil), "unexpected turn metadata = %+v", query)

	already := 3
	query.MetadataWorldBloomEventTurn = &already
	ensureDeckWorldBloomEventTurnMetadata(ctx, events, &masterdata.Event{ID: 1}, nil, query)
	testutil.RequireArgs(t, !(*query.MetadataWorldBloomEventTurn != 3), "existing metadata changed")

	query = &renderdeck.AutoQuery{WorldBloomEventTurn: drawing.IntPtr(1), WorldBloomCharacterID: drawing.IntPtr(21)}
	{
		err := resolveDeckEventAndWorldBloomSelection(ctx, query, appCharacters(&renderapp.App{}), renderregion.JP)
		testutil.RequireArgs(t, !(err == nil), "expected missing character event data error")
	}
}
