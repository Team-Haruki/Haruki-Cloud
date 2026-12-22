package chunithm

import (
	"time"

	"haruki-cloud/database/chunithm/maindb"
	"haruki-cloud/database/chunithm/music"

	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
)

// CacheConfig tunes the public CHUNITHM response cache.
type CacheConfig struct {
	// TTL is backend.api_cache_ttl: the lifetime of a cached 200 response,
	// also the (capped) negative TTL of an empty alias lookup.
	TTL time.Duration
	// FallbackTTL is backend.api_cache_ttl, used when TTL <= 0.
	FallbackTTL time.Duration
}

func RegisterChunithmRoutes(app fiber.Router, mainClient *maindb.Client, musicClient *music.Client, redisClient *redis.Client, cache CacheConfig) {
	group := app.Group(publicChunithmPrefix)
	registerAliasRoutes(group, mainClient, redisClient, cache)
	registerMusicRoutes(group, musicClient, redisClient, cache)
}
