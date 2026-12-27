package connection

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"haruki-cloud/internal/core/chatapp"
	"haruki-cloud/internal/core/upstreamerr"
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

func linkedContext(t *testing.T) context.Context {
	return chatapp.WithScope(t.Context(), chatapp.Scope{Platform: chatapp.QQBot, AppID: "1", App: &chatapp.App{Platform: chatapp.QQBot, ID: "1", BotID: "7"}})
}

// claimed is a service whose user u claimed a short code that can be confirmed
// for ten minutes.
func claimed(t *testing.T, accounts *fakeAccounts) (*Service, *time.Time) {
	t.Helper()
	now := time.Now()
	service := New(nil, accounts, nil)
	service.linked.now = func() time.Time { return now }
	service.linked.put("qqbot:u", now.Add(10*time.Minute))
	return service, &now
}

func TestImportLinkedWaitsForTheConfirmation(t *testing.T) {
	for name, err := range map[string]error{"nothing": nil, "refused": sekaiapi.ErrInvalidPlatformUser} {
		t.Run(name, func(t *testing.T) {
			accounts := &fakeAccounts{err: err}
			service, now := claimed(t, accounts)
			// The user has not entered the number yet.
			for range 2 {
				service.ImportLinked(linkedContext(t), "qqbot", "u")
			}
			if accounts.imports != 2 {
				t.Fatalf("%d imports, want 2", accounts.imports)
			}
			// It can no longer be entered: "nothing" is final.
			*now = now.Add(11 * time.Minute)
			for range 2 {
				service.ImportLinked(linkedContext(t), "qqbot", "u")
			}
			if accounts.imports != 3 {
				t.Fatalf("%d imports, want 3", accounts.imports)
			}
		})
	}
}

func TestImportLinkedTriesAgainAfterAFailure(t *testing.T) {
	accounts := &fakeAccounts{err: errors.New("down")}
	service, now := claimed(t, accounts)
	*now = now.Add(time.Hour)
	service.ImportLinked(linkedContext(t), "qqbot", "u")
	accounts.err, accounts.result = nil, accountdata.ImportResult{Eligible: 1, Added: 1}
	service.ImportLinked(linkedContext(t), "qqbot", "u")
	// Done: a user who removes the binding again does not get it back.
	service.ImportLinked(linkedContext(t), "qqbot", "u")
	if accounts.imports != 2 {
		t.Fatalf("%d imports, want 2", accounts.imports)
	}
}

func TestImportLinkedSkipsOthers(t *testing.T) {
	(*Service)(nil).ImportLinked(linkedContext(t), "qqbot", "u")
	accounts := &fakeAccounts{}
	service, now := claimed(t, accounts)
	service.ImportLinked(linkedContext(t), "qqbot", "someone-else")
	service.ImportLinked(linkedContext(t), "qq", "u")
	service.ImportLinked(t.Context(), "qqbot", "u") // no verified app
	accounts.bound = 1
	service.ImportLinked(linkedContext(t), "qqbot", "u")
	// Bound once, later unbound: not a new user.
	accounts.bound = 0
	service.ImportLinked(linkedContext(t), "qqbot", "u")
	service.linked.put("qqbot:u", *now)
	*now = now.Add(linkedTTL)
	service.ImportLinked(linkedContext(t), "qqbot", "u")
	if accounts.imports != 0 {
		t.Fatalf("%d imports", accounts.imports)
	}
}

func TestOnlyMissingAccessMeansNothingToBind(t *testing.T) {
	for want, kinds := range map[bool][]upstreamerr.Kind{
		true:  {upstreamerr.KindAccessDenied, upstreamerr.KindConnectionRequired},
		false: {upstreamerr.KindOwnerBanned, upstreamerr.KindGrantNeedsConfirm, upstreamerr.KindAccountNotSelected, upstreamerr.KindTimeout},
	} {
		for _, kind := range kinds {
			err := upstreamerr.NewSentinel(upstreamerr.ServiceToolbox, kind, 403, "refused")
			if nothingToBind(err) != want {
				t.Errorf("nothingToBind(%s) = %t", kind, !want)
			}
		}
	}
}

func TestExpiringMapIsBounded(t *testing.T) {
	m := newExpiringMap[int](time.Minute)
	for i := range expiringMaxEntries + 1 {
		m.put(strconv.Itoa(i), i)
	}
	if _, ok := m.get(strconv.Itoa(expiringMaxEntries)); !ok || len(m.entries) > expiringMaxEntries {
		t.Fatalf("%d entries, newest kept: %t", len(m.entries), ok)
	}
}

func TestRemindersOfConcurrentCommandsAreSentOnce(t *testing.T) {
	client := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	t.Cleanup(func() { _ = client.Close() })
	service := New(nil, nil, NewRedisReminderLimiter(client))
	var sent atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if _, ok := service.Reminder(t.Context(), "qqbot", "u", time.Time{}); ok {
				sent.Add(1)
			}
		})
	}
	wg.Wait()
	if sent.Load() != 1 {
		t.Fatalf("%d reminders", sent.Load())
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
