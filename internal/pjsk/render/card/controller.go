package card

import (
	"context"
	"fmt"
	"strings"
	"time"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/pjsk/drawing"
	"haruki-cloud/internal/pjsk/notfound"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/assets"
	"haruki-cloud/internal/pjsk/render/event"
	"haruki-cloud/internal/pjsk/render/masterdata"
	regionsource "haruki-cloud/internal/pjsk/render/source"
	"haruki-cloud/utils/usererror"
)

func NewController(defaultSource DataSource, defaultEventSource event.DataSource, drawingClient *drawing.HarukiDrawingClient, assetHelper *assets.AssetHelper) *Controller {
	if assetHelper == nil {
		assetHelper = assets.NewAssetHelper("", nil)
	}
	controller := &Controller{
		sources:   regionsource.NewRegistry[DataSource](renderregion.JP),
		events:    regionsource.NewRegistry[event.DataSource](renderregion.JP),
		drawing:   drawingClient,
		assets:    assetHelper,
		nicknames: newNicknameTable(defaultNicknames),
	}
	controller.RegisterSource(defaultSource)
	controller.RegisterEventSource(defaultEventSource)
	return controller
}

func (c *Controller) RegisterSource(source DataSource) {
	c.sources.RegisterSource(source)
}

func (c *Controller) RegisterEventSource(source event.DataSource) {
	c.events.RegisterSource(source)
}

// MergeNicknames adds items to the character nicknames card queries
// understand. A nickname that already names another character is kept.
func (c *Controller) MergeNicknames(items map[string]int) {
	if c == nil || len(items) == 0 {
		return
	}
	if c.nicknames == nil {
		c.nicknames = newNicknameTable(defaultNicknames)
	}
	c.nicknames.merge(items)
}

// ReplaceApprovedNicknames sets the character nicknames to the defaults plus
// items, so an alias deleted since the last call stops matching. The
// controller and every clone WithContext made from it see the new set.
func (c *Controller) ReplaceApprovedNicknames(items map[string]int) {
	if c == nil {
		return
	}
	if c.nicknames == nil {
		c.nicknames = newNicknameTable(defaultNicknames)
	}
	c.nicknames.replace(items)
}

// ResolveCharacterNickname returns the character a nickname names in the
// controller's current nickname set: the defaults plus the approved
// character aliases.
func (c *Controller) ResolveCharacterNickname(nickname string) (int, bool) {
	key := normalizeNicknameQuery(nickname)
	if key == "" {
		return 0, false
	}
	characterID, ok := c.nicknameMap()[key]
	return characterID, ok
}

// nicknameMap returns the current character nickname map; callers must not
// modify it.
func (c *Controller) nicknameMap() map[string]int {
	if c == nil {
		return defaultNicknames
	}
	return c.nicknames.load()
}

func (c *Controller) WithContext(ctx context.Context) *Controller {
	if c == nil {
		return nil
	}
	clone := *c
	clone.ctx = ctx
	clone.drawing = c.drawing.WithContext(ctx)
	clone.assets = c.assets.WithContext(ctx)
	clone.sources = regionsource.NewRegistry[DataSource](c.sources.ResolveRegion(renderregion.Unknown))
	for _, source := range c.sources.OrderedSources() {
		if contextual, ok := any(source).(contextualDataSource); ok {
			clone.sources.RegisterSource(contextual.WithContext(ctx))
			continue
		}
		clone.sources.RegisterSource(source)
	}
	clone.events = regionsource.NewRegistry[event.DataSource](c.events.ResolveRegion(renderregion.Unknown))
	for _, source := range c.events.OrderedSources() {
		if contextual, ok := any(source).(contextualEventSource); ok {
			clone.events.RegisterSource(contextual.WithContext(ctx))
			continue
		}
		clone.events.RegisterSource(source)
	}
	return &clone
}

func (c *Controller) BuildCardDetailRequest(query Query) (*drawing.CardDetailRequest, error) {
	region, source, builder, err := c.resolveBuilder(query.Region)
	if err != nil {
		return nil, err
	}
	searcher := NewSearchService(source, NewParser(c.nicknameMap())).WithAllowUnreleased(query.AllowUnreleased)
	card, err := searcher.Search(query.Query)
	if err != nil {
		return nil, fmt.Errorf("failed to search card: %w", err)
	}
	return builder.BuildCardDetailRequest(card, region)
}

func (c *Controller) RenderCardDetail(query Query) ([]byte, error) {
	image, err := c.RenderCardDetailImage(query)
	if err != nil {
		return nil, err
	}
	return image.Bytes(c.ctx)
}

func (c *Controller) RenderCardDetailImage(query Query) (drawing.ImageResult, error) {
	if c.drawing == nil {
		return drawing.ImageResult{}, drawing.ErrNotConfigured
	}
	finishBuild := commandtrace.MeasureOperation(c.ctx, payloadBuildStage)
	req, err := c.BuildCardDetailRequest(query)
	finishBuild()
	if err != nil {
		return drawing.ImageResult{}, err
	}
	return c.drawing.GenerateCardDetailImage(req)
}

func (c *Controller) BuildCardListRequest(query ListRequest) (*drawing.CardListRequest, error) {
	region, _, builder, cards, err := c.resolveCardsForListRequest(query)
	if err != nil {
		return nil, err
	}

	return buildResolvedCardListRequest(query, region, builder, cards)
}

func buildResolvedCardListRequest(query ListRequest, region renderregion.Value, builder *Builder, cards []*masterdata.Card) (*drawing.CardListRequest, error) {
	resolved := make([]*masterdata.Card, 0, len(cards))
	seen := make(map[int]struct{}, len(cards))
	for _, item := range cards {
		if item == nil || item.ID <= 0 {
			continue
		}
		if _, ok := seen[item.ID]; ok {
			continue
		}
		seen[item.ID] = struct{}{}
		resolved = append(resolved, item)
	}
	if len(resolved) == 0 {
		return nil, usererror.Misuse(i18n.M("card.query_required"))
	}
	req, err := builder.buildCardListRequestFromCards(resolved, region)
	if err != nil {
		return nil, err
	}
	markUnreleasedCardList(req.Cards)
	if query.Title != nil {
		req.Title = query.Title
	}
	if query.DetailedProfile != nil {
		req.UserInfo = query.DetailedProfile
	}
	return req, nil
}

func (c *Controller) RenderCardList(query ListRequest) ([]byte, error) {
	image, err := c.RenderCardListImage(query)
	if err != nil {
		return nil, err
	}
	return image.Bytes(c.ctx)
}

func (c *Controller) RenderCardListImage(query ListRequest) (drawing.ImageResult, error) {
	if c.drawing == nil {
		return drawing.ImageResult{}, drawing.ErrNotConfigured
	}
	finishBuild := commandtrace.MeasureOperation(c.ctx, payloadBuildStage)
	req, autoBox, err := c.buildCardListRenderRequest(query)
	finishBuild()
	if err != nil {
		return drawing.ImageResult{}, err
	}
	if autoBox {
		return c.drawing.GenerateCardBoxImage(req.(*drawing.CardBoxRequest))
	}
	return c.drawing.GenerateCardListImage(req.(*drawing.CardListRequest))
}

func (c *Controller) buildCardListRenderRequest(query ListRequest) (any, bool, error) {
	region, _, builder, cards, err := c.resolveCardsForListRequest(query)
	if err != nil {
		return nil, false, err
	}
	if len(cards) >= cardListAutoBoxThreshold {
		req, buildErr := builder.BuildCardBoxRequest(cards, region, nil, false, false, false, true, "")
		if buildErr != nil {
			return nil, false, buildErr
		}
		if query.Title != nil {
			req.Title = query.Title
		}
		return req, true, nil
	}
	req, err := buildResolvedCardListRequest(query, region, builder, cards)
	if err != nil {
		return nil, false, err
	}
	return req, false, nil
}

func (c *Controller) BuildCardBoxRequest(queries []Query) (*drawing.CardBoxRequest, error) {
	if len(queries) == 0 {
		return nil, usererror.Misuse(i18n.M("card.query_required"))
	}
	if (queries[0].ShowBox || queries[0].UnownedOnly || queries[0].GroupBy == CardBoxGroupByTime) && !hasOwnedCardData(queries[0].DetailedProfile) {
		return nil, usererror.Setup(i18n.M("card.box_needs_suite"))
	}

	region, source, builder, err := c.resolveBuilder(queries[0].Region)
	if err != nil {
		return nil, err
	}

	cards, err := c.resolveCardBoxCards(source, region, queries[0])
	if err != nil {
		return nil, err
	}
	useAfterTraining := true
	if queries[0].UseAfterTraining != nil {
		useAfterTraining = *queries[0].UseAfterTraining
	}
	req, err := builder.BuildCardBoxRequest(cards, region, queries[0].DetailedProfile, queries[0].ShowID, queries[0].ShowBox, queries[0].UnownedOnly, useAfterTraining, queries[0].GroupBy)
	if err != nil {
		return nil, err
	}
	req.ShowID = queries[0].ShowID
	req.ShowBox = queries[0].ShowBox
	req.UnownedOnly = queries[0].UnownedOnly
	if queries[0].DetailedProfile != nil {
		profile := *queries[0].DetailedProfile
		profile.UserCards = nil
		req.UserInfo = &profile
	}
	if queries[0].Title != nil {
		req.Title = queries[0].Title
	}
	return req, nil
}

func (c *Controller) resolveCardBoxCards(source DataSource, region renderregion.Value, query Query) ([]*masterdata.Card, error) {
	queryText := strings.TrimSpace(query.Query)
	if queryText == "" {
		cards, err := source.FilterCards(&PjskCardQueryInfo{})
		if err != nil {
			return nil, fmt.Errorf("failed to load cards for card box: %w", err)
		}
		cards = filterVisibleCards(cards, time.Now().UnixMilli())
		if len(cards) == 0 {
			return nil, usererror.New(usererror.CodeNotFound, i18n.M("card.none_released"))
		}
		return cards, nil
	}
	if query.StrictFilterOnly {
		cards, err := c.searchStrictFilterCards(source, queryText, false)
		if err != nil {
			return nil, fmt.Errorf("failed to search card box: %w", err)
		}
		return cards, nil
	}
	searcher := NewSearchService(source, NewParser(c.nicknameMap()))
	cards, err := searcher.SearchList(queryText)
	if err != nil {
		return nil, fmt.Errorf("failed to search card box: %w", err)
	}
	return cards, nil
}

func (c *Controller) RenderCardBox(queries []Query) ([]byte, error) {
	image, err := c.RenderCardBoxImage(queries)
	if err != nil {
		return nil, err
	}
	return image.Bytes(c.ctx)
}

func (c *Controller) RenderCardBoxImage(queries []Query) (drawing.ImageResult, error) {
	if c.drawing == nil {
		return drawing.ImageResult{}, drawing.ErrNotConfigured
	}
	finishBuild := commandtrace.MeasureOperation(c.ctx, payloadBuildStage)
	req, err := c.BuildCardBoxRequest(queries)
	finishBuild()
	if err != nil {
		return drawing.ImageResult{}, err
	}
	return c.drawing.GenerateCardBoxImage(req)
}

func (c *Controller) resolveBuilder(region string) (renderregion.Value, DataSource, *Builder, error) {
	resolved := c.sources.ResolveRegion(renderregion.Normalize(region))
	source, ok := c.sources.SourceForRegion(resolved)
	if !ok {
		return resolved, nil, nil, usererror.Misconfigured(fmt.Errorf("no card data source for region %s", resolved))
	}
	var eventSource event.DataSource
	if resolvedEventSource, ok := c.events.SourceForRegion(resolved); ok {
		eventSource = resolvedEventSource
	}
	return resolved, source, NewBuilder(source, c.translationSource(resolved), eventSource, c.assets), nil
}

func (c *Controller) resolveCardsForListRequest(query ListRequest) (renderregion.Value, DataSource, *Builder, []*masterdata.Card, error) {
	region, source, builder, err := c.resolveBuilder(query.Region)
	if err != nil {
		return region, nil, nil, nil, err
	}

	if len(query.CardIDs) > 0 {
		cards := resolveCardsByID(source, query.CardIDs, query.AllowUnreleased)
		if len(cards) == 0 {
			return region, nil, nil, nil, usererror.Misuse(i18n.M("card.query_required"))
		}
		return region, source, builder, cards, nil
	}

	rawQuery := strings.TrimSpace(query.Query)
	if rawQuery == "" {
		return region, nil, nil, nil, usererror.Misuse(i18n.M("card.query_required"))
	}

	cards, err := c.searchCardsForListRequest(source, rawQuery, query)
	if err != nil {
		return region, nil, nil, nil, fmt.Errorf("failed to search card list: %w", err)
	}
	if len(cards) == 0 {
		return region, nil, nil, nil, notfound.Card(rawQuery)
	}
	return region, source, builder, cards, nil
}

func resolveCardsByID(source DataSource, cardIDs []int, allowUnreleased bool) []*masterdata.Card {
	cards := make([]*masterdata.Card, 0, len(cardIDs))
	seen := make(map[int]struct{}, len(cardIDs))
	now := currentCardVisibilityTime()
	for _, cardID := range cardIDs {
		if cardID <= 0 {
			continue
		}
		if _, ok := seen[cardID]; ok {
			continue
		}
		seen[cardID] = struct{}{}
		card, err := source.GetCardByID(cardID)
		if err != nil || card == nil || (!allowUnreleased && !isCardVisibleAt(card, now)) {
			continue
		}
		cards = append(cards, card)
	}
	return cards
}

func (c *Controller) searchCardsForListRequest(source DataSource, rawQuery string, query ListRequest) ([]*masterdata.Card, error) {
	if query.StrictFilterOnly {
		return c.searchStrictFilterCards(source, rawQuery, query.AllowUnreleased)
	}
	searcher := NewSearchService(source, NewParser(c.nicknameMap())).WithAllowUnreleased(query.AllowUnreleased)
	return searcher.SearchList(rawQuery)
}

func (c *Controller) searchStrictFilterCards(source DataSource, rawQuery string, allowUnreleased bool) ([]*masterdata.Card, error) {
	parser := NewParser(c.nicknameMap())
	info, parseErr := parser.ParseStrictFilter(rawQuery)
	if parseErr != nil {
		return nil, parseErr
	}
	if info == nil || info.Type != QueryTypeFilter {
		return nil, usererror.Unrecognized()
	}
	items, err := source.FilterCards(info)
	if err != nil {
		return nil, err
	}
	if !allowUnreleased {
		items = filterVisibleCards(items, currentCardVisibilityTime())
	}
	if len(items) == 0 {
		return nil, notfound.Card(rawQuery)
	}
	sortCardsByReleaseAndID(items)
	return items, nil
}

func markUnreleasedCardList(cards []drawing.CardBasic) {
	now := currentCardVisibilityTime()
	label := i18n.T("render_card.unreleased")
	for i := range cards {
		releaseAt := cards[i].ReleaseAt
		if releaseAt == nil || *releaseAt <= now {
			continue
		}
		for j := range cards[i].ThumbnailInfo {
			cards[i].ThumbnailInfo[j].CustomText = &label
		}
	}
}

func (c *Controller) translationSource(region renderregion.Value) DataSource {
	if region != renderregion.JP {
		return nil
	}
	if source, ok := c.sources.SourceForRegion(renderregion.CN); ok {
		return source
	}
	return nil
}
