package handler

import (
	"errors"
	"fmt"
	"strings"
	"unicode"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/accountdata"
	"haruki-cloud/internal/pjsk/drawing"
	"haruki-cloud/internal/pjsk/parser"
	"haruki-cloud/internal/pjsk/render/card"
	"haruki-cloud/utils/usererror"
)

func (sekaiHandlers) CardDetailHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "card/detail",
		Commands: []string{
			"/card-detail", "/查卡", "/查牌", "/查卡牌", "/pjsk card",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			return resolveCardDetailOrList(ctx, false)
		},
	}, func(fs *commandFamilies) *cardFamily { return fs.card }, (*cardFamily).executeCard)
}

func (sekaiHandlers) CardListHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "card/list",
		Commands: []string{
			"/卡牌列表", "/cards", "/pjsk cards", "/card-list",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			return resolveCardDetailOrList(ctx, true)
		},
	}, func(fs *commandFamilies) *cardFamily { return fs.card }, (*cardFamily).executeCard)
}

func resolveCardDetailOrList(ctx HarrukiSekaiHandlerContext, preferFilter bool) (*CommandRequest, error) {
	args := strings.TrimSpace(ctx.GetArgs())
	if isCardBoxQuery(args) {
		ctx.SetArgs(cleanCardBoxArgs(args))
		params, err := newCardBoxParams(ctx, args, false)
		if err != nil {
			return nil, err
		}
		return makeCommandRequestWithParams(ctx, parser.ModuleCard, cardBoxCommand, params), nil
	}
	if preferFilter {
		params, err := newCardListParams(ctx, args, true)
		if err != nil {
			return nil, err
		}
		return makeCommandRequestWithParams(ctx, parser.ModuleCard, cardListCommand, params), nil
	}
	if looksLikeSingleCardQuery(args, preferFilter) {
		return makeCommandRequestWithParams(ctx, parser.ModuleCard, "card-detail", card.Query{Query: args, Region: ctx.Region().String()}), nil
	}
	params, err := newCardListParams(ctx, args, false)
	if err != nil {
		return nil, err
	}
	return makeCommandRequestWithParams(ctx, parser.ModuleCard, cardListCommand, params), nil
}

func looksLikeSingleCardQuery(args string, preferFilter bool) bool {
	if preferFilter {
		return card.LooksLikeSingleCardQueryPreferFilter(args)
	}
	return card.LooksLikeSingleCardQuery(args)
}

func (sekaiHandlers) CardBoxHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "card/box",
		Commands: []string{
			"/查箱", "/卡牌一览", "/卡面一览", "/卡一览", "/box", "/card-box", "/pjsk box",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			args := strings.TrimSpace(ctx.GetArgs())
			ctx.SetArgs(cleanCardBoxArgs(args))
			params, err := newCardBoxParams(ctx, args, true)
			if err != nil {
				return nil, err
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleCard, cardBoxCommand, params), nil
		},
	}, func(fs *commandFamilies) *cardFamily { return fs.card }, (*cardFamily).executeCard)
}

func isCardBoxQuery(args string) bool {
	lower := strings.ToLower(strings.TrimSpace(args))
	return hasCardBoxControlToken(lower, "box") ||
		hasCardBoxControlToken(lower, "id") ||
		hasCardBoxControlToken(lower, "before") ||
		hasCardBoxControlToken(lower, "时间") || //copylint:ignore 解析关键字
		hasCardBoxUnownedToken(lower)
}

func cardBoxParams(args string) map[string]any {
	lower := strings.ToLower(strings.TrimSpace(args))
	params := map[string]any{
		"show_id":            hasCardBoxControlToken(lower, "id"),
		"show_box":           hasCardBoxControlToken(lower, "box"),
		"unowned_only":       hasCardBoxUnownedToken(lower),
		"use_after_training": !hasCardBoxControlToken(lower, "before"),
	}
	if groupBy := cardBoxGroupBy(args); groupBy != "" {
		params["group_by"] = groupBy
		if groupBy == card.CardBoxGroupByTime {
			params["show_box"] = true
		}
	}
	return params
}

func newCardListParams(ctx HarrukiSekaiHandlerContext, args string, strictFilterOnly bool) (map[string]any, error) {
	params, err := newSelfQueryParamsMap(ctx)
	if err != nil {
		return nil, err
	}
	params["query"] = args
	params["region"] = ctx.Region().String()
	if strictFilterOnly {
		params["strict_filter_only"] = true
	}
	return params, nil
}

func newCardBoxParams(ctx HarrukiSekaiHandlerContext, args string, strictFilterOnly bool) (map[string]any, error) {
	if hasCardBoxControlToken(args, "时间") && (hasCardBoxUnownedToken(args) || cardBoxGroupBy(strings.ReplaceAll(args, "时间", "")) != "") { //copylint:ignore 解析关键字
		return nil, usererror.Invalid(i18n.M("card.time_mode_conflict"))
	}
	params, err := newSelfQueryParamsMap(ctx)
	if err != nil {
		return nil, err
	}
	for key, value := range cardBoxParams(args) {
		params[key] = value
	}
	if strictFilterOnly {
		params["strict_filter_only"] = true
	}
	return params, nil
}

func cleanCardBoxArgs(args string) string {
	lower := strings.ToLower(strings.ReplaceAll(args, "属性", " ")) //copylint:ignore 解析关键字
	tokens := strings.FieldsFunc(lower, isCardBoxTokenSeparator)
	kept := make([]string, 0, len(tokens))
	for _, token := range tokens {
		switch token {
		case "时间", "id", "box", "before", "attr", "attrs", "attribute", "attributes", "未持有", "未拥有", "unowned", "missing", "miss": //copylint:ignore 解析关键字
			continue
		default:
			kept = append(kept, token)
		}
	}
	return strings.TrimSpace(strings.Join(kept, " "))
}

func cardBoxGroupBy(args string) string {
	if hasCardBoxControlToken(args, "时间") { //copylint:ignore 解析关键字
		return card.CardBoxGroupByTime
	}
	lower := strings.ToLower(strings.TrimSpace(args))
	if strings.Contains(args, "属性") || //copylint:ignore 解析关键字
		hasCardBoxControlToken(lower, "attr") ||
		hasCardBoxControlToken(lower, "attrs") ||
		hasCardBoxControlToken(lower, "attribute") ||
		hasCardBoxControlToken(lower, "attributes") {
		return card.CardBoxGroupByAttr
	}
	return ""
}

func hasCardBoxUnownedToken(text string) bool {
	return hasCardBoxControlToken(text, "未持有") || //copylint:ignore 解析关键字
		hasCardBoxControlToken(text, "未拥有") || //copylint:ignore 解析关键字
		hasCardBoxControlToken(text, "unowned") ||
		hasCardBoxControlToken(text, "missing") ||
		hasCardBoxControlToken(text, "miss")
}

func hasCardBoxControlToken(text string, token string) bool {
	for _, item := range strings.FieldsFunc(text, isCardBoxTokenSeparator) {
		if item == token {
			return true
		}
	}
	return false
}

func isCardBoxTokenSeparator(ch rune) bool {
	return unicode.IsSpace(ch) || strings.ContainsRune(",，/\\+-_|｜", ch)
}

func (sekaiHandlers) CardImgHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "card/image",
		Commands: []string{
			"/pjsk card img",
			"/查卡面", "/卡面原图", "/卡面", "/card", "/卡图",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			args := strings.TrimSpace(ctx.GetArgs())
			if args == "" {
				return nil, usererror.Misuse(i18n.M("card.query_required"))
			}
			return makeCommandRequest(ctx, parser.ModuleCard, "card-image"), nil
		},
	}, func(fs *commandFamilies) *cardFamily { return fs.card }, (*cardFamily).executeCard)
}

// cardDeps are the dependencies of the card family.
type cardDeps struct {
	// cards renders card details, lists, boxes and images; nil when the
	// Sekai client is not configured.
	cards *card.Controller
}

// cardFamily executes the card commands.
type cardFamily struct {
	cards *card.Controller
}

func newCardFamily(deps cardDeps) *cardFamily {
	return &cardFamily{cards: deps.cards}
}

func (f *cardFamily) executeCard(rc *RequestContext) (message onebot11.Message, err error) {
	defer func() {
		region := ""
		query := ""
		if rc != nil {
			region = rc.RegionStr
			if rc.Cmd != nil {
				query = rc.Cmd.Query
			}
		}
		err = normalizeCardUserFacingErrorForLookup(err, region, query, rc.tempBindingNotice())
	}()

	if f.cards == nil {
		return nil, usererror.Misconfigured(errors.New("card service unavailable: sekai client not configured"))
	}
	cardCtrl := f.cards.WithContext(rc.Ctx)
	switch rc.Cmd.Mode {
	case "card-detail":
		return executeCardDetail(rc, cardCtrl)
	case cardListCommand:
		return executeCardList(rc, cardCtrl)
	case cardBoxCommand:
		return executeCardBox(rc, cardCtrl)
	case "card-image":
		return executeCardImages(rc, cardCtrl)
	default:
		return nil, unsupportedModeError("card", rc.Cmd.Mode)
	}
}

func executeCardDetail(rc *RequestContext, cardCtrl *card.Controller) (onebot11.Message, error) {
	q := card.Query{Query: rc.Cmd.Query, Region: rc.Cmd.Region}
	mergeParams(rc.Cmd.Params, &q)
	q.Region = rc.Cmd.Region
	q.AllowUnreleased = allowReadOnlyLeaks(q.Region)
	data, err := cardCtrl.RenderCardDetailImage(q)
	if err != nil {
		return nil, err
	}
	return rc.RenderedImageMessage(data)
}

func executeCardList(rc *RequestContext, cardCtrl *card.Controller) (onebot11.Message, error) {
	q := card.ListRequest{Region: rc.Cmd.Region}
	mergeParams(rc.Cmd.Params, &q)
	q.Region = rc.Cmd.Region
	q.AllowUnreleased = allowReadOnlyLeaks(q.Region)
	rc.warmSuiteAndPublicProfile(false)
	q.DetailedProfile, _ = resolveCommandDisplayProfiles(rc, rc.ResolveSnapshot(false))
	data, err := cardCtrl.RenderCardListImage(q)
	if err != nil {
		return nil, err
	}
	image, err := rc.RenderedImageMessage(data)
	if err != nil || !cardCtrl.ShouldShowSummaryForList(q) {
		return image, err
	}
	return prependCardSummary(image, cardCtrl.SummaryForList(q)), nil
}

func executeCardBox(rc *RequestContext, cardCtrl *card.Controller) (onebot11.Message, error) {
	q := card.Query{
		Query:            rc.Cmd.Query,
		Region:           rc.Cmd.Region,
		UseAfterTraining: commandBoolPtr(true),
		Title:            resolveCardCatalogTitle(rc),
		DetailedProfile:  resolveCardBoxDetailedProfile(rc),
	}
	mergeParams(rc.Cmd.Params, &q)
	q.Region = rc.Cmd.Region
	if cardCatalogNeedsOwnedData(q) && !hasCardCatalogOwnedData(q.DetailedProfile) {
		detail, err := requireCardCatalogDetailedProfile(rc)
		if err != nil {
			return nil, err
		}
		q.DetailedProfile = detail
	}
	data, err := cardCtrl.RenderCardBoxImage([]card.Query{q})
	if err != nil {
		return nil, err
	}
	image, err := rc.RenderedImageMessage(data)
	if err != nil || !cardCtrl.ShouldShowSummaryForBox(q) {
		return image, err
	}
	return prependCardSummary(image, cardCtrl.SummaryForBox(q)), nil
}

func executeCardImages(rc *RequestContext, cardCtrl *card.Controller) (onebot11.Message, error) {
	q := card.Query{Query: rc.Cmd.Query, Region: rc.Cmd.Region}
	mergeParams(rc.Cmd.Params, &q)
	q.Region = rc.Cmd.Region
	q.AllowUnreleased = allowReadOnlyLeaks(q.Region)
	result, err := cardCtrl.ResolveCardImages(q)
	if err != nil {
		return nil, err
	}
	message := make(onebot11.Message, 0, len(result.Paths))
	for _, path := range result.Paths {
		image, imageErr := rc.svc().images.assetImageMessage(rc.Ctx, path, rc.Assets(), BotModulePJSK)
		if imageErr != nil {
			return nil, imageErr
		}
		message = append(message, image...)
	}
	if len(message) == 0 {
		return nil, fmt.Errorf("bridge: card %d did not resolve any images", result.Card.ID)
	}
	return message, nil
}

func cardCatalogNeedsOwnedData(q card.Query) bool {
	return q.ShowBox || q.UnownedOnly || q.GroupBy == card.CardBoxGroupByTime || strings.TrimSpace(q.Query) == ""
}

func prependCardSummary(image onebot11.Message, summary string) onebot11.Message {
	if strings.TrimSpace(summary) == "" {
		return image
	}
	text := onebot11.Text(i18n.T("common.processed", i18n.Data{"Summary": summary}))
	return append(onebot11.Message{text}, image...)
}

func hasCardCatalogOwnedData(detail *drawing.DetailedProfileCardRequest) bool {
	return detail != nil && len(detail.UserCards) > 0
}

func requireCardCatalogDetailedProfile(rc *RequestContext) (*drawing.DetailedProfileCardRequest, error) {
	if rc == nil {
		return nil, suiteDataNotFoundError(nil)
	}
	binding, _ := rc.GetBinding()
	if binding == nil {
		if rc.bindingErr != nil {
			return nil, rc.bindingErr
		}
		return nil, accountdata.ErrNoBinding
	}
	if !binding.SuiteVisible {
		return nil, suiteDataNotFoundError(binding)
	}
	snap := rc.ResolveSnapshot(false)
	if snap == nil {
		if snapshotErr := rc.SnapshotError(false); snapshotErr != nil {
			return nil, normalizeToolboxDataFetchError(snapshotErr, "suite", binding, rc.tempBindingNotice())
		}
		return nil, suiteDataNotFoundError(binding)
	}
	detail := snap.DetailedProfile(rc.Region)
	if detail == nil || len(detail.UserCards) == 0 {
		return nil, suiteDataNotFoundError(binding)
	}
	return cloneDetailedProfileForCurrentTarget(rc, detail), nil
}
