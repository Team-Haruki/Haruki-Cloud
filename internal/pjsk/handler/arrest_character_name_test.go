package handler

import (
	"context"
	"fmt"
	"testing"
	"time"

	sekaienttest "haruki-cloud/database/sekai/enttest"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	"haruki-cloud/internal/testutil"
)

// The challenge character name comes from the region providers in JP, CN,
// TW, EN, KR order: the first region that knows the character names it.
func TestResolveArrestChallengeCharacterNamePrefersRegionOrder(t *testing.T) {
	ctx := context.Background()
	client := sekaienttest.Open(t, "sqlite3", fmt.Sprintf("file:handler_arrest_name_%d?mode=memory&cache=shared&_fk=1", time.Now().UnixNano()))
	t.Cleanup(func() { _ = client.Close() })
	for _, row := range []struct {
		region, first, given, firstEN, givenEN string
		id                                     int64
	}{
		{region: "en", first: "", given: "", firstEN: "Hatsune", givenEN: "Miku", id: 21},
		{region: "cn", first: "初音", given: "未来", id: 21},
		{region: "kr", first: "", given: "", firstEN: "Kagamine", givenEN: "Rin", id: 22},
		{region: "jp", first: "", given: "", id: 23},
	} {
		_, err := client.Gamecharacter.Create().SetServerRegion(row.region).SetGameID(row.id).
			SetFirstName(row.first).SetGivenName(row.given).SetFirstNameEnglish(row.firstEN).SetGivenNameEnglish(row.givenEN).Save(ctx)
		testutil.Require(t, err == nil, "create game character: %v", err)
	}
	app := &renderapp.App{Providers: sekaiTestProviders(client)}

	testutil.Require(t, resolveArrestChallengeCharacterName(ctx, app, 21) == "初音未来", "CN must win over EN: %q", resolveArrestChallengeCharacterName(ctx, app, 21))
	testutil.Require(t, resolveArrestChallengeCharacterName(ctx, app, 22) == "KagamineRin", "only KR knows 22: %q", resolveArrestChallengeCharacterName(ctx, app, 22))
	testutil.Require(t, resolveArrestChallengeCharacterName(ctx, app, 23) == "", "a nameless row yields no name")
	testutil.Require(t, resolveArrestChallengeCharacterName(ctx, app, 99) == "", "an unknown character yields no name")
	testutil.Require(t, resolveArrestChallengeCharacterName(ctx, nil, 21) == "", "nil app yields no name")
	testutil.Require(t, resolveArrestChallengeCharacterName(ctx, &renderapp.App{}, 21) == "", "an app without providers yields no name")
}
