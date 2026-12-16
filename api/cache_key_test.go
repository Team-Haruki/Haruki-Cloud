package api

import (
	"io"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
	"haruki-cloud/config"
	json "haruki-cloud/internal/jsonutil"
)

func TestBuildCacheKeyCanonicalizesRouteAndParams(t *testing.T) {
	const want = "test:/cache:query=4213fc4aacf338cd7ed11bb8456789925a6e37056cc2d1d8cd69662c87b9172c"
	if got := BuildCacheKey("test", "/Cache/", url.Values{"b": {"2"}, "a": {"3", "1"}}); got != want {
		t.Fatalf("key = %q, want %q", got, want)
	}
	if got := BuildCacheKey("test", "/cache", nil); got != "test:/cache:query=none" {
		t.Fatalf("key without params = %q", got)
	}
	if got := BuildCacheKey("test", "/cache", url.Values{"a": {}}); got != "test:/cache:query=none" {
		t.Fatalf("key with a valueless param = %q", got)
	}
	if got := BuildCacheKey("test", "/", nil); got != "test:/:query=none" {
		t.Fatalf("root key = %q", got)
	}
	// Values are escaped, so a value containing '&' or '=' cannot collide
	// with a different parameter set.
	joined := BuildCacheKey("test", "/cache", url.Values{"alias": {"a&b=c"}})
	split := BuildCacheKey("test", "/cache", url.Values{"alias": {"a"}, "b": {"c"}})
	if joined == split {
		t.Fatalf("distinct params share key %q", joined)
	}
}

// keyedCacheApp serves /items/:id through WithCacheOptions with only the
// parsed id in the key, the way the public routes do.
func keyedCacheApp(t *testing.T, fetch func(id int) (any, error)) (*fiber.App, *miniredis.Miniredis, *[]string) {
	t.Helper()
	original := config.Cfg
	config.Cfg.Backend.APICacheTTL = time.Minute
	t.Cleanup(func() { config.Cfg = original })
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	var keys []string
	app := fiber.New(fiber.Config{JSONEncoder: json.Marshal, JSONDecoder: json.Unmarshal})
	app.Get("/items/:id", func(c fiber.Ctx) error {
		id := fiber.Params[int](c, "id", -1)
		if id < 0 {
			return JSONResponse(c, fiber.StatusBadRequest, "invalid id")
		}
		keys = append(keys, CacheKey(c, "keyed", url.Values{"id": {strconv.Itoa(id)}}))
		opts := CacheOptions{NotFoundTTL: time.Hour, KeyParams: url.Values{"id": {strconv.Itoa(id)}}}
		return WithCacheOptions(c, client, "keyed", opts, func(string) (any, error) { return fetch(id) })
	})
	return app, server, &keys
}

func getPath(t *testing.T, app *fiber.App, path string) (int, string) {
	t.Helper()
	response, err := app.Test(httptest.NewRequest("GET", path, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, string(raw)
}

func TestWithCacheOptionsKeyIgnoresUnlistedQueryAndPathVariants(t *testing.T) {
	fetches := 0
	app, server, keys := keyedCacheApp(t, func(id int) (any, error) {
		fetches++
		return map[string]int{"id": id}, nil
	})
	var first string
	for i, path := range []string{
		"/items/7",
		"/items/7?nonce=1",
		"/items/7?nonce=2&b=3",
		"/ITEMS/7",
		"/items/7/",
		"/items/007",
	} {
		status, body := getPath(t, app, path)
		if status != fiber.StatusOK {
			t.Fatalf("%s: status %d", path, status)
		}
		if i == 0 {
			first = body
		} else if body != first {
			t.Fatalf("%s: body %s, want %s", path, body, first)
		}
	}
	if fetches != 1 {
		t.Fatalf("fetches = %d, want 1: query noise and path variants must reuse one key", fetches)
	}
	want := BuildCacheKey("keyed", "/items/:id", url.Values{"id": {"7"}})
	if got := server.Keys(); len(got) != 1 || got[0] != want {
		t.Fatalf("redis keys = %v, want [%s]", got, want)
	}
	for _, key := range *keys {
		if key != want {
			t.Fatalf("CacheKey = %q, want %q", key, want)
		}
	}

	if status, _ := getPath(t, app, "/items/8"); status != fiber.StatusOK || fetches != 2 {
		t.Fatalf("a different id must get its own key: status %d fetches %d", status, fetches)
	}
}

func TestWithCacheOptionsCapsNegativeTTL(t *testing.T) {
	app, server, _ := keyedCacheApp(t, func(int) (any, error) {
		return nil, &CacheableStatusError{Status: fiber.StatusNotFound, Message: "missing"}
	})
	if status, _ := getPath(t, app, "/items/1"); status != fiber.StatusNotFound {
		t.Fatalf("status = %d", status)
	}
	key := BuildCacheKey("keyed", "/items/:id", url.Values{"id": {"1"}})
	if ttl := server.TTL(key); ttl != config.MaxAPINegativeCacheTTL {
		t.Fatalf("404 TTL = %v, want the %v cap", ttl, config.MaxAPINegativeCacheTTL)
	}
}

func TestWithCacheOptionsEmptyResultUsesNegativeTTL(t *testing.T) {
	fetches := 0
	app, server, _ := keyedCacheApp(t, func(int) (any, error) {
		fetches++
		return EmptyResult{Data: map[string][]string{"aliases": {}}}, nil
	})
	status, first := getPath(t, app, "/items/3")
	if status != fiber.StatusOK {
		t.Fatalf("status = %d", status)
	}
	var envelope struct {
		Status  int                 `json:"status"`
		Message string              `json:"message"`
		Data    map[string][]string `json:"data"`
	}
	if err := json.Unmarshal([]byte(first), &envelope); err != nil || envelope.Status != 200 || envelope.Message != ResponseOK || envelope.Data["aliases"] == nil {
		t.Fatalf("empty body = %s (%v)", first, err)
	}
	if _, second := getPath(t, app, "/items/3"); second != first || fetches != 1 {
		t.Fatalf("cached empty = %s fetches %d", second, fetches)
	}
	key := BuildCacheKey("keyed", "/items/:id", url.Values{"id": {"3"}})
	if ttl := server.TTL(key); ttl != config.MaxAPINegativeCacheTTL {
		t.Fatalf("empty TTL = %v, want the negative cap %v, not api_cache_ttl", ttl, config.MaxAPINegativeCacheTTL)
	}
}

func TestWithCacheOptionsEmptyResultUncachedWithoutNegativeTTL(t *testing.T) {
	original := config.Cfg
	config.Cfg.Backend.APICacheTTL = time.Minute
	t.Cleanup(func() { config.Cfg = original })
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	fetches := 0
	app := fiber.New(fiber.Config{JSONEncoder: json.Marshal, JSONDecoder: json.Unmarshal})
	app.Get("/empty", func(c fiber.Ctx) error {
		return WithCacheOptions(c, client, "empty", CacheOptions{}, func(string) (any, error) {
			fetches++
			return EmptyResult{Data: []int{}}, nil
		})
	})
	for range 2 {
		if status, body := getPath(t, app, "/empty"); status != fiber.StatusOK || body != `{"data":[],"message":"ok","status":200}` {
			t.Fatalf("empty response = %d %s", status, body)
		}
	}
	if fetches != 2 || len(server.Keys()) != 0 {
		t.Fatalf("fetches = %d keys = %v; empty results must not be cached without a negative TTL", fetches, server.Keys())
	}
}
