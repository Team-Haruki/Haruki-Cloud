package connection

import (
	"context"
	"errors"
	"testing"
	"time"

	"haruki-cloud/internal/pjsk/accountdata"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

type fakeAccounts struct {
	bound   int
	result  accountdata.ImportResult
	err     error
	imports int
}

func (f *fakeAccounts) List(context.Context, string, string) ([]accountdata.BindingListItem, error) {
	return make([]accountdata.BindingListItem, f.bound), nil
}

func (f *fakeAccounts) ImportConfirmed(ctx context.Context, _, _ string) (accountdata.ImportResult, error) {
	f.imports++
	if _, bounded := ctx.Deadline(); !bounded {
		return accountdata.ImportResult{}, errors.New("the import has no deadline")
	}
	return f.result, f.err
}

func TestImportUnboundRemembersEmptyAnswers(t *testing.T) {
	for name, err := range map[string]error{"nothing": nil, "refused": sekaiapi.ErrInvalidPlatformUser, "Toolbox down": errors.New("down")} {
		t.Run(name, func(t *testing.T) {
			accounts := &fakeAccounts{err: err}
			service := New(nil, accounts, nil)
			now := time.Now()
			service.unbound.now = func() time.Time { return now }
			service.ImportUnbound(t.Context(), "qqbot", "u")
			service.ImportUnbound(t.Context(), "qqbot", "u")
			if accounts.imports != 1 {
				t.Fatalf("%d imports, want 1", accounts.imports)
			}
			now = now.Add(unboundTTL)
			service.ImportUnbound(t.Context(), "qqbot", "u")
			if accounts.imports != 2 {
				t.Fatalf("%d imports after the TTL, want 2", accounts.imports)
			}
		})
	}
}

func TestImportUnboundSkipsOthers(t *testing.T) {
	(*Service)(nil).ImportUnbound(t.Context(), "qqbot", "u")
	bound := &fakeAccounts{bound: 1}
	New(nil, bound, nil).ImportUnbound(t.Context(), "qqbot", "u")
	ordinary := &fakeAccounts{}
	New(nil, ordinary, nil).ImportUnbound(t.Context(), "qq", "12345")
	if bound.imports != 0 || ordinary.imports != 0 {
		t.Fatalf("imports = %d for a bound user, %d for an ordinary QQ", bound.imports, ordinary.imports)
	}
}

func TestReminderIsRareAndMoreFrequentNearTheEnd(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	service := New(nil, nil, NewRedisReminderLimiter(client))
	remind := func(userID string, until time.Time) string {
		note, ok := service.Reminder(t.Context(), "qqbot", userID, until)
		if !ok {
			return ""
		}
		return note.ID
	}
	if got := remind("u", time.Time{}); got != "connection.legacy.reminder" {
		t.Fatalf("first reminder = %q", got)
	}
	if got := remind("u", time.Time{}); got != "" {
		t.Fatalf("second reminder = %q", got)
	}
	if got := remind("other", time.Now().Add(60*24*time.Hour)); got != "connection.legacy.reminder_until" {
		t.Fatalf("another user = %q", got)
	}
	// Reminded four days ago.
	key := reminderKeyPrefix + identityKey("u")
	if err := client.Set(t.Context(), key, time.Now().Add(-4*24*time.Hour).Unix(), 0).Err(); err != nil {
		t.Fatal(err)
	}
	if got := remind("u", time.Now().Add(60*24*time.Hour)); got != "" {
		t.Fatalf("reminded after four days, long before the end: %q", got)
	}
	if got := remind("u", time.Now().Add(10*24*time.Hour)); got != "connection.legacy.reminder_until" {
		t.Fatalf("not reminded after four days near the end: %q", got)
	}
	for _, stored := range server.Keys() {
		if stored == reminderKeyPrefix+"u" {
			t.Fatal("the stored key names the user")
		}
	}

	server.Close()
	if got := remind("third", time.Time{}); got != "" {
		t.Fatalf("reminded without Redis: %q", got)
	}
	if _, ok := New(nil, nil, NewRedisReminderLimiter(nil)).Reminder(t.Context(), "qqbot", "u", time.Time{}); ok {
		t.Fatal("reminded without a limiter")
	}
}

func TestLooksLikeCode(t *testing.T) {
	for text, want := range map[string]bool{
		"BCDF-GHJK": true, "bcdfghjk": true, "BCDF GHJK": true,
		"": false, "abc": false, "12345678901234567": false, "关联一下": false, "ＢＣＤＦＧＨＪＫ": false, "BCDF/GHJK": false,
	} {
		if looksLikeCode(text) != want {
			t.Errorf("looksLikeCode(%q) = %t", text, !want)
		}
	}
}

func TestTruncateKeepsWholeCharacters(t *testing.T) {
	if got := truncate("星云希凪", 7); got != "星云" {
		t.Fatalf("truncate = %q", got)
	}
	if got := truncate("abc", 3); got != "abc" {
		t.Fatalf("truncate = %q", got)
	}
}
