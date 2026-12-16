package server

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	harukiConfig "haruki-cloud/config"
	pjskDB "haruki-cloud/database/pjsk"
	pjskenttest "haruki-cloud/database/pjsk/enttest"
	sekaienttest "haruki-cloud/database/sekai/enttest"
	usersenttest "haruki-cloud/database/users/enttest"
	"haruki-cloud/internal/cluster"
	"haruki-cloud/internal/core/dbpool"
	"haruki-cloud/internal/pjsk/accountdata"
	"haruki-cloud/internal/storage"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestOpenEntDriverAppliesPoolLimits(t *testing.T) {
	dsn := fmt.Sprintf("file:ent_pool_%d?mode=memory&cache=shared&_fk=1", time.Now().UnixNano())
	drv, err := openEntDriver("pool_test", "sqlite3", dsn, dbpool.Config{MaxOpen: 5, MaxIdle: 5, ConnMaxLifetime: time.Minute})
	if err != nil {
		t.Fatalf("openEntDriver: %v", err)
	}
	client := pjskDB.NewClient(pjskDB.Driver(drv))
	defer func() {
		dbpool.Unregister("pool_test", drv.DB())
		_ = client.Close()
	}()
	if err := client.Schema.Create(context.Background()); err != nil {
		t.Fatalf("schema: %v", err)
	}
	if got := drv.DB().Stats().MaxOpenConnections; got != 5 {
		t.Fatalf("MaxOpenConnections = %d, want 5", got)
	}
	if _, ok := dbpool.Stats().(map[string]dbpool.PoolStats)["pool_test"]; !ok {
		t.Fatal("pool should be registered for /debug/vars")
	}
}

func TestOpenEntDriverRejectsUnsupportedDriver(t *testing.T) {
	if _, err := openEntDriver("bad", "oracle", "dsn", dbpool.Defaults(1)); err == nil {
		t.Fatal("unsupported driver should be rejected")
	}
}

func TestNewSekaiRuntimeServices(t *testing.T) {
	preserveServerConfig(t)
	harukiConfig.Cfg = harukiConfig.Config{}
	harukiConfig.Cfg.Node.ReadOnly = true
	ctx := context.Background()

	if services := newSekaiRuntimeServices(nil, nil, renderRuntimeServices{}, nil, nil, storage.Set{}); services.aliases != nil || services.bindings != nil {
		t.Fatalf("services without the PJSK database = %#v", services)
	}

	suffix := time.Now().UnixNano()
	sekaiClient := sekaienttest.Open(t, "sqlite3", fmt.Sprintf("file:server_alias_sekai_%d?mode=memory&cache=shared&_fk=1", suffix))
	defer func() { _ = sekaiClient.Close() }()
	pjskClient := pjskenttest.Open(t, "sqlite3", fmt.Sprintf("file:server_alias_pjsk_%d?mode=memory&cache=shared&_fk=1", suffix))
	defer func() { _ = pjskClient.Close() }()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	defer func() { _ = client.Close() }()

	banChecker := accountdata.NewBanService(nil)
	services := newSekaiRuntimeServices(sekaiClient, pjskClient, renderRuntimeServices{banChecker: banChecker, redis: client}, nil, nil, storage.Set{})
	if services.aliases == nil {
		t.Fatal("the alias service needs only the Sekai and PJSK databases")
	}
	if services.bindings != nil || services.banChecker != nil {
		t.Fatal("bindings and the ban checker need the users database")
	}
	// Without the users database the alias service has no identity
	// resolver: reviews must fail cleanly instead of calling a typed-nil
	// resolver.
	if _, err := services.aliases.Approve(ctx, "qq", "1", []int64{1}); err == nil {
		t.Fatal("approve without an identity resolver should fail")
	}

	usersClient := usersenttest.Open(t, "sqlite3", fmt.Sprintf("file:server_alias_users_%d?mode=memory&cache=shared&_fk=1", suffix))
	defer func() { _ = usersClient.Close() }()
	services = newSekaiRuntimeServices(sekaiClient, pjskClient, renderRuntimeServices{users: usersClient, banChecker: banChecker}, nil, nil, storage.Set{})
	if services.aliases == nil || services.bindings == nil || services.banChecker != banChecker {
		t.Fatalf("services with the users database = %#v", services)
	}
	if _, err := services.aliases.Submit(ctx, "character", "qq", "1", "1", []string{"alias"}); !errors.Is(err, cluster.ErrReadOnly) {
		t.Fatal("a read-only node must refuse alias submissions")
	}
}
