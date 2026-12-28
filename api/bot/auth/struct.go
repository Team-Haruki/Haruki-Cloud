package auth

import (
	"context"
	"haruki-cloud/internal/core/buildpolicy"
	"haruki-cloud/internal/core/secevent"
	"haruki-cloud/internal/i18n"
	"time"

	"haruki-cloud/api"
	ent "haruki-cloud/database/bot"
)

// ================= Request Types =================

// AuthPayloadV3 是 AuthV3 解密后的登录载荷（MsgPack 编码）。
// 请求体格式: Noise NK Message 1，payload = MsgPack(AuthPayloadV3)。
// 载荷通过 Noise 通道传输，不再依赖二进制内置的共享 AES 密钥。
type AuthPayloadV3 struct {
	BotID      string `msgpack:"bot_id"`
	Credential string `msgpack:"credential"` // JWT 签名的 credential
	Timestamp  int64  `msgpack:"timestamp"`  // Unix 秒，服务端校验时间窗口
	// Nonce 为 16 字节随机数的 hex 编码（32 个 hex 字符），
	// 服务端按 bot_id + nonce 一次性消费。
	Nonce         string `msgpack:"nonce"`
	ClientVersion string `msgpack:"client_version"`
	BuildID       string `msgpack:"build_id"`
	// Target / BinarySHA256 是客户端自报的构建平台与二进制哈希，可选；
	// 存在时与构建许可清单比对（自报值不是远程证明，只抬高篡改成本）。
	Target       string `msgpack:"target"`
	BinarySHA256 string `msgpack:"binary_sha256"`
	// Method / Path 绑定请求上下文，防止密文被搬到其他接口重放。
	Method string `msgpack:"method"`
	Path   string `msgpack:"path"`
	// NoiseKeyID 为客户端本次握手使用的服务端公钥 ID；为空时不校验。
	NoiseKeyID string `msgpack:"noise_key_id"`
	// BuildProof 是构建证明，可选，见 internal/core/buildproof。
	BuildProof []byte `msgpack:"build_proof"`
}

// InternalVerifyRequest 内部服务验证请求
type InternalVerifyRequest struct {
	BotID        string `json:"bot_id"`
	SessionToken string `json:"session_token"`
}

// ================= Response Types =================

// AuthResponseV3 是 AuthV3 登录成功响应（MsgPack 编码，经 Noise NK Message 2 加密返回）。
type AuthResponseV3 struct {
	SessionToken string `msgpack:"session_token"`
	ExpiresAt    int64  `msgpack:"expires_at"` // Unix 秒
	// EchoNonce 回显请求中的 nonce（hex），供客户端确认响应与请求匹配。
	EchoNonce       string `msgpack:"echo_nonce"`
	SessionID       string `msgpack:"session_id"`
	ServerTime      int64  `msgpack:"server_time"` // Unix 秒
	AcceptedBuildID string `msgpack:"accepted_build_id"`
}

// InternalVerifyResponse 内部服务验证响应
type InternalVerifyResponse struct {
	Valid       bool  `json:"valid"`
	OwnerUserID int64 `json:"owner_user_id,omitempty"`
	BotID       int   `json:"bot_id,omitempty"`
}

// ================= Redis Key Prefixes =================

const (
	RedisKeySessionToken = api.RedisKeyBotSession
	RedisKeyNonceV3      = "hdb:bot:nonce:v3:%s:%s" // bot_id:nonce hex
	RedisKeyRateLimit    = "hdb:bot:rl:%s:%s"       // action:identifier
)

// ================= Cache Settings =================

const (
	// MaxAuthTimestampAge 认证时间戳最大偏差（秒），防重放攻击
	MaxAuthTimestampAge = 300

	// AuthV3RouteBase 是 AuthV3 公开路由前缀；完整路径为 <base>/:bot_id/auth。
	AuthV3RouteBase = "/api/v3/bot"
	// AuthV3NonceSize 是 AuthV3 nonce 的原始字节数（hex 编码后为 2 倍长度）。
	AuthV3NonceSize = 16
	// DefaultAuthV3SessionTTL 是 AuthV3 session 的默认有效期。
	DefaultAuthV3SessionTTL = time.Hour
	// MinAuthV3SessionTTL / MaxAuthV3SessionTTL 限定配置值的合法范围。
	MinAuthV3SessionTTL = time.Minute
	MaxAuthV3SessionTTL = 30 * 24 * time.Hour

	// Rate limit settings
	RateLimitAuth    = 10 // 每个来源 IP 对每个 bot_id 每分钟最多认证 10 次
	RateLimitAuthTTL = 1  // 分钟
)

// ================= Error Messages =================

// Messages returned to the bot program (catalog account.api.*).
var (
	ErrInvalidEncryptedData = i18n.T("account.api.payload_invalid")
	ErrAuthTimestampExpired = i18n.T("account.api.auth_expired")
	ErrBotIDMismatch        = i18n.T("account.api.bot_id_mismatch")
	ErrAuthFailed           = i18n.T("account.api.auth_failed")
	ErrSessionExpired       = i18n.T("account.api.session_expired")
	ErrRateLimitExceeded    = i18n.T("account.api.rate_limited")
	ErrReplayDetected       = i18n.T("account.api.replay_detected")
	ErrOwnerBanned          = i18n.T("account.api.owner_banned")
	ErrSecureChannelMissing = i18n.T("account.api.secure_channel_required")
	ErrRequestBindingBroken = i18n.T("account.api.request_binding_mismatch")
	ErrNoiseKeyMismatch     = i18n.T("account.api.noise_key_mismatch")
	ErrInvalidNonce         = i18n.T("account.api.nonce_invalid")
	// ErrClientNotAuthorized covers every build-policy rejection (unknown or
	// revoked build, revoked version/bot, blocked source) with one message so
	// the response does not reveal which rule matched.
	ErrClientNotAuthorized = i18n.T("account.api.client_not_authorized")
)

// ================= Service Structs =================

type RedisKVStore interface {
	Set(ctx context.Context, key string, value string, ttl time.Duration) error
	Get(ctx context.Context, key string) (string, error)
	Del(ctx context.Context, key string) error
	Incr(ctx context.Context, key string) (int64, error)
	Expire(ctx context.Context, key string, ttl time.Duration) error
}

type GlobalBanChecker interface {
	IsGloballyBanned(ctx context.Context, platform, userID string) (bool, error)
}

// BotRowCache is told when a request finds out a bot row changed, so the
// bot owner guard's per-bot cache (accountdata.BanService) reloads that bot
// instead of serving a deleted bot or a previous owner's ban until its TTL.
type BotRowCache interface {
	BotChanged(botID int)
}

type UserService struct {
	dbClient         *ent.Client
	redisStore       RedisKVStore
	globalBanChecker GlobalBanChecker
	botRows          BotRowCache
	buildPolicy      *buildpolicy.Store
	buildProof       BuildProofOptions
	security         secevent.Reporter
	// readOnly skips the login bookkeeping writes on a read-only node.
	readOnly bool
	// sessionSignToken and credentialSignToken are the HS256 keys of the
	// issued session JWT and of the bot credential JWT.
	sessionSignToken    string
	credentialSignToken string
	// authV3SessionTTL is harukibot_db.auth_v3_session_ttl, clamped at login
	// (see authV3SessionTTL).
	authV3SessionTTL time.Duration
}

type InternalService struct {
	dbClient         *ent.Client
	redisStore       RedisKVStore
	globalBanChecker GlobalBanChecker
	botRows          BotRowCache
	// sessionPolicy re-checks verified sessions against build-policy
	// revocations, like the command and manifest routes; nil = no policy.
	sessionPolicy api.SessionPolicy
	security      secevent.Reporter
	// sessionSignToken is the HS256 key of the session JWT.
	sessionSignToken string
}

type StatisticsService struct {
	client *ent.Client
	// readOnly turns the statistics writes into no-ops on a read-only node.
	readOnly bool
}

// ================= Handler Structs =================

type UserHandler struct {
	svc *UserService
}

type InternalHandler struct {
	svc *InternalService
}

type StatisticsHandler struct {
	svc *StatisticsService
}
