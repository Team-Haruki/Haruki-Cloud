package accountdata_test

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	pjskdb "haruki-cloud/database/pjsk"
	pjskenttest "haruki-cloud/database/pjsk/enttest"
	"haruki-cloud/database/pjsk/userdefaultbinding"
	usersdb "haruki-cloud/database/users"
	usersenttest "haruki-cloud/database/users/enttest"
	"haruki-cloud/database/users/user"
	pjskschema "haruki-cloud/ent/pjsk/schema"
	"haruki-cloud/internal/identity"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/pjsk/accountdata"
	"haruki-cloud/internal/pjsk/parser"

	"entgo.io/ent"
	_ "github.com/mattn/go-sqlite3"
)

type accountViewFixture struct {
	pjsk    *pjskdb.Client
	users   *usersdb.Client
	service *accountdata.BindingService
	queries atomic.Int64
}

func newAccountViewFixture(t *testing.T) *accountViewFixture {
	t.Helper()
	stamp := time.Now().UnixNano()
	f := &accountViewFixture{}
	f.pjsk = pjskenttest.Open(t, "sqlite3", fmt.Sprintf("file:account_view_pjsk_%d?mode=memory&cache=shared&_fk=1", stamp))
	t.Cleanup(func() { _ = f.pjsk.Close() })
	f.users = usersenttest.Open(t, "sqlite3", fmt.Sprintf("file:account_view_users_%d?mode=memory&cache=shared&_fk=1", stamp))
	t.Cleanup(func() { _ = f.users.Close() })
	count := ent.InterceptFunc(func(next ent.Querier) ent.Querier {
		return ent.QuerierFunc(func(ctx context.Context, query ent.Query) (ent.Value, error) {
			f.queries.Add(1)
			return next.Query(ctx, query)
		})
	})
	f.pjsk.Intercept(count)
	f.users.Intercept(count)
	f.service = accountdata.NewBindingService(f.pjsk, identity.NewResolver(f.users), &fakeProfileValidator{
		profiles: map[string]map[string]string{
			"jp": {"1001": "JP One", "1002": "JP Two"},
			"tw": {"2001": "TW One"},
		},
	})
	f.service.SetUsersDB(f.users)
	return f
}

func (f *accountViewFixture) bind(t *testing.T, ctx context.Context, uids ...string) {
	t.Helper()
	for _, uid := range uids {
		if _, err := f.service.Bind(ctx, "qq", "42", uid); err != nil {
			t.Fatalf("Bind(%s) error = %v", uid, err)
		}
	}
}

func resolvedUID(t *testing.T, service *accountdata.BindingService, ctx context.Context, scope string) string {
	t.Helper()
	_, binding, err := service.ResolveUserBinding(ctx, "qq", "42", scope)
	if err != nil {
		t.Fatalf("ResolveUserBinding(%s) error = %v", scope, err)
	}
	return binding.PJSKUserID
}

// The view resolves exactly as the database lookup did: the scope's default
// first, else the first binding on that server in display order.
func TestAccountViewResolvesDefaultThenFirstBindingInDisplayOrder(t *testing.T) {
	f := newAccountViewFixture(t)
	ctx := context.Background()
	f.bind(t, ctx, "1001", "1002", "2001")

	scoped := accountdata.WithRequestAccounts(ctx)
	for scope, want := range map[string]string{accountdata.GlobalDefaultBindingScope: "1001", "jp": "1001", "tw": "2001"} {
		if got := resolvedUID(t, f.service, scoped, scope); got != want {
			t.Fatalf("scope %s resolved %s, want %s", scope, got, want)
		}
	}
	if _, err := f.service.SetDefault(ctx, "qq", "42", "1002", "", "jp"); err != nil {
		t.Fatalf("SetDefault() error = %v", err)
	}
	if got := resolvedUID(t, f.service, accountdata.WithRequestAccounts(ctx), "jp"); got != "1002" {
		t.Fatalf("jp default resolved %s, want 1002", got)
	}

	// Without a jp default the first jp binding in display order wins.
	if _, err := f.pjsk.UserDefaultBinding.Delete().Where(userdefaultbinding.Server("jp")).Exec(ctx); err != nil {
		t.Fatalf("delete jp default: %v", err)
	}
	if got := resolvedUID(t, f.service, accountdata.WithRequestAccounts(ctx), "jp"); got != "1001" {
		t.Fatalf("jp fallback resolved %s, want 1001", got)
	}
	if _, err := f.service.Swap(ctx, "qq", "42", "u1", "u2", ""); err != nil {
		t.Fatalf("Swap() error = %v", err)
	}
	if got := resolvedUID(t, f.service, accountdata.WithRequestAccounts(ctx), "jp"); got != "1002" {
		t.Fatalf("jp fallback after swap resolved %s, want 1002", got)
	}
	if _, _, err := f.service.ResolveUserBinding(accountdata.WithRequestAccounts(ctx), "qq", "42", "kr"); !errors.Is(err, accountdata.ErrNoBinding) {
		t.Fatalf("kr resolve error = %v, want ErrNoBinding", err)
	}
}

// One request reads the account once, however many lookups it makes.
func TestRequestAccountScopeReadsTheAccountOnce(t *testing.T) {
	f := newAccountViewFixture(t)
	ctx := context.Background()
	f.bind(t, ctx, "1001", "2001")

	f.queries.Store(0)
	scoped, trace := commandtrace.WithTrace(accountdata.WithRequestAccounts(ctx))
	for range 3 {
		resolvedUID(t, f.service, scoped, accountdata.GlobalDefaultBindingScope)
		resolvedUID(t, f.service, scoped, "tw")
		if _, _, err := f.service.ResolveUserBindingBySelector(scoped, "qq", "42", "", "u2"); err != nil {
			t.Fatalf("ResolveUserBindingBySelector() error = %v", err)
		}
		if items, err := f.service.List(scoped, "qq", "42"); err != nil || len(items) != 2 {
			t.Fatalf("List() = %+v, %v", items, err)
		}
	}
	// users, user_bindings, game_accounts (eager), user_default_bindings.
	if got := f.queries.Load(); got != 4 {
		t.Fatalf("scoped lookups ran %d queries, want 4", got)
	}
	stats := map[string]int{}
	for _, op := range trace.Snapshot().Operations {
		stats[op.Name] = op.Count
	}
	if stats["account.view_load"] != 1 || stats["account.view_hit"] != 11 {
		t.Fatalf("account view operations = %+v", stats)
	}

	// Outside a scope every lookup reads the database, as before.
	f.queries.Store(0)
	resolvedUID(t, f.service, ctx, accountdata.GlobalDefaultBindingScope)
	resolvedUID(t, f.service, ctx, accountdata.GlobalDefaultBindingScope)
	if got := f.queries.Load(); got != 8 {
		t.Fatalf("unscoped lookups ran %d queries, want 8", got)
	}
}

// A write in the request drops the scope, so the next read sees it.
func TestRequestAccountScopeSeesWritesOfTheSameRequest(t *testing.T) {
	f := newAccountViewFixture(t)
	scoped := accountdata.WithRequestAccounts(context.Background())
	if _, _, err := f.service.ResolveUserBinding(scoped, "qq", "42", "jp"); !errors.Is(err, accountdata.ErrNoBinding) {
		t.Fatalf("resolve before bind error = %v, want ErrNoBinding", err)
	}
	f.bind(t, scoped, "1001")
	if got := resolvedUID(t, f.service, scoped, "jp"); got != "1001" {
		t.Fatalf("resolve after bind = %s", got)
	}
	f.bind(t, scoped, "1002")
	if _, err := f.service.SetDefault(scoped, "qq", "42", "1002", "", ""); err != nil {
		t.Fatalf("SetDefault() error = %v", err)
	}
	if got := resolvedUID(t, f.service, scoped, accountdata.GlobalDefaultBindingScope); got != "1002" {
		t.Fatalf("global default after SetDefault = %s", got)
	}
	if _, err := f.service.SetBindingSuiteVisible(scoped, "qq", "42", accountdata.GlobalDefaultBindingScope, false); err != nil {
		t.Fatalf("SetBindingSuiteVisible() error = %v", err)
	}
	if _, binding, err := f.service.ResolveUserBinding(scoped, "qq", "42", accountdata.GlobalDefaultBindingScope); err != nil || binding.SuiteVisible {
		t.Fatalf("suite visibility after write = %+v, %v", binding, err)
	}
	if _, err := f.service.Unbind(scoped, "qq", "42", "1002", ""); err != nil {
		t.Fatalf("Unbind() error = %v", err)
	}
	items, err := f.service.List(scoped, "qq", "42")
	if err != nil || len(items) != 1 || items[0].UserID != "1001" || !items[0].IsGlobalDefault {
		t.Fatalf("List() after unbind = %+v, %v", items, err)
	}

	// Settings: a read, a settings command, then the read sees the change.
	store := accountdata.NewUserSettingsStore(f.pjsk)
	hid, _, _ := f.service.ResolveUserBinding(scoped, "qq", "42", accountdata.GlobalDefaultBindingScope)
	if _, err := store.Get(scoped, hid); !errors.Is(err, accountdata.ErrUserSettingsNotFound) {
		t.Fatalf("settings before write error = %v", err)
	}
	if _, err := accountdata.ExecuteProfileSettingsCommand(scoped, f.service, accountdata.ProfileModeSetTimeZone, accountdata.ProfileSettingsCommandParams{
		Platform: "qq", PlatformUserID: "42", TimeZone: "Asia/Tokyo",
	}); err != nil {
		t.Fatalf("set time zone: %v", err)
	}
	settings, err := store.Get(scoped, hid)
	if err != nil || settings.TimeZone != "Asia/Tokyo" {
		t.Fatalf("settings after write = %+v, %v", settings, err)
	}
}

// A first-time identity still gets its users row, inside a scope too.
func TestRequestAccountScopeCreatesFirstTimeUsers(t *testing.T) {
	f := newAccountViewFixture(t)
	scoped := accountdata.WithRequestAccounts(context.Background())
	hid, binding, err := f.service.ResolveUserBinding(scoped, "qq", "777", accountdata.GlobalDefaultBindingScope)
	if !errors.Is(err, accountdata.ErrNoBinding) || binding != nil || hid <= 0 {
		t.Fatalf("first-time resolve = %d, %+v, %v", hid, binding, err)
	}
	row, err := f.users.User.Query().Where(user.Platform("qq"), user.UserID("777")).Only(scoped)
	if err != nil || row.ID != hid {
		t.Fatalf("users row = %+v, %v (want id %d)", row, err, hid)
	}
	items, err := f.service.List(scoped, "qq", "777")
	if err != nil || len(items) != 0 {
		t.Fatalf("List() = %+v, %v", items, err)
	}
}

// The ban check reuses the users row of the scope and evaluates a timed ban
// when it runs, not when the row was read.
func TestRequestAccountScopeBanCheckUsesTheRequestRow(t *testing.T) {
	f := newAccountViewFixture(t)
	bans := accountdata.NewBanService(f.users)
	ctx := context.Background()
	expired := time.Now().Add(-time.Minute)
	if _, err := f.users.User.Create().SetID(400001).SetPlatform("qq").SetUserID("42").
		SetBanState(true).SetBanReason("old").SetBanExpiresAt(expired).Save(ctx); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	scoped := accountdata.WithRequestAccounts(ctx)
	if _, _, err := f.service.ResolveUserBinding(scoped, "qq", "42", accountdata.GlobalDefaultBindingScope); !errors.Is(err, accountdata.ErrNoBinding) {
		t.Fatalf("resolve error = %v", err)
	}
	f.queries.Store(0)
	if err := bans.CheckBan(scoped, "qq", "42", parser.ModuleProfile); err != nil {
		t.Fatalf("expired ban CheckBan() = %v", err)
	}
	if got := f.queries.Load(); got != 0 {
		t.Fatalf("CheckBan in scope ran %d queries, want 0", got)
	}

	view, err := f.service.AccountView(accountdata.WithRequestAccounts(ctx), "qq", "42")
	if err != nil {
		t.Fatalf("AccountView() error = %v", err)
	}
	if status, ok := view.GlobalBan(); !ok || status.Active {
		t.Fatalf("expired ban status = %+v, %v", status, ok)
	}

	// Kill in the request drops the scope: the next check sees the ban.
	if _, err := bans.Kill(scoped, "42", "abuse", nil); err != nil {
		t.Fatalf("Kill() error = %v", err)
	}
	if err := bans.CheckBan(scoped, "qq", "42", parser.ModuleProfile); err == nil {
		t.Fatal("CheckBan after Kill in the same request allowed the requester")
	}
}

// Values handed out are the caller's own: changing them never reaches the
// view or the next caller.
func TestRequestAccountScopeHandsOutCopies(t *testing.T) {
	f := newAccountViewFixture(t)
	ctx := context.Background()
	f.bind(t, ctx, "1001")
	path := "bg/1001.png"
	account, err := f.pjsk.GameAccount.Query().Only(ctx)
	if err != nil {
		t.Fatalf("query game account: %v", err)
	}
	if err := f.pjsk.GameAccount.UpdateOneID(account.ID).SetBg(&pjskschema.ProfileBG{ImgPath: &path, Blur: 3}).Exec(ctx); err != nil {
		t.Fatalf("set bg: %v", err)
	}
	scoped := accountdata.WithRequestAccounts(ctx)
	hid, first, err := f.service.ResolveUserBinding(scoped, "qq", "42", "jp")
	if err != nil || first.Bg == nil || first.Bg.ImgPath == nil {
		t.Fatalf("first resolve = %+v, %v", first, err)
	}
	*first.Bg.ImgPath = "mutated"
	first.Bg.Blur = 99
	items, _ := f.service.List(scoped, "qq", "42")
	items[0].Bg.Blur = 77
	_, second, err := f.service.ResolveUserBinding(scoped, "qq", "42", "jp")
	if err != nil || *second.Bg.ImgPath != path || second.Bg.Blur != 3 {
		t.Fatalf("second resolve saw a caller's change: %+v, %v", second.Bg, err)
	}

	if err := accountdata.UpsertUserSettings(ctx, f.pjsk, hid, &pjskschema.UserSettings{
		PJSKEnabledDifficulties: []pjskschema.MusicDifficulty{pjskschema.MusicDifficultyExpert},
	}); err != nil {
		t.Fatalf("seed settings: %v", err)
	}
	store := accountdata.NewUserSettingsStore(f.pjsk)
	settings, err := store.Get(scoped, hid)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	settings.PJSKEnabledDifficulties[0] = pjskschema.MusicDifficultyMaster
	settings.TimeZone = "mutated"
	again, err := store.Get(scoped, hid)
	if err != nil || again.TimeZone != "" || again.PJSKEnabledDifficulties[0] != pjskschema.MusicDifficultyExpert {
		t.Fatalf("second Get() saw a caller's change: %+v, %v", again, err)
	}
}
