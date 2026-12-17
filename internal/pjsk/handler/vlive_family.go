package handler

import (
	"errors"
	"strings"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/parser"
	"haruki-cloud/internal/pjsk/render/vlive"
	"haruki-cloud/utils/usererror"
)

func (sekaiHandlers) LiveHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path:     "vlive",
		Commands: []string{"/pjsk live", "/虚拟live", "/pjsk vlive", "/vlive"},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			return makeCommandRequest(ctx, parser.ModuleVLive, "vlive-list"), nil
		},
	}, func(fs *commandFamilies) *vliveFamily { return fs.vlive }, (*vliveFamily).executeVLive)
}

// vliveDeps are the dependencies of the Virtual Live family.
type vliveDeps struct {
	// vlive renders the Virtual Live list and solo Live details; nil when
	// the Sekai client is not configured.
	vlive *vlive.Controller
}

// vliveFamily executes the Virtual Live commands.
type vliveFamily struct {
	vlive *vlive.Controller
}

func newVLiveFamily(deps vliveDeps) *vliveFamily {
	return &vliveFamily{vlive: deps.vlive}
}

func (f *vliveFamily) executeVLive(rc *RequestContext) (onebot11.Message, error) {
	if f.vlive == nil {
		return nil, usererror.Misconfigured(errors.New("vlive service unavailable: sekai client not configured"))
	}
	timeZone := rc.svc().prefs.requesterTimeZone(rc.Ctx, rc.Platform, rc.PlatformUserID)
	if vlive.IsDetailQuery(rc.Cmd.Query) {
		return f.executeVLiveDetail(rc, timeZone)
	}
	query := vlive.ListQuery{
		Region:   rc.Cmd.Region,
		TimeZone: timeZone,
	}
	mergeParams(rc.Cmd.Params, &query)
	data, err := f.vlive.WithContext(rc.Ctx).RenderListImage(query)
	if err != nil {
		if errors.Is(err, vlive.ErrNoLives) {
			return onebot11.Message{onebot11.Text(i18n.T("vlive.none"))}, nil
		}
		return nil, err
	}
	return rc.RenderedImageMessage(data)
}

func (f *vliveFamily) executeVLiveDetail(rc *RequestContext, timeZone string) (onebot11.Message, error) {
	query := vlive.DetailQuery{
		Region:   rc.Cmd.Region,
		TimeZone: timeZone,
		Query:    strings.TrimSpace(rc.Cmd.Query),
	}
	data, err := f.vlive.WithContext(rc.Ctx).RenderDetailImage(query)
	switch {
	case errors.Is(err, vlive.ErrNoSoloLives):
		return onebot11.Message{onebot11.Text(i18n.T("vlive.solo.none", i18n.Data{"Region": i18n.RegionLabel(regionWithDefault(rc.Cmd.Region))}))}, nil
	case errors.Is(err, vlive.ErrSoloLiveNotFound):
		return nil, usererror.New(usererror.CodeNotFound, i18n.M("vlive.solo.not_found", i18n.Data{"UserQuery": i18n.EchoQuery(query.Query)}))
	case err != nil:
		return nil, err
	}
	return rc.RenderedImageMessage(data)
}
