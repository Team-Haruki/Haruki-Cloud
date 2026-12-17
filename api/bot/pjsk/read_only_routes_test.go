package pjsk

import (
	"context"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func TestReadOnlyAppSkipsManifestSeedAndTelemetry(t *testing.T) {
	botClient := newBotCommandTestClient(t, "read_only")
	runtime := testRenderApp(t, nil)
	runtime.Config.ReadOnly = true

	dispatcher := RegisterPJSKBotRoutesWithOptions(context.Background(), fiber.New(), newTestBotRouteDeps(t, runtime), nil, botClient, BotRouteOptions{})
	if dispatcher == nil {
		t.Fatal("no dispatchers")
	}
	t.Cleanup(dispatcher.Close)
	if dispatcher.telemetry != nil {
		t.Fatal("read-only node built a command telemetry dispatcher")
	}
	if n, err := botClient.CommandManifest.Query().Count(context.Background()); err != nil || n != 0 {
		t.Fatalf("read-only node seeded %d manifest rows (%v)", n, err)
	}

	writable := testRenderApp(t, nil)
	writableDispatcher := RegisterPJSKBotRoutesWithOptions(context.Background(), fiber.New(), newTestBotRouteDeps(t, writable), nil, botClient, BotRouteOptions{})
	t.Cleanup(writableDispatcher.Close)
	if writableDispatcher.telemetry == nil {
		t.Fatal("writable node has no command telemetry dispatcher")
	}
	if n, err := botClient.CommandManifest.Query().Count(context.Background()); err != nil || n == 0 {
		t.Fatalf("writable node seeded %d manifest rows (%v)", n, err)
	}
}
