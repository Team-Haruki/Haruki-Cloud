package handler

import (
	"context"
	"errors"

	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/drawing"
	rendermysekai "haruki-cloud/internal/pjsk/render/mysekai"
	"haruki-cloud/internal/pjsk/render/profile"
	"haruki-cloud/internal/pjsk/render/provider"
	"haruki-cloud/internal/pjsk/render/snapshot"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
)

// mysekaiPayloadResolver is the MySekai payload provider as the MySekai
// family uses it: it resolves the raw MySekai payload of a selected account.
type mysekaiPayloadResolver interface {
	Resolve(ctx context.Context, selector snapshot.Selector, preferGlobalDefault bool) ([]byte, error)
}

// mysekaiDeps are the dependencies of the MySekai family.
type mysekaiDeps struct {
	// mysekai renders every MySekai view; nil replies that the MySekai
	// service is unavailable.
	mysekai *rendermysekai.Controller
	// profiles gates the profile prefetch of the MySekai render context; it
	// is only checked for nil.
	profiles *profile.Controller
	// payloads resolves raw MySekai payloads; hasPayloads reports whether a
	// provider is configured (the field is nil otherwise).
	payloads    mysekaiPayloadResolver
	hasPayloads bool
	// masterdata is the per-region master-data lookup; it serves the shop's
	// resource boxes.
	masterdata provider.RegionSet
	// drawing renders the convert recipes and the Suite info panel.
	drawing *drawing.HarukiDrawingClient
	// sekaiAPI downloads MySekai photos and samples the housing competition.
	sekaiAPI *sekaiapi.HarukiSekaiAPIClient
}

// mysekaiFamily executes the MySekai commands and the info panel; the two
// dispatch into each other (the MySekai info panel modes run as MySekai
// commands, and the info panel registry entry hands them to executeMysekai).
type mysekaiFamily struct {
	mysekai    *rendermysekai.Controller
	data       *mysekaiData
	masterdata provider.RegionSet
	drawing    *drawing.HarukiDrawingClient
	sekaiAPI   *sekaiapi.HarukiSekaiAPIClient
}

// mysekaiData resolves the MySekai render context of a request: the target
// account, its snapshot or raw MySekai payload and its profile card. Only the
// MySekai family uses it.
type mysekaiData struct {
	mysekai     *rendermysekai.Controller
	profiles    *profile.Controller
	payloads    mysekaiPayloadResolver
	hasPayloads bool
}

func newMysekaiFamily(deps mysekaiDeps) *mysekaiFamily {
	return &mysekaiFamily{
		mysekai: deps.mysekai,
		data: &mysekaiData{
			mysekai:     deps.mysekai,
			profiles:    deps.profiles,
			payloads:    deps.payloads,
			hasPayloads: deps.hasPayloads,
		},
		masterdata: deps.masterdata,
		drawing:    deps.drawing,
		sekaiAPI:   deps.sekaiAPI,
	}
}

// ErrMySekaiMapRenderUnavailable is returned by Runtime.RenderMySekaiMap when
// no MySekai renderer or no image hosting (image cache or image hosts) is
// configured.
var ErrMySekaiMapRenderUnavailable = errors.New("mysekai map render unavailable: mysekai renderer or image hosting is not configured")

// RenderMySekaiMap renders the MySekai map of a raw MySekai payload (the
// birthday monitor push) with highlightMaterialIDs outlined, as a rendered
// image message. It returns ErrMySekaiMapRenderUnavailable when the runtime
// cannot render or host the image.
func (rt *Runtime) RenderMySekaiMap(ctx context.Context, region string, payload []byte, highlightMaterialIDs []int) (onebot11.Message, error) {
	if rt == nil || rt.families == nil || rt.families.mysekai == nil || rt.families.mysekai.mysekai == nil {
		return nil, ErrMySekaiMapRenderUnavailable
	}
	images := rt.svc().images
	if !images.hasStore && images.imageHosts.Len() == 0 {
		return nil, ErrMySekaiMapRenderUnavailable
	}
	data, err := rt.families.mysekai.mysekai.WithContext(ctx).WithMySekaiData(payload).RenderMapImage(rendermysekai.MapQuery{
		Region:               region,
		HighlightMaterialIDs: highlightMaterialIDs,
	})
	if err != nil {
		return nil, err
	}
	return images.renderedImageMessage(ctx, data)
}
