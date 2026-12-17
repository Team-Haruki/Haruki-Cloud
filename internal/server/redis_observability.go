package server

import (
	"expvar"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// redisPoolMain names the shared Redis client in /debug/vars "redis_pools".
const redisPoolMain = "main"

// observedRedisPools holds the Redis clients whose go-redis pool statistics
// appear in /debug/vars "redis_pools", next to the database/sql "db_pools".
var observedRedisPools = struct {
	sync.Mutex
	clients map[string]*redis.Client
}{clients: make(map[string]*redis.Client)}

func init() {
	expvar.Publish("redis_pools", expvar.Func(redisPoolStats))
}

// observeRedisPool exposes client's pool under name; nil removes the name.
func observeRedisPool(name string, client *redis.Client) {
	observedRedisPools.Lock()
	defer observedRedisPools.Unlock()
	if client == nil {
		delete(observedRedisPools.clients, name)
		return
	}
	observedRedisPools.clients[name] = client
}

// RedisPoolStats is the expvar view of one go-redis pool. Hits/Misses count
// whether a command found an idle connection, WaitCount/WaitDurationMS how
// often and how long it queued behind PoolSize, Timeouts how often that
// wait gave up; PendingRequests is the current queue.
type RedisPoolStats struct {
	PoolSize        int     `json:"pool_size"`
	TotalConns      uint32  `json:"total_conns"`
	IdleConns       uint32  `json:"idle_conns"`
	StaleConns      uint32  `json:"stale_conns"`
	PendingRequests uint32  `json:"pending_requests"`
	Hits            uint32  `json:"hits"`
	Misses          uint32  `json:"misses"`
	Timeouts        uint32  `json:"timeouts"`
	Unusable        uint32  `json:"unusable"`
	WaitCount       uint32  `json:"wait_count"`
	WaitDurationMS  float64 `json:"wait_duration_ms"`
}

func redisPoolStats() any {
	observedRedisPools.Lock()
	clients := make(map[string]*redis.Client, len(observedRedisPools.clients))
	for name, client := range observedRedisPools.clients {
		clients[name] = client
	}
	observedRedisPools.Unlock()

	out := make(map[string]RedisPoolStats, len(clients))
	for name, client := range clients {
		s := client.PoolStats()
		out[name] = RedisPoolStats{
			PoolSize:        client.Options().PoolSize,
			TotalConns:      s.TotalConns,
			IdleConns:       s.IdleConns,
			StaleConns:      s.StaleConns,
			PendingRequests: s.PendingRequests,
			Hits:            s.Hits,
			Misses:          s.Misses,
			Timeouts:        s.Timeouts,
			Unusable:        s.Unusable,
			WaitCount:       s.WaitCount,
			WaitDurationMS:  float64(s.WaitDurationNs) / float64(time.Millisecond),
		}
	}
	return out
}
