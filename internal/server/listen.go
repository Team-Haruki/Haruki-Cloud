package server

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v3"
)

// listenShutdownRetryInterval is how often a shutdown is retried while the
// listen call has not returned yet.
const listenShutdownRetryInterval = 50 * time.Millisecond

// serveUntilDone runs listen and shuts app down once ctx ends.
//
// A single Shutdown is not enough. Fiber's Listen binds the socket, runs the
// OnListen hooks and only then calls fasthttp's Serve, which is what
// registers the listener with the server. A Shutdown that lands before Serve
// sees no listener, returns nil at once, and Serve then runs forever. The
// socket already accepts connections in that window, so "the port answers"
// does not mean Serve has started. The shutdown is therefore retried until
// listen returns or timeout ends.
//
// beforeShutdown, when set, runs once before the first attempt. onError gets
// the error of a failed attempt, or the timeout. serveUntilDone returns
// listen's error after the shutdown, when one ran, has finished draining.
func serveUntilDone(
	ctx context.Context,
	app *fiber.App,
	timeout time.Duration,
	beforeShutdown func(),
	onError func(error),
	listen func() error,
) error {
	ctx = ensureContext(ctx)
	listenDone := make(chan struct{})
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		select {
		case <-listenDone:
			return
		case <-ctx.Done():
		}
		if beforeShutdown != nil {
			beforeShutdown()
		}
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
		defer cancel()
		ticker := time.NewTicker(listenShutdownRetryInterval)
		defer ticker.Stop()
		for {
			if err := app.ShutdownWithContext(shutdownCtx); err != nil {
				if onError != nil {
					onError(err)
				}
				return
			}
			select {
			case <-listenDone:
				return
			case <-shutdownCtx.Done():
				if onError != nil {
					onError(shutdownCtx.Err())
				}
				return
			case <-ticker.C:
			}
		}
	}()
	err := listen()
	close(listenDone)
	<-shutdownDone
	return err
}
