package handler

import (
	"strconv"
	"strings"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/accountdata"
	pjskalias "haruki-cloud/internal/pjsk/alias"
	"haruki-cloud/internal/pjsk/drawing"
	"haruki-cloud/internal/pjsk/parser"
	rendermisc "haruki-cloud/internal/pjsk/render/misc"
	renderprovider "haruki-cloud/internal/pjsk/render/provider"
	"haruki-cloud/internal/pjsk/requestbuilder"
	"haruki-cloud/utils/usererror"
)

type miscBirthdayParams struct {
	Cid           int    `json:"cid,omitempty"`
	UpcomingIndex int    `json:"upcoming_index,omitempty"`
	Query         string `json:"query,omitempty"`
}

func (sekaiHandlers) MiscBirthdayHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "misc/birthday",
		Commands: []string{
			"/pjsk chara birthday", "/角色生日", "/生日", "/查生日",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			params, err := buildMiscBirthdayParams(ctx.GetArgs())
			if err != nil {
				return nil, err
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleMisc, "misc-birthday", params), nil
		},
	}, func(fs *commandFamilies) *miscFamily { return fs.misc }, (*miscFamily).executeMisc)
}

func buildMiscBirthdayParams(args string) (miscBirthdayParams, error) {
	args = strings.TrimSpace(args)
	if args == "" {
		return miscBirthdayParams{UpcomingIndex: 1}, nil
	}

	if index, err := strconv.Atoi(args); err == nil {
		if index <= 0 || index > 26 {
			return miscBirthdayParams{}, usererror.Invalid(i18n.M("misc.birthday.index_range", i18n.Data{"Max": 26}))
		}
		return miscBirthdayParams{UpcomingIndex: index}, nil
	}
	return miscBirthdayParams{Query: args}, nil
}

func (sekaiHandlers) ProfileHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "profile",
		Commands: []string{
			"/个人中心", "/profile", "/个人信息", "/个人资料",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			p, err := resolveUserQueryParams(ctx)
			if err != nil {
				return nil, err
			}
			p.ProfileVertical, _ = extractProfileVerticalArg(ctx.GetArgs())
			return makeCommandRequestWithParams(ctx, parser.ModuleProfile, accountdata.ProfileModeRender, p), nil
		},
	}, func(fs *commandFamilies) *profileFamily { return fs.profile }, (*profileFamily).executeProfile)
}

// miscDeps are the dependencies of the misc family.
type miscDeps struct {
	// misc renders the character birthday image.
	misc *rendermisc.Controller
	// masterdata is the master data by region the birthday cards and
	// characters are read from.
	masterdata renderprovider.RegionSet
	// aliases resolves character aliases of a birthday query; nil skips the
	// alias lookup.
	aliases *pjskalias.Service
}

// miscFamily executes the misc commands (character birthdays).
type miscFamily struct {
	misc       *rendermisc.Controller
	masterdata renderprovider.RegionSet
	aliases    *pjskalias.Service
}

func newMiscFamily(deps miscDeps) *miscFamily {
	return &miscFamily{misc: deps.misc, masterdata: deps.masterdata, aliases: deps.aliases}
}

func (f *miscFamily) executeMisc(rc *RequestContext) (message onebot11.Message, err error) {
	miscCtrl := f.misc.WithContext(rc.Ctx)
	var data drawing.ImageResult
	switch rc.Cmd.Mode {
	case "misc-birthday":
		finishBuild := measurePayloadBuild(rc.Ctx)
		req, resolveErr := requestbuilder.BuildMiscBirthdayRequest(rc.Ctx, toRequestBuilderCommandInput(rc.Cmd), requestbuilder.MiscBirthdayDeps{
			Providers: f.masterdata,
			Aliases:   f.aliases,
			Assets:    rc.Assets(),
		})
		finishBuild()
		if resolveErr != nil {
			return nil, resolveErr
		}
		data, err = miscCtrl.RenderCharaBirthdayImage(*req)
	default:
		return nil, unsupportedModeError("misc", rc.Cmd.Mode)
	}
	if err != nil {
		return nil, err
	}
	return rc.RenderedImageMessage(data)
}
