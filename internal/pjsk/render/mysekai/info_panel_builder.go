package mysekai

import (
	"fmt"

	"haruki-cloud/internal/pjsk/drawing"
	"haruki-cloud/internal/pjsk/render/common"
)

// BuildInfoPanelRequest builds the standalone info panel for MySekai data: the
// profile card every MySekai render carries, with only the MySekai source — or,
// with IncludeSuite, both sources as the shop and talk-list renders show them.
func (c *Controller) BuildInfoPanelRequest(query InfoPanelQuery) (*drawing.ProfileCardRequest, error) {
	c = c.withRegion(query.Region)
	merged, region, err := c.prepareSnapshot(query.Region)
	if err != nil {
		return nil, err
	}
	profile := c.mysekaiProfileCard(region, merged, query.Profile, query.IncludeSuite)
	if profile == nil {
		return nil, fmt.Errorf("mysekai info panel requires profile data")
	}
	return profile, nil
}

func (c *Controller) RenderInfoPanelImage(query InfoPanelQuery) (drawing.ImageResult, error) {
	if c == nil {
		return drawing.ImageResult{}, drawing.ErrNotConfigured
	}
	return common.RenderImage(c.requestCtx, c.drawing, c.BuildInfoPanelRequest, query, c.drawing.GenerateInfoPanelImage)
}
