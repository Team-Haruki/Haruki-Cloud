package costume

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/assets"
	regionsource "haruki-cloud/internal/pjsk/render/source"
	"haruki-cloud/utils/logger"
	"haruki-cloud/utils/usererror"
)

type Controller struct {
	sources   *regionsource.Registry[DataSource]
	drawing   *drawing.HarukiDrawingClient
	assets    *assets.AssetHelper
	preview3D *Preview3DService
	ctx       context.Context
}

var costumePartOrder = []string{"body", "head", "hair"}
var costumePreview3DLogger = logger.NewLoggerFromGlobal("Costume3DPreview")

func NewController(defaultSource DataSource, drawingClient *drawing.HarukiDrawingClient, assetHelper *assets.AssetHelper) *Controller {
	if assetHelper == nil {
		assetHelper = assets.NewAssetHelper("", nil)
	}
	controller := &Controller{
		sources: regionsource.NewRegistry[DataSource](renderregion.JP),
		drawing: drawingClient,
		assets:  assetHelper,
	}
	controller.RegisterSource(defaultSource)
	return controller
}

func (c *Controller) RegisterSource(source DataSource) {
	if c == nil {
		return
	}
	c.sources.RegisterSource(source)
}

// Set3DPreviewConfig installs the 3D preview service. Static captures are
// published through cfg.StaticStore (the static slot); the asset primary root
// is no longer used to derive an output directory (E1). An explicit
// StaticOutputDir is deprecated but still honoured, and warns.
func (c *Controller) Set3DPreviewConfig(cfg Preview3DConfig) {
	if c == nil {
		return
	}
	if dir := strings.TrimSpace(cfg.StaticOutputDir); dir != "" {
		costumePreview3DLogger.Warn("preview_3d.static_output_dir is deprecated; configure storage.static instead",
			"static_store_enabled", preview3DStoreEnabled(cfg.StaticStore))
	}
	c.preview3D = NewPreview3DService(cfg)
}

func (c *Controller) WithContext(ctx context.Context) *Controller {
	if c == nil {
		return nil
	}
	clone := *c
	clone.drawing = c.drawing.WithContext(ctx)
	clone.assets = c.assets.WithContext(ctx)
	clone.preview3D = c.preview3D
	clone.ctx = ctx
	clone.sources = regionsource.BindContext(c.sources, ctx)
	return &clone
}

// contextOrBackground returns the request context WithContext bound. A
// controller that was never bound is serving work outside a request
// (startup, warmups, tests), which runs detached.
func (c *Controller) contextOrBackground() context.Context {
	if c != nil && c.ctx != nil {
		return c.ctx
	}
	return context.Background()
}

func (c *Controller) resolveSource(regionText string) (renderregion.Value, DataSource, error) {
	if c == nil {
		return renderregion.Unknown, nil, usererror.Misconfigured(errors.New("costume controller is not configured"))
	}
	region := c.sources.ResolveRegion(renderregion.Normalize(regionText))
	source, ok := c.sources.SourceForRegion(region)
	if !ok || source == nil {
		return region, nil, fmt.Errorf("costume source is not configured for region %s", region)
	}
	return region, source, nil
}
