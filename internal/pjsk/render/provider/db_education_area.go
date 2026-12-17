package provider

import (
	"context"

	"haruki-cloud/database/sekai/areaitem"
	"haruki-cloud/database/sekai/areaitemlevel"
	"haruki-cloud/database/sekai/characterrank"
	"haruki-cloud/database/sekai/level"
)

func (p *dbEducationProvider) GetAreaItem(ctx context.Context, id int) *AreaItem {
	if id <= 0 {
		return nil
	}
	master, ok := p.areaMaster(ctx)
	if !ok {
		return nil
	}
	return cloneEdAreaItem(master.byID[id])
}

func (p *dbEducationProvider) GetAreaItems(ctx context.Context) []*AreaItem {
	master, ok := p.areaMaster(ctx)
	if !ok {
		return nil
	}
	items := make([]*AreaItem, 0, len(master.byID))
	for _, item := range master.byID {
		items = append(items, cloneEdAreaItem(item))
	}
	return items
}

func (p *dbEducationProvider) GetAreaItemLevels(ctx context.Context, areaItemID int) []*AreaItemLevel {
	if areaItemID <= 0 {
		return nil
	}
	master, ok := p.areaMaster(ctx)
	if !ok {
		return nil
	}
	return cloneEdAreaItemLevels(master.levelsByItem[areaItemID])
}

func (p *dbEducationProvider) GetAreaItemLevelRows(ctx context.Context, areaItemID, level int) []*AreaItemLevel {
	if areaItemID <= 0 || level <= 0 {
		return nil
	}
	master, ok := p.areaMaster(ctx)
	if !ok {
		return nil
	}
	if levels, ok := master.levelByItem[areaItemID]; ok {
		return cloneEdAreaItemLevels(levels[level])
	}
	return nil
}

func (p *dbEducationProvider) GetCharacterRank(ctx context.Context, characterID, rank int) *CharacterRank {
	if characterID <= 0 || rank <= 0 {
		return nil
	}
	p.init()
	byChar, err := p.ranks.get(ctx, "education.rank_index", p.loadCharacterRanks)
	if err != nil {
		return nil
	}
	if ranks, ok := byChar[characterID]; ok {
		return cloneEdCharacterRank(ranks[rank])
	}
	return nil
}

func (p *dbEducationProvider) GetCharacterLevels(ctx context.Context) []*CharacterLevel {
	p.init()
	levels, err := p.levels.get(ctx, "education.character_level_index", p.loadCharacterLevels)
	if err != nil {
		return nil
	}
	return cloneEdCharacterLevels(levels)
}

func (p *dbEducationProvider) areaMaster(ctx context.Context) (edAreaMaster, bool) {
	p.init()
	master, err := p.areas.get(ctx, "education.area_index", p.loadAreaMaster)
	return master, err == nil
}

func (p *dbEducationProvider) loadAreaMaster(ctx context.Context) (edAreaMaster, error) {
	items, err := p.client.Areaitem.Query().
		Where(areaitem.ServerRegionEQ(p.region.String())).
		All(ctx)
	if err != nil {
		return edAreaMaster{}, err
	}
	master := edAreaMaster{
		byID:         make(map[int]*AreaItem, len(items)),
		levelsByItem: make(map[int][]*AreaItemLevel),
		levelByItem:  make(map[int]map[int][]*AreaItemLevel),
	}
	for _, item := range items {
		master.byID[int(item.GameID)] = &AreaItem{
			ID:              int(item.GameID),
			AreaID:          int(item.AreaID),
			Name:            item.Name,
			AssetbundleName: item.AssetbundleName,
		}
	}

	// Order by row id so multi-row levels keep the master (ingest) order.
	levels, err := p.client.Areaitemlevel.Query().
		Where(areaitemlevel.ServerRegionEQ(p.region.String())).
		Order(areaitemlevel.ByID()).
		All(ctx)
	if err != nil {
		return edAreaMaster{}, err
	}
	for _, item := range levels {
		level := &AreaItemLevel{
			AreaItemID:            int(item.AreaItemID),
			Level:                 int(item.Level),
			TargetUnit:            item.TargetUnit,
			TargetCardAttr:        item.TargetCardAttr,
			TargetGameCharacterID: int(item.TargetGameCharacterID),
			Power1BonusRate:       item.Power1BonusRate,
		}
		master.levelsByItem[level.AreaItemID] = append(master.levelsByItem[level.AreaItemID], level)
		if _, ok := master.levelByItem[level.AreaItemID]; !ok {
			master.levelByItem[level.AreaItemID] = make(map[int][]*AreaItemLevel)
		}
		master.levelByItem[level.AreaItemID][level.Level] = append(master.levelByItem[level.AreaItemID][level.Level], level)
	}
	return master, nil
}

func (p *dbEducationProvider) loadCharacterRanks(ctx context.Context) (map[int]map[int]*CharacterRank, error) {
	items, err := p.client.Characterrank.Query().
		Where(characterrank.ServerRegionEQ(p.region.String())).
		All(ctx)
	if err != nil {
		return nil, err
	}
	byChar := make(map[int]map[int]*CharacterRank)
	for _, item := range items {
		rank := &CharacterRank{
			CharacterID:     int(item.CharacterID),
			Rank:            int(item.CharacterRank),
			Power1BonusRate: item.Power1BonusRate,
		}
		if _, ok := byChar[rank.CharacterID]; !ok {
			byChar[rank.CharacterID] = make(map[int]*CharacterRank)
		}
		byChar[rank.CharacterID][rank.Rank] = rank
	}
	return byChar, nil
}

func (p *dbEducationProvider) loadCharacterLevels(ctx context.Context) ([]*CharacterLevel, error) {
	items, err := p.client.Level.Query().
		Where(level.ServerRegionEQ(p.region.String()), level.LevelTypeEQ("character")).
		Order(level.ByLevel()).
		All(ctx)
	if err != nil {
		return nil, err
	}
	levels := make([]*CharacterLevel, 0, len(items))
	for _, item := range items {
		if item.Level <= 0 {
			continue
		}
		levels = append(levels, &CharacterLevel{
			Level:    int(item.Level),
			TotalExp: int(item.TotalExp),
		})
	}
	return levels, nil
}

func cloneEdAreaItem(source *AreaItem) *AreaItem {
	if source == nil {
		return nil
	}
	return new(*source)
}

func cloneEdAreaItemLevels(source []*AreaItemLevel) []*AreaItemLevel {
	if len(source) == 0 {
		return nil
	}
	out := make([]*AreaItemLevel, 0, len(source))
	for _, item := range source {
		if item == nil {
			continue
		}
		out = append(out, new(*item))
	}
	return out
}

func cloneEdAreaItemLevel(source *AreaItemLevel) *AreaItemLevel {
	if source == nil {
		return nil
	}
	return new(*source)
}

func cloneEdCharacterRank(source *CharacterRank) *CharacterRank {
	if source == nil {
		return nil
	}
	return new(*source)
}

func cloneEdCharacterLevels(source []*CharacterLevel) []*CharacterLevel {
	if len(source) == 0 {
		return nil
	}
	out := make([]*CharacterLevel, 0, len(source))
	for _, item := range source {
		if item == nil {
			continue
		}
		out = append(out, new(*item))
	}
	return out
}
