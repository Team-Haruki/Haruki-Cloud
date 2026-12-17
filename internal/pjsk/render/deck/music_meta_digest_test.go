package deck

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	renderregion "haruki-cloud/internal/pjsk/region"
)

type testDigestMusicMetaSource struct {
	data   []byte
	digest string
	gets   atomic.Int32
}

func (s *testDigestMusicMetaSource) Get(string) []byte {
	s.gets.Add(1)
	return s.data
}

func (s *testDigestMusicMetaSource) GetWithDigest(string) ([]byte, string) {
	return s.data, s.digest
}

func TestResolveMusicMetaUsesLoaderDigest(t *testing.T) {
	source := &testDigestMusicMetaSource{data: []byte("meta"), digest: "loader-digest"}
	controller := &Controller{metaLoader: source}
	data, digest := controller.resolveMusicMetaWithDigest(renderregion.JP)
	if string(data) != "meta" || digest != "loader-digest" {
		t.Fatalf("resolved %q, %q", data, digest)
	}
	if source.gets.Load() != 0 {
		t.Fatal("digest source should be read through GetWithDigest")
	}

	plain := &Controller{metaLoader: &testMusicMetaSource{data: []byte("meta")}}
	if data, digest := plain.resolveMusicMetaWithDigest(renderregion.JP); string(data) != "meta" || digest != "" {
		t.Fatalf("plain source resolved %q, %q", data, digest)
	}
}

func TestNormalizeReadyInputsPrefersSuppliedDigest(t *testing.T) {
	r := &RemoteDeckRecommender{region: "jp"}
	meta := []byte(`[{"music_id":1}]`)
	_, _, hash, err := r.normalizeReadyInputs(context.Background(), "jp", meta, "supplied", "")
	if err != nil || hash != "supplied" {
		t.Fatalf("hash = %q, err = %v", hash, err)
	}
	_, _, hash, _ = r.normalizeReadyInputs(context.Background(), "jp", meta, "", "")
	if hash != hashPayload(meta) {
		t.Fatalf("hash without digest = %q, want the payload hash", hash)
	}
	_, _, hash, _ = r.normalizeReadyInputs(context.Background(), "jp", nil, "stale", "/data/metas.json")
	if hash != musicMetaPathHashTag+"/data/metas.json" {
		t.Fatalf("hash without payload = %q, want the path tag", hash)
	}
}

// The target is pushed music metas again exactly when the supplied digest
// changes, and the push carries the current payload.
func TestEnsureReadyRepushesWhenSuppliedDigestChanges(t *testing.T) {
	var pushes atomic.Int32
	var lastBody atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		switch strings.TrimSuffix(r.URL.Path, "/") {
		case "/update/musicmetas/string":
			pushes.Add(1)
			body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			lastBody.Store(string(body))
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case "/update/masterdata":
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	recommender := newStandaloneTestRemoteDeckRecommender(server.URL, server.Client())
	recommender.region = "jp"
	exec := testRemoteExecution(t, recommender)
	defer exec.Release()

	first := []byte(`[{"music_id":1,"tap_count":1}]`)
	second := []byte(`[{"music_id":1,"tap_count":2}]`)
	steps := []struct {
		meta       []byte
		digest     string
		wantPushes int32
	}{
		{first, hashPayload(first), 1},
		{first, hashPayload(first), 1},
		{second, hashPayload(second), 2},
	}
	for i, step := range steps {
		if err := recommender.ensureReady(context.Background(), exec, "jp", step.meta, step.digest, ""); err != nil {
			t.Fatalf("step %d: ensureReady() error = %v", i, err)
		}
		if got := pushes.Load(); got != step.wantPushes {
			t.Fatalf("step %d: pushes = %d, want %d", i, got, step.wantPushes)
		}
	}
	if body, _ := lastBody.Load().(string); !strings.Contains(body, "tap_count") || !strings.Contains(body, "2") {
		t.Fatalf("last push did not carry the current metas: %q", body)
	}
	if got := testRemoteTargetState(t, recommender).musicMetaHash; got != hashPayload(second) {
		t.Fatalf("target music hash = %q, want the second digest", got)
	}
}
