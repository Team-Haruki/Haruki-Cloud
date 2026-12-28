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
	if err := service.Back(ctx, PlatformQQ, "900001"); err != nil {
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
		cache.put(id, ownerBanEntry{platform: "qq", userID: fmt.Sprint(id), fetchedAt: now}, 0, 0)
	}
	if got := len(cache.entries); got != 3 {
		t.Fatalf("entries = %d, want 3", got)
	}
	// A put that raced a ban write is dropped.
	cache.dropOwner("qq", "nobody")
	cache.put(11, ownerBanEntry{fetchedAt: now}, 0, 0)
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

// BotChanged makes the guard reload the bot: a deleted bot surfaces the
// lookup's not-found error instead of its cached owner, and a re-assigned bot
// is judged by its new owner at once.
func TestOwnerBanCacheBotChangedReloadsBot(t *testing.T) {
	service, _ := newOwnerBanTestService(t)
	ctx := context.Background()
	if _, err := service.Kill(ctx, "900001", "abuse", nil); err != nil {
		t.Fatalf("Kill() error = %v", err)
	}
	stub := &ownerLookupStub{}
	if banned, err := service.BotOwnerBanned(ctx, 1, stub.lookup); err != nil || !banned {
		t.Fatalf("banned owner = %v, %v", banned, err)
	}
	other := &ownerLookupStub{}
	if _, err := service.BotOwnerBanned(ctx, 2, other.lookup); err != nil {
		t.Fatal(err)
	}

	// Bot 1 now belongs to an unbanned owner.
	reassigned := func(context.Context, int) (string, string, error) { return "qq", "123", nil }
	if banned, _ := service.BotOwnerBanned(ctx, 1, reassigned); !banned {
		t.Fatal("entry reloaded before BotChanged")
	}
	service.BotChanged(1)
	if banned, err := service.BotOwnerBanned(ctx, 1, reassigned); err != nil || banned {
		t.Fatalf("re-assigned bot = %v, %v, want new owner's status", banned, err)
	}

	// Bot 1 is deleted.
	errMissing := errors.New("bot not found")
	service.BotChanged(1)
	deleted := &ownerLookupStub{err: errMissing}
	if _, err := service.BotOwnerBanned(ctx, 1, deleted.lookup); !errors.Is(err, errMissing) {
		t.Fatalf("deleted bot error = %v, want %v", err, errMissing)
	}
	// Other bots keep their entries.
	if _, err := service.BotOwnerBanned(ctx, 2, other.lookup); err != nil || other.calls.Load() != 1 {
		t.Fatalf("BotChanged(1) reloaded bot 2: lookups=%d err=%v", other.calls.Load(), err)
	}
	var nilService *BanService
	nilService.BotChanged(1)
}

// A lookup that read the bot row before BotChanged does not store it.
func TestOwnerBanCacheBotChangedDropsLookupInFlight(t *testing.T) {
	service, _ := newOwnerBanTestService(t)
	ctx := context.Background()
	stub := &ownerLookupStub{gate: make(chan struct{})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = service.BotOwnerBanned(ctx, 1, stub.lookup)
	}()
	for stub.calls.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	service.BotChanged(1)
	close(stub.gate)
	<-done
	service.owners.mu.Lock()
	_, stored := service.owners.entries[1]
	service.owners.mu.Unlock()
	if stored {
		t.Fatal("lookup that raced BotChanged stored its owner")
	}
}

// BotChanged on IDs this process never looked up (an unknown-bot login with
// arbitrary bot_ids) neither stops a lookup of another bot from filling the
// cache nor grows the cache's bookkeeping.
func TestOwnerBanCacheBotChangedSpamKeepsOtherBotsCached(t *testing.T) {
	service, _ := newOwnerBanTestService(t)
	ctx := context.Background()
	stub := &ownerLookupStub{gate: make(chan struct{})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = service.BotOwnerBanned(ctx, 1, stub.lookup)
	}()
	for stub.calls.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	for id := 1000; id < 11000; id++ {
		service.BotChanged(id)
	}
	close(stub.gate)
	<-done
	if _, err := service.BotOwnerBanned(ctx, 1, stub.lookup); err != nil {
		t.Fatal(err)
	}
	if got := stub.calls.Load(); got != 1 {
		t.Fatalf("owner lookups of bot 1 = %d, want 1 (entry stored despite BotChanged spam)", got)
	}
	owners := service.owners
	owners.mu.Lock()
	defer owners.mu.Unlock()
	if len(owners.botGenerations) != 0 || len(owners.flights) != 0 {
		t.Fatalf("bookkeeping grew: botGenerations=%d flights=%d, want 0", len(owners.botGenerations), len(owners.flights))
	}
}

// A bot's generation is tracked only while the bot has an entry or a lookup
// in flight, so the bookkeeping stays within the cache bound.
func TestOwnerBanCacheBotGenerationsStayBounded(t *testing.T) {
	cache := newOwnerBanCache(time.Minute, 3)
	now := time.Now()
	cache.now = func() time.Time { return now }
	for id := 1; id <= 50; id++ {
		gate := make(chan struct{})
		started := make(chan struct{})
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = cache.status(context.Background(), id, func(context.Context) (ownerBanEntry, error) {
				close(started)
				<-gate
				return ownerBanEntry{platform: "qq", userID: fmt.Sprint(id)}, nil
			})
		}()
		<-started
		cache.dropBot(id) // tracked: a lookup is in flight
		close(gate)
		<-done
		// The stale lookup was dropped, so a fresh one stores the bot.
		if _, err := cache.status(context.Background(), id, func(context.Context) (ownerBanEntry, error) {
			return ownerBanEntry{platform: "qq", userID: fmt.Sprint(id)}, nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if len(cache.entries) != 3 {
		t.Fatalf("entries = %d, want 3", len(cache.entries))
	}
	if len(cache.botGenerations) > len(cache.entries) || len(cache.flights) != 0 {
		t.Fatalf("botGenerations=%d flights=%d with %d entries", len(cache.botGenerations), len(cache.flights), len(cache.entries))
	}
	for id := range cache.botGenerations {
		if _, ok := cache.entries[id]; !ok {
			t.Fatalf("bot %d tracked without an entry or flight", id)
		}
	}
}

// A request whose context already ended fails at once and starts no lookup.
func TestOwnerBanCacheCancelledRequestFailsFast(t *testing.T) {
	service, _ := newOwnerBanTestService(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	stub := &ownerLookupStub{}
	if _, err := service.BotOwnerBanned(ctx, 1, stub.lookup); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled request error = %v, want context.Canceled", err)
	}
	if got := stub.calls.Load(); got != 0 {
		t.Fatalf("cancelled request ran %d lookups, want 0", got)
	}
}

// A waiter whose context ends stops waiting; the shared lookup completes,
// serves the other waiter and fills the cache.
func TestOwnerBanCacheWaiterStopsOnCancel(t *testing.T) {
	service, _ := newOwnerBanTestService(t)
	stub := &ownerLookupStub{gate: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	cancelled := make(chan error, 1)
	go func() {
		_, err := service.BotOwnerBanned(ctx, 1, stub.lookup)
		cancelled <- err
	}()
	for stub.calls.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	patient := make(chan error, 1)
	go func() {
		_, err := service.BotOwnerBanned(context.Background(), 1, stub.lookup)
		patient <- err
	}()
	cancel()
	select {
	case err := <-cancelled:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled waiter error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled waiter kept waiting for the lookup")
	}
	close(stub.gate)
	if err := <-patient; err != nil {
		t.Fatalf("other waiter error = %v", err)
	}
	if _, err := service.BotOwnerBanned(context.Background(), 1, stub.lookup); err != nil {
		t.Fatal(err)
	}
	if got := stub.calls.Load(); got != 1 {
		t.Fatalf("owner lookups = %d, want 1 (the shared lookup filled the cache)", got)
	}
}
