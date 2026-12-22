package handler

import (
	"strings"

	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/parser"
	rendermysekai "haruki-cloud/internal/pjsk/render/mysekai"
)

const mySekaiConvertRecipeCommand = "mysekai-convert-recipes"

func (sekaiHandlers) MysekaiConvertRecipesHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "mysekai/convert-recipes",
		Commands: []string{
			"/烤森合成表", "/烤森转换器", "/mysekai合成表", "/mysekai convert",
		},
		ParseUIDArg: new(false),
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			query := rendermysekai.ConvertRecipeQuery{Query: strings.Join(strings.Fields(ctx.GetArgs()), " ")}
			return makeCommandRequestWithParams(ctx, parser.ModuleMysekai, mySekaiConvertRecipeCommand, query), nil
		},
	}, func(fs *commandFamilies) *mysekaiFamily { return fs.mysekai }, (*mysekaiFamily).executeMysekai)
}

func (f *mysekaiFamily) executeMysekaiConvertRecipes(rc *RequestContext, region string) (onebot11.Message, error) {
	query := rendermysekai.ConvertRecipeQuery{}
	mergeParams(rc.Cmd.Params, &query)
	query.Region = regionWithDefault(region)
	finishBuild := measurePayloadBuild(rc.Ctx)
	payload, err := f.mysekai.WithContext(rc.Ctx).BuildConvertRecipeRequest(query)
	finishBuild()
	if err != nil {
		return nil, err
	}
	if f.drawing == nil {
		return onebot11.Message{onebot11.Text(payload.Text)}, nil
	}
	image, err := f.drawing.WithContext(rc.Ctx).GenerateMysekaiConvertRecipesImage(payload)
	if err != nil {
		return onebot11.Message{onebot11.Text(payload.Text)}, nil
	}
	if rc.svc().images.canSendRendered(image) {
		return mysekaiRenderedImageResult(rc, image, nil)
	}
	data, err := image.Bytes(rc.Ctx)
	if err != nil {
		return onebot11.Message{onebot11.Text(payload.Text)}, nil
	}
	return inlineImageMessage(rc.Ctx, data), nil
}
