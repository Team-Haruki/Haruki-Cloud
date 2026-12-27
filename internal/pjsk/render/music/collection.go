package music

import (
	"iter"

	"haruki-cloud/internal/pjsk/drawing"
	"haruki-cloud/internal/pjsk/render/provider"
	"haruki-cloud/internal/pjsk/render/snapshot"
)

// Multiplayer results can exist for songs the player does not own. Only
// userMusics establishes ownership. A missing field is not an empty collection.
func ownedMusicIDs(snap snapshot.Snapshot) map[int]bool {
	if snap == nil {
		return nil
	}
	raw := snap.RawData()
	if raw == nil || raw.UserMusics == nil {
		return nil
	}
	owned := make(map[int]bool, len(raw.UserMusics))
	for _, music := range raw.UserMusics {
		if music.MusicID > 0 {
			owned[music.MusicID] = true
		}
	}
	return owned
}

type musicShopSource interface {
	MusicCardCosts(now int64) map[int]int
}

func (a *ProviderAdapter) MusicCardCosts(now int64) map[int]int {
	shop := a.P.Education()
	if shop == nil {
		return nil
	}
	ctx := a.Context()
	return musicCardCosts(shop.GetShopItems(ctx), shop.GetResourceBoxesByPurpose(ctx, "shop_item"), now)
}

// Shop item IDs and song IDs differ. Resolve each active offer through
// its resource box and keep the cheapest price for duplicate offers.
func musicCardCosts(items []*provider.ShopItem, boxes []*provider.ResourceBox, now int64) map[int]int {
	const musicCardMaterialID = 13
	songByBox := make(map[int]int)
	for _, box := range boxes {
		if box == nil {
			continue
		}
		for _, detail := range box.Details {
			if detail.ResourceType == "music" && detail.ResourceID > 0 {
				songByBox[box.ID] = detail.ResourceID
			}
		}
	}
	prices := make(map[int]int)
	for _, item := range items {
		if item == nil || item.StartAt > now {
			continue
		}
		id := songByBox[item.ResourceBoxID]
		if id == 0 {
			continue
		}
		price := 0
		for _, cost := range item.Costs {
			if cost.ResourceType == "material" && cost.ResourceID == musicCardMaterialID {
				price += cost.Quantity
			}
		}
		if price > 0 && (prices[id] == 0 || price < prices[id]) {
			prices[id] = price
		}
	}
	return prices
}

func musicCollectionSummary(source DataSource, songIDs iter.Seq[int], owned map[int]bool) *drawing.MusicCollectionSummary {
	summary := &drawing.MusicCollectionSummary{}
	var prices map[int]int
	for id := range songIDs {
		summary.Total++
		if owned[id] {
			summary.Owned++
			continue
		}
		if prices == nil && !summary.PricesUnavailable {
			if shop, ok := source.(musicShopSource); ok {
				prices = shop.MusicCardCosts(currentMusicVisibilityTime())
			}
			// A missing regional shop must not block the list or claim a zero cost.
			summary.PricesUnavailable = len(prices) == 0
		}
		if price := prices[id]; price > 0 {
			summary.Exchangeable++
			summary.MusicCards += price
		}
	}
	return summary
}
