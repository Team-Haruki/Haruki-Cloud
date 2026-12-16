package app

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	pjskenttest "haruki-cloud/database/pjsk/enttest"
	sekaienttest "haruki-cloud/database/sekai/enttest"
	usersenttest "haruki-cloud/database/users/enttest"
	"haruki-cloud/internal/identity"
	pjskalias "haruki-cloud/internal/pjsk/alias"
	"haruki-cloud/internal/pjsk/meta"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/music"

	_ "github.com/mattn/go-sqlite3"
)

// musicAliasResolverOf reads the music controller's alias resolver, which
// the package keeps unexported.
func musicAliasResolverOf(t *testing.T, controller *music.Controller) uintptr {
	t.Helper()
	field := reflect.ValueOf(controller).Elem().FieldByName("aliases")
	if !field.IsValid() || field.IsNil() {
		return 0
	}
	return field.Elem().Pointer()
}

func TestNewSharesOneAliasServiceAndRefreshesCardNicknames(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	suffix := time.Now().UnixNano()
	sekaiClient := sekaienttest.Open(t, "sqlite3", fmt.Sprintf("file:app_alias_sekai_%d?mode=memory&cache=shared&_fk=1", suffix))
	pjskClient := pjskenttest.Open(t, "sqlite3", fmt.Sprintf("file:app_alias_pjsk_%d?mode=memory&cache=shared&_fk=1", suffix))
	usersClient := usersenttest.Open(t, "sqlite3", fmt.Sprintf("file:app_alias_users_%d?mode=memory&cache=shared&_fk=1", suffix))
	t.Cleanup(func() {
		_ = sekaiClient.Close()
		_ = pjskClient.Close()
		_ = usersClient.Close()
	})

	const characterID = 5
	if _, err := sekaiClient.Gamecharacter.Create().
		SetServerRegion(renderregion.JP.String()).
		SetGameID(characterID).
		SetFirstName("花里").
		SetGivenName("实乃理").
		SetFirstNameEnglish("Hanasato").
		SetGivenNameEnglish("Minori").
		Save(ctx); err != nil {
		t.Fatalf("create character: %v", err)
	}
	if _, err := pjskClient.Alias.Create().
		SetAliasType(pjskalias.PjskAliasTypeCharacter).
		SetAliasTypeID(characterID).
		SetAlias("启动时昵称").
		Save(ctx); err != nil {
		t.Fatalf("create startup alias: %v", err)
	}
	resolver := identity.NewResolver(usersClient)
	adminID, err := resolver.ResolveOrCreate(ctx, "qq", "9001")
	if err != nil {
		t.Fatalf("resolve admin: %v", err)
	}
	if _, err := pjskClient.AliasAdmin.Create().SetHarukiUserID(adminID).SetName("Admin").Save(ctx); err != nil {
		t.Fatalf("create admin: %v", err)
	}

	aliases := pjskalias.NewService(sekaiClient, pjskClient, resolver)
	runtime := New(sekaiClient, pjskClient, Config{
		InitContext:   ctx,
		DefaultRegion: renderregion.JP,
		MetaLoader:    meta.NewLoader(nil),
		Aliases:       aliases,
	})
	t.Cleanup(func() { _ = runtime.Close() })

	// One alias service for the whole process: the runtime field and the
	// music controller hold the instance the composition root built.
	if runtime.Aliases != aliases {
		t.Fatal("New replaced the configured alias service")
	}
	if got := musicAliasResolverOf(t, runtime.Music); got != reflect.ValueOf(aliases).Pointer() {
		t.Fatal("the music controller does not use the configured alias service")
	}
	if id, ok := runtime.Cards.ResolveCharacterNickname("启动时昵称"); !ok || id != characterID {
		t.Fatalf("startup alias = %d, %t", id, ok)
	}

	// A request in flight holds a shallow copy of the App and a card clone
	// made before the approval; both must see it without a restart.
	requestScoped := *runtime
	requestCards := requestScoped.Cards.WithContext(ctx)
	records, err := aliases.Submit(ctx, pjskalias.PjskAliasTypeCharacter, "qq", "42", "5", []string{"审核后昵称"})
	if err != nil || len(records) != 1 {
		t.Fatalf("Submit = %+v, %v", records, err)
	}
	if _, ok := requestCards.ResolveCharacterNickname("审核后昵称"); ok {
		t.Fatal("a pending alias must not reach the card nicknames")
	}
	if _, err := aliases.Approve(ctx, "qq", "9001", []int64{records[0].ReviewID}); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if id, ok := requestCards.ResolveCharacterNickname("审核后昵称"); !ok || id != characterID {
		t.Fatalf("approved alias in card search = %d, %t", id, ok)
	}

	if _, err := aliases.Delete(ctx, pjskalias.PjskAliasTypeCharacter, "qq", "9001", "5", []string{"审核后昵称"}); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, ok := runtime.Cards.ResolveCharacterNickname("审核后昵称"); ok {
		t.Fatal("a deleted alias still reaches card search")
	}

	// A change this node never saw (made by another node) arrives with the
	// next masterdata cache reset.
	if _, err := pjskClient.Alias.Create().
		SetAliasType(pjskalias.PjskAliasTypeCharacter).
		SetAliasTypeID(characterID).
		SetAlias("其他节点昵称").
		Save(ctx); err != nil {
		t.Fatalf("create remote alias: %v", err)
	}
	runtime.cardNicknames.ResetMasterdataCache()
	if id, ok := runtime.Cards.ResolveCharacterNickname("其他节点昵称"); !ok || id != characterID {
		t.Fatalf("alias after masterdata reset = %d, %t", id, ok)
	}
	found := false
	for _, resetter := range runtime.masterdataAdditionalResetters() {
		if resetter == masterdataCacheResetter(runtime.cardNicknames) {
			found = true
		}
	}
	if !found {
		t.Fatal("the card nickname refresher is not a masterdata resetter")
	}
}

func TestNewBuildsAliasServiceWhenNoneConfigured(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	suffix := time.Now().UnixNano()
	sekaiClient := sekaienttest.Open(t, "sqlite3", fmt.Sprintf("file:app_alias_default_sekai_%d?mode=memory&cache=shared&_fk=1", suffix))
	pjskClient := pjskenttest.Open(t, "sqlite3", fmt.Sprintf("file:app_alias_default_pjsk_%d?mode=memory&cache=shared&_fk=1", suffix))
	t.Cleanup(func() {
		_ = sekaiClient.Close()
		_ = pjskClient.Close()
	})

	runtime := New(sekaiClient, pjskClient, Config{InitContext: ctx, MetaLoader: meta.NewLoader(nil), ReadOnly: true})
	t.Cleanup(func() { _ = runtime.Close() })
	if runtime.Aliases == nil || runtime.cardNicknames == nil {
		t.Fatal("New should build the alias service from the database clients")
	}
	if got := musicAliasResolverOf(t, runtime.Music); got != reflect.ValueOf(runtime.Aliases).Pointer() {
		t.Fatal("the music controller does not use the runtime alias service")
	}
	if _, err := runtime.Aliases.Submit(ctx, pjskalias.PjskAliasTypeCharacter, "qq", "1", "1", []string{"x"}); err == nil {
		t.Fatal("the built alias service should carry the read-only flag")
	}
	if runtime.Bindings != nil || runtime.MySekaiPayloads != nil || runtime.PrivateDataCache != nil {
		t.Fatal("no account services without bindings")
	}

	// nil-safety of the refresher.
	var refresher *cardNicknameRefresher
	refresher.refresh(ctx, "test")
	refresher.onAliasChange(ctx, []pjskalias.AliasChange{{AliasType: pjskalias.PjskAliasTypeCharacter}})
	refresher.ResetMasterdataCache()
	if newCardNicknameRefresher(ctx, runtime.Cards, nil) != nil || newCardNicknameRefresher(ctx, nil, runtime.Aliases) != nil {
		t.Fatal("a refresher needs both the card controller and the alias service")
	}
	// Music alias changes leave the card nicknames alone.
	runtime.cardNicknames.onAliasChange(ctx, []pjskalias.AliasChange{{AliasType: pjskalias.PjskAliasTypeMusic}})
}
