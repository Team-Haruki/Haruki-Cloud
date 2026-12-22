package pjsk

import (
	"time"

	"haruki-cloud/database/pjsk"

	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
)

// AliasCacheConfig tunes the public alias response cache:
// backend.alias_api_cache_ttl and backend.alias_api_not_found_cache_ttl.
// A TTL <= 0 falls back to FallbackTTL (backend.api_cache_ttl);
// NotFoundTTL <= 0 does not cache misses.
type AliasCacheConfig struct {
	TTL         time.Duration
	NotFoundTTL time.Duration
	FallbackTTL time.Duration
}

func RegisterPJSKRoutes(app *fiber.App, client *pjsk.Client, redisClient *redis.Client, cache AliasCacheConfig) {
	group := app.Group(publicPJSKPrefix)
	// Keep alias query endpoints public; mutation/audit operations are disabled.
	registerAliasRoutes(group, client, redisClient, cache)
}
