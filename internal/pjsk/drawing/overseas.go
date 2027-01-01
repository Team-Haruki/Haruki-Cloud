package drawing

import (
	"errors"
	"strings"
	"sync"
	"time"

	"haruki-cloud/internal/core/upstream"
	"haruki-cloud/internal/core/urlhost"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/pjsk/drawsite"

	"github.com/go-resty/resty/v2"
)

const (
	// overseasPauseAfter failures in a row, overseas drawing is left alone for
	// overseasPause, so that an unreachable site costs few requests their
	// timeout.
	overseasPauseAfter = 3
	overseasPause      = 30 * time.Second
)

// overseasSite is the second render chain of a client: its own Drawing nodes,
// image store, render index and image hosts. Nothing is shared with the chain
// in China, so no picture of one is ever found through the other.
type overseasSite struct {
	client *HarukiDrawingClient
	hosts  *urlhost.Set

	mu       sync.Mutex
	failures int
	until    time.Time
	now      func() time.Time
}

// SetOverseas lets pictures that may leave China (see package drawsite) be
// drawn by client, whose image store hosts serve. A failure there falls back
// to c. Call it before the first render.
func (c *HarukiDrawingClient) SetOverseas(client *HarukiDrawingClient, hosts *urlhost.Set) {
	if c == nil || client == nil || hosts.Len() == 0 {
		return
	}
	c.overseas = &overseasSite{client: client, hosts: hosts, now: time.Now}
}

// StoreClosedPlatformsApart makes pictures of closed platforms that are drawn
// in China come back as bytes: nothing is looked up in or added to the image
// store there, and the caller stores them elsewhere. Call it before the first
// render.
func (c *HarukiDrawingClient) StoreClosedPlatformsApart() {
	if c != nil {
		c.closedApart = true
	}
}

// inChina returns the client that draws the request of c in China.
func (c *HarukiDrawingClient) inChina() *HarukiDrawingClient {
	if c == nil || !c.closedApart || !drawsite.IsClosedPlatform(c.requestCtx) {
		return c
	}
	clone := *c
	clone.cache, clone.localCache, clone.artifact = nil, nil, nil
	return &clone
}

// WithDialTimeout bounds opening a connection to a Drawing node.
func WithDialTimeout(timeout time.Duration) ClientOption {
	return func(client *resty.Client, _ *HarukiDrawingClient) {
		if client != nil && timeout > 0 {
			client.SetTransport(upstream.NewTunedTransport(upstream.TunedTransportConfig{
				IdleConnTimeout: drawingIdleConnTimeout, DialTimeout: timeout,
			}))
		}
	}
}

func (s *overseasSite) paused() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.now().Before(s.until)
}

func (s *overseasSite) note(failed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !failed {
		s.failures = 0
		return
	}
	if s.failures++; s.failures >= overseasPauseAfter {
		s.failures, s.until = 0, s.now().Add(overseasPause)
	}
}

// atSite runs render with the client of the site the request may use: overseas
// first when it is allowed, and in China otherwise or when that fails. render
// must not keep anything from a failed run.
func (c *HarukiDrawingClient) atSite(endpoint string, body any, render func(*HarukiDrawingClient) (ImageResult, error)) (ImageResult, error) {
	site := c.overseasFor(body)
	if site == nil {
		return render(c.inChina())
	}
	ctx := c.requestCtx
	finish := commandtrace.MeasureOperation(ctx, "drawing.overseas")
	image, err := render(site.client.WithContext(ctx))
	finish()
	if err == nil {
		site.note(false)
		if image.ref != nil {
			image.hosts = site.hosts
		}
		return image, nil
	}
	if errors.Is(err, ErrDrawingDataInsufficient) {
		// An answer about the data; it is the same everywhere.
		site.note(false)
		return image, err
	}
	if !contextLive(ctx) {
		// The caller left; that says nothing about the site.
		return image, err
	}
	site.note(true)
	commandtrace.RecordOperation(ctx, "drawing.overseas_fallback", 0)
	c.logger.WarnContext(ctx, "overseas drawing failed; drawing in China",
		"upstream", "drawing", "upstream_path", endpoint, "error", err)
	return render(c.inChina())
}

// overseasFor returns the overseas site when the picture of body may be drawn
// there now, else nil.
func (c *HarukiDrawingClient) overseasFor(body any) *overseasSite {
	if c == nil || c.overseas == nil || !drawsite.IsOverseas(c.requestCtx) || needsChinaFiles(body) || c.overseas.paused() {
		return nil
	}
	return c.overseas
}

// needsChinaFiles reports whether the picture shows a file that exists only in
// China: the background a player uploaded for the profile.
func needsChinaFiles(body any) bool {
	request, ok := body.(*ProfileRequest)
	return ok && request != nil && request.BgSettings != nil && request.BgSettings.ImgPath != nil &&
		strings.TrimSpace(*request.BgSettings.ImgPath) != ""
}

func (s *overseasSite) close() error {
	if s == nil {
		return nil
	}
	return s.client.Close()
}
