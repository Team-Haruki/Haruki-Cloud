package provider

import (
	"context"
	json "haruki-cloud/internal/jsonutil"
	"slices"
	"strings"

	"haruki-cloud/database/sekai/challengelivehighscorereward"
	"haruki-cloud/database/sekai/resourceboxe"
)

func (p *dbEducationProvider) GetChallengeRewardsByCharacter(ctx context.Context, charID int) []*ChallengeReward {
	if charID <= 0 {
		return nil
	}
	p.init()
	byChar, err := p.rewards.get(ctx, "education.challenge_reward_index", p.loadChallengeRewards)
	if err != nil {
		return nil
	}
	return cloneEdChallengeRewards(byChar[charID])
}

func (p *dbEducationProvider) loadChallengeRewards(ctx context.Context) (map[int][]*ChallengeReward, error) {
	items, err := p.client.Challengelivehighscorereward.Query().
		Where(challengelivehighscorereward.ServerRegionEQ(p.region.String())).
		All(ctx)
	if err != nil {
		return nil, err
	}
	byChar := make(map[int][]*ChallengeReward)
	for _, item := range items {
		reward := &ChallengeReward{
			ID:            int(item.GameID),
			CharacterID:   int(item.CharacterID),
			HighScore:     int(item.HighScore),
			ResourceBoxID: int(item.ResourceBoxID),
		}
		byChar[reward.CharacterID] = append(byChar[reward.CharacterID], reward)
	}
	return byChar, nil
}

func (p *dbEducationProvider) GetResourceBoxByPurpose(ctx context.Context, purpose string, id int) *ResourceBox {
	if id <= 0 {
		return nil
	}
	if !p.ensureResourceBoxesLoaded(ctx) {
		return nil
	}

	p.boxMu.RLock()
	defer p.boxMu.RUnlock()

	if strings.TrimSpace(purpose) == "" {
		return cloneEdResourceBox(p.boxByID[id])
	}
	if purposeMap, ok := p.boxByPurpose[purpose]; ok {
		return cloneEdResourceBox(purposeMap[id])
	}
	return nil
}

func (p *dbEducationProvider) GetResourceBoxesByPurpose(ctx context.Context, purpose string) []*ResourceBox {
	if !p.ensureResourceBoxesLoaded(ctx) {
		return nil
	}

	p.boxMu.RLock()
	defer p.boxMu.RUnlock()

	if strings.TrimSpace(purpose) == "" {
		items := make([]*ResourceBox, 0, len(p.boxByID))
		for _, item := range p.boxByID {
			items = append(items, cloneEdResourceBox(item))
		}
		return items
	}

	purposeMap, ok := p.boxByPurpose[purpose]
	if !ok {
		return nil
	}
	items := make([]*ResourceBox, 0, len(purposeMap))
	for _, item := range purposeMap {
		items = append(items, cloneEdResourceBox(item))
	}
	return items
}

// ensureResourceBoxesLoaded reports whether the resource box index is
// loaded, filling it when it is not. A fill whose rows a reset made stale
// is discarded and run again.
func (p *dbEducationProvider) ensureResourceBoxesLoaded(ctx context.Context) bool {
	p.init()
	for attempt := 0; ; attempt++ {
		p.boxMu.RLock()
		loaded := p.boxesLoaded
		p.boxMu.RUnlock()
		if loaded {
			return true
		}
		if cacheFillRetryErr(ctx, attempt) != nil {
			return false
		}
		if err := p.fill.Do(ctx, "resourceBoxes", p.loadResourceBoxes); err != nil {
			return false
		}
	}
}

// loadResourceBoxes is one fill of the resource box index. The queries and
// the local merge run without the mutex; the index is published only when
// no reset happened meanwhile, and otherwise the fill stores nothing.
func (p *dbEducationProvider) loadResourceBoxes(ctx context.Context) error {
	p.boxMu.RLock()
	loaded, generation := p.boxesLoaded, p.boxGeneration
	p.boxMu.RUnlock()
	if loaded {
		return nil
	}

	items, err := p.client.Resourceboxe.Query().
		Where(resourceboxe.ServerRegionEQ(p.region.String())).
		All(ctx)
	if err != nil {
		return err
	}
	byID := make(map[int]*ResourceBox, len(items))
	byPurpose := make(map[string]map[int]*ResourceBox)
	for _, item := range items {
		box := &ResourceBox{
			ID:                 int(item.GameID),
			ResourceBoxPurpose: item.ResourceBoxPurpose,
			ResourceBoxType:    item.ResourceBoxType,
			Description:        item.Description,
		}
		if len(item.Details) > 0 {
			var details []ResourceBoxDetail
			if err := json.Unmarshal(item.Details, &details); err != nil {
				continue
			}
			box.Details = details
		}
		byID[box.ID] = box
		if _, ok := byPurpose[box.ResourceBoxPurpose]; !ok {
			byPurpose[box.ResourceBoxPurpose] = make(map[int]*ResourceBox)
		}
		byPurpose[box.ResourceBoxPurpose][box.ID] = box
	}
	if err := supplementResourceBoxDetailsFromDB(ctx, p.client, p.region.String(), byPurpose); err != nil {
		return err
	}
	supplementResourceBoxDetailsFromStore(p.store, byPurpose)
	p.mergeLocalResourceBoxes(ctx, byID, byPurpose)

	p.boxMu.Lock()
	defer p.boxMu.Unlock()
	if generation != p.boxGeneration || p.boxesLoaded {
		return nil
	}
	p.boxByID = byID
	p.boxByPurpose = byPurpose
	p.boxesLoaded = true
	return nil
}

// mergeLocalResourceBoxes adds the local store's boxes that the database
// does not have to byID and byPurpose.
func (p *dbEducationProvider) mergeLocalResourceBoxes(ctx context.Context, byID map[int]*ResourceBox, byPurpose map[string]map[int]*ResourceBox) {
	if p.store == nil || !p.store.Configured() {
		return
	}
	local := &localEducationProvider{store: p.store}
	for _, item := range local.GetResourceBoxesByPurpose(ctx, "") {
		if item == nil || item.ID <= 0 {
			continue
		}
		if _, ok := byID[item.ID]; ok {
			continue
		}
		box := cloneEdResourceBox(item)
		byID[box.ID] = box
		if _, ok := byPurpose[box.ResourceBoxPurpose]; !ok {
			byPurpose[box.ResourceBoxPurpose] = make(map[int]*ResourceBox)
		}
		byPurpose[box.ResourceBoxPurpose][box.ID] = box
	}
}

func cloneEdChallengeRewards(source []*ChallengeReward) []*ChallengeReward {
	if len(source) == 0 {
		return nil
	}
	out := make([]*ChallengeReward, 0, len(source))
	for _, item := range source {
		if item == nil {
			continue
		}
		out = append(out, new(*item))
	}
	return out
}

func cloneEdResourceBox(source *ResourceBox) *ResourceBox {
	if source == nil {
		return nil
	}
	c := *source
	c.Details = slices.Clone(source.Details)
	return &c
}
