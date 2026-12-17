package server

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

// A cancel that lands after the socket is bound but before fasthttp's Serve
// has registered the listener used to make the single Shutdown a no-op and
// leave Serve running forever.
func TestServeUntilDoneStopsWhenCancelledBeforeServe(t *testing.T) {
	app := fiber.New()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var beforeCalls atomic.Int32
	var shutdownErrors atomic.Int32
	app.Hooks().OnListen(func(fiber.ListenData) error {
		// Cancel inside the window, then hold Serve back long enough for the
		// first shutdown attempt to find no listener.
		cancel()
		time.Sleep(4 * listenShutdownRetryInterval)
		return nil
	})

	done := make(chan error, 1)
	go func() {
		done <- serveUntilDone(ctx, app, 5*time.Second, func() { beforeCalls.Add(1) }, func(error) {
			shutdownErrors.Add(1)
		}, func() error {
			return app.Listen("127.0.0.1:0", fiber.ListenConfig{DisableStartupMessage: true})
		})
	}()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		_ = app.Shutdown()
		t.Fatal("serveUntilDone did not return after the context was cancelled before Serve")
	}
	if got := beforeCalls.Load(); got != 1 {
		t.Fatalf("beforeShutdown ran %d times, want 1", got)
	}
	if got := shutdownErrors.Load(); got != 0 {
		t.Fatalf("shutdown reported %d errors, want 0", got)
	}
}

func TestServeUntilDoneCancelledWhileServing(t *testing.T) {
	app := fiber.New()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	listening := make(chan struct{})
	app.Hooks().OnListen(func(fiber.ListenData) error {
		close(listening)
		return nil
	})
	done := make(chan error, 1)
	go func() {
		done <- serveUntilDone(ctx, app, 5*time.Second, nil, nil, func() error {
			return app.Listen("127.0.0.1:0", fiber.ListenConfig{DisableStartupMessage: true})
		})
	}()
	select {
	case <-listening:
	case <-time.After(10 * time.Second):
		t.Fatal("server never started listening")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serveUntilDone returned %v after a clean shutdown", err)
		}
	case <-time.After(10 * time.Second):
		_ = app.Shutdown()
		t.Fatal("serveUntilDone did not return after cancellation")
	}
}

func TestServeUntilDoneReturnsListenErrorWithoutShutdown(t *testing.T) {
	app := fiber.New()
	listenErr := errors.New("bind failed")
	beforeCalled := false
	err := serveUntilDone(context.Background(), app, time.Second, func() { beforeCalled = true }, nil, func() error {
		return listenErr
	})
	if !errors.Is(err, listenErr) {
		t.Fatalf("serveUntilDone returned %v, want the listen error", err)
	}
	if beforeCalled {
		t.Fatal("beforeShutdown ran although the context was never cancelled")
	}
}
