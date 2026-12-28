package identity

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	usersdb "haruki-cloud/database/users"
	usersenttest "haruki-cloud/database/users/enttest"
	"haruki-cloud/database/users/hook"
	"haruki-cloud/database/users/user"
	"haruki-cloud/internal/core/chatapp"
	"haruki-cloud/internal/testutil"
	"haruki-cloud/utils/usererror"

	_ "github.com/mattn/go-sqlite3"
)

func openUsersClient(t *testing.T) *usersdb.Client {
	t.Helper()
	dsn := fmt.Sprintf("file:identity_users_%d?mode=memory&cache=shared&_fk=1", time.Now().UnixNano())
	client := usersenttest.Open(t, "sqlite3", dsn)
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestResolveOrCreateCreatesThenReuses(t *testing.T) {
	ctx := context.Background()
	resolver := NewResolver(openUsersClient(t))

	first, err := resolver.ResolveOrCreate(ctx, "qq", "10001")
	if err != nil {
		t.Fatalf("ResolveOrCreate() error = %v", err)
	}
	if first < 100000 || first > 999999 {
		t.Fatalf("generated id %d outside 6-digit range", first)
	}
	second, err := resolver.ResolveOrCreate(ctx, "qq", "10001")
	if err != nil {
		t.Fatalf("ResolveOrCreate() second error = %v", err)
	}
	if second != first {
		t.Fatalf("expected stable id %d, got %d", first, second)
	}
}

// A concurrent first command from the same user inserts the natural key
// between our lookup and our insert. The unique (platform, user_id) violation
// must resolve to the winner's row instead of burning ID retries and failing.
func TestResolveOrCreateReturnsWinnerOnNaturalKeyConflict(t *testing.T) {
	ctx := context.Background()
	client := openUsersClient(t)
	const winnerID = 123456
	var raced atomic.Bool
	var creates atomic.Int64
	client.User.Use(func(next usersdb.Mutator) usersdb.Mutator {
		return hook.UserFunc(func(ctx context.Context, m *usersdb.UserMutation) (usersdb.Value, error) {
			if !m.Op().Is(usersdb.OpCreate) {
				return next.Mutate(ctx, m)
			}
			creates.Add(1)
			if raced.CompareAndSwap(false, true) {
				// Simulate the concurrent request committing first.
				if _, err := client.User.Create().
					SetID(winnerID).
					SetPlatform("qq").
					SetUserID("20002").
					Save(ctx); err != nil {
					return nil, fmt.Errorf("seed concurrent winner: %w", err)
				}
			}
			return next.Mutate(ctx, m)
		})
	})

	got, err := NewResolver(client).ResolveOrCreate(ctx, "qq", "20002")
	if err != nil {
		t.Fatalf("ResolveOrCreate() error = %v", err)
	}
	if got != winnerID {
		t.Fatalf("expected winner id %d, got %d", winnerID, got)
	}
	// One attempt by the resolver plus the seeded winner; no ID retries.
	if n := creates.Load(); n != 2 {
		t.Fatalf("expected 2 create mutations (winner + one attempt), got %d", n)
	}
	count, err := client.User.Query().Where(user.Platform("qq"), user.UserID("20002")).Count(ctx)
	if err != nil || count != 1 {
		t.Fatalf("expected exactly one row for natural key, count=%d err=%v", count, err)
	}
}

func TestResolveOrCreateRetriesOnPrimaryKeyCollision(t *testing.T) {
	ctx := context.Background()
	client := openUsersClient(t)
	var attempts atomic.Int64
	client.User.Use(func(next usersdb.Mutator) usersdb.Mutator {
		return hook.UserFunc(func(ctx context.Context, m *usersdb.UserMutation) (usersdb.Value, error) {
			if m.Op().Is(usersdb.OpCreate) {
				if uid, _ := m.UserID(); uid == "30003" && attempts.Add(1) == 1 {
					// Force the first insert to hit a primary-key collision by
					// pre-occupying the ID the resolver picked.
					id, _ := m.ID()
					if _, err := client.User.Create().
						SetID(id).
						SetPlatform("qq").
						SetUserID("occupant").
						Save(ctx); err != nil {
						return nil, fmt.Errorf("seed id collision: %w", err)
					}
				}
			}
			return next.Mutate(ctx, m)
		})
	})

	got, err := NewResolver(client).ResolveOrCreate(ctx, "qq", "30003")
	if err != nil {
		t.Fatalf("ResolveOrCreate() error = %v", err)
	}
	if attempts.Load() != 2 {
		t.Fatalf("expected one retry after ID collision, attempts=%d", attempts.Load())
	}
	row, err := client.User.Query().Where(user.Platform("qq"), user.UserID("30003")).Only(ctx)
	if err != nil || row.ID != got {
		t.Fatalf("expected persisted row id %d, row=%+v err=%v", got, row, err)
	}
}

func TestResolveOrCreateReadOnlyRefusesCreate(t *testing.T) {
	resolver := NewResolver(openUsersClient(t))
	resolver.SetReadOnly(true)
	if _, err := resolver.ResolveOrCreate(context.Background(), "qq", "40004"); err == nil {
		t.Fatal("expected read-only resolver to refuse creating a user")
	}
}

func TestResolveOrCreateNeedsACheckedRequestForClosedPlatforms(t *testing.T) {
	client := openUsersClient(t)
	resolver := NewResolver(client)
	app := &chatapp.App{Platform: chatapp.Telegram, ID: "100", BotID: "7"}
	checked := chatapp.WithScope(t.Context(), chatapp.Scope{Platform: chatapp.Telegram, AppID: "100", Enforce: true, App: app})

	_, err := resolver.ResolveOrCreate(t.Context(), "telegram", "12345")
	testutil.RequireUserError(t, err, usererror.CodeForbidden, "binding.target_other_bot")
	_, err = resolver.ResolveOrCreate(checked, "discord", "12345")
	testutil.RequireUserError(t, err, usererror.CodeForbidden, "binding.target_other_bot")
	if n := client.User.Query().CountX(t.Context()); n != 0 {
		t.Fatalf("%d refused identities were created", n)
	}
	telegram, err := resolver.ResolveOrCreate(checked, "telegram", "12345")
	if err != nil {
		t.Fatal(err)
	}
	// The same number on QQ is another person.
	if qq, err := resolver.ResolveOrCreate(t.Context(), "qq", "12345"); err != nil || qq == telegram {
		t.Fatalf("QQ user = %d, %v; Telegram user = %d", qq, err, telegram)
	}
}

func TestResolveOrCreateRefusesUsersOfAnotherOfficialBot(t *testing.T) {
	client := openUsersClient(t)
	resolver := NewResolver(client)
	id := strings.Repeat("0a", 32)
	ctx := chatapp.WithScope(t.Context(), chatapp.Scope{Platform: chatapp.QQBot, AppID: "100", Enforce: true})

	if _, err := resolver.ResolveOrCreate(ctx, "qqbot", id+"_100"); err != nil {
		t.Fatalf("user of the request's app: %v", err)
	}
	_, err := resolver.ResolveOrCreate(ctx, "qqbot", id+"_200")
	testutil.RequireUserError(t, err, usererror.CodeForbidden, "binding.target_other_bot")
	if n := client.User.Query().CountX(t.Context()); n != 1 {
		t.Fatalf("%d users, want 1: a refused identity must not be created", n)
	}
}
