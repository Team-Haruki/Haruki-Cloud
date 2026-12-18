package event

import (
	"errors"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/pjsk/drawing"
	"haruki-cloud/internal/pjsk/render/assets"
	"haruki-cloud/internal/pjsk/render/common"
	"haruki-cloud/internal/pjsk/render/provider"
	"haruki-cloud/utils/usererror"
)

func NewBuilder(source DataSource, assetHelper *assets.AssetHelper) *Builder {
	return &Builder{
		source: source,
		assets: assetHelper,
	}
}

func (b *Builder) BuildEventDetailRequest(query DetailQuery) (*drawing.EventDetailRequest, error) {
	if query.EventID == 0 {
		return nil, usererror.Misuse(i18n.M("event.query_required"))
	}

	eventInfo, err := b.source.GetEventByID(query.EventID)
	if err != nil {
		return nil, err
	}
	region := query.Region
	if region.IsZero() {
		region = b.source.DefaultRegion()
	}

	cards, err := b.source.GetEventCards(eventInfo.ID)
	if err != nil {
		if !isMissingEventCardsError(err) {
			return nil, err
		}
		cards = nil
	}
	cardThumbs := make([]drawing.CardFullThumbnailRequest, 0, len(cards))
	for _, card := range cards {
		cardThumbs = append(cardThumbs, common.BuildCardThumbnail(b.assets, card, region, common.ThumbnailOptions{AfterTraining: false}))
	}

	info, err := b.buildEventInfo(eventInfo)
	if err != nil {
		return nil, err
	}

	return &drawing.EventDetailRequest{
		Region:      region.String(),
		EventInfo:   info,
		EventAssets: b.buildEventAssets(eventInfo, info, region),
		EventCards:  cardThumbs,
	}, nil
}

func isMissingEventCardsError(err error) bool {
	return errors.Is(err, provider.ErrEventCardsNotFound)
}

func (b *Builder) BuildEventListRequest(query ListQuery) (*drawing.EventListRequest, error) {
	events := b.filterEvents(query)
	if len(events) == 0 {
		return nil, usererror.New(usererror.CodeNotFound, i18n.M("event.no_match"))
	}

	region := query.Region
	if region.IsZero() {
		region = b.source.DefaultRegion()
	}

	tasks := make([]func(*assets.AssetHelper), 0, len(events)*2)
	for _, eventInfo := range events {
		tasks = append(tasks, func(helper *assets.AssetHelper) {
			assets.ResolveEventListBannerPath(helper, region.String(), eventInfo.AssetBundleName)
		})
		cards, err := b.source.GetEventCards(eventInfo.ID)
		if err != nil {
			continue
		}
		for _, card := range cards[:min(6, len(cards))] {
			tasks = append(tasks, func(helper *assets.AssetHelper) {
				common.BuildCardThumbnail(helper, card, region, common.ThumbnailOptions{AfterTraining: false})
			})
		}
	}
	if err := b.assets.Prefetch(tasks); err != nil {
		return nil, err
	}
	briefs := make([]drawing.EventBrief, 0, len(events))
	for _, eventInfo := range events {
		brief, err := b.buildEventBrief(eventInfo, region)
		if err != nil {
			return nil, err
		}
		briefs = append(briefs, brief)
	}

	return &drawing.EventListRequest{
		EventInfo: briefs,
	}, nil
}
