package sekai

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"haruki-cloud/config"
)

func TestToolboxPrivateDataBodyKeepsCompressedFrame(t *testing.T) {
	plain := []byte(`{"upload_time":1710000500,"userGamedata":{"userId":1}}`)
	packed := toolboxEncode(t, plain)
	var zstdResponse bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept-Encoding") != "zstd" {
			t.Errorf("Accept-Encoding = %q", r.Header.Get("Accept-Encoding"))
		}
		if zstdResponse {
			w.Header().Set("Content-Encoding", "zstd")
			_, _ = w.Write(packed)
			return
		}
		_, _ = w.Write(plain)
	}))
	defer server.Close()
	client := NewToolboxClient(&config.ToolboxConfig{BaseURL: server.URL, ConditionalFetch: true})

	reads := map[string]func() (PrivateDataBody, bool, error){
		"suite": func() (PrivateDataBody, bool, error) {
			return client.GetSuiteDataBodyConditionalContext(context.Background(), "jp", 1, "qq", "10001", 0)
		},
		"fields": func() (PrivateDataBody, bool, error) {
			return client.GetSuiteDataFieldsBodyConditionalContext(context.Background(), "jp", 1, "qq", "10001", 0, []string{"upload_time"})
		},
		"mysekai": func() (PrivateDataBody, bool, error) {
			return client.GetMySekaiDataBodyConditionalContext(context.Background(), "jp", 1, "qq", "10001", 0)
		},
	}
	for name, read := range reads {
		for _, compressed := range []bool{true, false} {
			zstdResponse = compressed
			body, notModified, err := read()
			if err != nil || notModified || !bytes.Equal(body.Data, plain) {
				t.Fatalf("%s zstd=%t: body=%q notModified=%t err=%v", name, compressed, body.Data, notModified, err)
			}
			if compressed && !bytes.Equal(body.Packed, packed) {
				t.Fatalf("%s: Packed must be the frame as received", name)
			}
			if !compressed && body.Packed != nil {
				t.Fatalf("%s: a plain response has no Packed body", name)
			}
		}
	}
}
