package upstream

import (
	"context"
	"errors"
	"net"
	"net/http/httptrace"
	"sync/atomic"
)

// ConnTrace records how far one HTTP attempt got, to tell whether the
// target can have received the request.
type ConnTrace struct {
	gotConn       atomic.Bool
	writeFailed   atomic.Bool
	gotFirstBytes atomic.Bool
}

// WithConnTrace returns ctx carrying an httptrace.ClientTrace that fills the
// returned ConnTrace. Use the returned context for exactly one request.
func WithConnTrace(ctx context.Context) (context.Context, *ConnTrace) {
	trace := &ConnTrace{}
	return httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { trace.gotConn.Store(true) },
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err != nil {
				trace.writeFailed.Store(true)
			}
		},
		GotFirstResponseByte: func() { trace.gotFirstBytes.Store(true) },
	}), trace
}

// NeverProcessed reports that a failed attempt cannot have been processed by
// the target, so the same request may be sent again, to it or to another
// target: no connection was ever obtained (dial error, connection refused,
// DNS or TLS handshake failure), or the connection broke while the request
// was still being written and nothing came back (the targets read the whole
// body before acting on it). A timeout after a connection, a fully written
// request, any response byte and the caller's own cancellation or deadline
// are never safe. A nil trace is never safe.
func (t *ConnTrace) NeverProcessed(err error) bool {
	if err == nil || t == nil || t.gotFirstBytes.Load() {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if !t.gotConn.Load() {
		return true
	}
	if !t.writeFailed.Load() {
		return false
	}
	var netErr net.Error
	return !errors.As(err, &netErr) || !netErr.Timeout()
}
