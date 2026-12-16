package provider

import (
	"context"

	"haruki-cloud/internal/pjsk/render/masterdata"
)

// CardProvider exposes card-related masterdata queries.
type CardProvider interface {
	GetByID(ctx context.Context, id int) (*masterdata.Card, error)
	GetByCharacterAndSeq(ctx context.Context, characterID, seq int) (*masterdata.Card, error)
	// Filter returns cards the caller owns; their CardParameters may be
	// shared with the provider cache and must be treated as read-only.
	Filter(ctx context.Context, filter *CardFilter) ([]*masterdata.Card, error)
	GetSupplyType(ctx context.Context, card *masterdata.Card) string
	GetGachaByCardID(ctx context.Context, cardID int) (*masterdata.Gacha, error)
	GetCostume3dsByCardID(ctx context.Context, cardID int) ([]*masterdata.Costume3d, error)
	GetUnitByCardID(ctx context.Context, cardID int) (string, error)
}

// CardFilter describes filtering criteria for card queries.
// Individual fields are optional; zero-value fields are ignored.
type CardFilter struct {
	CharacterID int
	Unit        string
	MainUnit    string
	SupportUnit string
	Rarity      string
	Attr        string
	SkillType   string
	SkillIDs    []int
	SupplyType  string
	Year        int
	EventID     int
	Limit       int
}

func cardMatchesUnitFilter(filter *CardFilter, mainUnit, supportUnit string) bool {
	if filter == nil {
		return false
	}
	if filter.Unit == "" && filter.MainUnit == "" && filter.SupportUnit == "" {
		return true
	}

	mainUnit = cardNormalizeUnit(mainUnit)
	supportUnit = cardNormalizeSupportUnit(supportUnit)

	if filter.Unit != "" && filter.Unit != mainUnit && filter.Unit != supportUnit {
		return false
	}
	if filter.MainUnit != "" && filter.MainUnit != mainUnit {
		return false
	}
	if filter.SupportUnit != "" && filter.SupportUnit != supportUnit {
		return false
	}
	return true
}
