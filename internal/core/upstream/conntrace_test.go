package upstream

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"syscall"
	"testing"
)

func TestConnTraceNeverProcessedClassification(t *testing.T) {
	trace := func(gotConn, writeFailed, gotBytes bool) *ConnTrace {
		tr := &ConnTrace{}
		tr.gotConn.Store(gotConn)
		tr.writeFailed.Store(writeFailed)
		tr.gotFirstBytes.Store(gotBytes)
		return tr
	}
	reset := &net.OpError{Op: "write", Net: "tcp", Err: os.NewSyscallError("write", syscall.ECONNRESET)}
	refused := &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
	timeout := &net.OpError{Op: "write", Net: "tcp", Err: os.ErrDeadlineExceeded}
	cases := []struct {
		name  string
		err   error
		trace *ConnTrace
		want  bool
	}{
		{"refused before a connection", refused, trace(false, false, false), true},
		{"TLS handshake failure", errors.New("tls: handshake failure"), trace(false, false, false), true},
		{"reset while writing", reset, trace(true, true, false), true},
		{"timeout while writing", timeout, trace(true, true, false), false},
		{"reset after the request was written", reset, trace(true, false, false), false},
		{"error after response bytes", reset, trace(true, false, true), false},
		{"request deadline", fmt.Errorf("post: %w", context.DeadlineExceeded), trace(false, false, false), false},
		{"request cancelled", fmt.Errorf("post: %w", context.Canceled), trace(false, false, false), false},
		{"no error", nil, trace(false, false, false), false},
		{"no trace", refused, nil, false},
	}
	for _, tc := range cases {
		if got := tc.trace.NeverProcessed(tc.err); got != tc.want {
			t.Errorf("%s: NeverProcessed = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestWithConnTraceObservesRealAttempts(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	refusedURL := "http://" + listener.Addr().String()
	_ = listener.Close()
	ctx, trace := WithConnTrace(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, refusedURL, nil)
	if _, err := http.DefaultClient.Do(req); err == nil || !trace.NeverProcessed(err) {
		t.Fatalf("refused dial: err=%v never_processed=%v", err, trace.NeverProcessed(err))
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	ctx, trace = WithConnTrace(context.Background())
	req, _ = http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if !trace.gotConn.Load() || !trace.gotFirstBytes.Load() || trace.NeverProcessed(errors.New("late failure")) {
		t.Fatal("a completed attempt must not be classified as never processed")
	}
}
