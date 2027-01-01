package handler

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"haruki-cloud/internal/core/urlhost"
	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/drawing"
	"haruki-cloud/internal/pjsk/drawsite"
	"haruki-cloud/internal/pjsk/render/assets"
	"haruki-cloud/utils/usererror"
)

// imageStore stores image bytes and returns their public URL (the image
// cache client).
type imageStore interface {
	StoreAndGetURL(ctx context.Context, data []byte, group string) (string, error)
}

// imageOutput turns rendered images, image bytes and asset paths into image
// messages.
type imageOutput struct {
	// configured is false for an unconfigured runtime (nil App): asset
	// images then fail as "image storage is not configured" and rendered
	// refs are never resolved to a host URL.
	configured bool
	// store is the image cache; hasStore reports whether one is configured.
	store    imageStore
	hasStore bool
	// closedPlatformStore replaces store for requests of closed platforms when
	// storesClosedApart is set, also while it is a nil client whose calls fail:
	// those pictures must not end up in store, which keeps them longer.
	closedPlatformStore imageStore
	storesClosedApart   bool
	// imageHosts serve the image cache, assetHosts the static assets.
	imageHosts *urlhost.Set
	assetHosts *urlhost.Set
	// overseasAssetHosts serve the static assets to requests whose pictures are
	// drawn overseas (nil or empty: assetHosts serve them too).
	overseasAssetHosts *urlhost.Set
	// assetReader is the shared asset reader (nil: read through the
	// request's asset helper).
	assetReader *assets.AssetReader
}

// RenderedImageMessage emits a rendered image: an artifact ref (including a
// store-ref whose row Cloud recorded) as a public image-cache URL (preferring
// the writer node), anything else (including a drawing_artifact.no_store_paths
// render without store-ref) as bytes stored in the image cache and sent as a
// URL. Never inline: a bot v2 response is one Noise message
// capped at 65535 bytes, far below a rendered image as base64.
func (rc *RequestContext) RenderedImageMessage(image drawing.ImageResult) (onebot11.Message, error) {
	return rc.svc().images.renderedImageMessage(rc.Ctx, image)
}

// RenderedImageMessage is RequestContext.RenderedImageMessage for a route
// outside the command registry (the birthday monitor push).
func (rt *Runtime) RenderedImageMessage(ctx context.Context, image drawing.ImageResult) (onebot11.Message, error) {
	return rt.svc().images.renderedImageMessage(ctx, image)
}

// ImageMessage is a convenience method to store image bytes and return an image message.
func (rc *RequestContext) ImageMessage(data []byte) (onebot11.Message, error) {
	return rc.svc().images.imageMessage(rc.Ctx, data, BotModulePJSK)
}

func (o *imageOutput) renderedImageMessage(ctx context.Context, image drawing.ImageResult) (onebot11.Message, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if ref := image.Ref(); ref != nil && o.configured {
		finishURL := commandtrace.MeasureOperation(ctx, "image.result_url")
		hosts := image.Hosts()
		if hosts == nil {
			hosts = o.imageHosts
		}
		url, ok := hosts.URL(ref.NodeName, ref.EscapedCDNPath())
		if ok {
			message := onebot11.Message{onebot11.Image(url, "")}
			finishURL()
			return message, nil
		}
		finishURL()
	}
	data, err := image.Bytes(ctx)
	if err != nil {
		return nil, err
	}
	return o.imageMessage(ctx, data, BotModulePJSK)
}

// canSendRendered reports whether renderedImageMessage can send image
// without inlining its bytes: an image cache is configured, or image is an
// artifact ref and image hosts are configured. Text-fallback renders (help,
// MySekai convert recipes) inline the bytes otherwise.
func (o *imageOutput) canSendRendered(image drawing.ImageResult) bool {
	return o.hasStore || (image.Ref() != nil && o.imageHosts.Len() > 0)
}

// imageMessage stores img in the image cache and returns its URL as an
// image message.
func (o *imageOutput) imageMessage(ctx context.Context, img []byte, group string) (onebot11.Message, error) {
	tStore := time.Now()
	store := o.store
	if o.storesClosedApart && drawsite.IsClosedPlatform(ctx) {
		store = o.closedPlatformStore
	}
	url, err := store.StoreAndGetURL(ctx, img, group)
	recordCommandStage(ctx, "image.store", time.Since(tStore))
	if err != nil {
		return nil, err
	}
	return onebot11.Message{onebot11.Image(url, "")}, nil
}

// assetImageMessage sends the asset at path: a URL as is, a public asset
// host URL when asset hosts are configured, else the asset bytes stored in
// the image cache. requestAssets is the request-bound asset helper
// (RequestContext.Assets).
func (o *imageOutput) assetImageMessage(ctx context.Context, path string, requestAssets *assets.AssetHelper, group string) (onebot11.Message, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, usererror.Wrap(usererror.CodeUnavailable, i18n.M("upstream.render.asset_missing"), errors.New("asset path is empty"))
	}
	if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
		return onebot11.Message{onebot11.Image(path, "")}, nil
	}
	if !o.configured {
		return nil, usererror.Misconfigured(errors.New("image storage is not configured"))
	}
	// With public asset hosts configured, send a direct URL built by the one
	// Drawing-path -> URL rule instead of relaying the bytes.
	if hosts := o.assetHostsFor(ctx); hosts.Len() > 0 {
		url, err := assets.PublicAssetURL(hosts.Base(""), path)
		if err != nil {
			return nil, err
		}
		return onebot11.Message{onebot11.Image(url, "")}, nil
	}
	startedAt := time.Now()
	data, err := o.readAssetBytes(ctx, requestAssets, path)
	recordCommandStage(ctx, "asset.read", time.Since(startedAt))
	if err != nil {
		return nil, err
	}
	return o.imageMessage(ctx, data, group)
}

func (o *imageOutput) assetHostsFor(ctx context.Context) *urlhost.Set {
	if o.overseasAssetHosts.Len() > 0 && drawsite.IsOverseas(ctx) {
		return o.overseasAssetHosts
	}
	return o.assetHosts
}

// readAssetBytes reads one asset through the shared AssetReader, or through
// the request-bound asset helper without one. Without a store, an absolute
// path (a probe already resolved it on local disk) is read directly, exactly
// as before the reader existed.
func (o *imageOutput) readAssetBytes(ctx context.Context, requestAssets *assets.AssetHelper, path string) ([]byte, error) {
	reader := assets.ReaderOr(o.assetReader, requestAssets)
	if !reader.UsesStore() && filepath.IsAbs(path) {
		return os.ReadFile(path)
	}
	data, _, err := reader.ReadFirst(ctx, path)
	return data, err
}

// inlineImageMessage sends the bytes themselves (base64://). Only the help
// fallback without an image cache (dev setups) uses it: a bot v2 response is
// one Noise message capped at 65535 bytes.
func inlineImageMessage(ctx context.Context, data []byte) onebot11.Message {
	finish := commandtrace.MeasureOperation(ctx, "image.inline")
	defer finish()
	return onebot11.Message{onebot11.Image("base64://"+base64.StdEncoding.EncodeToString(data), "")}
}
