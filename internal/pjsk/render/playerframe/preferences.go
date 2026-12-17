package playerframe

import (
	"context"
	"path"
	"strings"
	"sync"
	"time"

	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/utils/logger"

	"golang.org/x/sync/singleflight"
)

// Preferences resolves an account's decoration after its real server and UID
// have been established. It must never key preferences by the requesting QQ.
type Preferences interface {
	Lookup(context.Context, renderregion.Value, string) *drawing.PlayerFramePaths
}

type frameClient interface {
	GetSponsorFrameContext(context.Context, string, string) (*sekaiapi.SponsorFrame, error)
}

type preferenceEntry struct {
	frame   *sekaiapi.SponsorFrame
	expires time.Time
}

// PreferencesConfig sets how long Toolbox sponsor-frame answers are reused.
// Zero or negative fields select the defaults.
type PreferencesConfig struct {
	// CacheTTL keeps a selected frame; it bounds how long a change, unlink,
	// ban or ownership transfer takes to reach images.
	CacheTTL time.Duration
	// NotFoundTTL keeps an answer without a frame (most accounts).
	NotFoundTTL time.Duration
}

const (
	// DefaultPreferenceCacheTTL is short because a cached frame keeps
	// rendering on the account's images after a ban, unlink or transfer.
	DefaultPreferenceCacheTTL = time.Minute
	// DefaultPreferenceNotFoundTTL stays below DefaultPreferenceCacheTTL so
	// a newly selected frame shows up sooner than a removed one disappears.
	DefaultPreferenceNotFoundTTL = 30 * time.Second
	// preferenceErrorTTL keeps a failed lookup (transport error, timeout,
	// unexpected answer) only briefly, so an outage costs one timeout per
	// account and window rather than one per render, and recovery is quick.
	preferenceErrorTTL = 10 * time.Second
	// preferenceLookupTimeout bounds one Toolbox lookup; renders fall back to
	// the operator/game frame when it expires.
	preferenceLookupTimeout   = 1500 * time.Millisecond
	preferenceCacheMaxEntries = 2048
)

// ToolboxPreferences bounds both latency and memory. Concurrent lookups of one
// account share a single Toolbox request; outages fall back to the existing
// operator/game frame, never fail rendering.
type ToolboxPreferences struct {
	client      frameClient
	ttl         time.Duration
	notFoundTTL time.Duration
	errorTTL    time.Duration
	now         func() time.Time
	lookups     singleflight.Group
	mu          sync.Mutex
	cache       map[string]preferenceEntry
}

func NewToolboxPreferences(client frameClient) *ToolboxPreferences {
	return NewToolboxPreferencesWithConfig(client, PreferencesConfig{})
}

func NewToolboxPreferencesWithConfig(client frameClient, cfg PreferencesConfig) *ToolboxPreferences {
	if cfg.CacheTTL <= 0 {
		cfg.CacheTTL = DefaultPreferenceCacheTTL
	}
	if cfg.NotFoundTTL <= 0 {
		cfg.NotFoundTTL = DefaultPreferenceNotFoundTTL
	}
	return &ToolboxPreferences{
		client:      client,
		ttl:         cfg.CacheTTL,
		notFoundTTL: cfg.NotFoundTTL,
		errorTTL:    min(preferenceErrorTTL, cfg.NotFoundTTL),
		now:         time.Now,
		cache:       make(map[string]preferenceEntry),
	}
}

// Lookup returns the account's selected sponsor frame. The Toolbox request
// is traced as toolbox.frame (the caller's wait, shared or not); cached
// answers record toolbox.frame_cache_hit.
func (p *ToolboxPreferences) Lookup(ctx context.Context, region renderregion.Value, uid string) *drawing.PlayerFramePaths {
	if p == nil || p.client == nil || uid == "" {
		return nil
	}
	key := overrideKey(region, uid)
	p.mu.Lock()
	entry, exists := p.cache[key]
	p.mu.Unlock()
	if exists && p.now().Before(entry.expires) {
		commandtrace.RecordOperation(ctx, "toolbox.frame_cache_hit", 0)
		return preferencePaths(entry.frame)
	}
	finish := commandtrace.MeasureOperation(ctx, "toolbox.frame")
	defer finish()
	// The shared lookup keeps only logging attributes: one waiter giving up
	// must not cancel it for the others. preferenceLookupTimeout bounds it.
	base := logger.DetachedContext(ctx)
	result := p.lookups.DoChan(key, func() (any, error) {
		return p.fetch(base, key, region, uid), nil
	})
	select {
	case <-ctx.Done():
		commandtrace.RecordOperation(ctx, "toolbox.frame_wait_canceled", 0)
		return nil
	case res := <-result:
		if res.Shared {
			commandtrace.RecordOperation(ctx, "toolbox.frame_shared", 0)
		}
		frame, _ := res.Val.(*sekaiapi.SponsorFrame)
		return preferencePaths(frame)
	}
}

// fetch asks Toolbox once and caches the answer: a frame for ttl, no frame
// for notFoundTTL, a failure for errorTTL.
func (p *ToolboxPreferences) fetch(base context.Context, key string, region renderregion.Value, uid string) *sekaiapi.SponsorFrame {
	requestCtx, cancel := context.WithTimeout(base, preferenceLookupTimeout)
	defer cancel()
	frame, err := p.client.GetSponsorFrameContext(requestCtx, region.String(), uid)
	ttl := p.notFoundTTL
	switch {
	case err != nil:
		frame, ttl = nil, p.errorTTL
	case frame != nil:
		// Store a value copy only. Each returned Drawing model is independent.
		frame, ttl = new(*frame), p.ttl
	}
	now := p.now()
	p.mu.Lock()
	if len(p.cache) >= preferenceCacheMaxEntries {
		for k, e := range p.cache {
			if !now.Before(e.expires) {
				delete(p.cache, k)
			}
		}
		for k := range p.cache {
			if len(p.cache) < preferenceCacheMaxEntries {
				break
			}
			delete(p.cache, k)
		}
	}
	p.cache[key] = preferenceEntry{frame: frame, expires: now.Add(ttl)}
	p.mu.Unlock()
	return frame
}

func preferenceParts(p sekaiapi.SponsorFrameParts) (drawing.PlayerFrameParts, bool) {
	for _, value := range []string{p.Base, p.CenterTop, p.LeftTop, p.RightTop, p.LeftBottom, p.RightBottom} {
		if !strings.HasPrefix(value, "static_images/custom_frames/") || path.Clean(value) != value ||
			strings.ContainsAny(value, "\\\x00\r\n") || !strings.HasSuffix(value, ".png") {
			return drawing.PlayerFrameParts{}, false
		}
	}
	return drawing.PlayerFrameParts{Base: p.Base, CenterTop: p.CenterTop, LeftTop: p.LeftTop, RightTop: p.RightTop, LeftBottom: p.LeftBottom, RightBottom: p.RightBottom}, true
}

func preferencePaths(frame *sekaiapi.SponsorFrame) *drawing.PlayerFramePaths {
	if frame == nil {
		return nil
	}
	h, ok := preferenceParts(frame.Horizontal)
	if !ok {
		return nil
	}
	v, ok := preferenceParts(frame.Vertical)
	if !ok {
		return nil
	}
	return &drawing.PlayerFramePaths{FrameType: "single", Base: h.Base, CenterTop: h.CenterTop, LeftTop: h.LeftTop, RightTop: h.RightTop,
		LeftBottom: h.LeftBottom, RightBottom: h.RightBottom, Horizontal: &h, Vertical: &v}
}

func ResolvePreferredAccount(ctx context.Context, preferences Preferences, source Source, overrides Overrides, region renderregion.Value, userID string, frames []UserFrame) *drawing.PlayerFramePaths {
	if preferences != nil {
		if selected := preferences.Lookup(ctx, region, userID); selected != nil {
			return selected
		}
	}
	return ResolveAccount(source, overrides, region, userID, frames)
}
