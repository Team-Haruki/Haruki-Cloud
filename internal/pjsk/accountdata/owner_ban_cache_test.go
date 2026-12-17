package accountdata

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	usersenttest "haruki-cloud/database/users/enttest"

	_ "github.com/mattn/go-sqlite3"
)

type ownerLookupStub struct {
	calls atomic.Int64
	err   error
	gate  chan struct{}
}

func (s *ownerLookupStub) lookup(ctx context.Context, botID int) (string, string, error) {
	s.calls.Add(1)
	if s.gate != nil {
		<-s.gate
	}
	if s.err != nil {
		return "", "", s.err
	}
	return "qq", fmt.Sprintf("%d", 900000+botID), nil
}

func newOwnerBanTestService(t *testing.T) (*BanService, *time.Time) {
	t.Helper()
	client := usersenttest.Open(t, "sqlite3", fmt.Sprintf("file:owner_ban_cache_%d?mode=memory&cache=shared&_fk=1", time.Now().UnixNano()))
	t.Cleanup(func() { _ = client.Close() })
	service := NewBanService(client)
	now := time.Now()
	service.owners.now = func() time.Time { return now }
	return service, &now
}

func TestOwnerBanCacheServesWithinTTLAndReloadsAfter(t *testing.T) {
	service, now := newOwnerBanTestService(t)
	ctx := context.Background()
	stub := &ownerLookupStub{}
	for range 3 {
		if banned, err := service.BotOwnerBanned(ctx, 1, stub.lookup); err != nil || banned {
			t.Fatalf("BotOwnerBanned() = %v, %v", banned, err)
		}
	}
	if got := stub.calls.Load(); got != 1 {
		t.Fatalf("owner lookups within TTL = %d, want 1", got)
	}
	*now = now.Add(ownerBanCacheTTL)
	if _, err := service.BotOwnerBanned(ctx, 1, stub.lookup); err != nil {
		t.Fatal(err)
	}
	if got := stub.calls.Load(); got != 2 {
		t.Fatalf("owner lookups after TTL = %d, want 2", got)
	}
}

// Kill and Back on this process apply to the owner guard at once.
func TestOwnerBanCacheDropsOwnerOnKillAndBack(t *testing.T) {
	service, _ := newOwnerBanTestService(t)
	ctx := context.Background()
	stub := &ownerLookupStub{}
	other := &ownerLookupStub{}
	if banned, _ := service.BotOwnerBanned(ctx, 1, stub.lookup); banned {
		t.Fatal("owner banned before Kill")
	}
	if banned, _ := service.BotOwnerBanned(ctx, 2, other.lookup); banned {
		t.Fatal("other owner banned before Kill")
	}
	if _, err := service.Kill(ctx, "900001", "abuse", nil); err != nil {
		t.Fatalf("Kill() error = %v", err)
	}
	if banned, err := service.BotOwnerBanned(ctx, 1, stub.lookup); err != nil || !banned {
		t.Fatalf("BotOwnerBanned() after Kill = %v, %v", banned, err)
	}
	if banned, _ := service.BotOwnerBanned(ctx, 2, other.lookup); banned || other.calls.Load() != 1 {
		t.Fatalf("Kill touched another owner's entry: banned=%v lookups=%d", banned, other.calls.Load())
	}
	if err := service.Back(ctx, "900001"); err != nil {
		t.Fatalf("Back() error = %v", err)
	}
	if banned, err := service.BotOwnerBanned(ctx, 1, stub.lookup); err != nil || banned {
		t.Fatalf("BotOwnerBanned() after Back = %v, %v", banned, err)
	}
}

// A cached timed ban ends at its expiry, even inside the TTL.
func TestOwnerBanCacheExpiresTimedBansAtReadTime(t *testing.T) {
	service, now := newOwnerBanTestService(t)
	ctx := context.Background()
	expiresAt := time.Now().Add(10 * time.Second)
	if _, err := service.Kill(ctx, "900001", "abuse", &expiresAt); err != nil {
		t.Fatalf("Kill() error = %v", err)
	}
	stub := &ownerLookupStub{}
	if banned, _ := service.BotOwnerBanned(ctx, 1, stub.lookup); !banned {
		t.Fatal("timed ban not active")
	}
	*now = expiresAt.Add(time.Second)
	if banned, _ := service.BotOwnerBanned(ctx, 1, stub.lookup); banned || stub.calls.Load() != 1 {
		t.Fatalf("expired cached ban: banned=%v lookups=%d", banned, stub.calls.Load())
	}
}

func TestOwnerBanCacheSharesOneLookupAndDoesNotCacheErrors(t *testing.T) {
	service, _ := newOwnerBanTestService(t)
	ctx := context.Background()
	stub := &ownerLookupStub{gate: make(chan struct{})}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, err := service.BotOwnerBanned(ctx, 1, stub.lookup); err != nil {
				t.Errorf("BotOwnerBanned() error = %v", err)
			}
		})
	}
	// Let the waiters join the flight before it completes.
	time.Sleep(50 * time.Millisecond)
	close(stub.gate)
	wg.Wait()
	if got := stub.calls.Load(); got != 1 {
		t.Fatalf("concurrent owner lookups = %d, want 1", got)
	}

	failing := &ownerLookupStub{err: errors.New("bot db down")}
	for range 2 {
		if _, err := service.BotOwnerBanned(ctx, 2, failing.lookup); err == nil {
			t.Fatal("lookup error was swallowed")
		}
	}
	if got := failing.calls.Load(); got != 2 {
		t.Fatalf("failed lookups = %d, want 2 (errors are not cached)", got)
	}
}

func TestOwnerBanCacheIsBounded(t *testing.T) {
	cache := newOwnerBanCache(time.Minute, 3)
	now := time.Now()
	cache.now = func() time.Time { return now }
	for id := 1; id <= 10; id++ {
		cache.put(id, ownerBanEntry{platform: "qq", userID: fmt.Sprint(id), fetchedAt: now}, 0)
	}
	if got := len(cache.entries); got != 3 {
		t.Fatalf("entries = %d, want 3", got)
	}
	// A put that raced a ban write is dropped.
	cache.dropOwner("qq", "nobody")
	cache.put(11, ownerBanEntry{fetchedAt: now}, 0)
	if _, ok := cache.entries[11]; ok {
		t.Fatal("stale-generation entry was stored")
	}
}

func TestBotOwnerBannedWithoutCache(t *testing.T) {
	stub := &ownerLookupStub{}
	var nilService *BanService
	if banned, err := nilService.BotOwnerBanned(context.Background(), 1, stub.lookup); err != nil || banned {
		t.Fatalf("nil service = %v, %v", banned, err)
	}
	stub.err = errors.New("missing")
	if _, err := (&BanService{}).BotOwnerBanned(context.Background(), 1, stub.lookup); err == nil {
		t.Fatal("uncached lookup error was swallowed")
	}
}
