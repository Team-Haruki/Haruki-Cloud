package accountdata

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"reflect"
	"testing"

	pjskenttest "haruki-cloud/database/pjsk/enttest"
	pjskschema "haruki-cloud/ent/pjsk/schema"
	"haruki-cloud/internal/pjsk/drawing"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"

	_ "github.com/mattn/go-sqlite3"
)

// Legacy column payloads exactly as they were written when the ent schema
// used drawing.ProfileBgSettings / sekai.MusicDifficultyType directly.
var (
	legacyProfileBGPayloads = []string{
		`{"img_path":"user_upload/profile_bg/jp/uid_1.jpg","blur":4,"alpha":100,"vertical":true}`,
		`{"img_path":"","blur":0,"alpha":0,"vertical":false}`,
		`{"blur":7,"alpha":66,"vertical":false}`,
	}
	legacyUserSettingsPayloads = []string{
		`{"pjsk_enabled_difficulties":["expert","master"]}`,
		`{"pjsk_enabled_difficulties":["easy","normal","hard","expert","master","append"],"noncompliant_bg_count":2,"time_zone":"Asia/Tokyo","chart_style":"white","sk_layout":"rich"}`,
		`{"noncompliant_bg_count":3}`,
		`{}`,
	}
)

func TestStoredProfileBGMatchesLegacyEncoding(t *testing.T) {
	for _, payload := range legacyProfileBGPayloads {
		var legacy drawing.ProfileBgSettings
		if err := json.Unmarshal([]byte(payload), &legacy); err != nil {
			t.Fatalf("decode legacy %s: %v", payload, err)
		}
		var stored pjskschema.ProfileBG
		if err := json.Unmarshal([]byte(payload), &stored); err != nil {
			t.Fatalf("decode stored %s: %v", payload, err)
		}
		storedBytes, err := json.Marshal(&stored)
		if err != nil {
			t.Fatal(err)
		}
		if string(storedBytes) != payload {
			t.Fatalf("stored re-encode mismatch:\n got %s\nwant %s", storedBytes, payload)
		}
		legacyBytes, _ := json.Marshal(&legacy)
		if !bytes.Equal(legacyBytes, storedBytes) {
			t.Fatalf("legacy/stored encoding diverged:\nlegacy %s\nstored %s", legacyBytes, storedBytes)
		}
		converted, _ := json.Marshal(profileBGToStored(&legacy))
		if !bytes.Equal(converted, storedBytes) {
			t.Fatalf("profileBGToStored changed encoding: %s", converted)
		}
		back, _ := json.Marshal(profileBGFromStored(&stored))
		if !bytes.Equal(back, legacyBytes) {
			t.Fatalf("profileBGFromStored changed encoding: %s", back)
		}
	}
}

func TestStoredUserSettingsMatchesLegacyEncoding(t *testing.T) {
	for _, payload := range legacyUserSettingsPayloads {
		var stored pjskschema.UserSettings
		if err := json.Unmarshal([]byte(payload), &stored); err != nil {
			t.Fatalf("decode %s: %v", payload, err)
		}
		encoded, err := json.Marshal(&stored)
		if err != nil {
			t.Fatal(err)
		}
		if string(encoded) != payload {
			t.Fatalf("re-encode mismatch:\n got %s\nwant %s", encoded, payload)
		}
		var legacy struct {
			Diffs []sekaiapi.MusicDifficultyType `json:"pjsk_enabled_difficulties,omitempty"`
		}
		if err := json.Unmarshal([]byte(payload), &legacy); err != nil {
			t.Fatal(err)
		}
		if got := EnabledDifficulties(&stored); !reflect.DeepEqual(got, legacy.Diffs) {
			t.Fatalf("EnabledDifficulties=%v want %v", got, legacy.Diffs)
		}
		if got := difficultiesToStored(legacy.Diffs); !reflect.DeepEqual(got, stored.PJSKEnabledDifficulties) {
			t.Fatalf("difficultiesToStored=%v want %v", got, stored.PJSKEnabledDifficulties)
		}
	}
	if EnabledDifficulties(nil) != nil {
		t.Fatal("nil settings should yield nil difficulties")
	}
}

// The stored types must stay field-for-field identical to the transport types
// they mirror, otherwise conversions would silently drop data.
func TestStoredTypesMirrorTransportTypes(t *testing.T) {
	assertSameJSONShape(t, reflect.TypeFor[drawing.ProfileBgSettings](), reflect.TypeFor[pjskschema.ProfileBG]())

	stored := map[sekaiapi.MusicDifficultyType]pjskschema.MusicDifficulty{
		sekaiapi.MusicDifficultyEasy:   pjskschema.MusicDifficultyEasy,
		sekaiapi.MusicDifficultyNormal: pjskschema.MusicDifficultyNormal,
		sekaiapi.MusicDifficultyHard:   pjskschema.MusicDifficultyHard,
		sekaiapi.MusicDifficultyExpert: pjskschema.MusicDifficultyExpert,
		sekaiapi.MusicDifficultyMaster: pjskschema.MusicDifficultyMaster,
		sekaiapi.MusicDifficultyAppend: pjskschema.MusicDifficultyAppend,
	}
	if len(stored) != len(sekaiapi.AllMusicDifficulties) {
		t.Fatalf("stored difficulty set size %d, sekai has %d", len(stored), len(sekaiapi.AllMusicDifficulties))
	}
	for _, diff := range sekaiapi.AllMusicDifficulties {
		value, ok := stored[diff]
		if !ok || string(value) != string(diff) {
			t.Fatalf("difficulty %q has no identical stored value (got %q)", diff, value)
		}
	}
}

func assertSameJSONShape(t *testing.T, want, got reflect.Type) {
	t.Helper()
	if want.NumField() != got.NumField() {
		t.Fatalf("%s has %d fields, %s has %d", want, want.NumField(), got, got.NumField())
	}
	for i := range want.NumField() {
		wf, gf := want.Field(i), got.Field(i)
		if wf.Name != gf.Name || wf.Type != gf.Type || wf.Tag != gf.Tag {
			t.Fatalf("field %d differs: %s %s %q vs %s %s %q", i, wf.Name, wf.Type, wf.Tag, gf.Name, gf.Type, gf.Tag)
		}
	}
}

func TestStoredProfileBGDatabaseRoundTrip(t *testing.T) {
	const dsn = "file:pjsk_stored_types_roundtrip?mode=memory&cache=shared&_fk=1"
	client := pjskenttest.Open(t, "sqlite3", dsn)
	defer client.Close()
	raw, err := sql.Open("sqlite3", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	ctx := t.Context()

	account, err := client.GameAccount.Create().SetServer("jp").SetUserID("1001").Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, payload := range legacyProfileBGPayloads {
		if _, err := raw.ExecContext(ctx, `UPDATE game_accounts SET bg = ? WHERE id = ?`, payload, account.ID); err != nil {
			t.Fatal(err)
		}
		loaded, err := loadProfileBackground(ctx, client, account.ID)
		if err != nil {
			t.Fatal(err)
		}
		var legacy drawing.ProfileBgSettings
		if err := json.Unmarshal([]byte(payload), &legacy); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(loaded, &legacy) {
			t.Fatalf("loaded %+v want %+v", loaded, legacy)
		}
		// Write back through the new column type and compare the raw column.
		if err := upsertProfileBackground(ctx, client, account.ID, loaded); err != nil {
			t.Fatal(err)
		}
		var column string
		if err := raw.QueryRowContext(ctx, `SELECT bg FROM game_accounts WHERE id = ?`, account.ID).Scan(&column); err != nil {
			t.Fatal(err)
		}
		if column != payload {
			t.Fatalf("stored column changed:\n got %s\nwant %s", column, payload)
		}
	}
}
