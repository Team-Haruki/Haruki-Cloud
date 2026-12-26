package server

import (
	"context"
	"fmt"
	"strings"

	harukiConfig "haruki-cloud/config"
	harukiLogger "haruki-cloud/utils/logger"
	harukiRedis "haruki-cloud/utils/redis"

	botAuth "haruki-cloud/api/bot/auth"
	publicChunithm "haruki-cloud/api/public/chunithm"
	publicPJSK "haruki-cloud/api/public/pjsk"

	botDB "haruki-cloud/database/bot"
	chunithmMainDB "haruki-cloud/database/chunithm/maindb"
	chunithmMusicDB "haruki-cloud/database/chunithm/music"
	pjskDB "haruki-cloud/database/pjsk"
	sekaiDB "haruki-cloud/database/sekai"
	usersDB "haruki-cloud/database/users"
	"haruki-cloud/internal/core/dbpool"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/pjsk/accountdata"

	"entgo.io/ent"
	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
)

// ensureContext returns ctx if non-nil, otherwise returns context.Background().
func ensureContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

// autoMigrateEnabled reports whether this process applies ent schema changes
// at startup (database.auto_migrate / HARUKI_DB_AUTO_MIGRATE, default on).
// The migrate role ignores it: applying the schema is its whole job.
func autoMigrateEnabled() bool {
	return harukiConfig.Cfg.Database.AutoMigrateEnabled()
}

// initDBClient opens a database connection and, when auto-migrate is enabled,
// creates its schema. On failure it emits a synchronous fatal record and
// terminates after a bounded best-effort log flush.
func initDBClient[T interface {
	Close() error
}](ctx context.Context, logger *harukiLogger.Logger, name string, openFn func() (T, error), schemaFn func(T, context.Context) error) T {
	client, err := openFn()
	if err != nil {
		fatalStartup(logger, "failed to connect to database", "database", name, "error_type", fmt.Sprintf("%T", err))
	}
	if autoMigrateEnabled() {
		if err := schemaFn(client, ctx); err != nil {
			fatalStartup(logger, "failed to create database schema", "database", name, "error_type", fmt.Sprintf("%T", err))
		}
	}
	installEntTracing(client)
	return client
}

// openEntDriver opens a bounded *sql.DB for an ent client: sql.Open, the
// pool limits, then entsql.OpenDB. The generated <db>.Open only takes a DSN
// and leaves database/sql defaults (2 idle connections, no lifetime).
func openEntDriver(name, driverName, dsn string, pool dbpool.Config) (*entsql.Driver, error) {
	switch driverName {
	case dialect.MySQL, dialect.Postgres, dialect.SQLite:
	default:
		return nil, fmt.Errorf("unsupported driver: %q", driverName)
	}
	db, err := dbpool.Open(name, driverName, dsn, pool)
	if err != nil {
		return nil, err
	}
	return entsql.OpenDB(driverName, db), nil
}

type traceableEntClient interface {
	Intercept(...ent.Interceptor)
	Use(...ent.Hook)
}

func installEntTracing(client any) {
	if traced, ok := client.(traceableEntClient); ok {
		traced.Intercept(commandtrace.EntQueryInterceptor())
		traced.Use(commandtrace.EntMutationHook())
	}
}

func initRedis(ctx context.Context, mainLogger *harukiLogger.Logger) *redis.Client {
	ctx = ensureContext(ctx)
	redisClient := harukiRedis.NewRedisClient(harukiConfig.Cfg.Redis)
	if err := redisClient.Ping(ctx).Err(); err != nil {
		fatalStartup(mainLogger, "failed to connect Redis", "error_type", fmt.Sprintf("%T", err))
	}
	observeRedisPool(redisPoolMain, redisClient)
	return redisClient
}

// The open* helpers build one ent client each from config. The API role and
// the migrate role share them, so both connect with the same pool limits.

func openChunithmMainClient() (*chunithmMainDB.Client, error) {
	cfg := harukiConfig.Cfg.Chunithm
	drv, err := openEntDriver("chunithm_main", cfg.BindingDBType, cfg.BindingDBURL, cfg.BindingDBPoolConfig())
	if err != nil {
		return nil, err
	}
	return chunithmMainDB.NewClient(chunithmMainDB.Driver(drv)), nil
}

func openChunithmMusicClient() (*chunithmMusicDB.Client, error) {
	cfg := harukiConfig.Cfg.Chunithm
	drv, err := openEntDriver("chunithm_music", cfg.MusicDBType, cfg.MusicDBURL, cfg.MusicDBPoolConfig())
	if err != nil {
		return nil, err
	}
	return chunithmMusicDB.NewClient(chunithmMusicDB.Driver(drv)), nil
}

func openUsersClient() (*usersDB.Client, error) {
	cfg := harukiConfig.Cfg.UsersDB
	drv, err := openEntDriver("users", cfg.DBType, cfg.DBURL, cfg.DBPool())
	if err != nil {
		return nil, err
	}
	return usersDB.NewClient(usersDB.Driver(drv)), nil
}

// openPJSKClient also returns the driver because the PJSK data migration
// step runs raw SQL against it.
func openPJSKClient() (*pjskDB.Client, *entsql.Driver, error) {
	cfg := harukiConfig.Cfg.PJSK
	drv, err := openEntDriver("pjsk", cfg.DBType, cfg.DBURL, cfg.DBPool())
	if err != nil {
		return nil, nil, err
	}
	return pjskDB.NewClient(pjskDB.Driver(drv)), drv, nil
}

func openBotClient() (*botDB.Client, error) {
	cfg := harukiConfig.Cfg.HarukiBotDB
	drv, err := openEntDriver("bot", cfg.DBType, cfg.DBURL, cfg.DBPool())
	if err != nil {
		return nil, err
	}
	return botDB.NewClient(botDB.Driver(drv)), nil
}

func usersDBConfigured() bool {
	return strings.TrimSpace(harukiConfig.Cfg.UsersDB.DBType) != "" && strings.TrimSpace(harukiConfig.Cfg.UsersDB.DBURL) != ""
}

func initChunithmIfEnabled(ctx context.Context, mainLogger *harukiLogger.Logger, app *fiber.App, redisClient *redis.Client) (*chunithmMainDB.Client, *chunithmMusicDB.Client) {
	if !harukiConfig.Cfg.Chunithm.Enabled {
		return nil, nil
	}
	ctx = ensureContext(ctx)

	chunithmMainClient := initDBClient(ctx, mainLogger, "Chunithm main", openChunithmMainClient,
		func(c *chunithmMainDB.Client, ctx context.Context) error {
			return c.Schema.Create(ctx, keepUnknownSchema)
		},
	)

	chunithmMusicClient := initDBClient(ctx, mainLogger, "Chunithm music", openChunithmMusicClient,
		func(c *chunithmMusicDB.Client, ctx context.Context) error {
			return c.Schema.Create(ctx, keepUnknownSchema)
		},
	)

	publicChunithm.RegisterChunithmRoutes(app, chunithmMainClient, chunithmMusicClient, redisClient, publicChunithm.CacheConfig{
		TTL:         harukiConfig.Cfg.Backend.APICacheTTL,
		FallbackTTL: harukiConfig.Cfg.Backend.APICacheTTL,
	})
	return chunithmMainClient, chunithmMusicClient
}

func initUsers(ctx context.Context, mainLogger *harukiLogger.Logger) *usersDB.Client {
	if !usersDBConfigured() {
		mainLogger.Warn("users database is not configured", "profile_binding_available", false)
		return nil
	}
	ctx = ensureContext(ctx)

	return initDBClient(ctx, mainLogger, "Users", openUsersClient,
		func(c *usersDB.Client, ctx context.Context) error { return c.Schema.Create(ctx, keepUnknownSchema) },
	)
}

func initPJSKIfEnabled(ctx context.Context, mainLogger *harukiLogger.Logger, app *fiber.App, redisClient *redis.Client) *pjskDB.Client {
	if !harukiConfig.Cfg.PJSK.Enabled {
		return nil
	}
	ctx = ensureContext(ctx)

	var pjskDriver *entsql.Driver
	pjskClient := initDBClient(ctx, mainLogger, "PJSK",
		func() (*pjskDB.Client, error) {
			client, drv, err := openPJSKClient()
			if err != nil {
				return nil, err
			}
			pjskDriver = drv
			return client, nil
		},
		func(c *pjskDB.Client, ctx context.Context) error {
			return migratePJSKSchema(ctx, mainLogger, c, pjskDriver)
		},
	)

	publicPJSK.RegisterPJSKRoutes(app, pjskClient, redisClient, publicPJSK.AliasCacheConfig{
		TTL:         harukiConfig.Cfg.Backend.AliasAPICacheTTL,
		NotFoundTTL: harukiConfig.Cfg.Backend.AliasAPINotFoundCacheTTL,
		FallbackTTL: harukiConfig.Cfg.Backend.APICacheTTL,
	})
	return pjskClient
}

// migratePJSKSchema is the PJSK database's auto-migrate: Schema.Create plus
// the idempotent data steps that must follow it.
func migratePJSKSchema(ctx context.Context, logger *harukiLogger.Logger, client *pjskDB.Client, drv *entsql.Driver) error {
	if err := client.Schema.Create(ctx, keepUnknownSchema); err != nil {
		return err
	}
	return migratePJSKData(ctx, logger, drv)
}

// migratePJSKData runs the idempotent data steps that follow an auto-migrate
// of the PJSK database. A read-only node leaves them to the writable one.
func migratePJSKData(ctx context.Context, logger *harukiLogger.Logger, drv *entsql.Driver) error {
	if nodeReadOnly() || drv == nil {
		return nil
	}
	backfilled, dropped, err := accountdata.DropLegacyVisibleColumn(ctx, drv.DB(), drv.Dialect())
	if err != nil {
		return err
	}
	if dropped {
		logger.Info("dropped the legacy user_bindings.visible column", "flags_backfilled", backfilled)
	}
	return nil
}

func initSekaiIfEnabled(ctx context.Context, mainLogger *harukiLogger.Logger) *sekaiDB.Client {
	if !harukiConfig.Cfg.Sekai.Enabled {
		return nil
	}
	ctx = ensureContext(ctx)

	cfg := harukiConfig.Cfg.Sekai
	drv, err := openEntDriver("sekai", cfg.DBType, cfg.DBURL, cfg.DBPool())
	if err != nil {
		fatalStartup(mainLogger, "failed to connect to Sekai DB", "error_type", fmt.Sprintf("%T", err))
	}
	client := sekaiDB.NewClient(sekaiDB.Driver(drv))
	if harukiConfig.Cfg.Sekai.AutoMigrate {
		if err := client.Schema.Create(ctx, keepUnknownSchema); err != nil {
			fatalStartup(mainLogger, "failed to create Sekai DB schema", "error_type", fmt.Sprintf("%T", err))
		}
	} else {
		mainLogger.Info("Sekai DB auto-migrate disabled")
	}
	installEntTracing(client)
	return client
}

func initBot(ctx context.Context, mainLogger *harukiLogger.Logger, app *fiber.App, redisClient *redis.Client, authOpts botAuth.BotAuthOptions) *botDB.Client {
	ctx = ensureContext(ctx)

	botDBClient := initDBClient(ctx, mainLogger, "Bot", openBotClient,
		func(c *botDB.Client, ctx context.Context) error { return c.Schema.Create(ctx, keepUnknownSchema) },
	)

	botAuth.RegisterBotRoutesWithOptions(app, botDBClient, redisClient, authOpts)
	return botDBClient
}
