package deck

import (
	"bytes"
	"fmt"
	"maps"

	json "haruki-cloud/internal/jsonutil"
	"haruki-cloud/internal/observability/commandtrace"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/snapshot"
)

func (c *Controller) prepareRecommendUserData(region renderregion.Value, recType string, query AutoQuery, option map[string]any) (*snapshot.RawUserData, []byte, error) {
	finishCopy := commandtrace.MeasureOperation(c.ctx, "deck.userdata_copy")
	defer finishCopy()
	original := c.snapshot.RawData()
	if original == nil {
		return nil, nil, fmt.Errorf("raw user snapshot is unavailable")
	}
	// Read-only: the bytes are only hashed, uploaded (the upload clones them)
	// or indexed, so the shared cached buffer is lent instead of copied.
	originalBytes, err := snapshot.RawBytesView(c.snapshot)
	if err != nil {
		return nil, nil, err
	}

	if !shouldPrepareRecommendUserData(query) {
		return original, originalBytes, nil
	}

	raw, err := snapshot.CloneRawUserData(original)
	if err != nil {
		return nil, nil, err
	}
	if raw == nil {
		return nil, nil, fmt.Errorf("raw user snapshot is unavailable")
	}

	finishCopy()
	finishPrepare := commandtrace.MeasureOperation(c.ctx, "deck.userdata_prepare")
	defer finishPrepare()
	if err := c.applyProfilePreset(region, raw, query); err != nil {
		return nil, nil, err
	}
	if err := c.applyUserCardFilters(region, raw, query); err != nil {
		return nil, nil, err
	}
	if err := c.applyCurrentDeckOption(raw, original, recType, query, option); err != nil {
		return nil, nil, err
	}
	if err := c.restoreFixedCards(region, raw, original, option, query.UseCurrentDeck); err != nil {
		return nil, nil, err
	}
	if err := c.applyAreaItemLevel(region, raw, optionInt(option, "area_item_level")); err != nil {
		return nil, nil, err
	}

	userBytes, err := encodePreparedRecommendUserData(originalBytes, original, raw)
	if err != nil {
		return nil, nil, err
	}
	return raw, userBytes, nil
}

// encodePreparedRecommendUserData re-encodes the original snapshot with the
// four prepared arrays swapped in. Only those members are decoded (shallowly,
// one object level per element); every other member, and every unchanged
// field of a merged element, keeps its original bytes, so fields the typed
// model does not know survive the round trip.
func encodePreparedRecommendUserData(originalBytes []byte, original, raw *snapshot.RawUserData) ([]byte, error) {
	if raw == nil {
		return nil, fmt.Errorf("raw user snapshot is unavailable")
	}
	if len(bytes.TrimSpace(originalBytes)) == 0 {
		return snapshot.EncodeRawUserData(raw)
	}

	// The index aliases originalBytes (often the shared cached snapshot); it
	// is only read and its entries are replaced, never modified in place.
	index, err := snapshot.IndexJSONObject(originalBytes)
	if err != nil {
		return nil, fmt.Errorf("decode original user snapshot: %w", err)
	}
	if index == nil {
		return snapshot.EncodeRawUserData(raw)
	}
	payload := make(map[string]json.RawMessage, len(index))
	maps.Copy(payload, index)

	var originalCards []snapshot.RawUserCard
	if original != nil {
		originalCards = original.UserCards
	}
	userCards, err := mergePreparedUserCards(payload["userCards"], originalCards, raw.UserCards)
	if err != nil {
		return nil, err
	}
	userAreas, err := mergePreparedUserAreas(payload["userAreas"], raw.UserAreas)
	if err != nil {
		return nil, err
	}
	userHonors, err := mergePreparedUserHonors(payload["userHonors"], raw.UserHonors)
	if err != nil {
		return nil, err
	}
	userProfileHonors, err := mergePreparedUserProfileHonors(payload["userProfileHonors"], raw.UserProfileHonors)
	if err != nil {
		return nil, err
	}

	for key, value := range map[string]any{
		"userCards":         userCards,
		"userAreas":         userAreas,
		"userHonors":        userHonors,
		"userProfileHonors": userProfileHonors,
	} {
		encoded, err := json.Marshal(value)
		if err != nil {
			return nil, fmt.Errorf("encode prepared user snapshot %s: %w", key, err)
		}
		payload[key] = encoded
	}

	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("encode prepared user snapshot: %w", err)
	}
	return encoded, nil
}

func mergePreparedUserCards(original json.RawMessage, originalCards, cards []snapshot.RawUserCard) ([]jsonObject, error) {
	if len(cards) == 0 {
		return []jsonObject{}, nil
	}

	originalItems := jsonArrayToObjects(original)
	originalByCardID := make(map[int]jsonObject, len(originalItems))
	for _, item := range originalItems {
		cardID, _ := jsonNumberToInt(item["cardId"])
		if cardID > 0 {
			originalByCardID[cardID] = item
		}
	}
	// First match wins, as with snapshot.FindUserCard.
	typedByCardID := make(map[int]*snapshot.RawUserCard, len(originalCards))
	for i := range originalCards {
		if _, ok := typedByCardID[originalCards[i].CardID]; !ok {
			typedByCardID[originalCards[i].CardID] = &originalCards[i]
		}
	}

	merged := make([]jsonObject, 0, len(cards))
	for _, card := range cards {
		existing := originalByCardID[card.CardID]
		if existing != nil && samePreparedUserCard(typedByCardID[card.CardID], &card) {
			cardMap := copyJSONObject(existing)
			normalizePreparedUserCardJSON(cardMap)
			merged = append(merged, cardMap)
			continue
		}

		cardMap, err := structToJSONObject(card)
		if err != nil {
			return nil, fmt.Errorf("encode prepared user card %d: %w", card.CardID, err)
		}
		if existing != nil {
			cardMap = mergeJSONObjects(existing, cardMap)
		}
		normalizePreparedUserCardJSON(cardMap)
		merged = append(merged, cardMap)
	}
	return merged, nil
}

func mergePreparedUserAreas(original json.RawMessage, areas []snapshot.RawUserArea) ([]jsonObject, error) {
	if len(areas) == 0 {
		return []jsonObject{}, nil
	}

	originalAreas := jsonArrayToObjects(original)
	merged := make([]jsonObject, 0, len(areas))
	for i := range areas {
		areaMap, err := structToJSONObject(areas[i])
		if err != nil {
			return nil, fmt.Errorf("encode prepared user area %d: %w", i, err)
		}
		var originalItems json.RawMessage
		if existing := objectAt(originalAreas, i); existing != nil {
			areaMap = mergeJSONObjects(existing, areaMap)
			originalItems = existing["areaItems"]
		}
		areaItems, err := mergePreparedAreaItems(originalItems, areas[i].AreaItems)
		if err != nil {
			return nil, err
		}
		encodedItems, err := json.Marshal(areaItems)
		if err != nil {
			return nil, fmt.Errorf("encode prepared area items %d: %w", i, err)
		}
		areaMap["areaItems"] = encodedItems
		normalizePreparedUserAreaJSON(areaMap)
		merged = append(merged, areaMap)
	}
	return merged, nil
}

func mergePreparedAreaItems(original json.RawMessage, items []snapshot.RawUserAreaItem) ([]jsonObject, error) {
	if len(items) == 0 {
		return []jsonObject{}, nil
	}

	originalItems := jsonArrayToObjects(original)
	originalByItemID := make(map[int]jsonObject, len(originalItems))
	for _, item := range originalItems {
		itemID, _ := jsonNumberToInt(item["areaItemId"])
		if itemID > 0 {
			originalByItemID[itemID] = item
		}
	}

	merged := make([]jsonObject, 0, len(items))
	for _, item := range items {
		itemMap, err := structToJSONObject(item)
		if err != nil {
			return nil, fmt.Errorf("encode prepared area item %d: %w", item.AreaItemID, err)
		}
		if existing := originalByItemID[item.AreaItemID]; existing != nil {
			itemMap = mergeJSONObjects(existing, itemMap)
		}
		merged = append(merged, itemMap)
	}
	return merged, nil
}

func mergePreparedUserHonors(original json.RawMessage, honors []snapshot.RawUserHonor) ([]jsonObject, error) {
	if len(honors) == 0 {
		return []jsonObject{}, nil
	}

	originalItems := jsonArrayToObjects(original)
	originalByHonorID := make(map[int]jsonObject, len(originalItems))
	for _, item := range originalItems {
		honorID, _ := jsonNumberToInt(item["honorId"])
		if honorID > 0 {
			originalByHonorID[honorID] = item
		}
	}

	merged := make([]jsonObject, 0, len(honors))
	for _, honor := range honors {
		honorMap, err := structToJSONObject(honor)
		if err != nil {
			return nil, fmt.Errorf("encode prepared user honor %d: %w", honor.HonorID, err)
		}
		if existing := originalByHonorID[honor.HonorID]; existing != nil {
			honorMap = mergeJSONObjects(existing, honorMap)
		}
		merged = append(merged, honorMap)
	}
	return merged, nil
}

func mergePreparedUserProfileHonors(original json.RawMessage, honors []snapshot.RawUserProfileHonor) ([]jsonObject, error) {
	if len(honors) == 0 {
		return []jsonObject{}, nil
	}

	originalItems := jsonArrayToObjects(original)
	originalBySeq := make(map[int]jsonObject, len(originalItems))
	for _, item := range originalItems {
		seq, _ := jsonNumberToInt(item["seq"])
		if seq > 0 {
			originalBySeq[seq] = item
		}
	}

	merged := make([]jsonObject, 0, len(honors))
	for _, honor := range honors {
		honorMap, err := structToJSONObject(honor)
		if err != nil {
			return nil, fmt.Errorf("encode prepared user profile honor seq %d: %w", honor.Seq, err)
		}
		if existing := originalBySeq[honor.Seq]; existing != nil {
			honorMap = mergeJSONObjects(existing, honorMap)
		}
		merged = append(merged, honorMap)
	}
	return merged, nil
}

func samePreparedUserCard(original, current *snapshot.RawUserCard) bool {
	if original == nil || current == nil {
		return false
	}
	if original.CardID != current.CardID {
		return false
	}
	if original.Level != current.Level ||
		original.SkillLevel != current.SkillLevel ||
		original.MasterRank != current.MasterRank ||
		original.SpecialTrainingStatus != current.SpecialTrainingStatus ||
		original.DefaultImage != current.DefaultImage {
		return false
	}
	if len(original.Episodes) != len(current.Episodes) {
		return false
	}
	for i := range original.Episodes {
		if original.Episodes[i] != current.Episodes[i] {
			return false
		}
	}
	return true
}

func normalizePreparedUserCardJSON(card jsonObject) {
	if card == nil {
		return
	}
	if value, ok := card["episodes"]; ok && isJSONNull(value) {
		delete(card, "episodes")
	}
}

func normalizePreparedUserAreaJSON(area jsonObject) {
	if area == nil {
		return
	}
	if value, ok := area["userAreaStatus"]; !ok || isJSONNull(value) {
		area["userAreaStatus"] = json.RawMessage(`{}`)
	}
}

func shouldPrepareRecommendUserData(query AutoQuery) bool {
	if query.MaxProfile || query.SubMaxProfile {
		return true
	}
	if len(query.FixedCards) > 0 {
		return true
	}
	if query.UnitFilter != "" || query.AttrFilter != "" || len(query.ExcludedCards) > 0 {
		return true
	}
	if query.AreaItemLevel != nil && *query.AreaItemLevel > 0 {
		return true
	}
	if query.UseCurrentDeck {
		return true
	}
	return false
}
