package provider

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"

	sekaiDB "haruki-cloud/database/sekai"
	"haruki-cloud/database/sekai/card"
	"haruki-cloud/database/sekai/cardsupplie"
	"haruki-cloud/database/sekai/cheerfulcarnivalteam"
	"haruki-cloud/database/sekai/event"
	"haruki-cloud/database/sekai/worldbloomchapterrankingrewardrange"
	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/pjsk/notfound"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/cachefill"
	"haruki-cloud/internal/pjsk/render/common"
	"haruki-cloud/internal/pjsk/render/masterdata"
	"haruki-cloud/utils/usererror"
)

type dbEventProvider struct {
	client *sekaiDB.Client
	region renderregion.Value
	once   sync.Once
	local  *localEventProvider
	store  *localStore
	fill   cachefill.Group

	eventMu    sync.RWMutex
	eventCache map[int]*masterdata.Event

	cardMu         sync.RWMutex
	cardCache      map[int]*masterdata.Card
	cardGeneration uint64

	cardLinks   dbMasterIndex[map[int][]int64]
	deckBonuses dbMasterIndex[map[int][]*masterdata.EventDeckBonus]
	allEvents   dbMasterIndex[[]*masterdata.Event]
	worldBlooms dbMasterIndex[map[int][]*masterdata.WorldBloom]
	// banEvents maps a banner character ID to the region's box events
	// (marathon or cheerful carnival with one bonus unit) whose banner card
	// is that character's, in start order.
	banEvents dbMasterIndex[map[int][]*masterdata.Event]

	supplyMu    sync.RWMutex
	supplyCache map[int]string

	wbRangeMu         sync.RWMutex
	wbRangesByChapter map[worldBloomChapterRankingRewardKey][]masterdata.WorldBloomChapterRankingRewardRange
	wbRangesLoaded    bool
	// wbRangeGeneration counts resets; a fill publishes only into the
	// generation it started in.
	wbRangeGeneration uint64
}

func (p *dbEventProvider) init() {
	p.once.Do(func() {
		p.eventCache = make(map[int]*masterdata.Event)
		p.cardCache = make(map[int]*masterdata.Card)
		p.supplyCache = make(map[int]string)
		p.wbRangesByChapter = make(map[worldBloomChapterRankingRewardKey][]masterdata.WorldBloomChapterRankingRewardRange)
	})
}

func (p *dbEventProvider) GetCheerfulTeams(ctx context.Context, eventID int) ([]masterdata.CheerfulTeam, error) {
	rows, err := p.client.Cheerfulcarnivalteam.Query().Where(
		cheerfulcarnivalteam.ServerRegionEQ(p.region.String()),
		cheerfulcarnivalteam.EventIDEQ(int64(eventID)),
	).Order(cheerfulcarnivalteam.ByGameID()).All(ctx)
	if p.local != nil && (err != nil || len(rows) == 0) {
		if teams, localErr := p.local.GetCheerfulTeams(ctx, eventID); localErr == nil && len(teams) > 0 {
			return teams, nil
		}
	}
	if err != nil {
		return nil, err
	}
	teams := make([]masterdata.CheerfulTeam, 0, len(rows))
	for _, row := range rows {
		teams = append(teams, masterdata.CheerfulTeam{ID: int(row.GameID), EventID: eventID, Name: row.TeamName, AssetBundleName: row.AssetbundleName})
	}
	return teams, nil
}

func (p *dbEventProvider) GetByID(ctx context.Context, id int) (*masterdata.Event, error) {
	if id == 0 {
		return nil, usererror.Misuse(i18n.M("event.query_required"))
	}
	p.init()

	p.eventMu.RLock()
	if cached, ok := p.eventCache[id]; ok {
		p.eventMu.RUnlock()
		return common.CloneEvent(cached), nil
	}
	p.eventMu.RUnlock()

	entity, err := p.client.Event.Query().
		Where(event.ServerRegionEQ(p.region.String()), event.GameIDEQ(int64(id))).
		Only(ctx)
	if err != nil {
		if p.local != nil {
			if fallback, fallbackErr := p.local.GetByID(ctx, id); fallbackErr == nil && fallback != nil {
				return fallback, nil
			}
		}
		if sekaiDB.IsNotFound(err) {
			return nil, notfound.Event().WithCause(err)
		}
		return nil, fmt.Errorf("query event %d: %w", id, err)
	}
	model := common.ConvertEventEntity(entity)
	p.eventMu.Lock()
	p.eventCache[id] = model
	p.eventMu.Unlock()
	return common.CloneEvent(model), nil
}

// errEventCardNotFound matches the message of the per-card query this
// lookup replaced; callers only test for a non-nil error.
var errEventCardNotFound = errors.New("sekai: eventcard not found")

// GetByCardID returns the earliest event (lowest event ID) that links the
// card, answered from the cached event-card index.
func (p *dbEventProvider) GetByCardID(ctx context.Context, cardID int) (*masterdata.Event, error) {
	p.init()
	eventID, err := p.firstEventIDForCard(ctx, cardID)
	if err != nil {
		if p.local != nil {
			if fallback, fallbackErr := p.local.GetByCardID(ctx, cardID); fallbackErr == nil && fallback != nil {
				return fallback, nil
			}
		}
		return nil, fmt.Errorf("query event by card %d: %w", cardID, err)
	}
	return p.GetByID(ctx, eventID)
}

func (p *dbEventProvider) firstEventIDForCard(ctx context.Context, cardID int) (int, error) {
	links, err := p.eventCardIDs(ctx)
	if err != nil {
		return 0, err
	}
	first := 0
	for eventID, cardIDs := range links {
		if (first == 0 || eventID < first) && slices.Contains(cardIDs, int64(cardID)) {
			first = eventID
		}
	}
	if first == 0 {
		return 0, errEventCardNotFound
	}
	return first, nil
}

// GetAll lists the region's events by start time from a cached index that
// follows the masterdata reset hooks like the other event indexes.
func (p *dbEventProvider) GetAll(ctx context.Context) []*masterdata.Event {
	p.init()
	events, err := p.allEvents.get(ctx, "events.all_index", p.loadAllEvents)
	if err != nil {
		if p.local != nil {
			return p.local.GetAll(ctx)
		}
		return nil
	}

	// The local fallback reads files, so it runs before the cache lock is
	// taken; the lock only covers the map writes.
	var localItems []*masterdata.Event
	if p.local != nil {
		localItems = p.local.GetAll(ctx)
	}
	result := make([]*masterdata.Event, 0, len(events)+len(localItems))
	for _, model := range events {
		result = append(result, common.CloneEvent(model))
	}
	p.eventMu.Lock()
	for _, model := range events {
		p.eventCache[model.ID] = model
	}
	for _, item := range localItems {
		if item == nil {
			continue
		}
		if _, ok := p.eventCache[item.ID]; ok {
			continue
		}
		p.eventCache[item.ID] = common.CloneEvent(item)
		result = append(result, common.CloneEvent(item))
	}
	p.eventMu.Unlock()
	if p.local != nil {
		sort.Slice(result, func(i, j int) bool {
			return result[i].StartAt < result[j].StartAt
		})
	}
	return result
}

// loadAllEvents reads only the columns ConvertEventEntity uses; the unused
// event_ranking_reward_ranges column alone is about 1.6 MB for JP.
func (p *dbEventProvider) loadAllEvents(ctx context.Context) ([]*masterdata.Event, error) {
	entities, err := p.client.Event.Query().
		Where(event.ServerRegionEQ(p.region.String())).
		Order(event.ByStartAt()).
		Select(
			event.FieldGameID, event.FieldEventType, event.FieldUnit, event.FieldName, event.FieldAssetbundleName,
			event.FieldStartAt, event.FieldAggregateAt, event.FieldClosedAt, event.FieldVirtualLiveID,
		).
		All(ctx)
	if err != nil {
		return nil, err
	}
	models := make([]*masterdata.Event, 0, len(entities))
	for _, entity := range entities {
		models = append(models, common.ConvertEventEntity(entity))
	}
	return models, nil
}

func (p *dbEventProvider) GetCards(ctx context.Context, eventID int) ([]*masterdata.Card, error) {
	p.init()
	linksByEvent, err := p.eventCardIDs(ctx)
	if err != nil {
		if p.local != nil {
			if fallback, fallbackErr := p.local.GetCards(ctx, eventID); fallbackErr == nil && len(fallback) > 0 {
				return fallback, nil
			}
		}
		return nil, fmt.Errorf("query event cards for event %d: %w", eventID, err)
	}
	cardIDs := linksByEvent[eventID]
	if len(cardIDs) == 0 {
		if p.local != nil {
			if fallback, fallbackErr := p.local.GetCards(ctx, eventID); fallbackErr == nil && len(fallback) > 0 {
				return fallback, nil
			}
		}
		return nil, eventCardsNotFound(eventID)
	}

	return p.getCardsByIDs(ctx, cardIDs)
}

func (p *dbEventProvider) GetRankingHonorRewards(ctx context.Context, eventID int) ([]masterdata.EventRankingHonorReward, error) {
	entity, err := p.client.Event.Query().
		Where(event.ServerRegionEQ(p.region.String()), event.GameIDEQ(int64(eventID))).
		Only(ctx)
	if err != nil {
		if p.local != nil {
			if fallback, fallbackErr := p.local.GetRankingHonorRewards(ctx, eventID); fallbackErr == nil {
				return fallback, nil
			}
		}
		return nil, fmt.Errorf("query ranking honor rewards for event %d: %w", eventID, err)
	}

	rewards := parseEventRankingHonorRewards(entity.EventRankingRewardRanges)
	if len(rewards) == 0 && p.local != nil {
		if fallback, fallbackErr := p.local.GetRankingHonorRewards(ctx, eventID); fallbackErr == nil {
			return fallback, nil
		}
	}
	return rewards, nil
}

func (p *dbEventProvider) GetBannerCharacterID(ctx context.Context, eventID int) (int, error) {
	cards, err := p.GetCards(ctx, eventID)
	if err != nil {
		return 0, err
	}
	characterID, ok := selectBannerCharacterID(cards, func(supplyID int) bool {
		return p.isFestivalCard(ctx, supplyID)
	})
	if !ok {
		return 0, fmt.Errorf("no valid banner card found for event %d", eventID)
	}
	return characterID, nil
}

// selectBannerCharacterID returns the character of the lowest-ID card that is
// not a festival card, or false when every card is a festival card.
func selectBannerCharacterID(cards []*masterdata.Card, isFestival func(supplyID int) bool) (int, bool) {
	var selected *masterdata.Card
	for _, cardInfo := range cards {
		if cardInfo == nil || isFestival(cardInfo.CardSupplyID) {
			continue
		}
		if selected == nil || cardInfo.ID < selected.ID {
			selected = cardInfo
		}
	}
	if selected == nil {
		return 0, false
	}
	return selected.CharacterID, true
}

func (p *dbEventProvider) GetDeckBonuses(ctx context.Context, eventID int) ([]*masterdata.EventDeckBonus, error) {
	byEvent, err := p.eventDeckBonuses(ctx)
	if err != nil {
		if p.local != nil {
			if fallback, fallbackErr := p.local.GetDeckBonuses(ctx, eventID); fallbackErr == nil && fallback != nil {
				return fallback, nil
			}
		}
		return nil, fmt.Errorf("query deck bonuses for event %d: %w", eventID, err)
	}

	result := cloneEventDeckBonuses(byEvent[eventID])
	if len(result) == 0 && p.local != nil {
		if fallback, fallbackErr := p.local.GetDeckBonuses(ctx, eventID); fallbackErr == nil && fallback != nil {
			return fallback, nil
		}
	}
	return result, nil
}

// GetBanEvents lists the character's box events in start order from the
// banner index, which is built once per masterdata generation. A load error
// yields nil and is retried on the next call.
func (p *dbEventProvider) GetBanEvents(ctx context.Context, charID int) []*masterdata.Event {
	p.init()
	index, err := p.banEvents.get(ctx, "events.ban_index", p.loadBanEventIndex)
	if err != nil {
		return nil
	}
	events := index[charID]
	result := make([]*masterdata.Event, 0, len(events))
	for _, eventInfo := range events {
		result = append(result, common.CloneEvent(eventInfo))
	}
	return result
}

// GetPublishedEventIDs lists the IDs of the region's database events from
// the cached event index; leaked local events are not included.
func (p *dbEventProvider) GetPublishedEventIDs(ctx context.Context) (map[int]struct{}, error) {
	p.init()
	events, err := p.allEvents.get(ctx, "events.all_index", p.loadAllEvents)
	if err != nil {
		return nil, err
	}
	ids := make(map[int]struct{}, len(events))
	for _, model := range events {
		if model != nil && model.ID > 0 {
			ids[model.ID] = struct{}{}
		}
	}
	return ids, nil
}

// GetRankingRecords reads the region's events with their ranking columns
// from the database on each call; the reward range JSON is large (about
// 1.6 MB for JP), so it is not kept in memory between calls.
func (p *dbEventProvider) GetRankingRecords(ctx context.Context) ([]*masterdata.EventRankingRecord, error) {
	entities, err := p.client.Event.Query().
		Where(event.ServerRegionEQ(p.region.String())).
		Select(
			event.FieldGameID, event.FieldEventType, event.FieldName, event.FieldAssetbundleName,
			event.FieldStartAt, event.FieldAggregateAt, event.FieldRankingAnnounceAt, event.FieldClosedAt,
			event.FieldEventRankingRewardRanges,
		).
		All(ctx)
	if err != nil {
		return nil, err
	}
	records := make([]*masterdata.EventRankingRecord, 0, len(entities))
	for _, entity := range entities {
		if entity == nil {
			continue
		}
		records = append(records, &masterdata.EventRankingRecord{
			ID:                  int(entity.GameID),
			EventType:           entity.EventType,
			Name:                entity.Name,
			AssetBundleName:     entity.AssetbundleName,
			StartAt:             entity.StartAt,
			AggregateAt:         entity.AggregateAt,
			RankingAnnounceAt:   entity.RankingAnnounceAt,
			ClosedAt:            entity.ClosedAt,
			RankingRewardRanges: entity.EventRankingRewardRanges,
		})
	}
	return records, nil
}

// GetWorldBloomChapters serves an event's chapters in chapter start order
// from the region's world bloom index, else from the local files when the
// database has none for the event or the index cannot be loaded.
func (p *dbEventProvider) GetWorldBloomChapters(ctx context.Context, eventID int) []*masterdata.WorldBloom {
	byEvent, err := p.worldBloomIndex(ctx)
	if err != nil {
		if p.local != nil {
			return p.local.GetWorldBloomChapters(ctx, eventID)
		}
		return nil
	}
	chapters := byEvent[eventID]
	if len(chapters) == 0 {
		if p.local != nil {
			return p.local.GetWorldBloomChapters(ctx, eventID)
		}
		return []*masterdata.WorldBloom{}
	}
	result := make([]*masterdata.WorldBloom, 0, len(chapters))
	for _, chapter := range chapters {
		clone := *chapter
		if chapter.GameCharacterID != nil {
			clone.GameCharacterID = new(*chapter.GameCharacterID)
		}
		result = append(result, &clone)
	}
	return result
}

// GetWorldBloomChapterRankingRewardRanges serves a chapter's reward ranges
// from the database, else from the local files when the database has none
// for the chapter. A query error is served from the local files when they
// are configured and returned otherwise.
func (p *dbEventProvider) GetWorldBloomChapterRankingRewardRanges(ctx context.Context, eventID, gameCharacterID int) ([]masterdata.WorldBloomChapterRankingRewardRange, error) {
	if eventID <= 0 || gameCharacterID <= 0 {
		return nil, nil
	}
	ranges, err := p.worldBloomChapterRankingRewardRangesFromDB(ctx, eventID, gameCharacterID)
	if err == nil && len(ranges) > 0 {
		return ranges, nil
	}
	if p.local != nil {
		ranges, localErr := p.local.GetWorldBloomChapterRankingRewardRanges(ctx, eventID, gameCharacterID)
		if localErr == nil && len(ranges) > 0 {
			return ranges, nil
		}
	}
	if p.store == nil || !p.store.Configured() {
		if err != nil {
			return nil, fmt.Errorf("load world bloom chapter ranking reward ranges: %w", err)
		}
		return nil, nil
	}
	local := &localEventProvider{store: p.store}
	return local.GetWorldBloomChapterRankingRewardRanges(ctx, eventID, gameCharacterID)
}

// worldBloomChapterRankingRewardRangesFromDB serves a chapter's reward ranges
// from worldbloomchapterrankingrewardranges. The region is loaded once,
// including an empty result, and kept until the masterdata cache is reset
// (the registry poll resets it after an ingest); a query error is returned
// and leaves the cache unloaded.
func (p *dbEventProvider) worldBloomChapterRankingRewardRangesFromDB(ctx context.Context, eventID, gameCharacterID int) ([]masterdata.WorldBloomChapterRankingRewardRange, error) {
	if err := p.ensureWorldBloomChapterRankingRewardRangesLoaded(ctx); err != nil {
		return nil, err
	}
	key := worldBloomChapterRankingRewardKey{eventID: eventID, gameCharacterID: gameCharacterID}
	p.wbRangeMu.RLock()
	defer p.wbRangeMu.RUnlock()
	ranges := p.wbRangesByChapter[key]
	if len(ranges) == 0 {
		return nil, nil
	}
	return slices.Clone(ranges), nil
}

func (p *dbEventProvider) ensureWorldBloomChapterRankingRewardRangesLoaded(ctx context.Context) error {
	p.init()
	for attempt := 0; ; attempt++ {
		p.wbRangeMu.RLock()
		loaded := p.wbRangesLoaded
		p.wbRangeMu.RUnlock()
		if loaded {
			return nil
		}
		if err := cacheFillRetryErr(ctx, attempt); err != nil {
			return err
		}
		if err := p.fill.Do(ctx, "worldBloomChapterRankingRewardRanges", p.loadWorldBloomChapterRankingRewardRanges); err != nil {
			return err
		}
	}
}

// loadWorldBloomChapterRankingRewardRanges is one fill of the chapter
// ranking reward index. The query runs without the mutex; the index is
// published only when no reset happened meanwhile, and otherwise the fill
// stores nothing.
func (p *dbEventProvider) loadWorldBloomChapterRankingRewardRanges(ctx context.Context) error {
	p.wbRangeMu.RLock()
	loaded, generation := p.wbRangesLoaded, p.wbRangeGeneration
	p.wbRangeMu.RUnlock()
	if loaded {
		return nil
	}
	items, err := p.client.Worldbloomchapterrankingrewardrange.Query().
		Where(worldbloomchapterrankingrewardrange.ServerRegionEQ(p.region.String())).
		All(ctx)
	if err != nil {
		return err
	}
	byChapter := make(map[worldBloomChapterRankingRewardKey][]masterdata.WorldBloomChapterRankingRewardRange)
	for _, item := range items {
		model := masterdata.WorldBloomChapterRankingRewardRange{
			ID:              int(item.GameID),
			EventID:         int(item.EventID),
			GameCharacterID: int(item.GameCharacterID),
			FromRank:        int(item.FromRank),
			ToRank:          int(item.ToRank),
			ResourceBoxID:   int(item.ResourceBoxID),
		}
		if model.EventID <= 0 || model.GameCharacterID <= 0 {
			continue
		}
		key := worldBloomChapterRankingRewardKey{eventID: model.EventID, gameCharacterID: model.GameCharacterID}
		byChapter[key] = append(byChapter[key], model)
	}
	for _, ranges := range byChapter {
		sort.Slice(ranges, func(i, j int) bool {
			if ranges[i].ToRank != ranges[j].ToRank {
				return ranges[i].ToRank < ranges[j].ToRank
			}
			return ranges[i].FromRank < ranges[j].FromRank
		})
	}
	p.wbRangeMu.Lock()
	defer p.wbRangeMu.Unlock()
	if generation != p.wbRangeGeneration || p.wbRangesLoaded {
		return nil
	}
	p.wbRangesByChapter = byChapter
	p.wbRangesLoaded = true
	return nil
}

func (p *dbEventProvider) getCardsByIDs(ctx context.Context, ids []int64) ([]*masterdata.Card, error) {
	result := make([]*masterdata.Card, len(ids))
	var missing []int64
	missingIndex := make(map[int64][]int)

	p.cardMu.RLock()
	generation := p.cardGeneration
	for idx, id := range ids {
		if cached, ok := p.cardCache[int(id)]; ok {
			result[idx] = common.CloneCard(cached)
			continue
		}
		if len(missingIndex[id]) == 0 {
			missing = append(missing, id)
		}
		missingIndex[id] = append(missingIndex[id], idx)
	}
	p.cardMu.RUnlock()

	if len(missing) == 0 {
		return result, nil
	}

	fetched, err := p.fetchCards(ctx, missing, generation)
	if err != nil {
		return nil, err
	}
	for id, model := range fetched {
		for _, idx := range missingIndex[int64(id)] {
			result[idx] = common.CloneCard(model)
		}
	}

	for idx, item := range result {
		if item == nil {
			return nil, fmt.Errorf("card not found for id %d", ids[idx])
		}
	}
	return result, nil
}

// eventCardQueryChunk bounds the IN list of one card query.
const eventCardQueryChunk = 500

// fetchCards queries the cards by game ID and caches them when generation is
// still current. Missing IDs are absent from the result; a query or convert
// error returns no result and caches nothing from the failing chunk.
func (p *dbEventProvider) fetchCards(ctx context.Context, ids []int64, generation uint64) (map[int]*masterdata.Card, error) {
	result := make(map[int]*masterdata.Card, len(ids))
	for chunk := range slices.Chunk(ids, eventCardQueryChunk) {
		entities, err := p.client.Card.Query().
			Where(card.ServerRegionEQ(p.region.String()), card.GameIDIn(chunk...)).
			All(ctx)
		if err != nil {
			return nil, err
		}
		models := make([]*masterdata.Card, 0, len(entities))
		for _, entity := range entities {
			model, err := common.ConvertCardEntity(entity)
			if err != nil {
				return nil, err
			}
			models = append(models, model)
		}
		p.cardMu.Lock()
		for _, model := range models {
			if p.cardGeneration == generation {
				p.cardCache[model.ID] = model
			}
			result[model.ID] = model
		}
		p.cardMu.Unlock()
	}
	return result, nil
}

func (p *dbEventProvider) isFestivalCard(ctx context.Context, supplyID int) bool {
	typ := p.getCardSupplyType(ctx, supplyID)
	return strings.Contains(typ, "festival")
}

func (p *dbEventProvider) getCardSupplyType(ctx context.Context, id int) string {
	if id == 0 {
		return ""
	}
	p.supplyMu.RLock()
	if cached, ok := p.supplyCache[id]; ok {
		p.supplyMu.RUnlock()
		return cached
	}
	p.supplyMu.RUnlock()

	supply, err := p.client.Cardsupplie.Query().
		Where(cardsupplie.ServerRegionEQ(p.region.String()), cardsupplie.GameIDEQ(int64(id))).
		Only(ctx)
	if err != nil {
		return ""
	}

	p.supplyMu.Lock()
	p.supplyCache[id] = supply.CardSupplyType
	p.supplyMu.Unlock()
	return supply.CardSupplyType
}
