package censor

import (
	"context"
	"encoding/base64"
	stdjson "encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"haruki-cloud/internal/observability/commandtrace"
)

func TestTencentIMSContextAndTrace(t *testing.T) {
	type contextKey string
	const key contextKey = "request"
	const value = "image-moderation"

	client := NewTencentIMSClient("secret-id", "secret-key", "ap-guangzhou", "")
	client.httpClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if got := req.Context().Value(key); got != value {
			return nil, fmt.Errorf("request context value = %v, want %q", got, value)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"Response":{"Suggestion":"Pass"}}`)),
			Request:    req,
		}, nil
	})}

	base := context.WithValue(context.Background(), key, value)
	ctx, trace := commandtrace.WithTrace(base)
	suggestion, err := client.ImageModerationContent(ctx, []byte("image-bytes"))
	if err != nil {
		t.Fatalf("ImageModerationContent() error = %v", err)
	}
	if suggestion != IMSSuggestionPass {
		t.Fatalf("suggestion = %q, want %q", suggestion, IMSSuggestionPass)
	}
	snapshot := trace.Snapshot()
	if got := operationCount(snapshot, "censor.http"); got != 1 {
		t.Fatalf("censor.http count = %d, want 1", got)
	}
	if got := operationCount(snapshot, "censor.decode"); got != 1 {
		t.Fatalf("censor.decode count = %d, want 1", got)
	}
}

func TestTencentIMSRejectsOversizedResponse(t *testing.T) {
	client := NewTencentIMSClient("secret-id", "secret-key", "ap-guangzhou", "")
	client.httpClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(strings.Repeat("x", imsMaxResponseBytes+1))),
			Request:    req,
		}, nil
	})}

	_, err := client.ImageModerationContent(context.Background(), []byte("image-bytes"))
	if !errors.Is(err, errTencentIMSResponseTooLarge) {
		t.Fatalf("ImageModerationContent() error = %v, want response size error", err)
	}
}

func TestTencentIMSErrorsDoNotLeakResponseOrRequestData(t *testing.T) {
	t.Run("API response", func(t *testing.T) {
		const sensitiveMarker = "private-upstream-error-message"
		client := NewTencentIMSClient("secret-id", "secret-key", "ap-guangzhou", "")
		client.httpClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body: io.NopCloser(strings.NewReader(
					`{"Response":{"Error":{"Code":"InternalError","Message":"` + sensitiveMarker + `"}}}`,
				)),
				Request: req,
			}, nil
		})}

		_, err := client.ImageModerationContent(context.Background(), []byte("image-bytes"))
		if !errors.Is(err, errTencentIMSAPIRejected) {
			t.Fatalf("ImageModerationContent() error = %v, want API rejection", err)
		}
		if strings.Contains(err.Error(), sensitiveMarker) {
			t.Fatalf("error leaked API response: %v", err)
		}
	})

	t.Run("transport error", func(t *testing.T) {
		const sensitiveMarker = "private-image-url-token"
		client := NewTencentIMSClient("secret-id", "secret-key", "ap-guangzhou", "")
		client.httpClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, fmt.Errorf("failed request containing %s", sensitiveMarker)
		})}

		_, err := client.ImageModerationContent(context.Background(), []byte(sensitiveMarker))
		if !errors.Is(err, errTencentIMSRequestFailed) {
			t.Fatalf("ImageModerationContent() error = %v, want sanitized request error", err)
		}
		if strings.Contains(err.Error(), sensitiveMarker) {
			t.Fatalf("error leaked request data: %v", err)
		}
	})
}

func TestTencentIMSSubmitsFileContentNotURL(t *testing.T) {
	content := []byte{0x89, 'P', 'N', 'G', 0x00, 0xff, 0x10}
	var body map[string]any
	client := NewTencentIMSClient("secret-id", "secret-key", "ap-guangzhou", "biz")
	client.httpClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		raw, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		if err := stdjson.Unmarshal(raw, &body); err != nil {
			return nil, err
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"Response":{"Suggestion":"Block"}}`)),
			Request:    req,
		}, nil
	})}

	suggestion, err := client.ImageModerationContent(context.Background(), content)
	if err != nil || suggestion != IMSSuggestionBlock {
		t.Fatalf("ImageModerationContent() = (%q, %v), want Block", suggestion, err)
	}
	if got := body["FileContent"]; got != base64.StdEncoding.EncodeToString(content) {
		t.Fatalf("FileContent = %v, want base64 of the submitted bytes", got)
	}
	if _, ok := body["FileUrl"]; ok {
		t.Fatalf("request carried FileUrl: %v", body)
	}
	if body["BizType"] != "biz" {
		t.Fatalf("BizType = %v, want biz", body["BizType"])
	}
	if _, err := client.ImageModerationContent(context.Background(), nil); !errors.Is(err, errTencentIMSEmptyContent) {
		t.Fatalf("empty content error = %v, want errTencentIMSEmptyContent", err)
	}
}
