package server

import (
	"encoding/json"
	"expvar"
	"testing"

	"github.com/redis/go-redis/v9"
)

func TestRedisPoolsExpvarReportsObservedClients(t *testing.T) {
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:0", PoolSize: 7})
	defer func() { _ = client.Close() }()
	observeRedisPool("test_pool", client)
	defer observeRedisPool("test_pool", nil)

	variable := expvar.Get("redis_pools")
	if variable == nil {
		t.Fatal("redis_pools is not published")
	}
	var stats map[string]RedisPoolStats
	if err := json.Unmarshal([]byte(variable.String()), &stats); err != nil {
		t.Fatalf("decode redis_pools: %v", err)
	}
	if got, ok := stats["test_pool"]; !ok || got.PoolSize != 7 {
		t.Fatalf("redis_pools[test_pool] = %+v (found %v)", got, ok)
	}

	observeRedisPool("test_pool", nil)
	if _, ok := redisPoolStats().(map[string]RedisPoolStats)["test_pool"]; ok {
		t.Fatal("removed pool still reported")
	}
}
