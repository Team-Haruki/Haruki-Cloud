package provider

import (
	"context"
	json "haruki-cloud/internal/jsonutil"
	"slices"

	"haruki-cloud/database/sekai/mysekaigatelevel"
	"haruki-cloud/database/sekai/shopitem"
)

func (p *dbEducationProvider) GetMysekaiGateLevel(ctx context.Context, gateID, level int) *MysekaiGateLevel {
	if gateID <= 0 || level <= 0 {
		return nil
	}
	byID, ok := p.gateLevels(ctx)
	if !ok {
		return nil
	}
	if levels, ok := byID[gateID]; ok {
		return cloneEdMysekaiGateLevel(levels[level])
	}
	return nil
}

func (p *dbEducationProvider) GetMysekaiGateMaxLevels(ctx context.Context) map[int]int {
	byID, ok := p.gateLevels(ctx)
	if !ok {
		return nil
	}
	return mysekaiGateMaxLevels(byID)
}

// mysekaiGateMaxLevels reduces a gate -> level -> row index to the highest
// level present per gate. Gates with no rows are omitted.
func mysekaiGateMaxLevels(byID map[int]map[int]*MysekaiGateLevel) map[int]int {
	if len(byID) == 0 {
		return nil
	}
	result := make(map[int]int, len(byID))
	for gateID, levels := range byID {
		maxLevel := 0
		for level, row := range levels {
			if row != nil && level > maxLevel {
				maxLevel = level
			}
		}
		if maxLevel > 0 {
			result[gateID] = maxLevel
		}
	}
	if len(result) == 0 {
		return nil
	}
	return result
}

func (p *dbEducationProvider) GetShopItemByResourceBoxID(ctx context.Context, resourceBoxID int) *ShopItem {
	if resourceBoxID <= 0 {
		return nil
	}
	master, ok := p.shopMaster(ctx)
	if !ok {
		return nil
	}
	return cloneEdShopItem(master.byBoxID[resourceBoxID])
}

func (p *dbEducationProvider) GetShopItems(ctx context.Context) []*ShopItem {
	master, ok := p.shopMaster(ctx)
	if !ok {
		return nil
	}
	return cloneEdShopItems(master.items)
}

func (p *dbEducationProvider) gateLevels(ctx context.Context) (map[int]map[int]*MysekaiGateLevel, bool) {
	p.init()
	byID, err := p.gates.get(ctx, "education.gate_level_index", p.loadGateLevels)
	return byID, err == nil
}

func (p *dbEducationProvider) loadGateLevels(ctx context.Context) (map[int]map[int]*MysekaiGateLevel, error) {
	items, err := p.client.Mysekaigatelevel.Query().
		Where(mysekaigatelevel.ServerRegionEQ(p.region.String())).
		All(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[int]map[int]*MysekaiGateLevel)
	for _, item := range items {
		level := &MysekaiGateLevel{
			GateID:         int(item.MysekaiGateID),
			Level:          int(item.Level),
			PowerBonusRate: item.PowerBonusRate,
		}
		if _, ok := byID[level.GateID]; !ok {
			byID[level.GateID] = make(map[int]*MysekaiGateLevel)
		}
		byID[level.GateID][level.Level] = level
	}
	return byID, nil
}

func (p *dbEducationProvider) shopMaster(ctx context.Context) (edShopMaster, bool) {
	p.init()
	master, err := p.shops.get(ctx, "education.shop_item_index", p.loadShopItems)
	return master, err == nil
}

func (p *dbEducationProvider) loadShopItems(ctx context.Context) (edShopMaster, error) {
	items, err := p.client.Shopitem.Query().
		Where(shopitem.ServerRegionEQ(p.region.String())).
		Order(shopitem.ByShopID(), shopitem.BySeq(), shopitem.ByGameID()).
		All(ctx)
	if err != nil {
		return edShopMaster{}, err
	}
	master := edShopMaster{
		byBoxID: make(map[int]*ShopItem, len(items)),
		items:   make([]*ShopItem, 0, len(items)),
	}
	for _, item := range items {
		shopEntry := &ShopItem{
			ID:                 int(item.GameID),
			ShopID:             int(item.ShopID),
			Seq:                int(item.Seq),
			ResourceBoxID:      int(item.ResourceBoxID),
			ReleaseConditionID: int(item.ReleaseConditionID),
			StartAt:            item.StartAt,
		}
		if len(item.Costs) > 0 {
			var rawCosts []struct {
				Cost ShopItemCost `json:"cost"`
			}
			if err := json.Unmarshal(item.Costs, &rawCosts); err == nil {
				shopEntry.Costs = make([]ShopItemCost, 0, len(rawCosts))
				for _, raw := range rawCosts {
					shopEntry.Costs = append(shopEntry.Costs, raw.Cost)
				}
			}
		}
		master.byBoxID[shopEntry.ResourceBoxID] = shopEntry
		master.items = append(master.items, shopEntry)
	}
	return master, nil
}

func cloneEdMysekaiGateLevel(source *MysekaiGateLevel) *MysekaiGateLevel {
	if source == nil {
		return nil
	}
	return new(*source)
}

func cloneEdShopItem(source *ShopItem) *ShopItem {
	if source == nil {
		return nil
	}
	c := *source
	c.Costs = slices.Clone(source.Costs)
	return &c
}

func cloneEdShopItems(source []*ShopItem) []*ShopItem {
	if len(source) == 0 {
		return nil
	}
	out := make([]*ShopItem, 0, len(source))
	for _, item := range source {
		if item == nil {
			continue
		}
		out = append(out, cloneEdShopItem(item))
	}
	return out
}
