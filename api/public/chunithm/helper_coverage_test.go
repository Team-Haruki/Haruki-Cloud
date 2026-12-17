package chunithm

import (
	"context"
	"net/http"
	"net/url"
	"sort"
	"testing"
	"time"

	"haruki-cloud/api"
	"haruki-cloud/config"

	"github.com/alicebob/miniredis/v2"
	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
)

func TestAliasServiceClearCache(t *testing.T) {
	mini := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	ctx := context.Background()
	byID := api.BuildCacheKey(CacheNSAlias, aliasByMusicIDRoute, aliasByMusicIDKeyParams(123))
	byAlias := api.BuildCacheKey(CacheNSAlias, aliasByAliasRoute, aliasByAliasKeyParams("a&b"))
	unrelated := api.BuildCacheKey(CacheNSAlias, aliasByMusicIDRoute, aliasByMusicIDKeyParams(124))
	for _, key := range []string{byID, byAlias, unrelated} {
		if err := client.Set(ctx, key, "{}", time.Minute).Err(); err != nil {
			t.Fatal(err)
		}
	}
	NewAliasService(nil, client).ClearCache(ctx, 123, "a&b")
	if keys := mini.Keys(); len(keys) != 1 || keys[0] != unrelated {
		t.Fatalf("keys after ClearCache = %v, want only %s", keys, unrelated)
	}
	NewAliasService(nil, nil).ClearCache(ctx, 123, "a&b") // nil redis is a no-op
}

func TestPublicChunithmCacheKeysIgnoreQueryNoise(t *testing.T) {
	ctx := context.Background()
	mainClient := openChunithmMainTestClient(t)
	musicClient := openChunithmMusicTestClient(t)
	t.Cleanup(func() {
		_ = mainClient.Close()
		_ = musicClient.Close()
	})
	if err := mainClient.Schema.Create(ctx); err != nil {
		t.Fatal(err)
	}
	if err := musicClient.Schema.Create(ctx); err != nil {
		t.Fatal(err)
	}
	seedPublicChunithmQueryData(ctx, mainClient, musicClient)
	mini := miniredis.RunT(t)
	redisClient := redis.NewClient(&redis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { _ = redisClient.Close() })
	app := fiber.New()
	RegisterChunithmRoutes(app, mainClient, musicClient, redisClient, CacheConfig{TTL: 2 * time.Minute})

	get := func(path string) apiEnvelope {
		t.Helper()
		resp := requestAPI(t, app, http.MethodGet, path, "")
		if resp.Status != fiber.StatusOK {
			t.Fatalf("GET %s: status %d message %s", path, resp.Status, resp.Message)
		}
		return resp
	}

	// Query noise and path variants reuse one key per logical request.
	for _, path := range []string{
		"/api/v2/public/chunithm/music/all-music",
		"/api/v2/public/chunithm/music/all-music?r=1",
		"/API/v2/public/chunithm/music/all-music/?r=2",
		"/api/v2/public/chunithm/alias/1001?r=3",
		"/api/v2/public/chunithm/alias/01001",
		"/api/v2/public/chunithm/alias/music-id?alias=ts&r=4",
		"/api/v2/public/chunithm/alias/music-id?r=5&alias=ts",
		"/api/v2/public/chunithm/music/1001/basic-info?r=6",
		"/api/v2/public/chunithm/music/1001/chart-data?r=7",
	} {
		get(path)
	}
	want := []string{
		api.BuildCacheKey(CacheNSMusic, "/api/v2/public/chunithm/music/all-music", nil),
		api.BuildCacheKey(CacheNSAlias, aliasByMusicIDRoute, aliasByMusicIDKeyParams(1001)),
		api.BuildCacheKey(CacheNSAlias, aliasByAliasRoute, aliasByAliasKeyParams("ts")),
		api.BuildCacheKey(CacheNSMusic, "/api/v2/public/chunithm/music/:music_id/basic-info", musicIDKeyParams(1001)),
		api.BuildCacheKey(CacheNSMusic, "/api/v2/public/chunithm/music/:music_id/chart-data", musicIDKeyParams(1001)),
	}
	assertKeys(t, mini, want)

	// A version with no row answers with the latest one, cached once per
	// music_id rather than once per arbitrary version string.
	for _, version := range []string{"missing-1", "missing-2", "missing-3"} {
		resp := get("/api/v2/public/chunithm/music/1001/difficulty-info?" + url.Values{"version": {version}}.Encode())
		if len(resp.Data) == 0 {
			t.Fatalf("version %s: empty data", version)
		}
	}
	get("/api/v2/public/chunithm/music/1001/difficulty-info?version=v1&r=8")
	difficultyRoute := "/api/v2/public/chunithm/music/:music_id/difficulty-info"
	exact := musicIDKeyParams(1001)
	exact.Set("version", "v1")
	want = append(want,
		api.BuildCacheKey(CacheNSMusic, difficultyRoute, musicIDKeyParams(1001)),
		api.BuildCacheKey(CacheNSMusic, difficultyRoute, exact),
	)
	assertKeys(t, mini, want)

	// An empty alias list is answered as before but kept only for the
	// negative TTL.
	resp := get("/api/v2/public/chunithm/alias/4242")
	if string(resp.Data) != `{"aliases":[]}` {
		t.Fatalf("empty alias data = %s", resp.Data)
	}
	emptyKey := api.BuildCacheKey(CacheNSAlias, aliasByMusicIDRoute, aliasByMusicIDKeyParams(4242))
	if ttl := mini.TTL(emptyKey); ttl != 2*time.Minute {
		t.Fatalf("empty alias TTL = %v, want 2m", ttl)
	}
	// A longer injected api_cache_ttl is capped for the empty answer.
	app = fiber.New()
	RegisterChunithmRoutes(app, mainClient, musicClient, redisClient, CacheConfig{TTL: time.Hour})
	mini.Del(emptyKey)
	get("/api/v2/public/chunithm/alias/4242")
	if ttl := mini.TTL(emptyKey); ttl != config.MaxAPINegativeCacheTTL {
		t.Fatalf("empty alias TTL = %v, want the %v cap", ttl, config.MaxAPINegativeCacheTTL)
	}
	if ttl := mini.TTL(want[1]); ttl != 2*time.Minute {
		t.Fatalf("non-empty alias TTL = %v, want api_cache_ttl", ttl)
	}
}

func assertKeys(t *testing.T, mini *miniredis.Miniredis, want []string) {
	t.Helper()
	got := mini.Keys()
	want = append([]string(nil), want...)
	sort.Strings(got)
	sort.Strings(want)
	if len(got) != len(want) {
		t.Fatalf("redis keys = %v, want %v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("redis keys = %v, want %v", got, want)
		}
	}
}
