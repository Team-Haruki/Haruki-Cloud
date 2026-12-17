package pjsk

import (
	"context"
	"testing"
	"time"

	harukiConfig "haruki-cloud/config"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func routeOptionsTestRedis(t *testing.T) *redis.Client {
	t.Helper()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	return client
}

// The replay settings come from BotRouteOptions; the process-wide config is
// not consulted.
func TestBotReplayGuardUsesRouteOptions(t *testing.T) {
	original := harukiConfig.Cfg.HarukiBotDB
	harukiConfig.Cfg.HarukiBotDB.AllowRequestsWithoutNonce = true
	harukiConfig.Cfg.HarukiBotDB.RequestNonceWindow = time.Hour
	t.Cleanup(func() { harukiConfig.Cfg.HarukiBotDB = original })
	client := routeOptionsTestRedis(t)

	guard := newBotReplayGuard(client, BotRouteOptions{})
	if guard == nil || !guard.requireNonce || guard.window != defaultReplayWindow {
		t.Fatalf("zero options guard = %+v, want nonce required and the default window", guard)
	}
	guard = newBotReplayGuard(client, BotRouteOptions{RequestNonceWindow: 90 * time.Second, AllowRequestsWithoutNonce: true})
	if guard == nil || guard.requireNonce || guard.window != 90*time.Second {
		t.Fatalf("configured guard = %+v, want nonce optional and a 90s window", guard)
	}
	if newBotReplayGuard(nil, BotRouteOptions{}) != nil {
		t.Fatal("no redis must build no replay guard")
	}
}

func TestBotCommandElectionUsesRouteOptions(t *testing.T) {
	original := harukiConfig.Cfg.HarukiBotDB
	harukiConfig.Cfg.HarukiBotDB.ResponseElectionWindow = -1
	t.Cleanup(func() { harukiConfig.Cfg.HarukiBotDB = original })
	client := routeOptionsTestRedis(t)
	guard := NewRequestGuard(client)
	t.Cleanup(guard.Close)

	election, command := newBotCommandElection(context.Background(), client, guard, 250*time.Millisecond, true, true)
	if election == nil || command == nil {
		t.Fatal("a positive window must enable the election despite the global config")
	}
	t.Cleanup(election.Close)
	if election.window != 250*time.Millisecond || election.roster == nil {
		t.Fatalf("election window=%s roster=%v, want 250ms with a roster", election.window, election.roster != nil)
	}
	if !election.logPanicStack {
		t.Fatal("the election must carry the route's panic stack setting")
	}

	election, command = newBotCommandElection(context.Background(), client, guard, -1, false, true)
	if election != nil {
		t.Fatal("a negative window must disable the election")
	}
	fallback, ok := command.(*requestGuardResponseElection)
	if !ok {
		t.Fatalf("disabled election fallback = %T, want the request guard", command)
	}
	if !fallback.logPanicStack {
		t.Fatal("the request guard fallback must carry the route's panic stack setting")
	}
}
