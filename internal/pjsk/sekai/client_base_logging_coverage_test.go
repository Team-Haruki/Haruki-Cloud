package sekai

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"syscall"
	"testing"

	"haruki-cloud/config"
	"haruki-cloud/utils/logger"

	"github.com/go-resty/resty/v2"
)

func TestRestyLoggingHookBranches(t *testing.T) {
	sentinel := errors.New("network failed")
	logRestyRetry(nil, sentinel)
	logRestyError(nil, sentinel)

	request := resty.New().R()
	request.Method = http.MethodPost
	request.Attempt = 2
	response := &resty.Response{
		Request: request,
		RawResponse: &http.Response{
			StatusCode: http.StatusServiceUnavailable,
		},
	}
	logRestyRetry(response, sentinel)
	logRestyRetry(response, nil)
	logRestyError(request, sentinel)
}

func TestRestyResponseLoggingBranches(t *testing.T) {
	if err := logRestyResponse(nil, nil); err != nil {
		t.Fatalf("nil response logging = %v", err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("failed"))
	}))
	defer server.Close()

	response, err := resty.New().R().Get(server.URL)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	if err := logRestyResponse(nil, response); err != nil {
		t.Fatalf("failed response logging = %v", err)
	}

	okResponse := &resty.Response{
		Request:     resty.New().R(),
		RawResponse: &http.Response{StatusCode: http.StatusOK},
	}
	if err := logRestyResponse(nil, okResponse); err != nil {
		t.Fatalf("fast response logging = %v", err)
	}
}

func TestRestyLogAdapterDropsURLLines(t *testing.T) {
	var buf bytes.Buffer
	adapter := restyLogAdapter{sink: logger.NewLogger("SekaiRESTY", "debug", &buf)}
	adapter.Warnf("%v, Attempt %v", `Get "http://10.0.0.1:8080/api/tw/1234567890/profile": context deadline exceeded`, 1)
	adapter.Errorf("%v", `Get "https://api.example.com/api/tw/1234567890/profile": EOF`)
	adapter.Debugf("debug %s", "line")
	if buf.Len() != 0 {
		t.Fatalf("adapter emitted request lines: %s", buf.String())
	}
	adapter.Warnf("Overwriting an existing pre-request hook: %s", "hook")
	if !strings.Contains(buf.String(), "Overwriting an existing pre-request hook") {
		t.Fatalf("adapter dropped a non-request warning: %q", buf.String())
	}
	restyLogAdapter{}.Errorf("no sink")
}

func TestRestyClientLogsNoRequestURL(t *testing.T) {
	var buf bytes.Buffer
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {}))
	baseURL := server.URL
	server.Close()

	client := newRestyClient(config.UpstreamRetryConfig{MaxRetries: -1}).
		SetLogger(restyLogAdapter{sink: logger.NewLogger("SekaiRESTY", "debug", &buf)})
	if _, err := client.R().Get(baseURL + "/api/tw/1234567890/profile"); err == nil {
		t.Fatal("request to a closed server succeeded")
	}
	if strings.Contains(buf.String(), "1234567890") || strings.Contains(buf.String(), "://") {
		t.Fatalf("resty logger emitted the request URL: %s", buf.String())
	}
}

func TestRestyErrorAttrsUnwrapTransportError(t *testing.T) {
	inner := &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
	err := &resty.ResponseError{Response: &resty.Response{}, Err: &url.Error{Op: "Get", URL: "http://x/api/tw/1/profile", Err: inner}}
	attrs := restyErrorAttrs(nil, err)
	want := []any{"error_type", "*net.OpError", "timeout", false, "no_route", true}
	if len(attrs) != len(want) {
		t.Fatalf("attrs = %v", attrs)
	}
	for i := range want {
		if attrs[i] != want[i] {
			t.Fatalf("attrs = %v, want %v", attrs, want)
		}
	}

	timeout := &url.Error{Op: "Get", URL: "http://x", Err: context.DeadlineExceeded}
	attrs = restyErrorAttrs(nil, timeout)
	if attrs[1] != "context.deadlineExceededError" || attrs[3] != true || attrs[5] != false {
		t.Fatalf("timeout attrs = %v", attrs)
	}
	if innerRestyError(nil) != nil || innerRestyError(&url.Error{}) == nil {
		t.Fatal("innerRestyError must keep a wrapper without a cause")
	}
}
