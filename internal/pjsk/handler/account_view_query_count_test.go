package handler

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	pjskenttest "haruki-cloud/database/pjsk/enttest"
	usersenttest "haruki-cloud/database/users/enttest"
	"haruki-cloud/internal/identity"
	"haruki-cloud/internal/pjsk/accountdata"
	"haruki-cloud/internal/pjsk/parser"
	renderapp "haruki-cloud/internal/pjsk/render/app"

	"entgo.io/ent"
	_ "github.com/mattn/go-sqlite3"
)

// identityQueryCounter counts every query the pjsk and users clients run,
// eager-loaded edges included (one SQL statement each).
type identityQueryCounter struct {
	n atomic.Int64
}

func (c *identityQueryCounter) interceptor() ent.Interceptor {
	return ent.InterceptFunc(func(next ent.Querier) ent.Querier {
		return ent.QuerierFunc(func(ctx context.Context, query ent.Query) (ent.Value, error) {
			c.n.Add(1)
			return next.Query(ctx, query)
		})
	})
}

// TestProfileCommandPathIdentityQueryCount drives the identity reads of a
// profile-style command (requester time zone, ban check, default region,
// the request binding and the snapshot binding list) and bounds the SQL
// statements they cost. Before the request account view the same path
// issued 18; now it is one account read (users, user_bindings,
// game_accounts, user_default_bindings) plus the user_preferences row.
func TestProfileCommandPathIdentityQueryCount(t *testing.T) {
	ctx := context.Background()
	stamp := time.Now().UnixNano()
	var counter identityQueryCounter
	pjskClient := pjskenttest.Open(t, "sqlite3", fmt.Sprintf("file:handler_query_count_pjsk_%d?mode=memory&cache=shared&_fk=1", stamp))
	pjskClient.Intercept(counter.interceptor())
	t.Cleanup(func() { _ = pjskClient.Close() })
	usersClient := usersenttest.Open(t, "sqlite3", fmt.Sprintf("file:handler_query_count_users_%d?mode=memory&cache=shared&_fk=1", stamp))
	usersClient.Intercept(counter.interceptor())
	t.Cleanup(func() { _ = usersClient.Close() })

	bindings := accountdata.NewBindingService(pjskClient, identity.NewResolver(usersClient), handlerTestBindingValidator{})
	if _, err := bindings.Bind(ctx, "qq", "50001", "12345678901234"); err != nil {
		t.Fatalf("Bind() error = %v", err)
	}
	harukiUserID, _, err := bindings.ResolveUserBinding(ctx, "qq", "50001", accountdata.GlobalDefaultBindingScope)
	if err != nil {
		t.Fatalf("ResolveUserBinding() error = %v", err)
	}
	if err := accountdata.UpsertUserSettings(ctx, pjskClient, harukiUserID, nil); err != nil {
		t.Fatalf("UpsertUserSettings() error = %v", err)
	}
	rt := NewRuntime(&renderapp.App{
		PJSK:       pjskClient,
		Bindings:   bindings,
		BanChecker: accountdata.NewBanService(usersClient),
	})

	counter.n.Store(0)
	runtime, short, err := rt.prepare(ctx, &CommandRequest{
		Module:            parser.ModuleProfile,
		Mode:              "profile",
		Region:            "jp",
		RequesterPlatform: "qq",
		RequesterUserID:   "50001",
	})
	if err != nil || short != nil {
		t.Fatalf("prepare() = %v, %v", short, err)
	}
	binding, hid := runtime.Request.GetBinding()
	if binding == nil || hid != harukiUserID {
		t.Fatalf("GetBinding() = %+v, %d", binding, hid)
	}
	items, err := bindings.List(runtime.Context, "qq", "50001")
	if err != nil || len(items) != 1 {
		t.Fatalf("List() = %+v, %v", items, err)
	}
	got := counter.n.Load()
	t.Logf("identity SQL statements for a profile-style command: %d", got)
	if got > 5 {
		t.Fatalf("profile-style command issued %d identity SQL statements, want at most 5", got)
	}
}
