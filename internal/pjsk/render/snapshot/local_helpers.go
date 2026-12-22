package snapshot

import (
	"context"
	"fmt"
	"reflect"
	"strings"

	json "haruki-cloud/internal/jsonutil"

	sekaiDB "haruki-cloud/database/sekai"
	"haruki-cloud/database/sekai/card"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/assets"
	"haruki-cloud/internal/pjsk/render/common"
)

func mergeMySekaiDataDecoded(userData []byte, mySekaiData []byte) ([]byte, error) {
	// Keep the original normalization and duplicate-name semantics for exports
	// and unusual payloads that cannot use the raw-field merge.
	baseMap, err := normalizeSnapshotDocument(userData)
	if err != nil {
		return nil, fmt.Errorf("decode user snapshot for mysekai merge: %w", err)
	}

	mySekaiMap, err := normalizeSnapshotDocument(mySekaiData)
	if err != nil {
		return nil, fmt.Errorf("decode mysekai snapshot: %w", err)
	}

	updatedKeys := mergeMySekaiUpdatedResources(baseMap, mySekaiMap)
	mergeMySekaiTopLevelFields(baseMap, mySekaiMap, updatedKeys)

	merged, err := json.Marshal(baseMap)
	if err != nil {
		return nil, fmt.Errorf("encode merged mysekai snapshot: %w", err)
	}
	return merged, nil
}

func mergeMySekaiUpdatedResources(baseMap, mySekaiMap map[string]any) map[string]struct{} {
	updatedKeys := make(map[string]struct{})
	updatedResources, ok := mySekaiMap["updatedResources"].(map[string]any)
	if !ok {
		return updatedKeys
	}
	for key, value := range updatedResources {
		if shouldPreserveSuiteSnapshotKey(key) {
			continue
		}
		updatedKeys[key] = struct{}{}
		// Don't overwrite a non-empty suite array with an empty mysekai delta.
		if !shouldSkipEmptyMySekaiOverride(baseMap, key, value) {
			baseMap[key] = value
		}
	}
	return updatedKeys
}

func mergeMySekaiTopLevelFields(baseMap, mySekaiMap map[string]any, updatedKeys map[string]struct{}) {
	for key, value := range mySekaiMap {
		if !isMergeableMySekaiTopLevelKey(key) {
			continue
		}
		if shouldSkipMySekaiTopLevelOverride(baseMap, updatedKeys, key, value) {
			continue
		}
		baseMap[key] = value
	}
}

func isMergeableMySekaiTopLevelKey(key string) bool {
	return key != "updatedResources" &&
		!shouldPreserveSuiteSnapshotKey(key) &&
		shouldMergeMySekaiTopLevelKey(key)
}

func shouldSkipEmptyMySekaiOverride(baseMap map[string]any, key string, value any) bool {
	existing, exists := baseMap[key]
	if !exists {
		return false
	}
	existingSlice, ok := existing.([]any)
	if !ok || len(existingSlice) == 0 {
		return false
	}
	newSlice, ok := value.([]any)
	return ok && len(newSlice) == 0
}

func shouldSkipMySekaiTopLevelOverride(baseMap map[string]any, updatedKeys map[string]struct{}, key string, value any) bool {
	if _, ok := updatedKeys[key]; ok {
		return true
	}
	if shouldSkipEmptyMySekaiOverride(baseMap, key, value) {
		return true
	}
	if !strings.HasPrefix(key, "userMysekai") && !strings.HasPrefix(key, "mysekai") {
		return false
	}
	existing, exists := baseMap[key]
	if !exists {
		return false
	}
	return !isEmptySnapshotValue(existing)
}

func isEmptySnapshotValue(value any) bool {
	switch typed := value.(type) {
	case nil:
		return true
	case []any:
		return len(typed) == 0
	case map[string]any:
		return len(typed) == 0
	case string:
		return strings.TrimSpace(typed) == ""
	default:
		return false
	}
}

func shouldPreserveSuiteSnapshotKey(key string) bool {
	key = strings.TrimSpace(key)
	if key == "" {
		return false
	}
	if key == "userMysekaiCharacterTalks" {
		return true
	}
	if strings.HasPrefix(key, "userMysekai") || strings.HasPrefix(key, "mysekai") {
		return false
	}
	switch key {
	case "userGamedata", "userProfile", "userDecks", "userCards", "userAreas", "userCharacters", "userHonors":
		return true
	default:
		return false
	}
}

func shouldMergeMySekaiTopLevelKey(key string) bool {
	key = strings.TrimSpace(key)
	if key == "" {
		return false
	}
	switch key {
	case "now", "upload_time", "source", "local_source":
		return true
	}
	return strings.HasPrefix(key, "userMysekai") || strings.HasPrefix(key, "mysekai")
}

func resolveLeaderImagePath(ctx context.Context, sekaiClient *sekaiDB.Client, assetHelper *assets.AssetHelper, region renderregion.Value, cardID int, afterTraining bool) string {
	if cardID == 0 {
		return ""
	}
	if ctx == nil {
		ctx = context.Background()
	}

	var assetBundleName string
	if sekaiClient != nil {
		entity, err := sekaiClient.Card.Query().
			Where(card.ServerRegionEQ(renderregion.WithDefault(region).String()), card.GameIDEQ(int64(cardID))).
			Only(ctx)
		if err == nil {
			assetBundleName = entity.AssetbundleName
		}
	}
	if strings.TrimSpace(assetBundleName) == "" {
		return ""
	}
	return common.ResolveCardThumbnailPath(assetHelper, renderregion.WithDefault(region), assetBundleName, afterTraining)
}

func SelectProfileImageCardID(profileImageType string, profileImageID, leaderCardID int) int {
	mode := strings.ToLower(strings.TrimSpace(profileImageType))
	if profileImageID > 0 && mode != "" && mode != "default" {
		return profileImageID
	}
	if leaderCardID > 0 {
		return leaderCardID
	}
	if profileImageID > 0 {
		return profileImageID
	}
	return 0
}

func fallbackLeaderImagePath(assetHelper *assets.AssetHelper) string {
	return assets.ResolveProfilePlaceholderPath(assetHelper)
}

func buildUserCardEntries(cards []RawUserCard) []any {
	seen := make(map[int]struct{}, len(cards))
	entries := make([]any, 0, len(cards))
	for _, userCard := range cards {
		if userCard.CardID == 0 {
			continue
		}
		if _, ok := seen[userCard.CardID]; ok {
			continue
		}
		seen[userCard.CardID] = struct{}{}
		entry := map[string]any{
			"cardId":                userCard.CardID,
			"createdAt":             userCard.CreatedAt,
			"level":                 userCard.Level,
			"masterRank":            userCard.MasterRank,
			"defaultImage":          userCard.DefaultImage,
			"specialTrainingStatus": userCard.SpecialTrainingStatus,
		}
		if userCard.SkillLevel > 0 {
			entry["skillLevel"] = userCard.SkillLevel
		}
		entries = append(entries, entry)
	}
	return entries
}

// CloneRawUserData returns a deep copy of raw that shares no slice, pointer
// or map storage with it, so callers may modify the copy freely while raw
// stays the immutable snapshot-cache value.
func CloneRawUserData(raw *RawUserData) (*RawUserData, error) {
	if raw == nil {
		return nil, nil
	}
	cloned := *raw
	if err := deepCopyInto(reflect.ValueOf(&cloned).Elem()); err == nil {
		return &cloned, nil
	}
	return cloneRawUserDataJSON(raw)
}

// cloneRawUserDataJSON is the encoding round-trip fallback for field types
// deepCopyInto cannot copy.
func cloneRawUserDataJSON(raw *RawUserData) (*RawUserData, error) {
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("encode raw user snapshot: %w", err)
	}
	var cloned RawUserData
	if err := json.Unmarshal(data, &cloned); err != nil {
		return nil, fmt.Errorf("decode raw user snapshot clone: %w", err)
	}
	return &cloned, nil
}

func EncodeRawUserData(raw *RawUserData) ([]byte, error) {
	if raw == nil {
		return nil, fmt.Errorf("raw user snapshot is unavailable")
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("encode raw user snapshot: %w", err)
	}
	return data, nil
}

// FindActiveDeck returns the deck with the given activeID, or the first deck if not found.
func FindActiveDeck(decks []RawUserDeck, activeID int) RawUserDeck {
	for _, deck := range decks {
		if deck.DeckID == activeID {
			return deck
		}
	}
	if len(decks) > 0 {
		return decks[0]
	}
	return RawUserDeck{}
}

func UserDeckCardIDs(deck *RawUserDeck) ([]int, bool) {
	if deck == nil {
		return nil, false
	}
	cards := []int{deck.Member1, deck.Member2, deck.Member3, deck.Member4, deck.Member5}
	for _, cardID := range cards {
		if cardID <= 0 {
			return nil, false
		}
	}
	return cards, true
}

// FindUserCard returns the card matching cardID, or nil if not found.
func FindUserCard(cards []RawUserCard, cardID int) *RawUserCard {
	for i := range cards {
		if cards[i].CardID == cardID {
			return &cards[i]
		}
	}
	return nil
}

func FindChallengeLiveDeck(decks []RawChallengeLiveDeck, characterID int) *RawChallengeLiveDeck {
	for i := range decks {
		if decks[i].CharacterID == characterID {
			return &decks[i]
		}
	}
	return nil
}

func ChallengeLiveDeckCardIDs(deck *RawChallengeLiveDeck) ([]int, bool) {
	if deck == nil {
		return nil, false
	}
	cards := []int{deck.Leader, deck.Support1, deck.Support2, deck.Support3, deck.Support4}
	for _, cardID := range cards {
		if cardID <= 0 {
			return nil, false
		}
	}
	return cards, true
}

func leaderCardUsesTrainedArt(cardInfo *RawUserCard) bool {
	if cardInfo == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(cardInfo.DefaultImage), "special_training")
}

func convertChallengeResults(source []RawChallengeLiveResult) []ChallengeLiveResult {
	out := make([]ChallengeLiveResult, 0, len(source))
	for _, item := range source {
		out = append(out, ChallengeLiveResult(item))
	}
	return out
}

func convertChallengeStages(source []RawChallengeLiveStage) []ChallengeLiveStage {
	out := make([]ChallengeLiveStage, 0, len(source))
	for _, item := range source {
		out = append(out, ChallengeLiveStage(item))
	}
	return out
}

func convertChallengeRewards(source []RawChallengeLiveReward) []ChallengeLiveReward {
	out := make([]ChallengeLiveReward, 0, len(source))
	for _, item := range source {
		out = append(out, ChallengeLiveReward{
			RewardID:    item.ChallengeLiveHighScoreRewardID,
			CharacterID: item.CharacterID,
		})
	}
	return out
}
