package provider

import (
	"context"
	"fmt"
	"strings"

	sekaiDB "haruki-cloud/database/sekai"
	"haruki-cloud/database/sekai/gamecharacter"
	"haruki-cloud/internal/pjsk/render/assets"
)

// deriveBirthdayAssetsForGroup finds the character a birthday honor group
// names and derives its background and frame. The character list is loaded
// once per masterdata generation by a shared detached load; a failed load is
// not cached, so the next call retries it. Derived assets are memoized for
// the generation they were derived in.
func (p *dbHonorProvider) deriveBirthdayAssetsForGroup(ctx context.Context, groupID int, groupName string) (honorBirthdayAssets, bool) {
	p.init()
	p.birthdayMu.RLock()
	cached, ok := p.birthdayByGroup[groupID]
	generation := p.birthdayGeneration
	p.birthdayMu.RUnlock()
	if ok {
		return cached, true
	}

	characters, err := p.birthdayChars.get(ctx, "honors.birthday_character_index", p.loadBirthdayCharacters)
	if err != nil {
		return honorBirthdayAssets{}, false
	}
	for _, row := range characters {
		gameID := int(row.GameID)
		if gameID <= 0 {
			continue
		}
		if !honorBirthdayGroupMatchesCharacter(groupName, row) {
			continue
		}
		suffix := fmt.Sprintf("01_%02d", gameID)
		derived := honorBirthdayAssets{
			background: "honor_bg_birthday_" + suffix,
			frame:      "honor_frame_birthday_" + suffix,
		}
		p.birthdayMu.Lock()
		if generation == p.birthdayGeneration {
			p.birthdayByGroup[groupID] = derived
		}
		p.birthdayMu.Unlock()
		return derived, true
	}
	return honorBirthdayAssets{}, false
}

func (p *dbHonorProvider) loadBirthdayCharacters(ctx context.Context) ([]*sekaiDB.Gamecharacter, error) {
	return p.client.Gamecharacter.Query().
		Where(gamecharacter.ServerRegionEQ(p.region.String())).
		All(ctx)
}

func honorBirthdayGroupMatchesCharacter(groupName string, row *sekaiDB.Gamecharacter) bool {
	if row == nil {
		return false
	}
	name := strings.TrimSpace(groupName)
	if name == "" {
		return false
	}
	candidates := []string{
		strings.TrimSpace(row.FirstName),
		strings.TrimSpace(row.GivenName),
		strings.TrimSpace(row.FirstName + row.GivenName),
		strings.TrimSpace(row.FirstNameEnglish),
		strings.TrimSpace(row.GivenNameEnglish),
		strings.TrimSpace(row.FirstNameEnglish + row.GivenNameEnglish),
	}
	for _, candidate := range candidates {
		if candidate != "" && strings.Contains(name, candidate) {
			return true
		}
	}
	if nickname, ok := assets.CharacterIDToNickname[int(row.GameID)]; ok && nickname != "" {
		if strings.Contains(strings.ToLower(name), strings.ToLower(strings.TrimSpace(nickname))) {
			return true
		}
	}
	return false
}
