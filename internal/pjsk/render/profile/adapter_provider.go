package profile

import (
	"context"
	"errors"

	"haruki-cloud/internal/pjsk/render/masterdata"
	"haruki-cloud/internal/pjsk/render/provider"
	"haruki-cloud/utils/usererror"
)

// ProviderAdapter bridges provider.MasterDataProvider to profile.DataSource.
type ProviderAdapter struct {
	provider.PjskProviderAdapterBase
}

func NewProviderAdapter(p provider.MasterDataProvider) *ProviderAdapter {
	return &ProviderAdapter{PjskProviderAdapterBase: provider.NewProviderAdapterBase(p)}
}

func (a *ProviderAdapter) WithContext(ctx context.Context) DataSource {
	if a == nil {
		return nil
	}
	return &ProviderAdapter{PjskProviderAdapterBase: a.CloneWithContext(ctx)}
}

// honor.DataSource methods

func (a *ProviderAdapter) GetHonorByID(id int) (*masterdata.Honor, error) {
	return a.P.Honors().GetByID(a.Context(), id)
}

func (a *ProviderAdapter) GetHonorGroupByID(id int) (*masterdata.HonorGroup, error) {
	return a.P.Honors().GetGroupByID(a.Context(), id)
}

func (a *ProviderAdapter) GetBondsHonorByID(id int) (*masterdata.BondsHonor, error) {
	return a.P.Honors().GetBondsHonorByID(a.Context(), id)
}

func (a *ProviderAdapter) GetBondsHonorWordByID(id int) (*masterdata.BondsHonorWord, error) {
	return a.P.Honors().GetBondsHonorWordByID(a.Context(), id)
}

func (a *ProviderAdapter) GetGameCharacterUnitByID(id int) (*masterdata.GameCharacterUnit, bool) {
	return a.P.Honors().GetGameCharacterUnitByID(a.Context(), id)
}

// HonorMasterRows implements renderhonor.MasterRowSource (honor background,
// word and medal rows).
func (a *ProviderAdapter) HonorMasterRows(filename string) (map[int]map[string]any, bool) {
	if a == nil {
		return nil, false
	}
	return provider.LoadMasterRows(a.Context(), a.P, filename)
}

// profile-specific methods

func (a *ProviderAdapter) GetPlayerFrameByID(id int) (*masterdata.PlayerFrame, error) {
	return a.P.PlayerFrames().GetByID(a.Context(), id)
}

func (a *ProviderAdapter) GetPlayerFrameGroupByID(id int) (*masterdata.PlayerFrameGroup, error) {
	return a.P.PlayerFrames().GetGroupByID(a.Context(), id)
}

func (a *ProviderAdapter) GetCardByID(id int) (*masterdata.Card, error) {
	return a.P.Cards().GetByID(a.Context(), id)
}

func (a *ProviderAdapter) GetEventIDByHonorID(honorID int) int {
	return a.P.Honors().GetEventIDByHonorID(a.Context(), honorID)
}

func (a *ProviderAdapter) GetPlayerFramePartsByGroupID(groupID int) (map[int]int, error) {
	return a.P.PlayerFrames().GetPartsByGroupID(a.Context(), groupID)
}

// CustomProfileSource methods

// CustomProfileMasterRows serves a whole master table (customProfile*,
// omikujis, story and honor layer rows) through the provider's row store:
// the database first, then the provider's configured local masterdata.
func (a *ProviderAdapter) CustomProfileMasterRows(filename string) (map[int]map[string]any, bool) {
	if a == nil {
		return nil, false
	}
	return provider.LoadMasterRows(a.Context(), a.P, filename)
}

func (a *ProviderAdapter) GetStamps() ([]masterdata.Stamp, error) {
	if a == nil || a.P == nil || a.P.Stamps() == nil {
		return nil, usererror.Misconfigured(errors.New("stamp masterdata provider is not configured"))
	}
	return a.P.Stamps().GetAll(a.Context())
}

func (a *ProviderAdapter) GetEventByID(id int) (*masterdata.Event, error) {
	if a == nil || a.P == nil || a.P.Events() == nil {
		return nil, errors.New("event masterdata provider is not configured")
	}
	return a.P.Events().GetByID(a.Context(), id)
}

var _ CustomProfileSource = (*ProviderAdapter)(nil)
