package sk

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/pjsk/drawing"
	"haruki-cloud/internal/pjsk/eventutil"
	renderregion "haruki-cloud/internal/pjsk/region"
	renderassets "haruki-cloud/internal/pjsk/render/assets"
	"haruki-cloud/internal/pjsk/render/common"
	"haruki-cloud/internal/pjsk/render/masterdata"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/utils/usererror"
)

type cheerfulEventSource interface {
	EventSource
	GetCheerfulTeams(eventID int) ([]masterdata.CheerfulTeam, error)
}

type winRateProvider interface {
	fetchWinRate(context.Context, *masterdata.Event) (*winRateForecast, error)
}

func (c *Controller) BuildWinRateRequest(req drawing.WinRateRequest) (*drawing.WinRateRequest, error) {
	if req.Region != "" && renderregion.Normalize(req.Region) != renderregion.JP {
		return nil, usererror.Invalid(i18n.M("common.param.region_invalid"))
	}
	if len(req.TeamInfo) > 0 {
		if len(req.TeamInfo) != 2 {
			return nil, usererror.Misuse(i18n.M("sk.winrate.teams_required"))
		}
		return &req, nil
	}
	source, ok := c.eventSourceForRegion("jp").(cheerfulEventSource)
	if !ok {
		return nil, usererror.Misconfigured(errors.New("JP cheerful event source unavailable"))
	}
	now := time.Now().UnixMilli()
	event, found := eventutil.SelectCurrentOrNext(source.GetEvents(), now, eventutil.WindowRankingOpen, masterdata.EventTiming)
	if !found {
		return nil, winRateUnavailable(errors.New("JP events unavailable"))
	}
	if event.EventType != string(sekaiapi.EventTypeCheerfulCarnival) || !eventutil.IsRankingOpen(event.StartAt, event.AggregateAt, now) {
		return nil, usererror.New(usererror.CodeNotFound, i18n.M("sk.winrate.inactive"))
	}
	teams, err := source.GetCheerfulTeams(event.ID)
	if err != nil {
		return nil, winRateUnavailable(err)
	}
	if len(teams) != 2 || teams[0].ID == teams[1].ID {
		return nil, winRateUnavailable(fmt.Errorf("invalid cheerful teams for event %d", event.ID))
	}
	provider, ok := c.forecast.(winRateProvider)
	if !ok {
		return nil, usererror.Misconfigured(errors.New("win rate provider unavailable"))
	}
	forecast, err := provider.fetchWinRate(c.contextOrBackground(), event)
	if err != nil {
		return nil, winRateUnavailable(err)
	}
	return c.winRatePayload(event, teams, forecast)
}

func winRateUnavailable(err error) error {
	return usererror.Wrap(usererror.CodeUnavailable, i18n.M("sk.predict.not_ready"), err)
}

func (c *Controller) winRatePayload(event *masterdata.Event, teams []masterdata.CheerfulTeam, forecast *winRateForecast) (*drawing.WinRateRequest, error) {
	banner := c.resolveEventBannerPath(event.AssetBundleName, renderregion.JP)
	req := &drawing.WinRateRequest{
		EventID:          event.ID,
		EventName:        event.Name,
		Region:           "jp",
		EventStartAt:     event.StartAt,
		EventAggregateAt: event.AggregateAt,
		UpdatedAt:        forecast.Timestamp,
		BannerImgPath:    &banner,
	}
	for _, team := range teams {
		rate := forecast.Rates[team.ID]
		if rate == nil || team.EventID != event.ID || strings.TrimSpace(team.Name) == "" || team.AssetBundleName == "" || event.AssetBundleName == "" {
			return nil, winRateUnavailable(fmt.Errorf("missing cheerful data for team %d", team.ID))
		}
		icon := renderassets.ResolveRegionAssetPath(c.assets, "jp", filepath.Join("event", event.AssetBundleName, "team_image", team.AssetBundleName+".png"))
		req.TeamInfo = append(req.TeamInfo, drawing.TeamInfo{
			TeamID:       team.ID,
			TeamName:     team.Name,
			TeamIconPath: &icon,
			WinRate:      *rate,
			IsRecruiting: forecast.Status[team.ID] == "recruite",
		})
	}
	return req, nil
}

func (c *Controller) RenderWinRateImage(req drawing.WinRateRequest) (drawing.ImageResult, error) {
	if c == nil {
		return drawing.ImageResult{}, drawing.ErrNotConfigured
	}
	return common.RenderImage(c.contextOrBackground(), c.drawing, c.BuildWinRateRequest, req, c.drawing.GenerateSKWinRateImage)
}
