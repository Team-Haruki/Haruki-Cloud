package event

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/assets"
	"haruki-cloud/internal/pjsk/render/masterdata"
	"haruki-cloud/internal/pjsk/render/provider"
	"haruki-cloud/internal/pjsk/render/snapshot"
	"haruki-cloud/utils/usererror"
)

// RecordSource is the master data the event record reads.
type RecordSource struct {
	Events    provider.EventProvider
	Education provider.EducationProvider
}

// RecordHistories are the event record rows: one per regular event and one
// per World Link chapter, each sorted best rank first.
type RecordHistories struct {
	Events      []drawing.EventHistory
	WorldBlooms []drawing.EventHistory
	// RankNote explains snapshot ranks in regions whose suite ranks are not
	// trusted; nil for JP.
	RankNote *string
}

// errNoRecordHistory reports a snapshot without any event history row.
var errNoRecordHistory = errors.New("event record requires at least one history entry")

// HasRecordHistorySource reports whether the snapshot holds any data the
// event record can list.
func HasRecordHistorySource(rawData *snapshot.RawUserData) bool {
	if rawData == nil {
		return false
	}
	return len(rawData.UserEvents) > 0 ||
		len(rawData.UserWorldBlooms) > 0 ||
		len(rawData.UserEventResults) > 0 ||
		len(rawData.UserHonors) > 0 ||
		len(rawData.UserProfileHonors) > 0
}

// BuildRecordHistories builds the event record rows from the player's
// snapshot and the region's event master data.
func BuildRecordHistories(ctx context.Context, source RecordSource, region renderregion.Value, rawData *snapshot.RawUserData, assetHelper *assets.AssetHelper) (*RecordHistories, error) {
	if source.Events == nil {
		return nil, usererror.Misconfigured(errors.New("event record unavailable: event master data not configured"))
	}
	if rawData == nil || !HasRecordHistorySource(rawData) {
		return nil, errNoRecordHistory
	}
	builder := eventRecordBuilder{ctx: ctx, source: source, region: region, rawData: rawData, assetHelper: assetHelper}
	builder.rankByEvent = eventRecordRanks(rawData)
	if err := builder.loadMasterData(); err != nil {
		return nil, err
	}
	builder.prepareRankDisplays()
	builder.buildRegularEntries()
	builder.buildWorldBloomEntries()
	if len(builder.eventInfo) == 0 && len(builder.wlEventInfo) == 0 {
		return nil, errNoRecordHistory
	}
	sortEventHistory(builder.eventInfo)
	sortEventHistory(builder.wlEventInfo)
	return &RecordHistories{Events: builder.eventInfo, WorldBlooms: builder.wlEventInfo, RankNote: recordRankNote(region)}, nil
}

type eventMasterEntry = map[string]any

type eventRecordBuilder struct {
	ctx                    context.Context
	source                 RecordSource
	region                 renderregion.Value
	assetHelper            *assets.AssetHelper
	rawData                *snapshot.RawUserData
	rankByEvent            map[int]int
	eventMaster            map[int]eventMasterEntry
	eventRankBoundaries    map[int]map[int]struct{}
	eventHonorTiers        map[int]map[int]int
	worldBloomEventIDs     map[int]struct{}
	rankDisplayByEvent     map[int]eventRecordHonorRankDisplay
	wlRankDisplayByChapter map[eventRecordWorldBloomChapterKey]eventRecordHonorRankDisplay
	regionString           string
	eventInfo              []drawing.EventHistory
	eventInfoByID          map[int]int
	wlEventInfo            []drawing.EventHistory
	wlEventInfoByKey       map[eventRecordWorldBloomChapterKey]int
}

func eventRecordRanks(rawData *snapshot.RawUserData) map[int]int {
	ranks := make(map[int]int, len(rawData.UserEventResults))
	for _, result := range rawData.UserEventResults {
		ranks[result.EventID] = result.Rank
	}
	for _, userEvent := range rawData.UserEvents {
		if userEvent.EventID <= 0 || userEvent.Rank <= 0 {
			continue
		}
		if _, exists := ranks[userEvent.EventID]; !exists {
			ranks[userEvent.EventID] = userEvent.Rank
		}
	}
	return ranks
}

func (b *eventRecordBuilder) loadMasterData() error {
	records, err := b.source.Events.GetRankingRecords(b.ctx)
	if err != nil {
		return usererror.Unavailable(i18n.FeatureGameData, fmt.Errorf("event record: query event master data: %w", err))
	}
	if len(records) == 0 {
		return fmt.Errorf("event master data not available")
	}
	b.eventMaster = make(map[int]eventMasterEntry, len(records))
	b.eventRankBoundaries = make(map[int]map[int]struct{}, len(records))
	b.eventHonorTiers = make(map[int]map[int]int, len(records))
	b.worldBloomEventIDs = make(map[int]struct{})
	resourceBoxHonorIDs := eventRecordResourceBoxHonorIDs(b.ctx, b.source.Education, eventRankingRewardPurpose)
	for _, record := range records {
		if record != nil {
			b.addMasterEvent(record, resourceBoxHonorIDs)
		}
	}
	return nil
}

func (b *eventRecordBuilder) addMasterEvent(record *masterdata.EventRankingRecord, resourceBoxHonorIDs map[int][]int) {
	id := record.ID
	b.eventMaster[id] = eventMasterEntry{
		"id": id, "eventType": record.EventType, "assetbundleName": record.AssetBundleName, "name": record.Name,
		"startAt": float64(record.StartAt), "aggregateAt": float64(record.AggregateAt),
		"rankingAnnounceAt": float64(record.RankingAnnounceAt), "closedAt": float64(record.ClosedAt),
	}
	rewardRanges := json.RawMessage(record.RankingRewardRanges)
	if boundaries := eventRecordRankBoundaries(rewardRanges); len(boundaries) > 0 {
		b.eventRankBoundaries[id] = boundaries
	}
	if tiers := eventRecordHonorTiers(rewardRanges, resourceBoxHonorIDs); len(tiers) > 0 {
		b.eventHonorTiers[id] = tiers
	}
	if record.EventType == WorldBloomEventType {
		b.worldBloomEventIDs[id] = struct{}{}
	}
}

func (b *eventRecordBuilder) prepareRankDisplays() {
	dropUntrustedEventRecordSnapshotRanks(b.region, b.rankByEvent, b.eventRankBoundaries)
	b.rankDisplayByEvent = buildEventRecordHonorRankDisplays(b.rawData, b.eventMaster, b.eventHonorTiers)
	b.wlRankDisplayByChapter = buildEventRecordWorldBloomChapterHonorRankDisplays(b.ctx, b.source, b.rawData, b.eventMaster)
	b.regionString = strings.ToLower(strings.TrimSpace(b.region.String()))
	if b.regionString == "" {
		b.regionString = renderregion.JP.String()
	}
}

func (b *eventRecordBuilder) buildRegularEntries() {
	b.eventInfo = make([]drawing.EventHistory, 0)
	b.eventInfoByID = make(map[int]int)
	b.appendUserEventEntries()
	b.appendHonorDisplayEntries()
	b.appendRankOnlyEntries()
}

func (b *eventRecordBuilder) appendUserEventEntries() {
	for _, userEvent := range b.rawData.UserEvents {
		history := b.newEventHistory(userEvent.EventID, drawing.IntPtr(userEvent.EventPoint))
		if history == nil {
			continue
		}
		b.applyEventDisplayAndRank(history, userEvent.EventID)
		b.appendEventHistory(userEvent.EventID, history)
	}
}

func (b *eventRecordBuilder) appendHonorDisplayEntries() {
	for eventID := range b.rankDisplayByEvent {
		if _, exists := b.eventInfoByID[eventID]; exists {
			continue
		}
		history := b.newEventHistory(eventID, nil)
		if history == nil {
			continue
		}
		b.applyEventDisplayAndRank(history, eventID)
		b.appendEventHistory(eventID, history)
	}
}

func (b *eventRecordBuilder) appendRankOnlyEntries() {
	for eventID, rank := range b.rankByEvent {
		if _, exists := b.eventInfoByID[eventID]; exists {
			continue
		}
		history := b.newEventHistory(eventID, nil)
		if history == nil {
			continue
		}
		history.Rank = drawing.IntPtr(rank)
		b.appendEventHistory(eventID, history)
	}
}

func (b *eventRecordBuilder) newEventHistory(eventID int, points *int) *drawing.EventHistory {
	history := buildEventHistoryFromMaster(b.eventMaster[eventID], eventID, points, b.assetHelper, b.regionString)
	if history != nil {
		_, history.IsWlEvent = b.worldBloomEventIDs[eventID]
	}
	return history
}

func (b *eventRecordBuilder) applyEventDisplayAndRank(history *drawing.EventHistory, eventID int) {
	if display, ok := b.rankDisplayByEvent[eventID]; ok {
		history.RankDisplay = drawing.StringPtr(display.text)
		history.RankTier = drawing.IntPtr(display.tier)
	}
	if rank, ok := b.rankByEvent[eventID]; ok {
		history.Rank = drawing.IntPtr(rank)
		history.RankDisplay = nil
		history.RankTier = nil
	}
}

func (b *eventRecordBuilder) appendEventHistory(eventID int, history *drawing.EventHistory) {
	b.eventInfo = append(b.eventInfo, *history)
	b.eventInfoByID[eventID] = len(b.eventInfo) - 1
}

func (b *eventRecordBuilder) buildWorldBloomEntries() {
	b.wlEventInfo = make([]drawing.EventHistory, 0, len(b.rawData.UserWorldBlooms))
	b.wlEventInfoByKey = make(map[eventRecordWorldBloomChapterKey]int)
	b.appendUserWorldBloomEntries()
	b.appendWorldBloomDisplayEntries()
}

func (b *eventRecordBuilder) appendUserWorldBloomEntries() {
	for _, worldBloom := range b.rawData.UserWorldBlooms {
		history := b.newWorldBloomHistory(worldBloom.EventID, worldBloom.GameCharacterID, drawing.IntPtr(worldBloom.WorldBloomChapterPoint))
		if history == nil {
			continue
		}
		key := eventRecordWorldBloomChapterKey{eventID: worldBloom.EventID, gameCharacterID: worldBloom.GameCharacterID}
		b.applyWorldBloomDisplay(history, key)
		if worldBloom.Rank > 0 {
			history.Rank = drawing.IntPtr(worldBloom.Rank)
			history.RankDisplay = nil
			history.RankTier = nil
		}
		b.appendWorldBloomHistory(key, history)
	}
}

func (b *eventRecordBuilder) appendWorldBloomDisplayEntries() {
	for key := range b.wlRankDisplayByChapter {
		if _, exists := b.wlEventInfoByKey[key]; exists {
			continue
		}
		history := b.newWorldBloomHistory(key.eventID, key.gameCharacterID, nil)
		if history == nil {
			continue
		}
		b.applyWorldBloomDisplay(history, key)
		b.appendWorldBloomHistory(key, history)
	}
}

func (b *eventRecordBuilder) newWorldBloomHistory(eventID int, gameCharacterID int, points *int) *drawing.EventHistory {
	history := buildEventHistoryFromMaster(b.eventMaster[eventID], eventID, points, b.assetHelper, b.regionString)
	if history == nil {
		return nil
	}
	history.IsWlEvent = true
	if gameCharacterID > 0 {
		history.WlCharaIconPath = drawing.StringPtr(assets.ResolveRegionAssetPath(
			b.assetHelper, b.regionString, fmt.Sprintf("character/character_sd_l/chr_sp_%d.png", gameCharacterID),
		))
	}
	return history
}

func (b *eventRecordBuilder) applyWorldBloomDisplay(history *drawing.EventHistory, key eventRecordWorldBloomChapterKey) {
	if display, ok := b.wlRankDisplayByChapter[key]; ok {
		history.RankDisplay = drawing.StringPtr(display.text)
		history.RankTier = drawing.IntPtr(display.tier)
	}
}

func (b *eventRecordBuilder) appendWorldBloomHistory(key eventRecordWorldBloomChapterKey, history *drawing.EventHistory) {
	b.wlEventInfo = append(b.wlEventInfo, *history)
	b.wlEventInfoByKey[key] = len(b.wlEventInfo) - 1
}

// Resource box purposes whose honors mark event and World Link chapter
// ranking rewards.
const (
	eventRankingRewardPurpose             = "event_ranking_reward"
	worldBloomChapterRankingRewardPurpose = "world_bloom_chapter_ranking_reward"
)

// eventRecordResourceBoxHonorIDs maps the purpose's resource boxes to the
// honors they grant.
func eventRecordResourceBoxHonorIDs(ctx context.Context, education provider.EducationProvider, purpose string) map[int][]int {
	if education == nil || ctx == nil {
		return nil
	}
	boxes := education.GetResourceBoxesByPurpose(ctx, purpose)
	out := make(map[int][]int)
	for _, box := range boxes {
		if box == nil || box.ID <= 0 {
			continue
		}
		details := make([]eventRecordRankingRewardDetail, 0, len(box.Details))
		for _, detail := range box.Details {
			details = append(details, eventRecordRankingRewardDetail{
				ResourceType: detail.ResourceType,
				ResourceID:   detail.ResourceID,
			})
		}
		eventRecordAddHonorDetails(out, box.ID, details)
	}
	return out
}

func buildEventRecordWorldBloomChapterHonorRankDisplays(ctx context.Context, source RecordSource, rawData *snapshot.RawUserData, eventMaster map[int]eventMasterEntry) map[eventRecordWorldBloomChapterKey]eventRecordHonorRankDisplay {
	if ctx == nil || source.Events == nil || rawData == nil || len(eventMaster) == 0 {
		return nil
	}
	userHonorIDs := collectEventRecordUserHonorIDs(rawData)
	if len(userHonorIDs) == 0 {
		return nil
	}
	resourceBoxHonorIDs := eventRecordResourceBoxHonorIDs(ctx, source.Education, worldBloomChapterRankingRewardPurpose)
	if len(resourceBoxHonorIDs) == 0 {
		return nil
	}
	now := eventRecordSnapshotNow(rawData)
	out := make(map[eventRecordWorldBloomChapterKey]eventRecordHonorRankDisplay)
	for eventID, master := range eventMaster {
		if stringVal(master, "eventType") != WorldBloomEventType {
			continue
		}
		appendEventRecordWorldBloomDisplays(ctx, out, source.Events, eventID, now, userHonorIDs, resourceBoxHonorIDs)
	}
	return out
}

type eventRecordRankingRewardRange struct {
	FromRank                   int                              `json:"fromRank"`
	ToRank                     int                              `json:"toRank"`
	EventRankingRewards        []eventRecordRankingReward       `json:"eventRankingRewards"`
	EventRankingRewards2       []eventRecordRankingReward       `json:"event_ranking_rewards"`
	EventRankingRewardDetails  []eventRecordRankingRewardDetail `json:"eventRankingRewardDetails"`
	EventRankingRewardDetails2 []eventRecordRankingRewardDetail `json:"event_ranking_reward_details"`
}

type eventRecordRankingReward struct {
	ResourceBoxID  int `json:"resourceBoxId"`
	ResourceBoxID2 int `json:"resource_box_id"`
}

type eventRecordRankingRewardDetail struct {
	ResourceType  string `json:"resourceType"`
	ResourceType2 string `json:"resource_type"`
	ResourceID    int    `json:"resourceId"`
	ResourceID2   int    `json:"resource_id"`
}

func eventRecordRankBoundaries(raw json.RawMessage) map[int]struct{} {
	if len(raw) == 0 {
		return nil
	}
	var ranges []eventRecordRankingRewardRange
	if err := json.Unmarshal(raw, &ranges); err != nil {
		return nil
	}
	boundaries := make(map[int]struct{}, len(ranges)*2)
	for _, item := range ranges {
		if item.FromRank > 0 {
			boundaries[item.FromRank] = struct{}{}
			if item.FromRank > 1 {
				boundaries[item.FromRank-1] = struct{}{}
			}
		}
		if item.ToRank > 0 {
			boundaries[item.ToRank] = struct{}{}
		}
	}
	return boundaries
}

type eventRecordHonorRankDisplay struct {
	text string
	tier int
}

func eventRecordHonorTiers(raw json.RawMessage, resourceBoxHonorIDs map[int][]int) map[int]int {
	if len(raw) == 0 {
		return nil
	}
	var ranges []eventRecordRankingRewardRange
	if err := json.Unmarshal(raw, &ranges); err != nil {
		return nil
	}
	tiers := make(map[int]int)
	for _, item := range ranges {
		if item.ToRank <= 0 {
			continue
		}
		for _, honorID := range eventRecordHonorIDsFromRewardRange(item, resourceBoxHonorIDs) {
			if honorID <= 0 {
				continue
			}
			if current, ok := tiers[honorID]; !ok || item.ToRank < current {
				tiers[honorID] = item.ToRank
			}
		}
	}
	return tiers
}

func eventRecordHonorIDsFromRewardRange(item eventRecordRankingRewardRange, resourceBoxHonorIDs map[int][]int) []int {
	var ids []int
	for _, detail := range append(item.EventRankingRewardDetails, item.EventRankingRewardDetails2...) {
		if eventRecordDetailResourceType(detail) == "honor" && eventRecordDetailResourceID(detail) > 0 {
			ids = append(ids, eventRecordDetailResourceID(detail))
		}
	}
	for _, reward := range append(item.EventRankingRewards, item.EventRankingRewards2...) {
		boxID := reward.ResourceBoxID
		if boxID <= 0 {
			boxID = reward.ResourceBoxID2
		}
		if boxID <= 0 {
			continue
		}
		ids = append(ids, resourceBoxHonorIDs[boxID]...)
	}
	return ids
}

type eventRecordWorldBloomChapterKey struct {
	eventID         int
	gameCharacterID int
}

func eventRecordSnapshotNow(rawData *snapshot.RawUserData) int64 {
	if rawData.Now > 0 {
		return rawData.Now
	}
	return time.Now().UnixMilli()
}

func appendEventRecordWorldBloomDisplays(ctx context.Context, out map[eventRecordWorldBloomChapterKey]eventRecordHonorRankDisplay, events provider.EventProvider, eventID int, now int64, userHonorIDs map[int]struct{}, resourceBoxHonorIDs map[int][]int) {
	for _, chapter := range events.GetWorldBloomChapters(ctx, eventID) {
		key, display, ok := eventRecordWorldBloomChapterDisplay(ctx, events, eventID, chapter, now, userHonorIDs, resourceBoxHonorIDs)
		if ok {
			out[key] = display
		}
	}
}

func eventRecordWorldBloomChapterDisplay(ctx context.Context, events provider.EventProvider, eventID int, chapter *masterdata.WorldBloom, now int64, userHonorIDs map[int]struct{}, resourceBoxHonorIDs map[int][]int) (eventRecordWorldBloomChapterKey, eventRecordHonorRankDisplay, bool) {
	if chapter == nil || chapter.GameCharacterID == nil || *chapter.GameCharacterID <= 0 || !eventRecordWorldBloomChapterClosed(chapter, now) {
		return eventRecordWorldBloomChapterKey{}, eventRecordHonorRankDisplay{}, false
	}
	gameCharacterID := *chapter.GameCharacterID
	ranges, err := events.GetWorldBloomChapterRankingRewardRanges(ctx, eventID, gameCharacterID)
	if err != nil || len(ranges) == 0 {
		return eventRecordWorldBloomChapterKey{}, eventRecordHonorRankDisplay{}, false
	}
	bestTier := eventRecordWorldBloomBestHonorTier(ranges, userHonorIDs, resourceBoxHonorIDs)
	if bestTier <= 0 {
		return eventRecordWorldBloomChapterKey{}, eventRecordHonorRankDisplay{}, false
	}
	key := eventRecordWorldBloomChapterKey{eventID: eventID, gameCharacterID: gameCharacterID}
	return key, eventRecordHonorRankDisplay{text: eventRecordTierText(bestTier), tier: bestTier}, true
}

func eventRecordWorldBloomBestHonorTier(ranges []masterdata.WorldBloomChapterRankingRewardRange, userHonorIDs map[int]struct{}, resourceBoxHonorIDs map[int][]int) int {
	bestTier := 0
	for _, item := range ranges {
		if item.ToRank <= 0 || item.ResourceBoxID <= 0 {
			continue
		}
		if !eventRecordUserHasAnyHonor(userHonorIDs, resourceBoxHonorIDs[item.ResourceBoxID]) {
			continue
		}
		if bestTier == 0 || item.ToRank < bestTier {
			bestTier = item.ToRank
		}
	}
	return bestTier
}

func eventRecordUserHasAnyHonor(userHonorIDs map[int]struct{}, honorIDs []int) bool {
	for _, honorID := range honorIDs {
		if honorID <= 0 {
			continue
		}
		if _, ok := userHonorIDs[honorID]; ok {
			return true
		}
	}
	return false
}

func eventRecordWorldBloomChapterClosed(chapter *masterdata.WorldBloom, now int64) bool {
	if chapter == nil {
		return false
	}
	closedAt := chapter.ChapterEndAt
	if closedAt <= 0 {
		closedAt = chapter.AggregateAt
	}
	return closedAt > 0 && now >= closedAt
}

func eventRecordAddHonorDetails(out map[int][]int, boxID int, details []eventRecordRankingRewardDetail) {
	if boxID <= 0 {
		return
	}
	for _, detail := range details {
		if eventRecordDetailResourceType(detail) != "honor" {
			continue
		}
		if id := eventRecordDetailResourceID(detail); id > 0 {
			out[boxID] = append(out[boxID], id)
		}
	}
}

func eventRecordDetailResourceType(detail eventRecordRankingRewardDetail) string {
	if value := strings.TrimSpace(detail.ResourceType); value != "" {
		return strings.ToLower(value)
	}
	return strings.ToLower(strings.TrimSpace(detail.ResourceType2))
}

func eventRecordDetailResourceID(detail eventRecordRankingRewardDetail) int {
	if detail.ResourceID > 0 {
		return detail.ResourceID
	}
	return detail.ResourceID2
}

func buildEventRecordHonorRankDisplays(rawData *snapshot.RawUserData, eventMaster map[int]eventMasterEntry, eventHonorTiers map[int]map[int]int) map[int]eventRecordHonorRankDisplay {
	if rawData == nil || len(eventHonorTiers) == 0 {
		return nil
	}
	userHonorIDs := collectEventRecordUserHonorIDs(rawData)
	if len(userHonorIDs) == 0 {
		return nil
	}

	now := eventRecordSnapshotNow(rawData)
	out := make(map[int]eventRecordHonorRankDisplay)
	for eventID, tiers := range eventHonorTiers {
		if !eventRecordRankingSettled(eventMaster[eventID], now) {
			continue
		}
		bestTier := eventRecordBestHonorTier(userHonorIDs, tiers)
		if bestTier > 0 {
			out[eventID] = eventRecordHonorRankDisplay{
				text: eventRecordTierText(bestTier),
				tier: bestTier,
			}
		}
	}
	return out
}

func eventRecordBestHonorTier(userHonorIDs map[int]struct{}, tiers map[int]int) int {
	bestTier := 0
	for honorID := range userHonorIDs {
		tier := tiers[honorID]
		if tier > 0 && (bestTier == 0 || tier < bestTier) {
			bestTier = tier
		}
	}
	return bestTier
}

func collectEventRecordUserHonorIDs(rawData *snapshot.RawUserData) map[int]struct{} {
	if rawData == nil {
		return nil
	}
	ids := make(map[int]struct{}, len(rawData.UserHonors)+len(rawData.UserProfileHonors))
	for _, honor := range rawData.UserHonors {
		if honor.HonorID > 0 {
			ids[honor.HonorID] = struct{}{}
		}
	}
	for _, honor := range rawData.UserProfileHonors {
		if honor.HonorID > 0 {
			ids[honor.HonorID] = struct{}{}
		}
		if honor.HonorId2 > 0 {
			ids[honor.HonorId2] = struct{}{}
		}
	}
	return ids
}

func eventRecordRankingSettled(master map[string]any, now int64) bool {
	settledAt := int64Val(master, "rankingAnnounceAt")
	if settledAt <= 0 {
		settledAt = int64Val(master, "aggregateAt")
	}
	if settledAt <= 0 {
		settledAt = int64Val(master, "closedAt")
	}
	return settledAt > 0 && now >= settledAt
}

// eventRecordTierText is the ranking tier a player reached, e.g. "T100".
func eventRecordTierText(tier int) string {
	return i18n.T("event.record.tier", i18n.Data{"Tier": tier})
}

func recordRankNote(region renderregion.Value) *string {
	switch region = renderregion.WithDefault(region); region {
	case renderregion.CN, renderregion.KR, renderregion.TW:
		return drawing.StringPtr(i18n.T("event.record.rank_note", i18n.Data{"Region": i18n.RegionLabel(region.String())}))
	default:
		return nil
	}
}

func dropUntrustedEventRecordSnapshotRanks(region renderregion.Value, rankByEvent map[int]int, boundariesByEvent map[int]map[int]struct{}) {
	if region == renderregion.JP || len(rankByEvent) == 0 || len(boundariesByEvent) == 0 {
		return
	}
	for eventID, rank := range rankByEvent {
		if rank < 1000 {
			continue
		}
		if boundaries, ok := boundariesByEvent[eventID]; ok {
			if _, suspicious := boundaries[rank]; suspicious {
				delete(rankByEvent, eventID)
			}
		}
	}
}

// buildEventHistoryFromMaster creates an EventHistory from master data.
func buildEventHistoryFromMaster(master map[string]any, eventID int, eventPoint *int, assetHelper *assets.AssetHelper, regionStr string) *drawing.EventHistory {
	if len(master) == 0 {
		return nil
	}
	assetBundle := stringVal(master, "assetbundleName")
	bannerPath := assets.ResolveEventBannerPath(assetHelper, regionStr, assetBundle)
	return &drawing.EventHistory{
		ID:         eventID,
		EventName:  stringVal(master, "name"),
		StartAt:    master["startAt"],
		EndAt:      master["closedAt"],
		EventPoint: eventPoint,
		BannerPath: bannerPath,
	}
}

func sortEventHistory(items []drawing.EventHistory) {
	sort.SliceStable(items, func(i, j int) bool {
		if ri, okI := eventHistorySortRank(items[i]); okI {
			if rj, okJ := eventHistorySortRank(items[j]); okJ {
				if ri != rj {
					return ri < rj
				}
			} else {
				return true
			}
		} else if _, okJ := eventHistorySortRank(items[j]); okJ {
			return false
		}
		pointI := eventHistoryPoint(items[i])
		pointJ := eventHistoryPoint(items[j])
		if pointI != pointJ {
			return pointI > pointJ
		}
		si, _ := items[i].StartAt.(float64)
		sj, _ := items[j].StartAt.(float64)
		return si > sj
	})
}

func eventHistoryPoint(item drawing.EventHistory) int {
	if item.EventPoint == nil {
		return 0
	}
	return *item.EventPoint
}

func eventHistorySortRank(item drawing.EventHistory) (int, bool) {
	if item.Rank != nil && *item.Rank > 0 {
		return *item.Rank, true
	}
	if item.RankTier != nil && *item.RankTier > 0 {
		return *item.RankTier, true
	}
	if item.RankDisplay != nil {
		return eventHistorySortRankDisplay(*item.RankDisplay)
	}
	return 0, false
}

func eventHistorySortRankDisplay(text string) (int, bool) {
	text = strings.TrimSpace(strings.ToUpper(text))
	if !strings.HasPrefix(text, "T") {
		return 0, false
	}
	rank, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(text, "T")))
	if err != nil || rank <= 0 {
		return 0, false
	}
	return rank, true
}

func stringVal(m map[string]any, key string) string {
	if v, ok := m[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

func intVal(m map[string]any, key string) int {
	if v, ok := m[key]; ok {
		switch n := v.(type) {
		case float64:
			return int(n)
		case int:
			return n
		case json.Number:
			i, _ := n.Int64()
			return int(i)
		}
	}
	return 0
}

func int64Val(m map[string]any, key string) int64 {
	if v, ok := m[key]; ok {
		switch n := v.(type) {
		case float64:
			return int64(n)
		case int:
			return int64(n)
		case int64:
			return n
		case json.Number:
			i, _ := n.Int64()
			return i
		}
	}
	return 0
}
