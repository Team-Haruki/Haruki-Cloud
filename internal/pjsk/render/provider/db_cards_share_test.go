package provider

import (
	"context"
	"fmt"
	"testing"
	"time"

	sekaienttest "haruki-cloud/database/sekai/enttest"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/masterdata"
	"haruki-cloud/internal/testutil"
)

func openSharedCardProvider(t testing.TB, cards int) *dbCardProvider {
	t.Helper()
	ctx := context.Background()
	client := sekaienttest.Open(t, "sqlite3", fmt.Sprintf("file:card_share_%d?mode=memory&cache=shared&_fk=1", time.Now().UnixNano()))
	t.Cleanup(func() { _ = client.Close() })
	for id := 1; id <= cards; id++ {
		_, err := client.Card.Create().
			SetGameID(int64(id)).SetCharacterID(int64(1 + id%26)).SetReleaseAt(int64(id)).
			SetCardRarityType("rarity_4").SetAttr("cool").SetPrefix("cached").
			SetCardParameters([]byte(fmt.Sprintf(`[{"id":1,"cardId":%d,"cardLevel":1,"cardParameterType":"param1","power":100},{"id":2,"cardId":%d,"cardLevel":60,"cardParameterType":"param1","power":900},{"id":3,"cardId":%d,"cardLevel":60,"cardParameterType":"param2","power":800}]`, id, id, id))).
			SetServerRegion(renderregion.JP.String()).
			Save(ctx)
		if err != nil {
			t.Fatalf("create card %d: %v", id, err)
		}
	}
	return &dbCardProvider{client: client, region: renderregion.JP}
}

func TestCardIndexReadsShareReadOnlyParametersAndOwnHeaders(t *testing.T) {
	ctx := context.Background()
	p := openSharedCardProvider(t, 3)

	first, err := p.Filter(ctx, &CardFilter{})
	testutil.Require(t, err == nil && len(first) == 3, "all cards = %d, %v", len(first), err)
	second, err := p.Filter(ctx, &CardFilter{CharacterID: first[0].CharacterID})
	testutil.Require(t, err == nil && len(second) == 1, "filtered cards = %d, %v", len(second), err)
	testutil.Require(t, first[0] != second[0], "callers must get their own card headers")
	testutil.Require(t, &first[0].CardParameters[0] == &second[0].CardParameters[0], "index reads must share the cached parameters")
	testutil.Require(t, len(first[0].CardParameters) == 2 && first[0].CardParameters[0].Power == 900,
		"cached parameters = %+v, want the per-type maximum", first[0].CardParameters)

	// Callers own the header and may rebind or append to the parameters;
	// none of that reaches the index.
	first[0].Prefix = "mutated"
	first[0].CardParameters = append(first[0].CardParameters, masterdata.CardParameter{CardParameterType: "param9", Power: 1})
	bySeq, err := p.GetByCharacterAndSeq(ctx, second[0].CharacterID, 1)
	testutil.Require(t, err == nil && bySeq.Prefix == "cached" && len(bySeq.CardParameters) == 2,
		"index after caller writes = %+v, %v", bySeq, err)
}

// BenchmarkCardIndexReadAll measures a full-region card read (the deck
// MaxProfile path and the card list), which used to deep-copy every card's
// parameters on each call.
func BenchmarkCardIndexReadAll(b *testing.B) {
	ctx := context.Background()
	p := openSharedCardProvider(b, 1500)
	if _, err := p.Filter(ctx, &CardFilter{}); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := p.Filter(ctx, &CardFilter{}); err != nil {
			b.Fatal(err)
		}
	}
}
