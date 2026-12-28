package auth

import (
	"context"
	"errors"
	"fmt"
	"haruki-cloud/internal/core/buildpolicy"
	"haruki-cloud/internal/core/secevent"
	"time"

	"haruki-cloud/api"
	ent "haruki-cloud/database/bot"

	"github.com/redis/go-redis/v9"
)

var errRedisClientUnavailable = errors.New("redis client is unavailable")

type redisKVStore struct {
	client *redis.Client
}

func newRedisKVStore(client *redis.Client) RedisKVStore {
	return &redisKVStore{client: client}
}

func (s *redisKVStore) Set(ctx context.Context, key string, value string, ttl time.Duration) error {
	if s.client == nil {
		return errRedisClientUnavailable
	}
	return s.client.Set(ctx, key, value, ttl).Err()
}

func (s *redisKVStore) Get(ctx context.Context, key string) (string, error) {
	if s.client == nil {
		return "", errRedisClientUnavailable
	}
	return s.client.Get(ctx, key).Result()
}

func (s *redisKVStore) Del(ctx context.Context, key string) error {
	if s.client == nil {
		return errRedisClientUnavailable
	}
	return s.client.Del(ctx, key).Err()
}

func (s *redisKVStore) Incr(ctx context.Context, key string) (int64, error) {
	if s.client == nil {
		return 0, errRedisClientUnavailable
	}
	return s.client.Incr(ctx, key).Result()
}

func (s *redisKVStore) Expire(ctx context.Context, key string, ttl time.Duration) error {
	if s.client == nil {
		return errRedisClientUnavailable
	}
	return s.client.Expire(ctx, key, ttl).Err()
}

// ================= Service Constructors =================

func NewUserService(dbClient *ent.Client, redisClient *redis.Client) *UserService {
	return NewUserServiceWithDependencies(dbClient, newRedisKVStore(redisClient))
}

func NewUserServiceWithDependencies(dbClient *ent.Client, redisStore RedisKVStore) *UserService {
	if redisStore == nil {
		redisStore = newRedisKVStore(nil)
	}
	return &UserService{
		dbClient:   dbClient,
		redisStore: redisStore,
	}
}

func NewInternalService(dbClient *ent.Client, redisClient *redis.Client) *InternalService {
	return NewInternalServiceWithStore(dbClient, newRedisKVStore(redisClient))
}

func NewInternalServiceWithStore(dbClient *ent.Client, redisStore RedisKVStore) *InternalService {
	if redisStore == nil {
		redisStore = newRedisKVStore(nil)
	}
	return &InternalService{dbClient: dbClient, redisStore: redisStore}
}

func (s *UserService) WithGlobalBanChecker(checker GlobalBanChecker) *UserService {
	if s != nil {
		s.globalBanChecker = checker
	}
	return s
}

// WithBotRowCache installs the cache told about the bot rows login reads
// (found or missing); nil disables it.
func (s *UserService) WithBotRowCache(cache BotRowCache) *UserService {
	if s != nil {
		s.botRows = cache
	}
	return s
}

// WithBuildPolicy installs the client build policy evaluated at AuthV3 login.
func (s *UserService) WithBuildPolicy(store *buildpolicy.Store) *UserService {
	if s != nil {
		s.buildPolicy = store
	}
	return s
}

// WithBuildProof installs what checks the build proofs the policy asks for.
func (s *UserService) WithBuildProof(opts BuildProofOptions) *UserService {
	if s != nil {
		s.buildProof = opts
	}
	return s
}

// WithSecurityReporter installs the security event sink.
func (s *UserService) WithSecurityReporter(reporter secevent.Reporter) *UserService {
	if s != nil {
		s.security = reporter
	}
	return s
}

// WithReadOnly makes login skip its bookkeeping writes (node.read_only).
func (s *UserService) WithReadOnly(readOnly bool) *UserService {
	if s != nil {
		s.readOnly = readOnly
	}
	return s
}

// WithSigningKeys installs the HS256 keys of the issued session JWT
// (harukibot_db.session_sign_token) and of the bot credential JWT
// (harukibot_db.credential_sign_token).
func (s *UserService) WithSigningKeys(sessionSignToken, credentialSignToken string) *UserService {
	if s != nil {
		s.sessionSignToken = sessionSignToken
		s.credentialSignToken = credentialSignToken
	}
	return s
}

// WithAuthV3SessionTTL installs harukibot_db.auth_v3_session_ttl; login
// clamps it to [1m, 30d] and uses 1h when it is <= 0.
func (s *UserService) WithAuthV3SessionTTL(ttl time.Duration) *UserService {
	if s != nil {
		s.authV3SessionTTL = ttl
	}
	return s
}

func (s *InternalService) WithGlobalBanChecker(checker GlobalBanChecker) *InternalService {
	if s != nil {
		s.globalBanChecker = checker
	}
	return s
}

// WithSessionPolicy makes verify-session refuse sessions whose bot, client
// version or build the build policy has revoked, and report them. A nil
// policy (or a nil *buildpolicy.Store) disables the check.
func (s *InternalService) WithSessionPolicy(policy api.SessionPolicy, reporter secevent.Reporter) *InternalService {
	if s != nil {
		s.sessionPolicy = policy
		s.security = reporter
	}
	return s
}

// WithSessionSignToken installs the HS256 key of the session JWT
// (harukibot_db.session_sign_token) that verify-session checks.
// WithBotRowCache installs the cache told about bot rows verify-session
// finds missing; nil disables it.
func (s *InternalService) WithBotRowCache(cache BotRowCache) *InternalService {
	if s != nil {
		s.botRows = cache
	}
	return s
}

func (s *InternalService) WithSessionSignToken(token string) *InternalService {
	if s != nil {
		s.sessionSignToken = token
	}
	return s
}

// botRowChanged tells cache that botID's row may differ from what it holds.
func botRowChanged(cache BotRowCache, botID int) {
	if cache != nil {
		cache.BotChanged(botID)
	}
}

func ownerIsGloballyBanned(ctx context.Context, checker GlobalBanChecker, ownerUserID int64) (bool, error) {
	if checker == nil {
		return false, nil
	}
	return checker.IsGloballyBanned(ctx, "qq", fmt.Sprintf("%d", ownerUserID))
}

func NewStatisticsService(client *ent.Client) *StatisticsService {
	return &StatisticsService{client: client}
}

// WithReadOnly turns the statistics writes into no-ops (node.read_only).
func (s *StatisticsService) WithReadOnly(readOnly bool) *StatisticsService {
	if s != nil {
		s.readOnly = readOnly
	}
	return s
}

// ================= Handler Constructors =================

func NewUserHandler(svc *UserService) *UserHandler {
	return &UserHandler{svc: svc}
}

func NewInternalHandler(svc *InternalService) *InternalHandler {
	return &InternalHandler{svc: svc}
}

func NewStatisticsHandler(svc *StatisticsService) *StatisticsHandler {
	return &StatisticsHandler{svc: svc}
}

// ================= UserService Methods =================

func (s *UserService) setRedisKey(ctx context.Context, pattern string, id any, value string, ttlMinutes int) error {
	key := fmt.Sprintf(pattern, id)
	return s.redisStore.Set(ctx, key, value, time.Duration(ttlMinutes)*time.Minute)
}

func (s *UserService) getRedisKey(ctx context.Context, pattern string, id any) (string, error) {
	key := fmt.Sprintf(pattern, id)
	return s.redisStore.Get(ctx, key)
}

func (s *UserService) delRedisKey(ctx context.Context, pattern string, id any) error {
	key := fmt.Sprintf(pattern, id)
	return s.redisStore.Del(ctx, key)
}

// ================= InternalService Methods =================

func (s *InternalService) getRedisKey(ctx context.Context, pattern string, id any) (string, error) {
	key := fmt.Sprintf(pattern, id)
	return s.redisStore.Get(ctx, key)
}

// ================= Rate Limiting =================

// checkRateLimit 检查速率限制。返回 true 表示允许通过，false 表示已超限。
// 使用 INCR + EXPIRE 模式：仅在首次创建 key 时设置 TTL，后续递增不会重置窗口。
func (s *UserService) checkRateLimit(ctx context.Context, action string, identifier string, maxRequests int, windowMinutes int) (bool, error) {
	key := fmt.Sprintf(RedisKeyRateLimit, action, identifier)
	count, err := s.redisStore.Incr(ctx, key)
	if err != nil {
		return false, err
	}

	// 首次创建 key（count == 1）时设置 TTL
	if count == 1 {
		if err := s.redisStore.Expire(ctx, key, time.Duration(windowMinutes)*time.Minute); err != nil {
			// A counter without a TTL would permanently rate-limit this identifier.
			// Best-effort cleanup makes the next request retry a fresh window.
			_ = s.redisStore.Del(ctx, key)
			return false, fmt.Errorf("set rate-limit expiry: %w", err)
		}
	}

	return count <= int64(maxRequests), nil
}
