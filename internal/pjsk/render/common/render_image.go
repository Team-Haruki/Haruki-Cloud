package common

import (
	"context"

	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/pjsk/drawing"
)

// PayloadBuildStage is the trace operation that times payload building
// before a render reaches Drawing.
const PayloadBuildStage = "payload.build"

// RenderImage is the shared controller render path: it rejects a missing
// drawing client with drawing.ErrNotConfigured, builds the payload for query
// under the PayloadBuildStage trace operation, and hands the payload to the
// drawing entry point. Pass method values, for example
//
//	common.RenderImage(c.ctx, c.drawing, c.BuildGachaListRequest, query, c.drawing.GenerateGachaListImage)
func RenderImage[Q, R any](
	ctx context.Context,
	client *drawing.HarukiDrawingClient,
	build func(Q) (R, error),
	query Q,
	draw func(R) (drawing.ImageResult, error),
) (drawing.ImageResult, error) {
	if client == nil {
		return drawing.ImageResult{}, drawing.ErrNotConfigured
	}
	finishBuild := commandtrace.MeasureOperation(ctx, PayloadBuildStage)
	payload, err := build(query)
	finishBuild()
	if err != nil {
		return drawing.ImageResult{}, err
	}
	return draw(payload)
}
