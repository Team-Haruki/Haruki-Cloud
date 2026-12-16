package profile

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	json "haruki-cloud/internal/jsonutil"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/assets"
	"haruki-cloud/internal/pjsk/render/common"
	renderhonor "haruki-cloud/internal/pjsk/render/honor"
	"haruki-cloud/internal/pjsk/render/masterdata"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/utils/usererror"
)

// CustomProfileSource is what custom profile card resource resolution reads
// from a region's data source on top of DataSource: whole master rows with
// the game JSON key names, the stamp table and events by ID. ProviderAdapter
// implements it.
type CustomProfileSource interface {
	DataSource
	CustomProfileMasterRows(filename string) (map[int]map[string]any, bool)
	GetStamps() ([]masterdata.Stamp, error)
	GetEventByID(id int) (*masterdata.Event, error)
}

// BuildCustomProfileResources resolves the master rows, asset paths and honor
// requests a custom profile card references, for the Drawing payload. Every
// row comes from the data source registered for region (its database first,
// then the provider's configured local masterdata store); a region without a
// source is an error, the rows of another region are never served in its
// place.
func (c *Controller) BuildCustomProfileResources(region renderregion.Value, card sekaiapi.UserCustomProfileCard, resp *sekaiapi.GetAnotherProfileResponse) (drawing.CustomProfileResources, error) {
	if c == nil {
		return nil, usererror.Misconfigured(errors.New("profile controller is not configured"))
	}
	return c.newCustomProfileBuilder(region).build(card, resp)
}

// RenderCustomProfileCardImage renders card with the resources
// BuildCustomProfileResources returned.
func (c *Controller) RenderCustomProfileCardImage(region string, card sekaiapi.UserCustomProfileCard, resp *sekaiapi.GetAnotherProfileResponse, resources drawing.CustomProfileResources) (drawing.ImageResult, error) {
	if c == nil || c.drawing == nil {
		return drawing.ImageResult{}, drawing.ErrNotConfigured
	}
	return c.drawing.GenerateCustomProfileCardImage(drawing.NewCustomProfileCardRenderRequest(region, card, resp, resources))
}

type customProfileBuilder struct {
	ctx    context.Context
	region renderregion.Value
	assets *assets.AssetHelper
	reader *assets.AssetReader
	source CustomProfileSource
}

func (c *Controller) newCustomProfileBuilder(region renderregion.Value) customProfileBuilder {
	b := customProfileBuilder{
		ctx:    c.contextOrBackground(),
		region: renderregion.WithDefault(renderregion.Normalize(region.String())),
		assets: c.assets,
		reader: c.assetReader,
	}
	if c.sources != nil {
		if src, ok := c.sources.SourceForRegion(b.region); ok {
			if custom, ok := any(src).(CustomProfileSource); ok {
				b.source = custom
			}
		}
	}
	return b
}

// requireSource returns the region's source, or an error when the region has
// none.
func (b customProfileBuilder) requireSource() (CustomProfileSource, error) {
	if b.source == nil {
		return nil, fmt.Errorf("custom profile masterdata is not available for region %s", b.region)
	}
	return b.source, nil
}

func (b customProfileBuilder) build(card sekaiapi.UserCustomProfileCard, resp *sekaiapi.GetAnotherProfileResponse) (drawing.CustomProfileResources, error) {
	resources := drawing.CustomProfileResources{}
	resources["charaRankIconPathMap"] = customProfileCharaRankIconPathMap(b.assets)
	collector := newCustomProfileResourceCollector(card, resp)

	if err := b.collectMasterResources(collector, resources); err != nil {
		return nil, err
	}
	if err := b.collectStampResources(collector, resources); err != nil {
		return nil, err
	}
	if err := b.collectCardResources(collector, resources); err != nil {
		return nil, err
	}
	if err := b.collectStoryFavoriteResources(collector, resources); err != nil {
		return nil, err
	}
	if err := b.collectHonorResources(collector, resources); err != nil {
		return nil, err
	}
	b.collectHonorLayerResources(collector, resources)

	return resources, nil
}

func customProfileCharaRankIconPathMap(helper *assets.AssetHelper) map[string]string {
	result := make(map[string]string, len(assets.CharacterIDToNickname))
	for id, nickname := range assets.CharacterIDToNickname {
		result[strconv.Itoa(id)] = assets.ResolveAssetPath(helper, assets.StaticImagesDir, filepath.Join("chara_icon", nickname+".png"))
	}
	return result
}

type customProfileResourceCollector struct {
	textColorIDs      map[int]struct{}
	textFontIDs       map[int]struct{}
	shapeIDs          map[int]struct{}
	playerInfoIDs     map[int]struct{}
	generalBgIDs      map[int]struct{}
	storyBgIDs        map[int]struct{}
	standMemberIDs    map[int]struct{}
	collectionIDs     map[int]struct{}
	collectionTargets map[int]map[int]struct{}
	otherIDs          map[int]struct{}
	stampIDs          map[int]struct{}
	characterIconIDs  map[int]struct{}
	materialIDs       map[int]struct{}
	userInterfaceIDs  map[int]struct{}
	cardIDs           map[int]struct{}
	honorQueries      map[string]renderhonor.Query
	honorBgIDs        map[int]struct{}
	honorWordIDs      map[int]struct{}
	profileHonors     map[string]renderhonor.Query
	bondsHonorQueries map[string]renderhonor.Query
	storyFavorites    []sekaiapi.UserStoryFavorite
}

func newCustomProfileResourceCollector(card sekaiapi.UserCustomProfileCard, resp *sekaiapi.GetAnotherProfileResponse) customProfileResourceCollector {
	c := newEmptyCustomProfileResourceCollector()
	collectCustomProfileElementIDs(&c, card)
	fcApLevels := customProfileHonorFcApLevels(resp)
	collectCustomProfileResponseResources(&c, resp, fcApLevels)
	collectCustomProfileCardHonors(&c, card, resp, fcApLevels)
	if _, ok := c.playerInfoIDs[14]; ok && resp != nil {
		c.storyFavorites = append(c.storyFavorites, resp.UserStoryFavorites...)
	}
	return c
}

func newEmptyCustomProfileResourceCollector() customProfileResourceCollector {
	return customProfileResourceCollector{
		textColorIDs:      make(map[int]struct{}),
		textFontIDs:       make(map[int]struct{}),
		shapeIDs:          make(map[int]struct{}),
		playerInfoIDs:     make(map[int]struct{}),
		generalBgIDs:      make(map[int]struct{}),
		storyBgIDs:        make(map[int]struct{}),
		standMemberIDs:    make(map[int]struct{}),
		collectionIDs:     make(map[int]struct{}),
		collectionTargets: make(map[int]map[int]struct{}),
		otherIDs:          make(map[int]struct{}),
		stampIDs:          make(map[int]struct{}),
		characterIconIDs:  make(map[int]struct{}),
		materialIDs:       make(map[int]struct{}),
		userInterfaceIDs:  make(map[int]struct{}),
		cardIDs:           make(map[int]struct{}),
		honorQueries:      make(map[string]renderhonor.Query),
		honorBgIDs:        make(map[int]struct{}),
		honorWordIDs:      make(map[int]struct{}),
		profileHonors:     make(map[string]renderhonor.Query),
		bondsHonorQueries: make(map[string]renderhonor.Query),
	}
}

func collectCustomProfileElementIDs(c *customProfileResourceCollector, card sekaiapi.UserCustomProfileCard) {
	data := card.CustomProfileCard
	for _, item := range data.Generals {
		addID(c.playerInfoIDs, item.PlayerInfoResourceID)
	}
	for _, item := range data.GeneralBackgrounds {
		addID(c.generalBgIDs, item.ID)
	}
	for _, item := range data.StoryBackgrounds {
		addID(c.storyBgIDs, item.ID)
	}
	for _, item := range data.StandMembers {
		addID(c.standMemberIDs, item.ID)
	}
	for _, item := range data.Collections {
		addID(c.collectionIDs, item.ID)
		addNestedID(c.collectionTargets, item.ID, item.TargetID)
	}
	for _, item := range data.Others {
		addID(c.otherIDs, item.ID)
	}
	for _, item := range data.Shapes {
		addID(c.shapeIDs, item.ID)
		addID(c.textColorIDs, item.ColorID)
		addID(c.textColorIDs, item.OutlineColorID)
	}
	for _, item := range data.Texts {
		addID(c.textColorIDs, item.ColorID)
		addID(c.textColorIDs, item.OutlineColorID)
		addID(c.textFontIDs, item.FontID)
	}
	for _, item := range data.Stamps {
		addID(c.stampIDs, item.ID)
	}
	for _, item := range data.CharacterIcons {
		addID(c.characterIconIDs, item.ID)
	}
	for _, item := range data.Materials {
		addID(c.materialIDs, item.ID)
	}
	for _, item := range data.UserInterfaceIcons {
		addID(c.userInterfaceIDs, item.ID)
	}
	for _, item := range data.CardMembers {
		addID(c.cardIDs, item.ID)
	}
}

func collectCustomProfileResponseResources(c *customProfileResourceCollector, resp *sekaiapi.GetAnotherProfileResponse, fcApLevels map[int]*int) {
	if resp == nil {
		return
	}
	deck := resp.UserDeck
	for _, cardID := range []int{deck.Leader, deck.Member1, deck.Member2, deck.Member3, deck.Member4, deck.Member5} {
		addID(c.cardIDs, cardID)
	}
	for _, row := range resp.UserProfileHonors {
		query := renderhonor.Query{
			HonorID:             row.HonorID,
			HonorLevel:          row.HonorLevel,
			IsMain:              row.Seq == 1,
			BondsHonorViewType:  row.BondsHonorViewType,
			BondsHonorWordID:    row.BondsHonorWordID,
			FcOrApLevelOverride: fcApLevels[row.HonorID],
			HonorBackgroundID:   row.HonorBackgroundID,
			HonorWordID:         row.HonorWordID,
		}
		if query.HonorID <= 0 {
			continue
		}
		c.profileHonors[fmt.Sprintf("profile:%d", row.Seq)] = query
		c.profileHonors[fmt.Sprintf("profile:%d:%d", row.HonorID, row.Seq)] = query
		addCustomProfileHonorQuery(c.profileHonors, row.HonorID, row.HonorLevel, query)
		c.addHonorLayerIDs(query)
	}
}

func collectCustomProfileCardHonors(c *customProfileResourceCollector, card sekaiapi.UserCustomProfileCard, resp *sekaiapi.GetAnotherProfileResponse, fcApLevels map[int]*int) {
	for _, item := range card.CustomProfileCard.Honors {
		level := customProfileUserHonorLevel(resp, item.ID)
		query := renderhonor.Query{
			HonorID:             item.ID,
			HonorLevel:          level,
			IsMain:              item.FullSize,
			FcOrApLevelOverride: fcApLevels[item.ID],
			HonorBackgroundID:   item.HonorBackgroundID,
			HonorWordID:         item.HonorWordID,
		}
		if query.HonorID > 0 {
			addCustomProfileHonorQuery(c.honorQueries, item.ID, level, query)
			c.addHonorLayerIDs(query)
		}
	}
	for _, item := range card.CustomProfileCard.BondsHonors {
		level := customProfileUserBondsHonorLevel(resp, item.ID)
		query := renderhonor.Query{
			HonorID:              item.ID,
			HonorLevel:           level,
			IsMain:               item.FullSize,
			BondsHonorViewType:   customProfileBondsViewType(item.Inverse),
			BondsHonorWordID:     item.WordID,
			UseUnitVirtualSinger: item.UseUnitVirtualSinger,
		}
		if query.HonorID > 0 {
			c.bondsHonorQueries[customProfileBondsHonorRequestKey(item.ID, level, item.FullSize, item.WordID, item.Inverse, item.UseUnitVirtualSinger)] = query
		}
	}
}

func (b customProfileBuilder) collectMasterResources(c customProfileResourceCollector, resources drawing.CustomProfileResources) error {
	tables := []struct {
		key         string
		filename    string
		ids         map[int]struct{}
		fallbackDir string
		withPath    bool
	}{
		{"customProfileTextColors", "customProfileTextColors.json", c.textColorIDs, "", false},
		{"customProfileTextFonts", "customProfileTextFonts.json", c.textFontIDs, "", false},
		{"customProfileShapeResources", "customProfileShapeResources.json", c.shapeIDs, "shape", true},
		{"customProfilePlayerInfoResources", "customProfilePlayerInfoResources.json", c.playerInfoIDs, "", true},
		{"customProfileGeneralBackgroundResources", "customProfileGeneralBackgroundResources.json", c.generalBgIDs, "", true},
		{"customProfileStoryBackgroundResources", "customProfileStoryBackgroundResources.json", c.storyBgIDs, "", true},
		{"customProfileMemberStandingPictureResources", "customProfileMemberStandingPictureResources.json", c.standMemberIDs, "", true},
		{"customProfileCollectionResources", "customProfileCollectionResources.json", c.collectionIDs, "", true},
		{"customProfileEtcResources", "customProfileEtcResources.json", c.otherIDs, "", true},
		{"customProfileCharacterIconResources", "customProfileCharacterIconResources.json", c.characterIconIDs, "", true},
		{"customProfileMaterialResources", "customProfileMaterialResources.json", c.materialIDs, "", true},
		{"customProfileUserInterfaceIconResources", "customProfileUserInterfaceIconResources.json", c.userInterfaceIDs, "", true},
	}

	for _, table := range tables {
		if len(table.ids) == 0 {
			continue
		}
		items, err := b.loadMasterTable(table.filename, table.ids)
		if err != nil {
			return err
		}
		if table.withPath {
			for _, item := range items {
				if imagePath := resolveCustomProfileResourceImagePath(b.assets, b.region, item, table.fallbackDir); imagePath != "" {
					item["imagePath"] = imagePath
				}
			}
		}
		resources[table.key] = items
		if table.key == "customProfileCollectionResources" {
			if err := b.collectOmikujiResources(c, items, resources); err != nil {
				return err
			}
		}
	}
	return nil
}

func (b customProfileBuilder) collectOmikujiResources(c customProfileResourceCollector, collectionResources map[int]map[string]any, resources drawing.CustomProfileResources) error {
	ids := make(map[int]struct{})
	for resourceID, resource := range collectionResources {
		if !strings.EqualFold(strings.TrimSpace(mapString(resource, "customProfileResourceCollectionType")), "omikuji") {
			continue
		}
		for targetID := range c.collectionTargets[resourceID] {
			addID(ids, targetID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	omikujis, err := b.loadMasterTable("omikujis.json", ids)
	if err != nil {
		return err
	}
	resources["omikujis"] = omikujis
	return nil
}

func (b customProfileBuilder) collectStampResources(c customProfileResourceCollector, resources drawing.CustomProfileResources) error {
	if len(c.stampIDs) == 0 {
		return nil
	}
	src, err := b.requireSource()
	if err != nil {
		return err
	}
	stamps, err := src.GetStamps()
	if err != nil {
		return err
	}
	masters := make(map[int]map[string]any, len(c.stampIDs))
	assetsByID := make(map[int]map[string]any, len(c.stampIDs))
	for _, stamp := range stamps {
		if _, ok := c.stampIDs[stamp.ID]; !ok {
			continue
		}
		masters[stamp.ID] = map[string]any{
			"id":              stamp.ID,
			"assetbundleName": stamp.AssetBundleName,
			"characterId":     stamp.CharacterID,
		}
		assetsByID[stamp.ID] = map[string]any{
			"id":              stamp.ID,
			"assetbundleName": stamp.AssetBundleName,
			"imagePath":       resolveCustomProfileStampImagePath(b.assets, b.region, stamp),
		}
	}
	resources["stamps"] = masters
	resources["stampAssets"] = assetsByID
	return nil
}

func (b customProfileBuilder) collectCardResources(c customProfileResourceCollector, resources drawing.CustomProfileResources) error {
	if len(c.cardIDs) == 0 {
		return nil
	}
	src, err := b.requireSource()
	if err != nil {
		return err
	}
	cards := make(map[int]map[string]any, len(c.cardIDs))
	cardAssets := make(map[int]map[string]any, len(c.cardIDs))
	for cardID := range c.cardIDs {
		cardInfo, err := src.GetCardByID(cardID)
		if err != nil || cardInfo == nil {
			continue
		}
		cards[cardInfo.ID] = customProfileCardMasterMap(cardInfo)
		cardAssets[cardInfo.ID] = customProfileCardAssetMap(b.assets, b.region, cardInfo)
	}
	resources["cards"] = cards
	resources["cardAssets"] = cardAssets
	return nil
}

func (b customProfileBuilder) collectStoryFavoriteResources(c customProfileResourceCollector, resources drawing.CustomProfileResources) error {
	if len(c.storyFavorites) == 0 {
		return nil
	}
	eventStoryIDs, unitStoryIDs := customProfileStoryFavoriteIDs(c.storyFavorites)
	if len(eventStoryIDs) == 0 && len(unitStoryIDs) == 0 {
		return nil
	}
	eventStories, err := b.loadMasterTable("eventStories.json", eventStoryIDs)
	if err != nil {
		return err
	}
	unitStories, err := b.loadMasterTable("unitStoryEpisodeGroups.json", unitStoryIDs)
	if err != nil {
		return err
	}
	events := b.loadStoryEvents(eventStories)
	items := make(map[string]any, len(eventStories)+len(unitStories))
	for _, story := range c.storyFavorites {
		key := customProfileStoryFavoriteKey(story.StoryType, story.StoryID)
		items[key] = customProfileStoryFavoriteResource(b.assets, b.region, story, eventStories, unitStories, events)
	}
	resources["storyFavoriteResources"] = items
	return nil
}

func customProfileStoryFavoriteIDs(stories []sekaiapi.UserStoryFavorite) (map[int]struct{}, map[int]struct{}) {
	eventStoryIDs := make(map[int]struct{})
	unitStoryIDs := make(map[int]struct{})
	for _, story := range stories {
		if story.StoryID <= 0 {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(story.StoryType)) {
		case "event_story":
			eventStoryIDs[story.StoryID] = struct{}{}
		case "unit_story":
			unitStoryIDs[story.StoryID] = struct{}{}
		}
	}
	return eventStoryIDs, unitStoryIDs
}

// loadStoryEvents resolves the event names behind favourite event stories
// through the typed event source (database first, like every other event
// read), falling back to the source's events master rows only when the typed
// lookup found none of them.
func (b customProfileBuilder) loadStoryEvents(eventStories map[int]map[string]any) map[int]map[string]any {
	eventIDs := make(map[int]struct{})
	for _, row := range eventStories {
		if eventID, ok := mapInt(row, "eventId"); ok {
			eventIDs[eventID] = struct{}{}
		}
	}
	events := map[int]map[string]any{}
	if len(eventIDs) == 0 {
		return events
	}
	if src, err := b.requireSource(); err == nil {
		for eventID := range eventIDs {
			eventInfo, err := src.GetEventByID(eventID)
			if err != nil || eventInfo == nil {
				continue
			}
			events[eventID] = map[string]any{"id": eventInfo.ID, "name": eventInfo.Name}
		}
		if len(events) > 0 {
			return events
		}
	}
	if loaded, err := b.loadMasterTable("events.json", eventIDs); err == nil {
		return loaded
	}
	return events
}

func customProfileStoryFavoriteResource(helper *assets.AssetHelper, region renderregion.Value, story sekaiapi.UserStoryFavorite, eventStories, unitStories, events map[int]map[string]any) map[string]any {
	item := map[string]any{"storyType": story.StoryType, "storyId": story.StoryID}
	switch strings.ToLower(strings.TrimSpace(story.StoryType)) {
	case "event_story":
		applyCustomProfileEventStoryResource(item, helper, region, eventStories[story.StoryID], events)
	case "unit_story":
		applyCustomProfileUnitStoryResource(item, helper, region, unitStories[story.StoryID])
	}
	return item
}

func applyCustomProfileEventStoryResource(item map[string]any, helper *assets.AssetHelper, region renderregion.Value, row map[string]any, events map[int]map[string]any) {
	if row == nil {
		return
	}
	assetBundleName := strings.TrimSpace(mapString(row, "assetbundleName"))
	item["assetbundleName"] = assetBundleName
	if imagePath := resolveCustomProfileEventStoryBannerPath(helper, region, assetBundleName); imagePath != "" {
		item["imagePath"] = imagePath
	}
	eventID, ok := mapInt(row, "eventId")
	if !ok {
		return
	}
	item["eventId"] = eventID
	if title := strings.TrimSpace(mapString(events[eventID], "name")); title != "" {
		item["title"] = title
	}
}

func applyCustomProfileUnitStoryResource(item map[string]any, helper *assets.AssetHelper, region renderregion.Value, row map[string]any) {
	if row == nil {
		return
	}
	assetBundleName := strings.TrimSpace(mapString(row, "assetbundleName"))
	item["assetbundleName"] = assetBundleName
	optional := map[string]string{
		"unit":                strings.TrimSpace(mapString(row, "unit")),
		"unitEpisodeCategory": strings.TrimSpace(mapString(row, "unitEpisodeCategory")),
		"title":               customProfileUnitStoryTitle(row),
		"imagePath":           resolveCustomProfileUnitStoryBannerPath(helper, region, assetBundleName),
	}
	for key, value := range optional {
		if value != "" {
			item[key] = value
		}
	}
}

// collectHonorResources builds the honor requests the card and the profile
// reference with the region's source, the same builder the honor controller
// uses.
func (b customProfileBuilder) collectHonorResources(c customProfileResourceCollector, resources drawing.CustomProfileResources) error {
	if len(c.honorQueries) == 0 && len(c.profileHonors) == 0 && len(c.bondsHonorQueries) == 0 {
		return nil
	}
	src, err := b.requireSource()
	if err != nil {
		return err
	}
	finishBuild := commandtrace.MeasureOperation(b.ctx, "payload.build")
	defer finishBuild()
	builder := renderhonor.NewBuilder(src, b.assets).WithAssetReader(b.ctx, b.reader)
	build := func(queries map[string]renderhonor.Query) (map[string]any, error) {
		out := make(map[string]any, len(queries))
		for key, query := range queries {
			query.Region = b.region
			req, err := builder.BuildHonorRequest(query)
			if err != nil {
				return nil, err
			}
			out[key] = req
		}
		return out, nil
	}
	for _, group := range []struct {
		key     string
		queries map[string]renderhonor.Query
	}{
		{"honorRequests", c.honorQueries},
		{"profileHonorRequests", c.profileHonors},
		{"bondsHonorRequests", c.bondsHonorQueries},
	} {
		if len(group.queries) == 0 {
			continue
		}
		items, err := build(group.queries)
		if err != nil {
			return err
		}
		resources[group.key] = items
	}
	return nil
}

// collectHonorLayerResources forwards the honorBackgrounds / honorWords rows
// the card references (JP 7.0.0). A region or database without the tables
// simply sends nothing: Drawing then uses the prebuilt honor requests, which
// already fell back to the classic honor art.
func (b customProfileBuilder) collectHonorLayerResources(c customProfileResourceCollector, resources drawing.CustomProfileResources) {
	for _, table := range []struct {
		key      string
		filename string
		ids      map[int]struct{}
	}{
		{"honorBackgrounds", "honorBackgrounds.json", c.honorBgIDs},
		{"honorWords", "honorWords.json", c.honorWordIDs},
	} {
		if len(table.ids) == 0 {
			continue
		}
		rows, ok := b.masterRows(table.filename)
		if !ok {
			continue
		}
		items := make(map[int]map[string]any, len(table.ids))
		for id := range table.ids {
			if row := rows[id]; row != nil {
				items[id] = cloneCustomProfileMasterRow(row)
			}
		}
		if len(items) > 0 {
			resources[table.key] = items
		}
	}
}

// loadMasterTable returns the requested rows of a custom profile master
// table, whole, cloned and with the game JSON key names, so Drawing receives
// the same payload whichever source served them. A table the region's source
// cannot serve is an error.
func (b customProfileBuilder) loadMasterTable(filename string, ids map[int]struct{}) (map[int]map[string]any, error) {
	if len(ids) == 0 {
		return map[int]map[string]any{}, nil
	}
	rows, ok := b.masterRows(filename)
	if !ok {
		return nil, fmt.Errorf("custom profile masterdata %s is not available for region %s", filename, b.region)
	}
	result := make(map[int]map[string]any, len(ids))
	for id := range ids {
		if row := rows[id]; row != nil {
			result[id] = cloneCustomProfileMasterRow(row)
		}
	}
	return result, nil
}

// masterRows serves a whole master table from the region's source. ok is
// false when the region has no source or none of its stores (database, local
// masterdata) could answer. The rows are shared with the source cache and
// must be cloned before they are handed out.
func (b customProfileBuilder) masterRows(filename string) (map[int]map[string]any, bool) {
	if b.source == nil {
		return nil, false
	}
	startedAt := time.Now()
	defer func() {
		commandtrace.RecordOperation(b.ctx, "custom_profile.master.rows", time.Since(startedAt))
	}()
	return b.source.CustomProfileMasterRows(filename)
}

func cloneCustomProfileMasterValue(value any) any {
	switch item := value.(type) {
	case map[string]any:
		result := make(map[string]any, len(item))
		for key, nested := range item {
			result[key] = cloneCustomProfileMasterValue(nested)
		}
		return result
	case []any:
		result := make([]any, len(item))
		for i, nested := range item {
			result[i] = cloneCustomProfileMasterValue(nested)
		}
		return result
	case []float64:
		return append([]float64(nil), item...)
	case []string:
		return append([]string(nil), item...)
	default:
		return item
	}
}

func cloneCustomProfileMasterRow(row map[string]any) map[string]any {
	cloned, _ := cloneCustomProfileMasterValue(row).(map[string]any)
	return cloned
}

func customProfileCardMasterMap(card *masterdata.Card) map[string]any {
	return map[string]any{
		"id":                           card.ID,
		"characterId":                  card.CharacterID,
		"cardRarityType":               card.CardRarityType,
		"attr":                         card.Attr,
		"prefix":                       card.Prefix,
		"assetbundleName":              card.AssetBundleName,
		"releaseAt":                    card.ReleaseAt,
		"initialSpecialTrainingStatus": card.InitialSpecialTrainingStatus,
	}
}

func customProfileCardAssetMap(helper *assets.AssetHelper, region renderregion.Value, card *masterdata.Card) map[string]any {
	item := customProfileCardMasterMap(card)
	item["normalPath"] = common.ResolveCardMemberImagePath(helper, region, card.AssetBundleName, "card_normal.png")
	item["afterTrainingPath"] = common.ResolveCardMemberImagePath(helper, region, card.AssetBundleName, "card_after_training.png")
	item["deckNormalPath"] = resolveCustomProfileDeckCardImagePath(helper, region, card.AssetBundleName, false)
	item["deckAfterTrainingPath"] = resolveCustomProfileDeckCardImagePath(helper, region, card.AssetBundleName, true)
	item["clipNormalPath"] = resolveCustomProfileClipCardImagePath(helper, region, card.AssetBundleName, false)
	item["clipAfterTrainingPath"] = resolveCustomProfileClipCardImagePath(helper, region, card.AssetBundleName, true)
	item["smallNormalPath"] = resolveCustomProfileSmallCardImagePath(helper, region, card.AssetBundleName, false)
	item["smallAfterTrainingPath"] = resolveCustomProfileSmallCardImagePath(helper, region, card.AssetBundleName, true)
	return item
}

func resolveCustomProfileSmallCardImagePath(helper *assets.AssetHelper, region renderregion.Value, bundle string, afterTraining bool) string {
	fileName := "card_normal.png"
	if afterTraining {
		fileName = "card_after_training.png"
	}
	return assets.ResolveRegionAssetPath(helper, region.String(),
		filepath.Join("character", "member_small", bundle, fileName),
		filepath.Join("character", "member_small", bundle+"_rip", fileName),
	)
}

func resolveCustomProfileDeckCardImagePath(helper *assets.AssetHelper, region renderregion.Value, bundle string, afterTraining bool) string {
	cutoutFile := "normal.png"
	cutoutTrimFile := "card_normal_trim.png"
	if afterTraining {
		cutoutFile = "after_training.png"
		cutoutTrimFile = "card_after_training_trim.png"
	}
	return assets.ResolveRegionAssetPath(helper, region.String(),
		filepath.Join("character", "member_cutout", bundle, cutoutFile),
		filepath.Join("character", "member_cutout", bundle, cutoutTrimFile),
		filepath.Join("character", "member_cutout", bundle+"_rip", cutoutFile),
		filepath.Join("character", "member_cutout", bundle+"_rip", cutoutTrimFile),
		filepath.Join("character", "member_cutout", bundle, "deck.png"),
		filepath.Join("character", "member_cutout", bundle+"_rip", "deck.png"),
	)
}

func resolveCustomProfileClipCardImagePath(helper *assets.AssetHelper, region renderregion.Value, bundle string, afterTraining bool) string {
	cutoutFile := "normal.png"
	cutoutTrimFile := "card_normal_trim.png"
	if afterTraining {
		cutoutFile = "after_training.png"
		cutoutTrimFile = "card_after_training_trim.png"
	}
	return assets.ResolveRegionAssetPath(helper, region.String(),
		filepath.Join("character", "member_cutout_trm", bundle, cutoutFile),
		filepath.Join("character", "member_cutout_trm", bundle, cutoutTrimFile),
		filepath.Join("character", "member_cutout_trm", bundle+"_rip", cutoutFile),
		filepath.Join("character", "member_cutout_trm", bundle+"_rip", cutoutTrimFile),
	)
}

func resolveCustomProfileStampImagePath(helper *assets.AssetHelper, region renderregion.Value, stamp masterdata.Stamp) string {
	return assets.ResolveRegionAssetPath(helper, region.String(), filepath.Join("stamp", stamp.AssetBundleName, stamp.AssetBundleName+".png"))
}

func resolveCustomProfileEventStoryBannerPath(helper *assets.AssetHelper, region renderregion.Value, assetBundleName string) string {
	assetBundleName = strings.TrimSpace(assetBundleName)
	if assetBundleName == "" {
		return ""
	}
	return assets.ResolveRegionAssetPath(helper, region.String(),
		filepath.Join("event_story", assetBundleName, "screen_image", "banner_event_story.png"),
	)
}

func resolveCustomProfileUnitStoryBannerPath(helper *assets.AssetHelper, region renderregion.Value, assetBundleName string) string {
	assetBundleName = strings.TrimSpace(assetBundleName)
	if assetBundleName == "" {
		return ""
	}
	return assets.ResolveRegionAssetPath(helper, region.String(),
		filepath.Join("unit_story", assetBundleName, "screen_image", "banner_unit_story.png"),
	)
}

func customProfileUnitStoryTitle(row map[string]any) string {
	if title := strings.TrimSpace(mapString(row, "title")); title != "" {
		return title
	}
	if outline := strings.TrimSpace(mapString(row, "outline")); outline != "" {
		if idx := strings.IndexAny(outline, "\r\n"); idx > 0 {
			return strings.TrimSpace(outline[:idx])
		}
		return outline
	}
	return ""
}

func resolveCustomProfileResourceImagePath(helper *assets.AssetHelper, region renderregion.Value, resource map[string]any, fallbackDir string) string {
	fileName := strings.Trim(mapString(resource, "fileName"), "/")
	if fileName == "" {
		return ""
	}
	if !strings.HasSuffix(strings.ToLower(fileName), ".png") {
		fileName += ".png"
	}
	loadVal := strings.Trim(mapString(resource, "resourceLoadVal"), "/")
	rels := make([]string, 0, 3)
	switch {
	case strings.HasPrefix(loadVal, "custom_profile/"):
		rels = append(rels, filepath.Join(loadVal, fileName))
	case loadVal == "custom_profile":
		rels = append(rels, filepath.Join("custom_profile", fileName))
	case loadVal != "":
		rels = append(rels, filepath.Join("custom_profile", loadVal, fileName), filepath.Join(loadVal, fileName))
	case fallbackDir != "":
		rels = append(rels, filepath.Join("custom_profile", fallbackDir, fileName))
	default:
		rels = append(rels, filepath.Join("custom_profile", fileName))
	}
	return assets.ResolveRegionAssetPath(helper, region.String(), rels...)
}

func customProfileUserHonorLevel(resp *sekaiapi.GetAnotherProfileResponse, honorID int) int {
	if resp == nil {
		return 0
	}
	for _, row := range resp.UserHonors {
		if row.HonorID == honorID {
			return row.Level
		}
	}
	for _, row := range resp.UserProfileHonors {
		if row.HonorID == honorID {
			return row.HonorLevel
		}
	}
	return 0
}

func customProfileHonorFcApLevels(resp *sekaiapi.GetAnotherProfileResponse) map[int]*int {
	if resp == nil || len(resp.UserMusicDifficultyClearCount) == 0 {
		return nil
	}
	counts := make(map[string]sekaiapi.AnotherUserMusicDifficultyClearCount, len(resp.UserMusicDifficultyClearCount))
	for _, count := range resp.UserMusicDifficultyClearCount {
		difficulty := strings.ToLower(strings.TrimSpace(string(count.MusicDifficultyType)))
		if difficulty != "" {
			counts[difficulty] = count
		}
	}
	result := make(map[int]*int)
	for _, honorID := range []int{3009, 3010, 3011, 3012, 3013, 3014, 4700, 4701} {
		difficulty, score, ok := renderhonor.LookupFcApCounter(honorID)
		if !ok {
			continue
		}
		count, ok := counts[strings.ToLower(strings.TrimSpace(difficulty))]
		if !ok {
			continue
		}
		value := 0
		switch score {
		case "fullCombo":
			value = count.FullCombo
		case "allPerfect":
			value = count.AllPerfect
		default:
			continue
		}
		result[honorID] = new(value)
	}
	return result
}

func customProfileUserBondsHonorLevel(resp *sekaiapi.GetAnotherProfileResponse, bondsHonorID int) int {
	if resp == nil {
		return 0
	}
	for _, row := range resp.UserBondsHonors {
		if row.BondsHonorID == bondsHonorID {
			return row.Level
		}
	}
	return 0
}

// addCustomProfileHonorQuery stores a normal-honor query under the plain
// "id:level:mode" key Drawing has always looked up and, for a JP 7.0.0
// customized honor, also under "id:level:mode:bgID:wordID" (0 for unset),
// which Drawing looks up first. An uncustomized query wins the plain key so
// two slots of the same honor with different customizations stay distinct.
func addCustomProfileHonorQuery(queries map[string]renderhonor.Query, honorID, level int, query renderhonor.Query) {
	plain := customProfileHonorRequestKey(honorID, level, query.IsMain)
	if !customProfileHonorCustomized(query) {
		queries[plain] = query
		return
	}
	queries[customProfileCustomizedHonorRequestKey(honorID, level, query.IsMain, query.HonorBackgroundID, query.HonorWordID)] = query
	if _, ok := queries[plain]; !ok {
		queries[plain] = query
	}
}

func customProfileHonorCustomized(query renderhonor.Query) bool {
	return positiveIntPtr(query.HonorBackgroundID) > 0 || positiveIntPtr(query.HonorWordID) > 0
}

func customProfileCustomizedHonorRequestKey(honorID, level int, fullSize bool, backgroundID, wordID *int) string {
	return fmt.Sprintf("%s:%d:%d", customProfileHonorRequestKey(honorID, level, fullSize), positiveIntPtr(backgroundID), positiveIntPtr(wordID))
}

func positiveIntPtr(value *int) int {
	if value == nil || *value < 0 {
		return 0
	}
	return *value
}

func (c *customProfileResourceCollector) addHonorLayerIDs(query renderhonor.Query) {
	if id := positiveIntPtr(query.HonorBackgroundID); id > 0 {
		c.honorBgIDs[id] = struct{}{}
	}
	if id := positiveIntPtr(query.HonorWordID); id > 0 {
		c.honorWordIDs[id] = struct{}{}
	}
}

func customProfileHonorRequestKey(honorID, level int, fullSize bool) string {
	mode := "sub"
	if fullSize {
		mode = "main"
	}
	return fmt.Sprintf("%d:%d:%s", honorID, level, mode)
}

func customProfileBondsHonorRequestKey(honorID, level int, fullSize bool, wordID int, inverse bool, useUnitVirtualSinger bool) string {
	view := "normal"
	if inverse {
		view = "reverse"
	}
	mode := "sub"
	if fullSize {
		mode = "main"
	}
	suffix := ""
	if useUnitVirtualSinger {
		suffix = ":unit_vs"
	}
	return fmt.Sprintf("%d:%d:%s:%d:%s%s", honorID, level, mode, wordID, view, suffix)
}

func customProfileStoryFavoriteKey(storyType string, storyID int) string {
	return fmt.Sprintf("%s:%d", strings.TrimSpace(storyType), storyID)
}

func customProfileBondsViewType(inverse bool) string {
	if inverse {
		return "reverse"
	}
	return ""
}

func addID(set map[int]struct{}, id int) {
	if id > 0 {
		set[id] = struct{}{}
	}
}

func addNestedID(set map[int]map[int]struct{}, id int, nestedID int) {
	if id <= 0 || nestedID <= 0 {
		return
	}
	if set[id] == nil {
		set[id] = make(map[int]struct{})
	}
	set[id][nestedID] = struct{}{}
}

func mapInt(row map[string]any, key string) (int, bool) {
	value, ok := row[key]
	if !ok {
		return 0, false
	}
	switch v := value.(type) {
	case int:
		return v, true
	case int64:
		return int(v), true
	case float64:
		return int(v), true
	case json.Number:
		i, err := v.Int64()
		return int(i), err == nil
	case string:
		i, err := strconv.Atoi(strings.TrimSpace(v))
		return i, err == nil
	default:
		return 0, false
	}
}

func mapString(row map[string]any, key string) string {
	value, ok := row[key]
	if !ok || value == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(value))
}
