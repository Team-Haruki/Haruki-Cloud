package handler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	renderregion "haruki-cloud/internal/pjsk/region"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	"haruki-cloud/internal/pjsk/render/deck"
	renderevent "haruki-cloud/internal/pjsk/render/event"
	"haruki-cloud/internal/pjsk/render/masterdata"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/pjsk/drawing"
	"haruki-cloud/utils/usererror"
)

func resolveDeckCharacterSelections(ctx context.Context, q *deck.AutoQuery, app *renderapp.App) error {
	if q == nil {
		return nil
	}

	region := renderregion.WithDefault(renderregion.Normalize(q.Region))

	if err := resolveDeckEventAndWorldBloomSelection(ctx, q, app, region); err != nil {
		return err
	}
	if err := resolveDeckForcedLeaderSelection(ctx, q, app, region); err != nil {
		return err
	}
	if err := resolveDeckWorldBloomCharacterQuery(ctx, q, app, region); err != nil {
		return err
	}
	if err := resolveDeckChallengeCharacterQuery(ctx, q, app, region); err != nil {
		return err
	}
	if err := resolveDeckFixedCharacterQueries(ctx, q, app, region); err != nil {
		return err
	}
	if err := validateDeckCharacterIDs(q.FixedCharacters); err != nil {
		return err
	}
	return nil
}

func resolveDeckForcedLeaderSelection(ctx context.Context, q *deck.AutoQuery, app *renderapp.App, region renderregion.Value) error {
	if !isResolvedDeckWorldBloomFinale(q) {
		q.ForcedLeaderCharacterID = nil
		q.ForcedLeaderCharacterQuery = ""
		return nil
	}
	if q.ForcedLeaderCharacterID != nil || strings.TrimSpace(q.ForcedLeaderCharacterQuery) == "" {
		return nil
	}
	charID, err := resolveGameCharacterIDByQuery(ctx, app, region, q.ForcedLeaderCharacterQuery, "deck")
	if err != nil {
		return err
	}
	q.ForcedLeaderCharacterID = drawing.IntPtr(charID)
	q.ForcedLeaderCharacterQuery = ""
	return nil
}

func resolveDeckWorldBloomCharacterQuery(ctx context.Context, q *deck.AutoQuery, app *renderapp.App, region renderregion.Value) error {
	if q.WorldBloomCharacterID != nil || strings.TrimSpace(q.WorldBloomCharacterQuery) == "" {
		return nil
	}
	charID, err := resolveGameCharacterIDByQuery(ctx, app, region, q.WorldBloomCharacterQuery, "deck")
	if err != nil {
		return err
	}
	q.WorldBloomCharacterID = drawing.IntPtr(charID)
	q.WorldBloomCharacterQuery = ""
	if strings.TrimSpace(q.EventUnit) == "" {
		q.EventUnit = resolveDeckCharacterUnit(charID)
	}
	return nil
}

func resolveDeckChallengeCharacterQuery(ctx context.Context, q *deck.AutoQuery, app *renderapp.App, region renderregion.Value) error {
	if q.ChallengeLiveCharacterID != nil || strings.TrimSpace(q.ChallengeLiveCharacterQuery) == "" {
		return nil
	}
	charID, err := resolveGameCharacterIDByQuery(ctx, app, region, q.ChallengeLiveCharacterQuery, "deck")
	if err == nil {
		q.ChallengeLiveCharacterID = drawing.IntPtr(charID)
		q.ChallengeLiveCharacterQuery = ""
		return nil
	}
	if strings.TrimSpace(q.MusicQuery) == "" && isCharacterNotFoundError(err) {
		assignDeckFallbackMusicQuery(q, q.ChallengeLiveCharacterQuery)
		q.ChallengeLiveCharacterQuery = ""
		return nil
	}
	return err
}

func resolveDeckFixedCharacterQueries(ctx context.Context, q *deck.AutoQuery, app *renderapp.App, region renderregion.Value) error {
	for _, raw := range q.FixedCharacterQueries {
		charID, err := resolveGameCharacterIDByQuery(ctx, app, region, raw, "deck")
		if err != nil {
			return err
		}
		q.FixedCharacters = append(q.FixedCharacters, charID)
	}
	q.FixedCharacterQueries = nil
	return nil
}

func prepareDeckWorldBloomFinaleSimulation(q *deck.AutoQuery, turn int) error {
	if q == nil {
		return nil
	}
	if q.ForcedLeaderCharacterID == nil && strings.TrimSpace(q.ForcedLeaderCharacterQuery) == "" {
		return usererror.Misuse(i18n.M("deck.wl.finale_needs_leader", i18n.Data{"UserTurn": i18n.UserNumber(turn)}))
	}

	q.EventID = nil
	q.WorldBloomFinaleTurn = drawing.IntPtr(turn)
	q.WorldBloomEventTurn = nil
	q.MetadataWorldBloomFinale = true
	q.WorldBloomCharacterID = nil
	q.WorldBloomCharacterQuery = ""
	q.EventUnit = ""
	q.EventAttr = ""
	return nil
}

func resolveDeckEventAndWorldBloomSelection(ctx context.Context, q *deck.AutoQuery, app *renderapp.App, region renderregion.Value) error {
	resolver := deckEventSelectionResolver{ctx: ctx, query: q, app: app, region: region, events: deckEventSelector(app, region)}
	return resolver.resolve()
}

// deckEventSelector reads the region's event master data through its
// provider; without one, every data lookup fails.
func deckEventSelector(app *renderapp.App, region renderregion.Value) deck.EventSelector {
	selector := deck.EventSelector{Region: region}
	if app == nil {
		return selector
	}
	if source := app.ProviderForRegion(region); source != nil {
		if events := source.Events(); events != nil {
			selector.Source = events
		}
	}
	return selector
}

type deckEventSelectionResolver struct {
	ctx       context.Context
	query     *deck.AutoQuery
	app       *renderapp.App
	region    renderregion.Value
	events    deck.EventSelector
	eventID   int
	eventInfo *masterdata.Event
	chapters  []*masterdata.WorldBloom
}

func (r *deckEventSelectionResolver) resolve() error {
	if r.query == nil || r.query.EventMEUnit != "" {
		return nil
	}
	if stop, err := r.resolveFinaleSelection(); stop || err != nil {
		return err
	}
	if r.app == nil {
		return nil
	}
	if stop, err := r.resolveTurnSelection(); stop || err != nil {
		return err
	}
	if r.hasStandaloneSimulationSelection() {
		return nil
	}
	if stop, err := r.ensureEventSelection(); stop || err != nil {
		return err
	}
	if stop, err := r.loadEvent(); stop || err != nil {
		return err
	}
	if !renderevent.IsWorldBloom(r.eventInfo) {
		return r.resolveNonWorldBloom()
	}
	return r.resolveWorldBloom()
}

func (r *deckEventSelectionResolver) resolveFinaleSelection() (bool, error) {
	q := r.query
	if q.WorldBloomFinaleTurn != nil && *q.WorldBloomFinaleTurn > 0 {
		turn := *q.WorldBloomFinaleTurn
		eventInfo, err := r.events.FinaleEventByTurn(r.ctx, turn)
		if err != nil {
			var futureTurnErr *deck.FutureWorldBloomFinaleTurnError
			if errors.As(err, &futureTurnErr) && shouldKeepDeckWorldBloomSimulationSelection(q) {
				return true, prepareDeckWorldBloomFinaleSimulation(q, turn)
			}
			return true, err
		}
		q.EventID = drawing.IntPtr(eventInfo.ID)
		q.WorldBloomFinaleTurn = nil
		q.MetadataWorldBloomFinale = true
	}
	if !isResolvedDeckWorldBloomFinale(q) {
		return false, nil
	}
	normalizeDeckWorldBloomFinaleSelection(q)
	return true, nil
}

func (r *deckEventSelectionResolver) resolveTurnSelection() (bool, error) {
	q := r.query
	if q.WorldBloomEventTurn == nil || *q.WorldBloomEventTurn <= 0 {
		return false, nil
	}
	turn := *q.WorldBloomEventTurn
	if err := resolveDeckWorldBloomTurnCharacterSelection(r.ctx, q, r.app, r.region); err != nil {
		return true, err
	}
	eventInfo, err := r.events.EventByTurnSelection(r.ctx, q)
	if err != nil {
		var futureTurnErr *deck.FutureWorldBloomTurnError
		if errors.As(err, &futureTurnErr) && shouldKeepDeckWorldBloomSimulationSelection(q) {
			return true, nil
		}
		return true, err
	}
	q.EventID = drawing.IntPtr(eventInfo.ID)
	q.MetadataWorldBloomEventTurn = drawing.IntPtr(turn)
	q.WorldBloomEventTurn = nil
	return false, nil
}

func (r *deckEventSelectionResolver) hasStandaloneSimulationSelection() bool {
	q := r.query
	return !hasPendingDeckWorldBloomSelection(q) && (strings.TrimSpace(q.EventUnit) != "" || strings.TrimSpace(q.EventAttr) != "")
}

func (r *deckEventSelectionResolver) ensureEventSelection() (bool, error) {
	q := r.query
	if q.EventID != nil && *q.EventID > 0 {
		return false, nil
	}
	if !shouldResolveDeckEventByRecommendType(q.RecommendType) {
		return true, nil
	}
	eventInfo, err := r.events.PickAutoEvent(r.ctx, q.RecommendType)
	if err == nil && eventInfo != nil {
		q.EventID = drawing.IntPtr(eventInfo.ID)
		return false, nil
	}
	if shouldFallbackDeckEventRecommendToNoEvent(q) {
		clearDeckAutoEventSelection(q)
		q.RecommendType = "no_event"
	}
	return true, nil
}

func (r *deckEventSelectionResolver) loadEvent() (bool, error) {
	r.eventID = *r.query.EventID
	eventInfo, err := r.events.EventByID(r.ctx, r.eventID)
	if err != nil {
		if isEventNotFoundError(err) {
			return true, eventNotFoundInRegionError(r.region, r.eventID)
		}
		return true, fmt.Errorf("query deck event %d failed: %w", r.eventID, err)
	}
	if err := r.events.EnsureUnlocked(r.ctx, eventInfo); err != nil {
		return true, err
	}
	r.eventInfo = eventInfo
	return false, nil
}

func (r *deckEventSelectionResolver) resolveNonWorldBloom() error {
	q := r.query
	if q.WorldBloomCharacterQuery != "" && isDeckWorldBloomSelectorQuery(q.WorldBloomCharacterQuery) {
		return usererror.Invalid(i18n.M("deck.wl.not_wl_event", i18n.Data{"Event": eventLabel(r.region.String(), r.eventID)}))
	}
	q.WorldBloomCharacterID = nil
	return nil
}

func (r *deckEventSelectionResolver) resolveWorldBloom() error {
	chapters, err := r.events.WorldBloomChapters(r.ctx, r.eventID)
	if err != nil {
		return err
	}
	r.chapters = chapters
	if renderevent.HasFinaleChapter(chapters) {
		r.query.MetadataWorldBloomFinale = true
		normalizeDeckWorldBloomFinaleSelection(r.query)
		return nil
	}
	if err := r.tryMusicCharacterSelections(); err != nil {
		return err
	}
	if r.query.WorldBloomCharacterID != nil && *r.query.WorldBloomCharacterID > 0 {
		return r.resolveCharacterID()
	}
	if resolved, err := r.resolveCharacterQuery(); resolved || err != nil {
		return err
	}
	return r.selectDefaultChapter()
}

func (r *deckEventSelectionResolver) tryMusicCharacterSelections() error {
	q := r.query
	if hasNoDeckWorldBloomCharacter(q) {
		if err := tryResolveDeckMusicQueryAsWorldBloomCharacter(r.ctx, q, r.app, r.region, r.chapters); err != nil {
			return err
		}
	}
	if hasNoDeckWorldBloomCharacter(q) {
		if err := tryResolveDeckMusicCompareQueryAsWorldBloomCharacter(r.ctx, q, r.app, r.region, r.chapters); err != nil {
			return err
		}
	}
	if hasNoDeckWorldBloomCharacter(q) {
		return tryResolveDeckMusicQueryPrefixAsWorldBloomCharacter(r.ctx, q, r.app, r.region, r.chapters)
	}
	return nil
}

func hasNoDeckWorldBloomCharacter(q *deck.AutoQuery) bool {
	return q.WorldBloomCharacterID == nil && strings.TrimSpace(q.WorldBloomCharacterQuery) == ""
}

func (r *deckEventSelectionResolver) resolveCharacterID() error {
	charID := *r.query.WorldBloomCharacterID
	if !renderevent.HasChapterCharacter(r.chapters, charID) {
		return usererror.Invalid(i18n.M("sk.wl.no_character_chapter", i18n.Data{"Event": eventLabel(r.region.String(), r.eventID), "Character": characterLabel(r.ctx, r.app, charID)}))
	}
	ensureDeckWorldBloomEventTurnMetadata(r.ctx, r.events, r.eventInfo, r.chapters, r.query)
	return nil
}

func (r *deckEventSelectionResolver) resolveCharacterQuery() (bool, error) {
	q := r.query
	query := strings.TrimSpace(q.WorldBloomCharacterQuery)
	if query == "" {
		return false, nil
	}
	chapter, err := resolveTrackerWorldBloomChapterSelection(r.ctx, r.app, r.region, r.eventInfo, r.chapters, query)
	if err != nil {
		if !isCharacterNotFoundError(err) {
			return true, err
		}
		if strings.TrimSpace(q.MusicQuery) == "" {
			assignDeckFallbackMusicQuery(q, query)
		}
		q.WorldBloomCharacterQuery = ""
		return false, nil
	}
	return true, r.applyChapterCharacter(chapter)
}

func (r *deckEventSelectionResolver) selectDefaultChapter() error {
	chapter := renderevent.DefaultChapter(r.eventInfo, r.chapters, time.Now().UnixMilli())
	if chapter == nil {
		return missingDeckWorldBloomChapterError(r.query, r.eventID)
	}
	return r.applyChapterCharacter(chapter)
}

func (r *deckEventSelectionResolver) applyChapterCharacter(chapter *masterdata.WorldBloom) error {
	charID := renderevent.ChapterCharacterID(chapter)
	if charID <= 0 {
		return usererror.New(usererror.CodeUnavailable, i18n.M("sk.wl.chapter_incomplete", i18n.Data{"Event": eventLabel(r.region.String(), r.eventID)}))
	}
	r.query.WorldBloomCharacterID = drawing.IntPtr(charID)
	r.query.WorldBloomCharacterQuery = ""
	if strings.TrimSpace(r.query.EventUnit) == "" {
		r.query.EventUnit = resolveDeckCharacterUnit(charID)
	}
	ensureDeckWorldBloomEventTurnMetadata(r.ctx, r.events, r.eventInfo, r.chapters, r.query)
	return nil
}

func isResolvedDeckWorldBloomFinale(q *deck.AutoQuery) bool {
	return q != nil && (q.MetadataWorldBloomFinale || (q.EventID != nil && *q.EventID == deck.WorldBloomFinaleEventID))
}

func normalizeDeckWorldBloomFinaleSelection(q *deck.AutoQuery) {
	if q == nil {
		return
	}
	q.MetadataWorldBloomFinale = true
	if q.ForcedLeaderCharacterID == nil && q.WorldBloomCharacterID != nil && *q.WorldBloomCharacterID > 0 {
		q.ForcedLeaderCharacterID = drawing.IntPtr(*q.WorldBloomCharacterID)
	}
	if strings.TrimSpace(q.ForcedLeaderCharacterQuery) == "" && q.WorldBloomCharacterQuery != "" && !isDeckWorldBloomSelectorQuery(q.WorldBloomCharacterQuery) {
		q.ForcedLeaderCharacterQuery = q.WorldBloomCharacterQuery
	}
	q.WorldBloomCharacterID = nil
	q.WorldBloomCharacterQuery = ""
	q.WorldBloomEventTurn = nil
	q.WorldBloomFinaleTurn = nil
	q.EventUnit = ""
}

func ensureDeckWorldBloomEventTurnMetadata(ctx context.Context, events deck.EventSelector, eventInfo *masterdata.Event, chapters []*masterdata.WorldBloom, q *deck.AutoQuery) {
	if q == nil || q.MetadataWorldBloomEventTurn != nil {
		return
	}
	characterID := 0
	if q.WorldBloomCharacterID != nil && *q.WorldBloomCharacterID > 0 {
		characterID = *q.WorldBloomCharacterID
	}
	if turn := events.EventTurn(ctx, eventInfo, chapters, characterID, q.EventUnit); turn > 0 {
		q.MetadataWorldBloomEventTurn = drawing.IntPtr(turn)
	}
}

func resolveDeckWorldBloomTurnCharacterSelection(ctx context.Context, q *deck.AutoQuery, app *renderapp.App, region renderregion.Value) error {
	if q == nil || app == nil {
		return nil
	}
	if q.WorldBloomCharacterID != nil && *q.WorldBloomCharacterID > 0 {
		return nil
	}

	query := strings.TrimSpace(q.WorldBloomCharacterQuery)
	if query == "" || isDeckWorldBloomSelectorQuery(query) {
		return nil
	}

	charID, err := resolveGameCharacterIDByQuery(ctx, app, region, query, "deck")
	if err != nil {
		return err
	}

	q.WorldBloomCharacterID = drawing.IntPtr(charID)
	q.WorldBloomCharacterQuery = ""
	if strings.TrimSpace(q.EventUnit) == "" {
		q.EventUnit = resolveDeckCharacterUnit(charID)
	}
	return nil
}

func hasPendingDeckWorldBloomSelection(q *deck.AutoQuery) bool {
	if q == nil {
		return false
	}
	return (q.WorldBloomEventTurn != nil && *q.WorldBloomEventTurn > 0) ||
		(q.WorldBloomCharacterID != nil && *q.WorldBloomCharacterID > 0) ||
		strings.TrimSpace(q.WorldBloomCharacterQuery) != ""
}

func tryResolveDeckMusicQueryAsWorldBloomCharacter(
	ctx context.Context,
	q *deck.AutoQuery,
	app *renderapp.App,
	region renderregion.Value,
	chapters []*masterdata.WorldBloom,
) error {
	if q == nil || app == nil {
		return nil
	}

	query := strings.TrimSpace(q.MusicQuery)
	if query == "" {
		return nil
	}

	charID, err := resolveGameCharacterIDByQuery(ctx, app, region, query, "deck")
	if err != nil {
		if isCharacterNotFoundError(err) {
			return nil
		}
		return err
	}
	if !renderevent.HasChapterCharacter(chapters, charID) {
		return nil
	}

	q.WorldBloomCharacterID = drawing.IntPtr(charID)
	q.MusicQuery = ""
	if strings.TrimSpace(q.EventUnit) == "" {
		q.EventUnit = resolveDeckCharacterUnit(charID)
	}
	return nil
}

func tryResolveDeckMusicQueryPrefixAsWorldBloomCharacter(
	ctx context.Context,
	q *deck.AutoQuery,
	app *renderapp.App,
	region renderregion.Value,
	chapters []*masterdata.WorldBloom,
) error {
	if q == nil || app == nil {
		return nil
	}

	query := strings.TrimSpace(q.MusicQuery)
	fields := strings.Fields(query)
	if len(fields) < 2 {
		return nil
	}

	for split := len(fields) - 1; split >= 1; split-- {
		charID, musicQuery, matched, err := resolveDeckMusicPrefixCandidate(ctx, app, region, chapters, fields, split)
		if err != nil {
			return err
		}
		if !matched {
			continue
		}
		q.WorldBloomCharacterID = drawing.IntPtr(charID)
		q.MusicQuery = musicQuery
		if strings.TrimSpace(q.EventUnit) == "" {
			q.EventUnit = resolveDeckCharacterUnit(charID)
		}
		return nil
	}

	return nil
}

func resolveDeckMusicPrefixCandidate(ctx context.Context, app *renderapp.App, region renderregion.Value, chapters []*masterdata.WorldBloom, fields []string, split int) (int, string, bool, error) {
	charQuery := strings.TrimSpace(strings.Join(fields[:split], " "))
	musicQuery := strings.TrimSpace(strings.Join(fields[split:], " "))
	if charQuery == "" || musicQuery == "" {
		return 0, "", false, nil
	}
	charID, err := resolveGameCharacterIDByQuery(ctx, app, region, charQuery, "deck")
	if err != nil {
		if isCharacterNotFoundError(err) {
			return 0, "", false, nil
		}
		return 0, "", false, err
	}
	if !renderevent.HasChapterCharacter(chapters, charID) {
		return 0, "", false, nil
	}
	return charID, musicQuery, true, nil
}

func tryResolveDeckMusicCompareQueryAsWorldBloomCharacter(
	ctx context.Context,
	q *deck.AutoQuery,
	app *renderapp.App,
	region renderregion.Value,
	chapters []*masterdata.WorldBloom,
) error {
	if q == nil || !q.MusicCompare || len(q.MusicCompareQueries) == 0 {
		return nil
	}

	queries := make([]string, 0, len(q.MusicCompareQueries))
	for _, raw := range q.MusicCompareQueries {
		if query := strings.TrimSpace(raw); query != "" {
			queries = append(queries, query)
		}
	}
	if len(queries) == 0 {
		return nil
	}

	for split := len(queries); split >= 1; split-- {
		charQuery := strings.TrimSpace(strings.Join(queries[:split], " "))
		charID, err := resolveDeckWorldBloomCharacterCandidateID(ctx, app, region, charQuery)
		if err != nil {
			return err
		}
		if charID <= 0 || !renderevent.HasChapterCharacter(chapters, charID) {
			continue
		}

		q.WorldBloomCharacterID = drawing.IntPtr(charID)
		q.MusicCompareQueries = append([]string(nil), queries[split:]...)
		if strings.TrimSpace(q.EventUnit) == "" {
			q.EventUnit = resolveDeckCharacterUnit(charID)
		}
		return nil
	}

	return nil
}

func resolveDeckWorldBloomCharacterCandidateID(ctx context.Context, app *renderapp.App, region renderregion.Value, raw string) (int, error) {
	if charID, _ := resolveDeckCharacterToken(raw); charID > 0 {
		return charID, nil
	}
	if app == nil || len(app.OrderedProviders()) == 0 {
		return 0, nil
	}

	charID, err := resolveGameCharacterIDByQuery(ctx, app, region, raw, "deck")
	if err != nil {
		if isCharacterNotFoundError(err) {
			return 0, nil
		}
		return 0, err
	}
	return charID, nil
}

func shouldResolveDeckEventByRecommendType(recommendType string) bool {
	switch strings.ToLower(strings.TrimSpace(recommendType)) {
	case "event", "bonus", "mysekai":
		return true
	default:
		return false
	}
}

func isDeckWorldBloomSelectorQuery(query string) bool {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "wl" {
		return true
	}
	if _, ok := renderevent.ParseChapterNo(query); ok {
		return true
	}
	return strings.HasPrefix(query, "wl")
}

func shouldFallbackDeckEventRecommendToNoEvent(q *deck.AutoQuery) bool {
	if q == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(q.RecommendType), "event")
}

func clearDeckAutoEventSelection(q *deck.AutoQuery) {
	if q == nil {
		return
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

func missingDeckWorldBloomChapterError(q *deck.AutoQuery, eventID int) error {
	switch strings.ToLower(strings.TrimSpace(q.RecommendType)) {
	case "mysekai":
		return usererror.Misuse(i18n.M("deck.wl.chapter_required_mysekai", i18n.Data{"UserEventID": i18n.UserNumber(eventID)}))
	default:
		return usererror.Misuse(i18n.M("deck.wl.chapter_required", i18n.Data{"UserEventID": i18n.UserNumber(eventID)}))
	}
}

func shouldKeepDeckWorldBloomSimulationSelection(q *deck.AutoQuery) bool {
	if q == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(q.RecommendType), "event") ||
		strings.EqualFold(strings.TrimSpace(q.RecommendType), "mysekai")
}
