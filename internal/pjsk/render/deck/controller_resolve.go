package deck

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"haruki-cloud/internal/pjsk/drawing"
	"haruki-cloud/internal/pjsk/eventutil"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/assets"
	"haruki-cloud/internal/pjsk/render/common"
	"haruki-cloud/internal/pjsk/render/masterdata"
	"haruki-cloud/utils/usererror"
)

func (c *Controller) resolveProfile(region renderregion.Value, override *drawing.DetailedProfileCardRequest, source string) *drawing.DetailedProfileCardRequest {
	if override != nil {
		return sanitizeDeckProfile(new(*override))
	}
	if c.snapshot != nil {
		if profile := c.snapshot.DetailedProfile(region); profile != nil {
			return sanitizeDeckProfile(profile)
		}
	}
	return sanitizeDeckProfile(&drawing.DetailedProfileCardRequest{
		ID:              "1",
		Region:          strings.ToUpper(region.String()),
		Nickname:        "Unknown",
		Source:          source,
		UpdateTime:      time.Now().UnixMilli(),
		IsHideUID:       true,
		LeaderImagePath: "",
		HasFrame:        false,
	})
}

func sanitizeDeckProfile(profile *drawing.DetailedProfileCardRequest) *drawing.DetailedProfileCardRequest {
	if profile == nil {
		return nil
	}
	cloned := *profile
	cloned.Source = ""
	cloned.Mode = nil
	cloned.Rank = common.CloneIntPtr(profile.Rank)
	return &cloned
}

func (c *Controller) resolveMusicMeta(region renderregion.Value) []byte {
	payload, _ := c.resolveMusicMetaWithDigest(region)
	return payload
}

// resolveMusicMetaWithDigest returns the region's music metas and, when the
// loader provides it, their SHA-256 digest; the snapshot fallback has none.
func (c *Controller) resolveMusicMetaWithDigest(region renderregion.Value) ([]byte, string) {
	if c != nil && c.metaLoader != nil {
		if source, ok := c.metaLoader.(MusicMetaDigestSource); ok {
			if payload, digest := source.GetWithDigest(region.String()); len(payload) > 0 {
				return payload, digest
			}
		} else if payload := c.metaLoader.Get(region.String()); len(payload) > 0 {
			return payload, ""
		}
	}
	if c != nil && c.snapshot != nil {
		return c.snapshot.MusicMetaBytes(), ""
	}
	return nil, ""
}

func (c *Controller) resolveUserDataFilePath() string {
	if c == nil || c.snapshot == nil {
		return ""
	}
	return c.snapshot.RawFilePath()
}

func (c *Controller) resolveMusicMetaFilePath() string {
	if c == nil || c.snapshot == nil {
		return ""
	}
	return c.snapshot.MusicMetaPath()
}

// pickCurrentOrNextEventID is the event a deck request that names none
// uses. Deck uses eventutil.WindowRankingOpen: once an event's ranking is
// aggregated a deck for it is no longer useful, so the next event is chosen.
func (c *Controller) pickCurrentOrNextEventID(region renderregion.Value) int {
	_, eventSource, ok := c.resolveEventSource(region)
	if !ok {
		return 0
	}
	event, ok := eventutil.SelectCurrentOrNext(eventSource.GetEvents(), time.Now().UnixMilli(), eventutil.WindowRankingOpen, masterdata.EventTiming)
	if !ok {
		return 0
	}
	return event.ID
}

func (c *Controller) resolveCardSource(requested renderregion.Value) (renderregion.Value, CardSource, error) {
	if c == nil || c.cardSources == nil {
		return renderregion.WithDefault(requested), nil, usererror.Misconfigured(errors.New("deck card source is not configured"))
	}
	normalized := renderregion.Normalize(requested.String())
	if !normalized.IsZero() {
		source, ok := c.cardSources.SourceForRegion(normalized)
		if !ok {
			return normalized, nil, usererror.Misconfigured(fmt.Errorf("no deck card source for region %s", normalized))
		}
		return normalized, source, nil
	}
	source, ok := c.cardSources.SourceForRegion(renderregion.Unknown)
	if !ok {
		return c.cardSources.ResolveRegion(renderregion.Unknown), nil, usererror.Misconfigured(errors.New("deck card source is not configured"))
	}
	return renderregion.WithDefault(source.DefaultRegion()), source, nil
}

func (c *Controller) resolveEventSource(requested renderregion.Value) (renderregion.Value, EventSource, bool) {
	if c == nil || c.eventSources == nil {
		return renderregion.WithDefault(requested), nil, false
	}
	normalized := renderregion.Normalize(requested.String())
	if !normalized.IsZero() {
		source, ok := c.eventSources.SourceForRegion(normalized)
		return normalized, source, ok
	}
	source, ok := c.eventSources.SourceForRegion(renderregion.Unknown)
	if !ok {
		return c.eventSources.ResolveRegion(renderregion.Unknown), nil, false
	}
	return renderregion.WithDefault(source.DefaultRegion()), source, true
}

func (c *Controller) resolveEventBannerPath(assetBundleName string, region renderregion.Value) string {
	if c == nil || c.assets == nil || strings.TrimSpace(assetBundleName) == "" {
		return ""
	}
	return assets.ResolveEventBannerPath(c.assets, region.String(), assetBundleName)
}
