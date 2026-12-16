package sk

import (
	"haruki-cloud/internal/i18n"
	"haruki-cloud/utils/usererror"

	"haruki-cloud/internal/pjsk/drawing"
	"haruki-cloud/internal/pjsk/render/common"
)

func (c *Controller) BuildWinRateRequest(req drawing.WinRateRequest) (*drawing.WinRateRequest, error) {
	if len(req.TeamInfo) == 0 {
		return nil, usererror.Misuse(i18n.M("sk.winrate.teams_required"))
	}
	return &req, nil
}

func (c *Controller) RenderWinRateImage(req drawing.WinRateRequest) (drawing.ImageResult, error) {
	if c == nil {
		return drawing.ImageResult{}, drawing.ErrNotConfigured
	}
	return common.RenderImage(c.contextOrBackground(), c.drawing, c.BuildWinRateRequest, req, c.drawing.GenerateSKWinRateImage)
}
