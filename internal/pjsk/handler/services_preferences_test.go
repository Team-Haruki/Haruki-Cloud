package handler

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	pjskenttest "haruki-cloud/database/pjsk/enttest"
	pjskschema "haruki-cloud/ent/pjsk/schema"
	"haruki-cloud/internal/pjsk/accountdata"
	"haruki-cloud/internal/pjsk/displaytime"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
)

// fakeSettingsReader is a userSettingsReader over canned settings; a
// missing user answers ErrUserSettingsNotFound and err fails every read.
type fakeSettingsReader struct {
	settings map[int]*pjskschema.UserSettings
	err      error
	reads    []int
}

func (f *fakeSettingsReader) Get(_ context.Context, harukiUserID int) (*pjskschema.UserSettings, error) {
	f.reads = append(f.reads, harukiUserID)
	if f.err != nil {
		return nil, f.err
	}
	settings, ok := f.settings[harukiUserID]
	if !ok {
		return nil, accountdata.ErrUserSettingsNotFound
	}
	return settings, nil
}

func newFakePreferences(bindings map[string]fakeBindingResult, settings map[int]*pjskschema.UserSettings) (*userPreferences, *fakeBindingLookup, *fakeSettingsReader) {
	lookup := &fakeBindingLookup{results: bindings}
	reader := &fakeSettingsReader{settings: settings}
	return &userPreferences{bindings: lookup, hasBindings: true, settings: reader, hasSettings: true}, lookup, reader
}

func TestUserPreferencesReadStoredSettings(t *testing.T) {
	ctx := t.Context()
	prefs, _, _ := newFakePreferences(
		map[string]fakeBindingResult{"42/" + accountdata.GlobalDefaultBindingScope: {hid: 1}},
		map[int]*pjskschema.UserSettings{1: {
			TimeZone:                "Asia/Tokyo",
			ChartStyle:              " WHITE ",
			SKLayout:                " RICH ",
			PJSKEnabledDifficulties: []pjskschema.MusicDifficulty{"append"},
		}},
	)
	if got := prefs.timeZone(ctx, 1); got != "Asia/Tokyo" {
		t.Fatalf("timeZone = %q", got)
	}
	if got := prefs.chartStyle(ctx, 1); got != "white" {
		t.Fatalf("chartStyle = %q", got)
	}
	if got := prefs.skLayout(ctx, 1); got != "rich" {
		t.Fatalf("skLayout = %q", got)
	}
	if got := prefs.enabledDifficulties(ctx, 1); !slices.Equal(got, []sekaiapi.MusicDifficultyType{"append"}) {
		t.Fatalf("enabledDifficulties = %v", got)
	}
	if got := prefs.requesterTimeZone(ctx, "qq", "42"); got != "Asia/Tokyo" {
		t.Fatalf("requesterTimeZone = %q", got)
	}
	if got := prefs.requesterChartStyle(ctx, "qq", "42"); got != "white" {
		t.Fatalf("requesterChartStyle = %q", got)
	}
	if got := prefs.requesterSKLayout(ctx, "qq", "42"); got != "rich" {
		t.Fatalf("requesterSKLayout = %q", got)
	}
}

func TestUserPreferencesDefaults(t *testing.T) {
	ctx := t.Context()
	requireDefaults := func(name string, prefs *userPreferences, hid int) {
		t.Helper()
		if got := prefs.timeZone(ctx, hid); got != displaytime.DefaultTimeZone {
			t.Fatalf("%s: timeZone = %q", name, got)
		}
		if got := prefs.chartStyle(ctx, hid); got != "" {
			t.Fatalf("%s: chartStyle = %q", name, got)
		}
		if got := prefs.skLayout(ctx, hid); got != "" {
			t.Fatalf("%s: skLayout = %q", name, got)
		}
		if got := prefs.enabledDifficulties(ctx, hid); got != nil {
			t.Fatalf("%s: enabledDifficulties = %v", name, got)
		}
		if got := prefs.requesterTimeZone(ctx, "qq", "42"); got != displaytime.DefaultTimeZone {
			t.Fatalf("%s: requesterTimeZone = %q", name, got)
		}
		if got := prefs.requesterChartStyle(ctx, "qq", "42"); got != "" {
			t.Fatalf("%s: requesterChartStyle = %q", name, got)
		}
		if got := prefs.requesterSKLayout(ctx, "qq", "42"); got != "" {
			t.Fatalf("%s: requesterSKLayout = %q", name, got)
		}
	}
	stored := map[int]*pjskschema.UserSettings{1: {TimeZone: "Asia/Tokyo", ChartStyle: "white", SKLayout: "rich"}}
	global := map[string]fakeBindingResult{"42/" + accountdata.GlobalDefaultBindingScope: {hid: 1}}

	requireDefaults("nil", nil, 1)
	requireDefaults("unconfigured", appServices(nil).prefs, 1)
	requireDefaults("empty app", appServices(&renderapp.App{}).prefs, 1)

	noSettings, _, reader := newFakePreferences(global, stored)
	noSettings.hasSettings = false
	requireDefaults("no settings store", noSettings, 1)
	if len(reader.reads) != 0 {
		t.Fatalf("an unconfigured settings store was read: %v", reader.reads)
	}

	noBindings, lookup, _ := newFakePreferences(global, stored)
	noBindings.hasBindings = false
	if got := noBindings.requesterTimeZone(ctx, "qq", "42"); got != displaytime.DefaultTimeZone || len(lookup.calls) != 0 {
		t.Fatalf("no binding store: requesterTimeZone = %q, calls %v", got, lookup.calls)
	}

	unknownUser, _, reader := newFakePreferences(map[string]fakeBindingResult{"42/" + accountdata.GlobalDefaultBindingScope: {hid: 0}}, stored)
	requireDefaults("unknown user", unknownUser, 0)
	if got := unknownUser.timeZone(ctx, -1); got != displaytime.DefaultTimeZone || slices.Contains(reader.reads, 0) || slices.Contains(reader.reads, -1) {
		t.Fatalf("non-positive users must not be read: %v", reader.reads)
	}

	failing, _, reader := newFakePreferences(global, stored)
	reader.err = errors.New("db down")
	requireDefaults("read error", failing, 1)

	unbound, _, _ := newFakePreferences(map[string]fakeBindingResult{}, stored)
	if got := unbound.requesterTimeZone(ctx, "qq", "42"); got != displaytime.DefaultTimeZone {
		t.Fatalf("unbound requesterTimeZone = %q", got)
	}
}

// A lookup error that still names the Haruki user keeps that user's
// preferences, as before.
func TestUserPreferencesRequesterLookupErrorWithUser(t *testing.T) {
	ctx := t.Context()
	prefs, _, _ := newFakePreferences(
		map[string]fakeBindingResult{"42/" + accountdata.GlobalDefaultBindingScope: {hid: 1, err: accountdata.ErrNoBinding}},
		map[int]*pjskschema.UserSettings{1: {TimeZone: "Asia/Tokyo", ChartStyle: "white", SKLayout: "rich"}},
	)
	if got := prefs.requesterTimeZone(ctx, "qq", "42"); got != "Asia/Tokyo" {
		t.Fatalf("requesterTimeZone = %q", got)
	}
	if got := prefs.requesterChartStyle(ctx, "qq", "42"); got != "white" {
		t.Fatalf("requesterChartStyle = %q", got)
	}
	if got := prefs.requesterSKLayout(ctx, "qq", "42"); got != "rich" {
		t.Fatalf("requesterSKLayout = %q", got)
	}
}

// Only the SK layout requires a ready binding service: every ranking query
// reads it, so a deployment without a binding store reads "no preference".
func TestUserPreferencesSKLayoutRequiresReadyBindings(t *testing.T) {
	ctx := t.Context()
	prefs, lookup, _ := newFakePreferences(
		map[string]fakeBindingResult{"42/" + accountdata.GlobalDefaultBindingScope: {hid: 1}},
		map[int]*pjskschema.UserSettings{1: {TimeZone: "Asia/Tokyo", SKLayout: "rich"}},
	)
	lookup.notReady = true
	if got := prefs.requesterSKLayout(ctx, "qq", "42"); got != "" || len(lookup.calls) != 0 {
		t.Fatalf("requesterSKLayout without a ready binding store = %q, calls %v", got, lookup.calls)
	}
	if got := prefs.requesterTimeZone(ctx, "qq", "42"); got != "Asia/Tokyo" {
		t.Fatalf("requesterTimeZone must not require a ready binding store, got %q", got)
	}
}

// The wired preferences read the App's pjsk database through the user
// settings store.
func TestUserPreferencesReadTheAppDatabase(t *testing.T) {
	ctx := context.Background()
	db := pjskenttest.Open(t, "sqlite3", fmt.Sprintf("file:handler_preferences_%d?mode=memory&cache=shared&_fk=1", time.Now().UnixNano()))
	t.Cleanup(func() { _ = db.Close() })
	prefs := appServices(&renderapp.App{PJSK: db}).prefs
	if got := prefs.chartStyle(ctx, 1); got != "" {
		t.Fatalf("missing chart style = %q", got)
	}
	if got := prefs.timeZone(ctx, 1); got != displaytime.DefaultTimeZone {
		t.Fatalf("missing settings time zone = %q", got)
	}
	if err := accountdata.UpsertUserSettings(ctx, db, 1, &pjskschema.UserSettings{ChartStyle: " WHITE ", TimeZone: "Asia/Tokyo", SKLayout: " RICH "}); err != nil {
		t.Fatal(err)
	}
	if got := prefs.chartStyle(ctx, 1); got != "white" {
		t.Fatalf("stored chart style = %q", got)
	}
	if got := prefs.timeZone(ctx, 1); got != "Asia/Tokyo" {
		t.Fatalf("stored time zone = %q", got)
	}
	if got := prefs.skLayout(ctx, 1); got != "rich" {
		t.Fatalf("stored layout = %q", got)
	}
	if err := accountdata.UpsertUserSettings(ctx, db, 1, &pjskschema.UserSettings{SKLayout: "something-else"}); err != nil {
		t.Fatal(err)
	}
	if got := prefs.skLayout(ctx, 1); got != "" {
		t.Fatalf("an unknown stored value must read as no preference, got %q", got)
	}
	// Without a binding service the requester has no preferences.
	if got := prefs.requesterChartStyle(ctx, "qq", "1"); got != "" {
		t.Fatalf("requester chart style without bindings = %q", got)
	}
	if got := prefs.requesterTimeZone(ctx, "qq", "1"); got != displaytime.DefaultTimeZone {
		t.Fatalf("requester time zone without bindings = %q", got)
	}
}
