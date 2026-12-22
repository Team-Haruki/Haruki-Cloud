package handler

import (
	"errors"
	"strings"

	"haruki-cloud/internal/onebot11"
	rendermysekai "haruki-cloud/internal/pjsk/render/mysekai"
	"haruki-cloud/utils/usererror"
)

func (f *mysekaiFamily) executeMysekaiHousingSK(rc *RequestContext, region string) (onebot11.Message, error) {
	if rc == nil || f.mysekai == nil {
		return nil, usererror.Misconfigured(errors.New("mysekai service unavailable: mysekai controller is not configured"))
	}
	if f.sekaiAPI == nil {
		return nil, usererror.Misconfigured(errors.New("sekai api client is not configured"))
	}

	query := rendermysekai.HousingCompetitionLineQuery{Region: region}
	mergeParams(rc.Cmd.Params, &query)
	if strings.TrimSpace(query.Region) == "" {
		query.Region = regionWithDefault(region)
	}

	apiClient := f.sekaiAPI.WithContext(rc.Ctx)
	controller := f.mysekai.WithContext(rc.Ctx)
	result, err := controller.BuildHousingCompetitionLine(rc.Ctx, apiClient, query)
	if err != nil {
		return nil, err
	}
	lineImage, err := controller.RenderHousingCompetitionLineImage(result)
	if err != nil {
		return nil, err
	}
	return rc.RenderedImageMessage(lineImage)
}
