package drawing

import (
	"context"

	"haruki-cloud/internal/core/urlhost"
	"haruki-cloud/internal/observability/commandtrace"
)

// ImageResult is a rendered image: its bytes, or an artifact ref whose bytes
// are read back only when a caller actually needs them.
type ImageResult struct {
	data    []byte
	ref     *ArtifactRef
	fetcher *artifactFetcher
	hosts   *urlhost.Set
}

func ImageBytes(data []byte) ImageResult { return ImageResult{data: data} }

// ImageArtifact wraps a ref without a byte reader: URL emission works, Bytes
// reports ErrArtifactBytesUnavailable.
func ImageArtifact(ref *ArtifactRef) ImageResult { return ImageResult{ref: ref} }

// Ref returns the artifact ref of a result Drawing stored, or nil.
func (r ImageResult) Ref() *ArtifactRef { return r.ref }

// Hosts are the image hosts that serve Ref when it is not in the image store in
// China; nil otherwise.
func (r ImageResult) Hosts() *urlhost.Set { return r.hosts }

func (r ImageResult) Bytes(ctx context.Context) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	finish := commandtrace.MeasureOperation(ctx, "image.result_bytes")
	defer finish()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if r.ref != nil && r.data == nil {
		return r.fetcher.fetch(ctx, r.ref)
	}
	return r.data, nil
}

func (c *RenderCacheClient) RenderImageSharedContext(ctx context.Context, endpoint string, request any, render func(context.Context) ([]byte, error)) (ImageResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if c == nil {
		data, err := render(ctx)
		return ImageBytes(data), err
	}
	policy, key, ok := resolveRenderCachePolicyKey(ctx, endpoint, request)
	if !ok {
		data, err := render(ctx)
		return ImageBytes(data), err
	}
	return c.renderRemoteImageFlight(ctx, endpoint, key, policy, render)
}

func (c *HarukiDrawingClient) cachedPostImage(endpoint string, body any) (ImageResult, error) {
	if c == nil {
		return ImageResult{}, ErrNotConfigured
	}
	return c.atSite(endpoint, body, func(client *HarukiDrawingClient) (ImageResult, error) {
		return client.renderImageWithCacheRequestAndPrepare(endpoint, body, body, nil, func(renderCtx context.Context, prepared any) ([]byte, error) {
			return client.WithContext(renderCtx).postPrepared(endpoint, prepared)
		}, true)
	})
}
