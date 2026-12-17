package provider

import (
	"context"
	"fmt"
	"slices"

	sekaiDB "haruki-cloud/database/sekai"
	sekaiStamp "haruki-cloud/database/sekai/stamp"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/masterdata"
)

type dbStampProvider struct {
	client *sekaiDB.Client
	region renderregion.Value

	// stamps is loaded once per masterdata generation by a shared load
	// detached from the caller; no lock is held while the query runs.
	stamps dbMasterIndex[[]masterdata.Stamp]
}

func (p *dbStampProvider) GetAll(ctx context.Context) ([]masterdata.Stamp, error) {
	stamps, err := p.stamps.get(ctx, "stamps.index", p.loadStamps)
	if err != nil {
		return nil, err
	}
	return slices.Clone(stamps), nil
}

func (p *dbStampProvider) loadStamps(ctx context.Context) ([]masterdata.Stamp, error) {
	items, err := p.client.Stamp.Query().
		Where(sekaiStamp.ServerRegionEQ(p.region.String())).
		All(ctx)
	if err != nil {
		return nil, fmt.Errorf("query stamps: %w", err)
	}
	stamps := make([]masterdata.Stamp, 0, len(items))
	for _, item := range items {
		stamps = append(stamps, masterdata.Stamp{
			ID:              int(item.GameID),
			AssetBundleName: item.AssetbundleName,
			CharacterID:     int(item.CharacterId1),
			CharacterID2:    int(item.CharacterId2),
		})
	}
	return stamps, nil
}
