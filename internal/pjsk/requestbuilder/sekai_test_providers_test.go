package requestbuilder

import (
	sekaidb "haruki-cloud/database/sekai"
	renderregion "haruki-cloud/internal/pjsk/region"
	renderprovider "haruki-cloud/internal/pjsk/render/provider"
)

// sekaiTestProviders registers a database provider over client for every
// region, as the render App does when a Sekai client is configured; character
// and card reads go through these providers, not the raw client.
func sekaiTestProviders(client *sekaidb.Client) map[renderregion.Value]renderprovider.MasterDataProvider {
	regions := []renderregion.Value{renderregion.JP, renderregion.CN, renderregion.TW, renderregion.KR, renderregion.EN}
	providers := make(map[renderregion.Value]renderprovider.MasterDataProvider, len(regions))
	for _, region := range regions {
		providers[region] = renderprovider.NewDatabaseProvider(client, region)
	}
	return providers
}

// sekaiTestRegionSet is the region set over sekaiTestProviders(client) with
// no legacy provider and the default region unset.
func sekaiTestRegionSet(client *sekaidb.Client) renderprovider.RegionSet {
	return renderprovider.NewRegionSet(sekaiTestProviders(client), nil, renderregion.Unknown)
}
