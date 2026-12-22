package accountdata_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	pjskenttest "haruki-cloud/database/pjsk/enttest"
	"haruki-cloud/ent/pjsk/schema"
	"haruki-cloud/internal/pjsk/accountdata"

	_ "github.com/mattn/go-sqlite3"
)

func TestUserSettingsStoreGet(t *testing.T) {
	ctx := context.Background()

	for name, store := range map[string]*accountdata.UserSettingsStore{
		"nil store": nil,
		"nil db":    accountdata.NewUserSettingsStore(nil),
	} {
		if _, err := store.Get(ctx, 1); err == nil || err.Error() != "pjsk: client is not configured" {
			t.Fatalf("%s Get err = %v, want client is not configured", name, err)
		}
	}

	db := pjskenttest.Open(t, "sqlite3", fmt.Sprintf("file:user_settings_store_%d?mode=memory&cache=shared&_fk=1", time.Now().UnixNano()))
	t.Cleanup(func() { _ = db.Close() })
	store := accountdata.NewUserSettingsStore(db)

	if _, err := store.Get(ctx, 0); err == nil {
		t.Fatal("invalid user id Get succeeded")
	}
	if _, err := store.Get(ctx, 7); !errors.Is(err, accountdata.ErrUserSettingsNotFound) {
		t.Fatalf("missing row Get err = %v, want ErrUserSettingsNotFound", err)
	}

	want := &schema.UserSettings{TimeZone: "Asia/Tokyo", ChartStyle: "white", NoncompliantBGCount: 1}
	if err := accountdata.UpsertUserSettings(ctx, db, 7, want); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	got, err := store.Get(ctx, 7)
	if err != nil || got == nil || got.TimeZone != want.TimeZone || got.ChartStyle != want.ChartStyle || got.NoncompliantBGCount != 1 {
		t.Fatalf("Get = %#v, err=%v", got, err)
	}
	legacy, legacyErr := accountdata.GetUserSettings(ctx, db, 7)
	if legacyErr != nil || legacy.TimeZone != got.TimeZone || legacy.ChartStyle != got.ChartStyle {
		t.Fatalf("store and GetUserSettings disagree: %#v vs %#v (%v)", got, legacy, legacyErr)
	}
}
