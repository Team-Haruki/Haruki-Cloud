package provider

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"entgo.io/ent"

	sekaiDB "haruki-cloud/database/sekai"
	sekaienttest "haruki-cloud/database/sekai/enttest"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/masterdata"
)

func openRecordedSekaiClient(t *testing.T, name string) (*sekaiDB.Client, *sqlRecorder) {
	t.Helper()
	recorder := &sqlRecorder{}
	client := sekaienttest.Open(t, "sqlite3", fmt.Sprintf("file:provider_%s_%d?mode=memory&cache=shared&_fk=1", name, time.Now().UnixNano()),
		sekaienttest.WithOptions(sekaiDB.Debug(), sekaiDB.Log(recorder.record)))
	t.Cleanup(func() { _ = client.Close() })
	return client, recorder
}

func seedBanEventFixture(t *testing.T, client *sekaiDB.Client) {
	t.Helper()
	ctx := t.Context()
	type eventSeed struct {
		id        int64
		eventType string
		startAt   int64
		cards     []int64
		units     []int64
	}
	seeds := []eventSeed{
		{id: 1, eventType: "marathon", startAt: 1000, cards: []int64{102, 101}, units: []int64{501, 503}},
		{id: 2, eventType: "cheerful_carnival", startAt: 2000, cards: []int64{100, 103}, units: []int64{501}},
		{id: 3, eventType: "marathon", startAt: 3000, cards: []int64{104}, units: []int64{501, 502}},
		{id: 4, eventType: "world_bloom", startAt: 4000, cards: []int64{105}, units: []int64{501}},
		{id: 5, eventType: "marathon", startAt: 1500, cards: []int64{106}, units: []int64{502}},
		{id: 6, eventType: "marathon", startAt: 5000, cards: []int64{107, 999}, units: []int64{501}},
		{id: 7, eventType: "marathon", startAt: 6000, cards: []int64{108}},
	}
	for _, seed := range seeds {
		if _, err := client.Event.Create().SetGameID(seed.id).SetName(fmt.Sprintf("event %d", seed.id)).SetEventType(seed.eventType).
			SetStartAt(seed.startAt).SetServerRegion("jp").Save(ctx); err != nil {
			t.Fatal(err)
		}
		for _, cardID := range seed.cards {
			if _, err := client.Eventcard.Create().SetGameID(seed.id*1000 + cardID).SetEventID(seed.id).SetCardID(cardID).SetServerRegion("jp").Save(ctx); err != nil {
				t.Fatal(err)
			}
		}
		for idx, unitID := range seed.units {
			if _, err := client.Eventdeckbonuse.Create().SetGameID(seed.id*10 + int64(idx)).SetEventID(seed.id).SetGameCharacterUnitID(unitID).
				SetServerRegion("jp").Save(ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, item := range []struct{ id, characterID, supplyID int64 }{
		{100, 6, 2}, {101, 5, 1}, {102, 6, 1}, {103, 5, 1}, {104, 5, 1}, {105, 5, 1}, {106, 7, 1}, {107, 5, 1}, {108, 5, 1},
	} {
		if _, err := client.Card.Create().SetGameID(item.id).SetCharacterID(item.characterID).SetCardSupplyID(item.supplyID).
			SetServerRegion("jp").Save(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for _, item := range []struct {
		id   int64
		kind string
	}{{1, "normal"}, {2, "colorful_festival_limited"}} {
		if _, err := client.Cardsupplie.Create().SetGameID(item.id).SetCardSupplyType(item.kind).SetServerRegion("jp").Save(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for _, item := range []struct {
		id   int64
		unit string
	}{{501, " Idol "}, {502, "street"}, {503, "idol"}} {
		if _, err := client.Gamecharacterunit.Create().SetGameID(item.id).SetUnit(item.unit).SetServerRegion("jp").Save(ctx); err != nil {
			t.Fatal(err)
		}
	}
	// Another region's box event for the same character stays out of the JP index.
	if _, err := client.Event.Create().SetGameID(8).SetName("tw event").SetEventType("marathon").SetStartAt(10).SetServerRegion("tw").Save(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Eventcard.Create().SetGameID(8101).SetEventID(8).SetCardID(101).SetServerRegion("tw").Save(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Eventdeckbonuse.Create().SetGameID(80).SetEventID(8).SetGameCharacterUnitID(501).SetServerRegion("tw").Save(ctx); err != nil {
		t.Fatal(err)
	}
}

func countSelects(logs []string) int {
	count := 0
	for _, line := range logs {
		if strings.Contains(line, "SELECT") {
			count++
		}
	}
	return count
}

func eventIDs(events []*masterdata.Event) []int {
	ids := make([]int, 0, len(events))
	for _, item := range events {
		ids = append(ids, item.ID)
	}
	return ids
}

func TestEventBanIndexLoadsEachTableOnce(t *testing.T) {
	ctx := t.Context()
	client, recorder := openRecordedSekaiClient(t, "ban_index")
	seedBanEventFixture(t, client)
	recorder.take()
	provider := NewDatabaseProvider(client, renderregion.JP)

	if got := eventIDs(provider.events.GetBanEvents(ctx, 5)); !slices.Equal(got, []int{1, 2}) {
		t.Fatalf("GetBanEvents(5) = %v, want [1 2]", got)
	}
	logs := recorder.take()
	for _, table := range []string{"events", "eventcards", "eventdeckbonuses", "cards", "cardsupplies", "gamecharacterunits"} {
		if count := countQueries(logs, table); count != 1 {
			t.Fatalf("cold ban index read %s %d times, want 1: %v", table, count, logs)
		}
	}

	if got := eventIDs(provider.events.GetBanEvents(ctx, 7)); !slices.Equal(got, []int{5}) {
		t.Fatalf("GetBanEvents(7) = %v, want [5]", got)
	}
	first := provider.events.GetBanEvents(ctx, 5)
	first[0].Name = "mutated"
	if again := provider.events.GetBanEvents(ctx, 5); again[0].Name != "event 1" {
		t.Fatal("caller mutation reached the cached ban index")
	}
	if got := provider.events.GetBanEvents(ctx, 6); len(got) != 0 {
		t.Fatalf("GetBanEvents(6) = %v, want none", eventIDs(got))
	}
	if logs := recorder.take(); countSelects(logs) != 0 {
		for _, line := range logs {
			t.Log(line)
		}
		t.Fatal("warm ban index queried the database")
	}

	// The index agrees with the per-event banner lookup.
	for eventID, want := range map[int]int{1: 5, 2: 5, 3: 5, 5: 7} {
		if got, err := provider.events.GetBannerCharacterID(ctx, eventID); err != nil || got != want {
			t.Fatalf("GetBannerCharacterID(%d) = %d, %v; want %d", eventID, got, err, want)
		}
	}
	if _, err := provider.events.GetBannerCharacterID(ctx, 6); err == nil {
		t.Fatal("event linking a missing card must not have a banner character")
	}

	if _, err := client.Event.Create().SetGameID(9).SetName("event 9").SetEventType("marathon").SetStartAt(500).SetServerRegion("jp").Save(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Eventcard.Create().SetGameID(9103).SetEventID(9).SetCardID(103).SetServerRegion("jp").Save(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Eventdeckbonuse.Create().SetGameID(90).SetEventID(9).SetGameCharacterUnitID(502).SetServerRegion("jp").Save(ctx); err != nil {
		t.Fatal(err)
	}
	provider.ResetMasterdataCache()
	if got := eventIDs(provider.events.GetBanEvents(ctx, 5)); !slices.Equal(got, []int{9, 1, 2}) {
		t.Fatalf("GetBanEvents(5) after reset = %v, want [9 1 2]", got)
	}
}

func TestEventBanIndexDoesNotCacheFailedLoads(t *testing.T) {
	ctx := t.Context()
	client, _ := openRecordedSekaiClient(t, "ban_index_failure")
	seedBanEventFixture(t, client)
	var fail atomic.Bool
	fail.Store(true)
	client.Cardsupplie.Intercept(ent.InterceptFunc(func(next ent.Querier) ent.Querier {
		return ent.QuerierFunc(func(ctx context.Context, query ent.Query) (ent.Value, error) {
			if fail.Load() {
				return nil, errors.New("supply query failed")
			}
			return next.Query(ctx, query)
		})
	}))
	provider := NewDatabaseProvider(client, renderregion.JP)

	if got := provider.events.GetBanEvents(ctx, 5); got != nil {
		t.Fatalf("GetBanEvents on a failed load = %v, want nil", eventIDs(got))
	}
	if provider.events.banEvents.isLoaded() {
		t.Fatal("a failed load was cached")
	}
	fail.Store(false)
	if got := eventIDs(provider.events.GetBanEvents(ctx, 5)); !slices.Equal(got, []int{1, 2}) {
		t.Fatalf("GetBanEvents(5) after recovery = %v, want [1 2]", got)
	}
}

func TestEventWorldBloomChaptersAreIndexed(t *testing.T) {
	ctx := t.Context()
	client, recorder := openRecordedSekaiClient(t, "world_bloom_index")
	for _, item := range []struct{ id, eventID, characterID, startAt int64 }{
		{1, 4, 5, 300}, {2, 4, 0, 100}, {3, 4, 6, 200}, {4, 9, 7, 50},
	} {
		if _, err := client.Worldbloom.Create().SetGameID(item.id).SetEventID(item.eventID).SetGameCharacterID(item.characterID).
			SetChapterStartAt(item.startAt).SetServerRegion("jp").Save(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := client.Worldbloom.Create().SetGameID(5).SetEventID(4).SetChapterStartAt(1).SetServerRegion("tw").Save(ctx); err != nil {
		t.Fatal(err)
	}
	recorder.take()
	provider := NewDatabaseProvider(client, renderregion.JP)

	chapters := provider.events.GetWorldBloomChapters(ctx, 4)
	if len(chapters) != 3 || chapters[0].ChapterStartAt != 100 || chapters[0].GameCharacterID != nil ||
		chapters[1].ChapterStartAt != 200 || *chapters[1].GameCharacterID != 6 || chapters[2].ChapterStartAt != 300 {
		t.Fatalf("GetWorldBloomChapters(4) = %+v", chapters)
	}
	*chapters[1].GameCharacterID = 99
	if again := provider.events.GetWorldBloomChapters(ctx, 4); *again[1].GameCharacterID != 6 {
		t.Fatal("caller mutation reached the cached world bloom index")
	}
	if other := provider.events.GetWorldBloomChapters(ctx, 9); len(other) != 1 || other[0].EventID != 9 {
		t.Fatalf("GetWorldBloomChapters(9) = %+v", other)
	}
	if missing := provider.events.GetWorldBloomChapters(ctx, 404); missing == nil || len(missing) != 0 {
		t.Fatalf("GetWorldBloomChapters(404) = %+v, want empty", missing)
	}
	if logs := recorder.take(); countQueries(logs, "worldblooms") != 1 {
		t.Fatalf("world blooms were queried more than once: %v", logs)
	}

	if _, err := client.Worldbloom.Create().SetGameID(6).SetEventID(404).SetServerRegion("jp").Save(ctx); err != nil {
		t.Fatal(err)
	}
	provider.ResetMasterdataCache()
	if reloaded := provider.events.GetWorldBloomChapters(ctx, 404); len(reloaded) != 1 {
		t.Fatalf("GetWorldBloomChapters(404) after reset = %+v", reloaded)
	}
}

func TestCardCostumesBatchAndSkipCachingOnError(t *testing.T) {
	ctx := t.Context()
	client, recorder := openRecordedSekaiClient(t, "card_costume_batch")
	for _, id := range []int64{30, 10, 20} {
		if _, err := client.Cardcostume3D.Create().SetCardID(1).SetCostume3DID(id).SetServerRegion("jp").Save(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := client.Cardcostume3D.Create().SetCardID(1).SetCostume3DID(40).SetServerRegion("jp").Save(ctx); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{10, 20, 30} {
		if _, err := client.Costume3D.Create().SetGameID(id).SetName(fmt.Sprintf("costume %d", id)).SetServerRegion("jp").Save(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var fail atomic.Bool
	fail.Store(true)
	client.Costume3D.Intercept(ent.InterceptFunc(func(next ent.Querier) ent.Querier {
		return ent.QuerierFunc(func(ctx context.Context, query ent.Query) (ent.Value, error) {
			if fail.Load() {
				return nil, errors.New("costume query failed")
			}
			return next.Query(ctx, query)
		})
	}))
	recorder.take()
	provider := NewDatabaseProvider(client, renderregion.JP)

	if costumes, err := provider.cards.GetCostume3dsByCardID(ctx, 1); err == nil || costumes != nil {
		t.Fatalf("GetCostume3dsByCardID on a failed costume query = %+v, %v; want an error", costumes, err)
	}
	fail.Store(false)
	recorder.take()
	costumes, err := provider.cards.GetCostume3dsByCardID(ctx, 1)
	if err != nil || len(costumes) != 3 || costumes[0].ID != 10 || costumes[1].ID != 20 || costumes[2].ID != 30 {
		t.Fatalf("GetCostume3dsByCardID(1) = %+v, %v", costumes, err)
	}
	logs := recorder.take()
	if countQueries(logs, "cardcostume3ds") != 1 || countQueries(logs, "costume3ds") != 1 {
		t.Fatalf("card costumes were not read in one batch: %v", logs)
	}
	if cached, err := provider.cards.GetCostume3dsByCardID(ctx, 1); err != nil || len(cached) != 3 {
		t.Fatalf("cached GetCostume3dsByCardID(1) = %+v, %v", cached, err)
	}
	if logs := recorder.take(); countSelects(logs) != 0 {
		t.Fatalf("cached card costumes queried again: %v", logs)
	}
}
