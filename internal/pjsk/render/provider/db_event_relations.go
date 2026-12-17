package provider

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"haruki-cloud/database/sekai/cardsupplie"
	"haruki-cloud/database/sekai/eventcard"
	"haruki-cloud/database/sekai/eventdeckbonuse"
	"haruki-cloud/database/sekai/gamecharacterunit"
	"haruki-cloud/database/sekai/worldbloom"
	"haruki-cloud/internal/pjsk/render/masterdata"
)

func (p *dbEventProvider) eventCardIDs(ctx context.Context) (map[int][]int64, error) {
	return p.cardLinks.get(ctx, "events.card_links_index", func(loadCtx context.Context) (map[int][]int64, error) {
		links, err := p.client.Eventcard.Query().Where(eventcard.ServerRegionEQ(p.region.String())).Order(eventcard.ByCardID()).All(loadCtx)
		if err != nil {
			return nil, err
		}
		index := make(map[int][]int64)
		for _, link := range links {
			index[int(link.EventID)] = append(index[int(link.EventID)], link.CardID)
		}
		return index, nil
	})
}

func (p *dbEventProvider) eventDeckBonuses(ctx context.Context) (map[int][]*masterdata.EventDeckBonus, error) {
	return p.deckBonuses.get(ctx, "events.deck_bonus_index", func(loadCtx context.Context) (map[int][]*masterdata.EventDeckBonus, error) {
		items, err := p.client.Eventdeckbonuse.Query().Where(eventdeckbonuse.ServerRegionEQ(p.region.String())).All(loadCtx)
		if err != nil {
			return nil, err
		}
		index := make(map[int][]*masterdata.EventDeckBonus)
		for _, item := range items {
			model := &masterdata.EventDeckBonus{
				ID: item.ID, EventID: int(item.EventID), GameCharacterUnitID: int(item.GameCharacterUnitID),
				CardAttr: item.CardAttr, BonusRate: item.BonusRate,
			}
			index[model.EventID] = append(index[model.EventID], model)
		}
		return index, nil
	})
}

func cloneEventDeckBonuses(items []*masterdata.EventDeckBonus) []*masterdata.EventDeckBonus {
	result := make([]*masterdata.EventDeckBonus, 0, len(items))
	for _, item := range items {
		clone := *item
		result = append(result, &clone)
	}
	return result
}

// PreloadList batches the card entities used by both thumbnails and banner
// selection. Failures leave ordinary per-event fallback handling available.
func (p *dbEventProvider) PreloadList(ctx context.Context, eventIDs []int) error {
	if len(eventIDs) == 0 {
		return nil
	}
	p.init()
	links, linkErr := p.eventCardIDs(ctx)
	_, bonusErr := p.eventDeckBonuses(ctx)
	if linkErr != nil {
		return errors.Join(linkErr, bonusErr)
	}
	seen := make(map[int64]struct{})
	for _, id := range eventIDs {
		for _, cardID := range links[id] {
			seen[cardID] = struct{}{}
		}
	}
	ids := make([]int64, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	_, cardErr := p.getCardsByIDs(ctx, ids)
	if cardErr != nil {
		cardErr = fmt.Errorf("preload event cards: %w", cardErr)
	}
	return errors.Join(bonusErr, cardErr)
}

// worldBloomIndex maps an event ID to its chapters in chapter start order.
func (p *dbEventProvider) worldBloomIndex(ctx context.Context) (map[int][]*masterdata.WorldBloom, error) {
	return p.worldBlooms.get(ctx, "events.world_bloom_index", func(loadCtx context.Context) (map[int][]*masterdata.WorldBloom, error) {
		items, err := p.client.Worldbloom.Query().
			Where(worldbloom.ServerRegionEQ(p.region.String())).
			Order(worldbloom.ByChapterStartAt(), worldbloom.ByID()).
			All(loadCtx)
		if err != nil {
			return nil, err
		}
		index := make(map[int][]*masterdata.WorldBloom)
		for _, item := range items {
			var gameCharacterID *int
			if item.GameCharacterID != 0 {
				gameCharacterID = new(int(item.GameCharacterID))
			}
			model := &masterdata.WorldBloom{
				ID:              item.ID,
				EventID:         int(item.EventID),
				GameCharacterID: gameCharacterID,
				ChapterNo:       int(item.ChapterNo),
				ChapterStartAt:  item.ChapterStartAt,
				AggregateAt:     item.AggregateAt,
				ChapterEndAt:    item.ChapterEndAt,
				IsSupplemental:  item.IsSupplemental,
				ChapterType:     item.WorldBloomChapterType,
			}
			index[model.EventID] = append(index[model.EventID], model)
		}
		return index, nil
	})
}

// banEventCandidate is one marathon or cheerful carnival event with the cards
// and deck bonuses its banner and box checks read.
type banEventCandidate struct {
	event   *masterdata.Event
	cards   []*masterdata.Card
	bonuses []*masterdata.EventDeckBonus
}

// loadBanEventIndex builds the banner-character index from the region's
// event, event-card and deck-bonus indexes plus one batched read each of the
// event cards, their card supplies and the bonus character units. The local
// files stand in for an event with no cards or bonuses in the database, as
// GetCards and GetDeckBonuses do. Any query error fails the whole load, so
// the index is never cached from partial data.
func (p *dbEventProvider) loadBanEventIndex(ctx context.Context) (map[int][]*masterdata.Event, error) {
	events, err := p.allEvents.get(ctx, "events.all_index", p.loadAllEvents)
	if err != nil {
		return nil, fmt.Errorf("load events: %w", err)
	}
	links, err := p.eventCardIDs(ctx)
	if err != nil {
		return nil, fmt.Errorf("load event cards: %w", err)
	}
	bonusesByEvent, err := p.eventDeckBonuses(ctx)
	if err != nil {
		return nil, fmt.Errorf("load event deck bonuses: %w", err)
	}

	candidates := make([]banEventCandidate, 0, len(events))
	cardIDSet := make(map[int64]struct{})
	for _, eventInfo := range events {
		if eventInfo == nil || (eventInfo.EventType != "marathon" && eventInfo.EventType != "cheerful_carnival") {
			continue
		}
		candidates = append(candidates, banEventCandidate{event: eventInfo})
		for _, cardID := range links[eventInfo.ID] {
			cardIDSet[cardID] = struct{}{}
		}
	}
	cardIDs := sortedIDs(cardIDSet)
	p.cardMu.RLock()
	cardGeneration := p.cardGeneration
	p.cardMu.RUnlock()
	cardsByID, err := p.fetchCards(ctx, cardIDs, cardGeneration)
	if err != nil {
		return nil, fmt.Errorf("load event cards: %w", err)
	}

	supplyIDs := make(map[int64]struct{})
	unitIDs := make(map[int64]struct{})
	for idx := range candidates {
		candidate := &candidates[idx]
		candidate.cards = p.banCandidateCards(ctx, candidate.event.ID, links[candidate.event.ID], cardsByID)
		candidate.bonuses = bonusesByEvent[candidate.event.ID]
		if len(candidate.bonuses) == 0 && p.local != nil {
			if fallback, fallbackErr := p.local.GetDeckBonuses(ctx, candidate.event.ID); fallbackErr == nil {
				candidate.bonuses = fallback
			}
		}
		for _, cardInfo := range candidate.cards {
			if cardInfo != nil && cardInfo.CardSupplyID != 0 {
				supplyIDs[int64(cardInfo.CardSupplyID)] = struct{}{}
			}
		}
		for _, bonus := range candidate.bonuses {
			if bonus != nil && bonus.GameCharacterUnitID != 0 {
				unitIDs[int64(bonus.GameCharacterUnitID)] = struct{}{}
			}
		}
	}
	supplyTypes, err := p.loadCardSupplyTypes(ctx, sortedIDs(supplyIDs))
	if err != nil {
		return nil, fmt.Errorf("load card supplies: %w", err)
	}
	units, err := p.loadBonusUnits(ctx, sortedIDs(unitIDs))
	if err != nil {
		return nil, fmt.Errorf("load game character units: %w", err)
	}

	isFestival := func(supplyID int) bool {
		return strings.Contains(supplyTypes[supplyID], "festival")
	}
	resolveUnit := func(_ context.Context, id int) (string, bool) {
		unit := units[id]
		return unit, unit != ""
	}
	index := make(map[int][]*masterdata.Event)
	for _, candidate := range candidates {
		if len(candidate.cards) == 0 || len(candidate.bonuses) == 0 {
			continue
		}
		characterID, ok := selectBannerCharacterID(candidate.cards, isFestival)
		if !ok || !eventUsesSingleBonusUnit(ctx, candidate.bonuses, resolveUnit) {
			continue
		}
		index[characterID] = append(index[characterID], candidate.event)
	}
	return index, nil
}

// banCandidateCards returns an event's cards from the batched read. An event
// with no card links falls back to the local files; one that links a card the
// database lacks has no cards, matching GetCards.
func (p *dbEventProvider) banCandidateCards(ctx context.Context, eventID int, ids []int64, cardsByID map[int]*masterdata.Card) []*masterdata.Card {
	if len(ids) == 0 {
		if p.local == nil {
			return nil
		}
		fallback, err := p.local.GetCards(ctx, eventID)
		if err != nil {
			return nil
		}
		return fallback
	}
	cards := make([]*masterdata.Card, 0, len(ids))
	for _, id := range ids {
		cardInfo, ok := cardsByID[int(id)]
		if !ok {
			return nil
		}
		cards = append(cards, cardInfo)
	}
	return cards
}

// loadCardSupplyTypes reads the supply types of ids in batches.
func (p *dbEventProvider) loadCardSupplyTypes(ctx context.Context, ids []int64) (map[int]string, error) {
	result := make(map[int]string, len(ids))
	for chunk := range slices.Chunk(ids, eventCardQueryChunk) {
		items, err := p.client.Cardsupplie.Query().
			Where(cardsupplie.ServerRegionEQ(p.region.String()), cardsupplie.GameIDIn(chunk...)).
			All(ctx)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			result[int(item.GameID)] = item.CardSupplyType
		}
	}
	return result, nil
}

// loadBonusUnits reads the normalised units of the game character unit ids in
// batches.
func (p *dbEventProvider) loadBonusUnits(ctx context.Context, ids []int64) (map[int]string, error) {
	result := make(map[int]string, len(ids))
	for chunk := range slices.Chunk(ids, eventCardQueryChunk) {
		items, err := p.client.Gamecharacterunit.Query().
			Where(gamecharacterunit.ServerRegionEQ(p.region.String()), gamecharacterunit.GameIDIn(chunk...)).
			All(ctx)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			unit, _ := normalizeEventBonusUnit(item.Unit)
			result[int(item.GameID)] = unit
		}
	}
	return result, nil
}

func sortedIDs(set map[int64]struct{}) []int64 {
	ids := make([]int64, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}
