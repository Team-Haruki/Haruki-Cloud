package handler

import (
	"haruki-cloud/internal/pjsk/accountdata"
	"strconv"
	"strings"

	"haruki-cloud/internal/i18n"
	json "haruki-cloud/internal/jsonutil"
	"haruki-cloud/internal/onebot11"
	"haruki-cloud/internal/pjsk/drawing"
	"haruki-cloud/internal/pjsk/parser"
	"haruki-cloud/internal/pjsk/render/deck"
	"haruki-cloud/internal/pjsk/render/profile"
	rendersnapshot "haruki-cloud/internal/pjsk/render/snapshot"
	"haruki-cloud/utils/usererror"
)

func buildDeckParamsWithSelfQuery(ctx HarrukiSekaiHandlerContext, mode string) (deckAutoQueryParams, UserQueryParams, error) {
	params, err := buildDeckQueryParams(ctx, mode)
	if err != nil {
		return deckAutoQueryParams{}, UserQueryParams{}, err
	}
	query, err := resolveSelfOnlyQueryParams(ctx)
	if err != nil {
		return deckAutoQueryParams{}, UserQueryParams{}, err
	}
	params.Selector = query.Selector
	return params, query, nil
}

func (sekaiHandlers) EventDeckHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "deck/event",
		Commands: []string{
			"/pjsk event card", "/pjsk event deck", "/pjsk deck",
			"/活动组卡", "/活动组队", "/活动卡组", "/活动配队",
			"/组卡", "/组队", "/配队",
			"/指定属性组卡", "/指定属性组队", "/指定属性卡组", "/指定属性配队",
			"/模拟组卡", "/模拟配队", "/模拟组队", "/模拟卡组",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			params, _, err := buildDeckParamsWithSelfQuery(ctx, deckEventCommand)
			if err != nil {
				return nil, err
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleDeck, deckEventCommand, params), nil
		},
	}, func(fs *commandFamilies) *deckFamily { return fs.deck }, (*deckFamily).executeDeck)
}

func (sekaiHandlers) ChallengeDeckHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "deck/challenge",
		Commands: []string{
			"/pjsk challenge card", "/pjsk challenge deck",
			"/挑战组卡", "/挑战组队", "/挑战卡组", "/挑战配队",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			params, _, err := buildDeckParamsWithSelfQuery(ctx, deckChallengeCommand)
			if err != nil {
				return nil, err
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleDeck, deckChallengeCommand, params), nil
		},
	}, func(fs *commandFamilies) *deckFamily { return fs.deck }, (*deckFamily).executeDeck)
}

func (sekaiHandlers) NoEventDeckHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "deck/no-event",
		Commands: []string{
			"/pjsk no event deck", "/pjsk best deck",
			"/长草组卡", "/长草组队", "/长草卡组", "/长草配队",
			"/最强卡组", "/最强组卡", "/最强组队", "/最强配队",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			params, _, err := buildDeckParamsWithSelfQuery(ctx, deckNoEventCommand)
			if err != nil {
				return nil, err
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleDeck, deckNoEventCommand, params), nil
		},
	}, func(fs *commandFamilies) *deckFamily { return fs.deck }, (*deckFamily).executeDeck)
}

func (sekaiHandlers) BonusDeckHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "deck/bonus",
		Commands: []string{
			"/pjsk bonus deck", "/pjsk bonus card",
			"/加成组卡", "/加成组队", "/加成卡组", "/加成配队",
			"/控分组卡", "/控分组队", "/控分卡组", "/控分配队",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			params, _, err := buildDeckParamsWithSelfQuery(ctx, deckBonusCommand)
			if err != nil {
				return nil, err
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleDeck, deckBonusCommand, params), nil
		},
	}, func(fs *commandFamilies) *deckFamily { return fs.deck }, (*deckFamily).executeDeck)
}

func (sekaiHandlers) MysekaiDeckHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "deck/mysekai",
		Commands: []string{
			"/mysekai deck", "/pjsk mysekai deck",
			"/烤森组卡", "/烤森组队", "/烤森卡组", "/烤森配队",
			"/ms组卡", "/ms组队", "/ms卡组", "/ms配队",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			params, p, err := buildDeckParamsWithSelfQuery(ctx, deckMySekaiCommand)
			if err != nil {
				return nil, err
			}
			return makeCommandRequestWithParams(ctx, parser.ModuleDeck, deckMySekaiCommand, mysekaiDeckCombinedParams{
				Deck:  params,
				Query: p,
			}), nil
		},
	}, func(fs *commandFamilies) *deckFamily { return fs.deck }, (*deckFamily).executeDeck)
}

func (sekaiHandlers) ScoreUpHandle() HarukiSekaiCommandHandler {
	return bindFamily(HarukiSekaiCommandHandler{
		Path: "deck/score-up",
		Commands: []string{
			"/实效", "/倍率", "/时效", "/pjsk score up",
		},
		handleFunc: func(ctx HarrukiSekaiHandlerContext) (*CommandRequest, error) {
			parts := strings.Fields(strings.TrimSpace(ctx.GetArgs()))
			if len(parts) != 5 {
				return nil, usererror.Misuse(i18n.M("deck.score_up.usage"))
			}

			values := make([]float64, 0, 5)
			for _, p := range parts {
				v, err := strconv.ParseFloat(p, 64)
				if err != nil || v < 0 {
					return nil, usererror.Misuse(i18n.M("deck.score_up.usage"))
				}
				values = append(values, v)
			}

			leader := values[0]
			others := values[1] + values[2] + values[3] + values[4]
			scoreUp := leader + others*0.2
			return makeCommandRequestWithParams(ctx, parser.ModuleDeck, "deck-score-up", deckScoreUpParams{
				Leader:     leader,
				Internal:   leader + others,
				ScoreUp:    scoreUp,
				Multiplier: scoreUp/100.0 + 1.0,
			}), nil
		},
	}, func(fs *commandFamilies) *deckFamily { return fs.deck }, (*deckFamily).executeDeck)
}

// deckScoreUpParams are the results of /实效, computed when the command is
// parsed and shown when it is executed.
type deckScoreUpParams struct {
	Leader     float64 `json:"leader"`
	Internal   float64 `json:"internal"`
	ScoreUp    float64 `json:"score_up"`
	Multiplier float64 `json:"multiplier"`
}

func (p deckScoreUpParams) text() string {
	return i18n.T("deck.score_up.result", i18n.Data{
		"Leader":     i18n.Percent(p.Leader),
		"Internal":   i18n.Decimal(p.Internal, 1),
		"ScoreUp":    i18n.Percent(p.ScoreUp),
		"Multiplier": i18n.Decimal(p.Multiplier, 3),
	})
}

type deckUserTargetParams struct {
	Selector string `json:"selector,omitempty"`
}

func (f *deckFamily) executeDeck(rc *RequestContext) (message onebot11.Message, err error) {
	defer func() {
		region := ""
		mode := ""
		if rc != nil {
			region = rc.RegionStr
			if rc.Cmd != nil {
				mode = rc.Cmd.Mode
			}
		}
		err = normalizeDeckUserFacingErrorForCommand(err, region, mode, rc.tempBindingNotice())
	}()

	if msg, disabled := f.recommendDisabledMessage(rc); disabled {
		return onebot11.Message{onebot11.Text(msg)}, nil
	}
	switch rc.Cmd.Mode {
	case deckMySekaiCommand:
		return f.executeMySekaiDeck(rc)
	case "deck-score-up":
		var params deckScoreUpParams
		if err := json.Unmarshal(rc.Cmd.Params, &params); err != nil {
			return nil, err
		}
		return onebot11.Message{onebot11.Text(params.text())}, nil
	}
	recommendType, ok := deckRecommendType(rc.Cmd.Mode)
	if !ok {
		return nil, unsupportedModeError("deck", rc.Cmd.Mode)
	}
	return f.executeStandardDeck(rc, recommendType)
}

func deckRecommendType(mode string) (string, bool) {
	switch mode {
	case deckEventCommand:
		return "event", true
	case deckChallengeCommand:
		return "challenge", true
	case deckNoEventCommand:
		return "no_event", true
	case deckBonusCommand:
		return "bonus", true
	default:
		return "", false
	}
}

func buildDeckDoneText(query deck.AutoQuery) string {
	done := i18n.M("common.processed", i18n.Data{"Summary": formatDeckQuerySummary(query)})
	if query.RecommendType == "event" {
		return i18n.LinesText([]i18n.Message{done, i18n.M("deck.done_toolbox_hint")})
	}
	return done.String()
}

func (f *deckFamily) executeStandardDeck(rc *RequestContext, recommendType string) (onebot11.Message, error) {
	q := deck.AutoQuery{Region: rc.Cmd.Region, RecommendType: recommendType}
	mergeParams(rc.Cmd.Params, &q)
	var targetParams deckUserTargetParams
	mergeParams(rc.Cmd.Params, &targetParams)
	detail, snapshot, region, publicResp, err := f.resolveRenderProfileSnapshotAndPublic(rc, targetParams.Selector, q.UseCurrentDeck)
	if err != nil {
		return nil, err
	}
	q.Region = region
	if detail != nil {
		q.Profile = detail
	}
	q.PublicProfileResp = publicResp
	if err := resolveDeckCharacterSelections(rc.Ctx, &q, rc.svc().characters); err != nil {
		return nil, err
	}
	applyDefaultChallengeDeckAutoQueryMusic(&q)
	if err := resolveDeckMusicSelection(&q, rc.Music()); err != nil {
		return nil, err
	}

	deckCtrl := f.decks.WithContext(rc.Ctx)
	if snapshot != nil {
		deckCtrl = deckCtrl.WithSnapshot(snapshot)
	}

	data, err := deckCtrl.RenderAutoRecommendImage(q)
	if err != nil {
		return nil, err
	}
	image, imageErr := rc.RenderedImageMessage(data)
	if imageErr != nil {
		return nil, imageErr
	}
	return append(onebot11.Message{onebot11.Text(buildDeckDoneText(q))}, image...), nil
}

func (f *deckFamily) executeMySekaiDeck(rc *RequestContext) (onebot11.Message, error) {
	var combined struct {
		Deck  json.RawMessage `json:"deck"`
		Query userQueryParams `json:"query"`
	}
	mergeParams(rc.Cmd.Params, &combined)
	regionStr := regionWithDefault(rc.Cmd.Region)
	if !rc.svc().mysekaiGate.isDeckRegionAllowed(rc.Cmd, regionStr) {
		return rc.svc().mysekaiGate.reject(rc)
	}
	query := deck.AutoQuery{Region: regionStr, RecommendType: "mysekai"}
	mergeParams(combined.Deck, &query)
	if isTheoreticalDeckQuery(query) {
		return f.executeTheoreticalMySekaiDeck(rc, query)
	}
	return f.executeTargetMySekaiDeck(rc, query, combined.Query, regionStr)
}

func (f *deckFamily) executeTheoreticalMySekaiDeck(rc *RequestContext, query deck.AutoQuery) (onebot11.Message, error) {
	if err := prepareMySekaiDeckQuery(rc, &query); err != nil {
		return nil, err
	}
	return f.renderMySekaiDeck(rc, query, nil)
}

func (f *deckFamily) executeTargetMySekaiDeck(rc *RequestContext, query deck.AutoQuery, params userQueryParams, regionStr string) (onebot11.Message, error) {
	if params.Mode == "" {
		params.Mode = "self"
		params.Platform = strings.TrimSpace(rc.Cmd.RequesterPlatform)
		params.PlatformUserID = strings.TrimSpace(rc.Cmd.RequesterUserID)
	}
	target, err := rc.resolveGameTarget(params, regionStr, rc.Cmd.RegionExplicit, accountdata.ExposureProfile)
	if err != nil {
		return nil, err
	}
	regionStr = resolvedTargetRegion(regionStr, target)
	if !rc.svc().mysekaiGate.isDeckRegionAllowed(rc.Cmd, regionStr) {
		return rc.svc().mysekaiGate.reject(rc)
	}
	platform, platformUserID := platformCredentials(params)
	targetSnapshot, err := rc.svc().snapshots.resolveTargetWithError(rc.Ctx, rc.Assets(), regionStr, platform, platformUserID, target.PJSKUserID, false)
	if err != nil {
		return nil, normalizeToolboxDataFetchError(err, "suite", target.Binding, rc.tempBindingNotice())
	}
	if target.Binding != nil && targetSnapshot == nil {
		return nil, suiteDataNotFoundError(target.Binding)
	}

	query.Region = regionStr
	if err := prepareMySekaiDeckQuery(rc, &query); err != nil {
		return nil, err
	}
	f.applyMySekaiDeckProfile(rc, &query, target, regionStr, targetSnapshot)
	return f.renderMySekaiDeck(rc, query, targetSnapshot)
}

func prepareMySekaiDeckQuery(rc *RequestContext, query *deck.AutoQuery) error {
	explicitEventSelection := hasExplicitMySekaiEventSelection(*query)
	if err := resolveDeckCharacterSelections(rc.Ctx, query, rc.svc().characters); err != nil {
		return err
	}
	applyDefaultChallengeDeckAutoQueryMusic(query)
	if !explicitEventSelection {
		preserveImplicitMysekaiWorldBloomMetadata(query)
	}
	return resolveDeckMusicSelection(query, rc.Music())
}

func hasExplicitMySekaiEventSelection(query deck.AutoQuery) bool {
	return query.EventID != nil ||
		strings.TrimSpace(query.EventMEUnit) != "" ||
		strings.TrimSpace(query.EventUnit) != "" ||
		strings.TrimSpace(query.EventAttr) != "" ||
		query.WorldBloomEventTurn != nil ||
		query.WorldBloomFinaleTurn != nil ||
		query.WorldBloomCharacterID != nil ||
		strings.TrimSpace(query.WorldBloomCharacterQuery) != ""
}

func (f *deckFamily) applyMySekaiDeckProfile(rc *RequestContext, query *deck.AutoQuery, target ResolvedGameTarget, regionStr string, targetSnapshot rendersnapshot.Snapshot) {
	// The snapshot is already resolved, so the profile wait is alone on the
	// critical path: it gets the soft deadline unless the current deck,
	// which only the live profile has, is wanted.
	resp := resolveDeckPublicProfileForTarget(rc, target, regionStr, profileWait{full: query.UseCurrentDeck})
	if resp == nil {
		return
	}
	query.PublicProfileResp = resp
	if f.profiles == nil {
		return
	}
	profileQuery := profile.Query{Region: regionStr, Visible: target.UIDVisible, BgSettings: target.BgSettings}
	finishBuild := measurePayloadBuild(rc.Ctx)
	detail, err := f.profiles.WithContext(rc.Ctx).BuildDetailedProfileCardFromAPIWithSnapshot(profileQuery, resp, targetSnapshot)
	finishBuild()
	if err == nil {
		query.Profile = detail
	}
}

func (f *deckFamily) renderMySekaiDeck(rc *RequestContext, query deck.AutoQuery, targetSnapshot rendersnapshot.Snapshot) (onebot11.Message, error) {
	deckCtrl := f.decks.WithContext(rc.Ctx)
	if targetSnapshot != nil {
		deckCtrl = deckCtrl.WithSnapshot(targetSnapshot)
	}
	data, err := deckCtrl.RenderAutoRecommendImage(query)
	if err != nil {
		return nil, err
	}
	image, err := rc.RenderedImageMessage(data)
	if err != nil {
		return nil, err
	}
	return append(onebot11.Message{onebot11.Text(buildDeckDoneText(query))}, image...), nil
}

// recommendDisabledMessage is the reply of a deck recommendation while
// pjsk_render.deck_recommend.disable is set: the configured reason, or the
// generic notice. Other deck modes (score up) are never disabled.
func (f *deckFamily) recommendDisabledMessage(rc *RequestContext) (string, bool) {
	if rc == nil || rc.Cmd == nil || !isDeckRecommendMode(rc.Cmd.Mode) {
		return "", false
	}
	if !f.config.recommendDisabled {
		return "", false
	}
	reason := strings.TrimSpace(f.config.disableReason)
	if reason == "" {
		return i18n.T("deck.disabled"), true
	}
	return i18n.T("deck.disabled_reason", i18n.Data{"Reason": reason}), true
}

func isDeckRecommendMode(mode string) bool {
	switch mode {
	case deckEventCommand, deckChallengeCommand, deckNoEventCommand, deckBonusCommand, deckMySekaiCommand:
		return true
	default:
		return false
	}
}

func preserveImplicitMysekaiWorldBloomMetadata(q *deck.AutoQuery) {
	if q == nil {
		return
	}
	if q.WorldBloomCharacterID != nil && *q.WorldBloomCharacterID > 0 {
		q.MetadataWorldBloomCharacterID = drawing.IntPtr(*q.WorldBloomCharacterID)
	}
	q.EventID = nil
	q.EventUnit = ""
	q.EventAttr = ""
	q.WorldBloomEventTurn = nil
	q.WorldBloomFinaleTurn = nil
	q.MetadataWorldBloomFinale = false
	q.WorldBloomCharacterID = nil
	q.WorldBloomCharacterQuery = ""
}

func isTheoreticalDeckQuery(q deck.AutoQuery) bool {
	return !q.UseCurrentDeck && (q.MaxProfile || q.SubMaxProfile)
}
