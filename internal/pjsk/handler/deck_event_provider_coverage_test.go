package handler

import (
	"context"
	"testing"
	"time"

	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	renderdeck "haruki-cloud/internal/pjsk/render/deck"
	"haruki-cloud/internal/pjsk/render/provider"
	"haruki-cloud/internal/testutil"
)

func newDeckEventCoverageApp(t *testing.T) *renderapp.App {
	t.Helper()
	root := t.TempDir()
	now := time.Now().UnixMilli()
	writeJSONFile(t, root+"/events.json", []map[string]any{
		{"id": 90, "eventType": "marathon", "unit": "idol", "name": "old", "startAt": now - 30_000, "aggregateAt": now - 20_000, "closedAt": now - 10_000},
		{"id": 100, "eventType": "world_bloom", "unit": "", "name": "current-wl", "startAt": now - 5_000, "aggregateAt": now + 50_000, "closedAt": now + 60_000},
		{"id": 101, "eventType": "world_bloom", "unit": "piapro", "name": "future-wl", "startAt": now + 100_000, "aggregateAt": now + 150_000, "closedAt": now + 160_000},
		{"id": 102, "eventType": "marathon", "unit": "idol", "name": "future-regular", "startAt": now + 200_000, "aggregateAt": now + 250_000, "closedAt": now + 260_000},
	})
	writeJSONFile(t, root+"/worldBlooms.json", []map[string]any{
		{"id": 1, "eventId": 100, "gameCharacterId": 21, "worldBloomChapterType": "normal", "chapterNo": 1, "chapterStartAt": now - 5_000, "aggregateAt": now + 40_000},
		{"id": 2, "eventId": 100, "gameCharacterId": 5, "worldBloomChapterType": "normal", "chapterNo": 2, "chapterStartAt": now + 40_001, "aggregateAt": now + 49_000},
		{"id": 3, "eventId": 101, "gameCharacterId": 21, "worldBloomChapterType": "finale", "chapterNo": 1, "chapterStartAt": now + 100_000, "aggregateAt": now + 140_000},
	})
	src := provider.NewLocalProvider(root, renderregion.JP)
	return &renderapp.App{
		Provider: src,
		Providers: map[renderregion.Value]provider.MasterDataProvider{
			renderregion.JP: src,
		},
	}
}

func TestDeckWorldBloomEventTurnMetadataWithLocalProvider(t *testing.T) {
	ctx := context.Background()
	app := newDeckEventCoverageApp(t)
	events := appCharacters(app).eventSelector(renderregion.JP)

	event, err := events.EventByID(ctx, 100)
	testutil.Require(t, err == nil, "EventByID = %#v, %v", event, err)
	chapters, err := events.WorldBloomChapters(ctx, 100)
	testutil.Require(t, err == nil, "WorldBloomChapters = %#v, %v", chapters, err)

	query := &renderdeck.AutoQuery{WorldBloomCharacterID: drawing.IntPtr(21)}
	ensureDeckWorldBloomEventTurnMetadata(ctx, events, event, chapters, query)
	testutil.Require(t, query.MetadataWorldBloomEventTurn != nil && *query.MetadataWorldBloomEventTurn == 1, "event turn metadata = %+v", query)

	query = &renderdeck.AutoQuery{EventUnit: "piapro"}
	ensureDeckWorldBloomEventTurnMetadata(ctx, events, event, nil, query)
	testutil.Require(t, query.MetadataWorldBloomEventTurn != nil && *query.MetadataWorldBloomEventTurn == 1, "unit turn metadata = %+v", query)

	testutil.Require(t, appCharacters(nil).eventSelector(renderregion.JP).Source == nil, "nil app returned a source")
	testutil.Require(t, appCharacters(&renderapp.App{}).eventSelector(renderregion.JP).Source == nil, "app without providers returned a source")
}

func TestDeckEventSelectionWithLocalProvider(t *testing.T) {
	ctx := context.Background()
	app := newDeckEventCoverageApp(t)

	current, err := appCharacters(app).eventSelector(renderregion.JP).PickAutoEvent(ctx, "event")
	{
		testutil.Require(t, !(err != nil), "current auto event = %#v, %v", current, err)
		testutil.Require(t, !(current == nil), "current auto event = %#v, %v", current, err)
		testutil.Require(t, !(current.ID != 100), "current auto event = %#v, %v", current, err)
	}

	current, err = appCharacters(app).eventSelector(renderregion.JP).PickAutoEvent(ctx, "")
	{
		testutil.Require(t, !(err != nil), "current-or-next event = %#v, %v", current, err)
		testutil.Require(t, !(current == nil), "current-or-next event = %#v, %v", current, err)
		testutil.Require(t, !(current.ID != 100), "current-or-next event = %#v, %v", current, err)
	}

	query := &renderdeck.AutoQuery{EventID: drawing.IntPtr(100), RecommendType: "event", WorldBloomCharacterID: drawing.IntPtr(21)}
	{
		err := resolveDeckEventAndWorldBloomSelection(ctx, query, appCharacters(app), renderregion.JP)
		testutil.Require(t, !(err != nil), "resolve explicit WL event = %v", err)
	}
	{

		testutil.Require(t, !(query.MetadataWorldBloomEventTurn == nil), "resolved WL query = %+v", query)
		testutil.Require(t, !(*query.MetadataWorldBloomEventTurn != 1), "resolved WL query = %+v", query)
	}

	query = &renderdeck.AutoQuery{EventID: drawing.IntPtr(100), RecommendType: "event"}
	{
		err := resolveDeckEventAndWorldBloomSelection(ctx, query, appCharacters(app), renderregion.JP)
		testutil.Require(t, !(err != nil), "resolve default WL chapter = %v", err)
	}
	{

		testutil.Require(t, !(query.WorldBloomCharacterID == nil), "default WL query = %+v", query)
		testutil.Require(t, !(*query.WorldBloomCharacterID != 21), "default WL query = %+v", query)
	}

	query = &renderdeck.AutoQuery{EventID: drawing.IntPtr(90), RecommendType: "event", WorldBloomCharacterID: drawing.IntPtr(21)}
	{
		err := resolveDeckEventAndWorldBloomSelection(ctx, query, appCharacters(app), renderregion.JP)
		testutil.Require(t, !(err != nil), "resolve regular event = %v", err)
	}

	testutil.Require(t, !(query.WorldBloomCharacterID != nil), "regular event retained WL character: %+v", query)

	turn := 1
	query = &renderdeck.AutoQuery{RecommendType: "event", WorldBloomEventTurn: &turn, WorldBloomCharacterID: drawing.IntPtr(21)}
	{
		err := resolveDeckEventAndWorldBloomSelection(ctx, query, appCharacters(app), renderregion.JP)
		testutil.Require(t, !(err != nil), "resolve WL turn = %v", err)
	}
	{

		testutil.Require(t, !(query.EventID == nil), "resolved WL turn query = %+v", query)
		testutil.Require(t, !(*query.EventID != 100), "resolved WL turn query = %+v", query)
		testutil.Require(t, !(query.MetadataWorldBloomEventTurn == nil), "resolved WL turn query = %+v", query)
	}

	turn = 3
	query = &renderdeck.AutoQuery{RecommendType: "event", WorldBloomEventTurn: &turn, WorldBloomCharacterID: drawing.IntPtr(21)}
	{
		err := resolveDeckEventAndWorldBloomSelection(ctx, query, appCharacters(app), renderregion.JP)
		{
			testutil.Require(t, !(err != nil), "future simulated WL selection = %+v, %v", query, err)
			testutil.Require(t, !(query.EventID != nil), "future simulated WL selection = %+v, %v", query, err)
		}
	}

}
