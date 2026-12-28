package auth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"haruki-cloud/internal/core/authban"
	"haruki-cloud/internal/core/buildpolicy"
	"haruki-cloud/internal/core/secevent"
	"log/slog"
	"strconv"
	"time"

	"haruki-cloud/internal/middleware/secure"

	"github.com/gofiber/fiber/v3"
	"github.com/golang-jwt/jwt/v5"
	"github.com/shamaton/msgpack/v3"
)

// AuthV3 登录 - Noise NK 通道认证（公开 API）
//
// 路由挂载在 secure 中间件之后：请求体是 Noise NK Message 1，中间件完成握手并把
// 解密后的 MsgPack(AuthPayloadV3) 写回 body；响应写出 MsgPack(AuthResponseV3)，
// 由同一中间件用本次握手的密钥封装成 Noise NK Message 2。
//
// 安全模型：
//   - 客户端只需预置服务端 Noise 公钥，二进制里没有任何共享密钥；
//   - nonce 由客户端显式提供，服务端按 bot_id + nonce 一次性消费；
//   - method / path 绑定请求上下文，密文无法搬到其他接口重放；
//   - session 有效期由 auth_v3_session_ttl 决定（默认 1 小时）。
func (h *UserHandler) AuthV3(c fiber.Ctx) error {
	ctx := c.Context()
	botIDStr := c.Params("bot_id")
	botID, err := strconv.Atoi(botIDStr)
	if err != nil {
		authban.MarkFailure(c, authban.ReasonAuthFailed)
		return c.Status(fiber.StatusBadRequest).SendString(ErrAuthFailed)
	}

	// 防御性检查：即使路由被错误挂载到 Noise 之外，也拒绝处理明文请求。
	if wrapped, _ := c.Locals(secure.LocalSecureNoise).(bool); !wrapped {
		return c.Status(fiber.StatusBadRequest).SendString(ErrSecureChannelMissing)
	}

	// 速率限制：每个来源 IP 对每个 bot_id 每分钟最多 RateLimitAuth 次。按 (IP, bot_id)
	// 计数，其他来源的垃圾登录不会耗尽这个 bot 自己的配额；单个来源的反复失败
	// 由登录 IP 封禁兜底。
	allowed, rlErr := h.svc.checkRateLimit(ctx, "auth", authRateLimitIdentifier(c.IP(), botIDStr), RateLimitAuth, RateLimitAuthTTL)
	if rlErr != nil {
		return c.SendStatus(fiber.StatusInternalServerError)
	}
	if !allowed {
		h.reportSecurity(ctx, secevent.Event{Kind: secevent.KindRateLimited, BotID: botIDStr, SourceIP: c.IP(), Enforced: true})
		return c.Status(fiber.StatusTooManyRequests).SendString(ErrRateLimitExceeded)
	}

	payload, authErr := h.decodeAuthPayloadV3(ctx, c, botIDStr)
	if authErr != nil {
		h.reportSecurity(ctx, authFailureEvent(botIDStr, c.IP(), authErr))
		markLoginFailure(c, authErr, authban.ReasonAuthFailed)
		return sendAuthResponseError(c, authErr)
	}
	proof, authErr := h.applyBuildPolicy(ctx, c, botIDStr, payload)
	if authErr != nil {
		markLoginFailure(c, authErr, authban.ReasonBuildRejected)
		return sendAuthResponseError(c, authErr)
	}
	authenticated, authErr := h.authenticateBot(ctx, botID, botIDStr, payload.Credential)
	if authErr != nil {
		h.reportSecurity(ctx, secevent.Event{
			Kind: secevent.KindAuthFailed, BotID: botIDStr, BuildID: payload.BuildID,
			ClientVersion: payload.ClientVersion, SourceIP: c.IP(), Reason: authErr.eventReason(), Enforced: true,
		})
		markLoginFailure(c, authErr, authban.ReasonAuthFailed)
		return sendAuthResponseError(c, authErr)
	}

	proofResult, authErr := h.checkBuildProof(ctx, c, proof, payload)
	if authErr != nil {
		markLoginFailure(c, authErr, authban.ReasonBuildRejected)
		return sendAuthResponseError(c, authErr)
	}

	now := time.Now()
	sessionTTL := authV3SessionTTL(h.svc.authV3SessionTTL)
	expiresAt := now.Add(sessionTTL).Unix()
	sessionID, err := randomHex(AuthV3NonceSize)
	if err != nil {
		return c.SendStatus(fiber.StatusInternalServerError)
	}

	// bid / cv 把登录时自报的构建身份钉进会话，供会话期内的撤销检查使用。
	sessionToken, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"bot_id": botIDStr,
		"sid":    sessionID,
		"iat":    now.Unix(),
		"exp":    expiresAt,
		"ver":    3,
		"bid":    payload.BuildID,
		"cv":     payload.ClientVersion,
	}).SignedString([]byte(h.svc.sessionSignToken))
	if err != nil {
		return c.SendStatus(fiber.StatusInternalServerError)
	}
	if err := h.svc.redisStore.Set(ctx, fmt.Sprintf(RedisKeySessionToken, botIDStr), sessionToken, sessionTTL); err != nil {
		return c.SendStatus(fiber.StatusInternalServerError)
	}

	authban.MarkSuccess(c)
	h.reportLoginAnomalies(ctx, botIDStr, c.IP(), authenticated, payload)
	if !h.svc.readOnly {
		h.recordLoginV3(ctx, authenticated.userID, c.IP(), payload)
	}
	slog.InfoContext(ctx, "bot auth v3 succeeded",
		"bot_id", botIDStr,
		"client_version", payload.ClientVersion,
		"build_id", payload.BuildID,
		"noise_key_id", c.Locals(secure.LocalNoiseKeyID),
		"build_proof", proofResult,
	)

	respBytes, err := msgpack.Marshal(AuthResponseV3{
		SessionToken:    sessionToken,
		ExpiresAt:       expiresAt,
		EchoNonce:       payload.Nonce,
		SessionID:       sessionID,
		ServerTime:      now.Unix(),
		AcceptedBuildID: payload.BuildID,
	})
	if err != nil {
		return c.SendStatus(fiber.StatusInternalServerError)
	}
	c.Set("Content-Type", "application/msgpack")
	return c.Send(respBytes)
}

func (h *UserHandler) reportSecurity(ctx context.Context, ev secevent.Event) {
	secevent.Report(ctx, h.svc.security, ev)
}

// authFailureEvent classifies a payload-level rejection: a consumed nonce is
// a replay, everything else is a failed login.
func authFailureEvent(botID, sourceIP string, authErr *authResponseError) secevent.Event {
	kind := secevent.KindAuthFailed
	if authErr.replay {
		kind = secevent.KindReplayDetected
	}
	return secevent.Event{Kind: kind, BotID: botID, SourceIP: sourceIP, Reason: authErr.eventReason(), Enforced: true}
}

// authRateLimitIdentifier keys the login rate limit on the source address and
// the bot id together. Keying on the bot id alone let any client that knows
// the server public key lock a bot out of its own re-login. Without a source
// address (never the case behind Fiber) the bot id alone is used.
func authRateLimitIdentifier(sourceIP, botID string) string {
	if sourceIP == "" {
		return botID
	}
	return sourceIP + ":" + botID
}

// markLoginFailure reports a rejection to the login IP ban. Only rejections
// caused by what the client sent count: a 400 (bad credential, unknown bot,
// malformed or replayed payload) and the build-policy 403. A 5xx is the
// server's fault and a banned owner (also 403) already blocks the bot, so
// neither counts against the address that other bots may share.
func markLoginFailure(c fiber.Ctx, authErr *authResponseError, reason authban.Reason) {
	switch {
	case authErr.status == fiber.StatusBadRequest:
		if authErr.replay {
			reason = authban.ReasonReplay
		}
		authban.MarkFailure(c, reason)
	case authErr.status == fiber.StatusForbidden && reason == authban.ReasonBuildRejected:
		authban.MarkFailure(c, reason)
	}
}

// applyBuildPolicy evaluates the release allowlist / revocations before the
// credential is checked, so a revoked build or blocked source never reaches
// the database. Under log-only the outcome is reported but the login proceeds.
// It returns how to check the build proof, which has to wait for the credential.
func (h *UserHandler) applyBuildPolicy(ctx context.Context, c fiber.Ctx, botID string, payload AuthPayloadV3) (buildpolicy.Proof, *authResponseError) {
	decision := h.svc.buildPolicy.Evaluate(buildpolicy.Request{
		BotID:         botID,
		ClientVersion: payload.ClientVersion,
		BuildID:       payload.BuildID,
		Target:        payload.Target,
		BinarySHA256:  payload.BinarySHA256,
		SourceIP:      c.IP(),
	})
	if decision.Passed {
		return decision.Proof, nil
	}
	kind := secevent.KindBuildRejected
	if decision.Code == buildpolicy.CodePolicyUnavailable {
		kind = secevent.KindPolicyUnavailable
	}
	h.reportSecurity(ctx, secevent.Event{
		Kind: kind, BotID: botID, BuildID: payload.BuildID, ClientVersion: payload.ClientVersion,
		SourceIP: c.IP(), Reason: decision.Code + ": " + decision.Reason, Enforced: !decision.Allowed,
	})
	if decision.Allowed {
		return buildpolicy.Proof{}, nil
	}
	return buildpolicy.Proof{}, &authResponseError{status: fiber.StatusForbidden, message: ErrClientNotAuthorized}
}

// reportLoginAnomalies flags a successful login whose source address or
// client identity differs from the previous successful login of the same bot.
func (h *UserHandler) reportLoginAnomalies(ctx context.Context, botID, sourceIP string, previous authenticatedBot, payload AuthPayloadV3) {
	if previous.lastLoginIP != "" && sourceIP != "" && previous.lastLoginIP != sourceIP {
		h.reportSecurity(ctx, secevent.Event{
			Kind: secevent.KindLoginSourceChanged, BotID: botID, BuildID: payload.BuildID,
			ClientVersion: payload.ClientVersion, SourceIP: sourceIP,
			Reason: "previous login from " + previous.lastLoginIP,
		})
	}
	if (previous.lastClientVersion != "" && previous.lastClientVersion != payload.ClientVersion) ||
		(previous.lastBuildID != "" && previous.lastBuildID != payload.BuildID) {
		h.reportSecurity(ctx, secevent.Event{
			Kind: secevent.KindClientChanged, BotID: botID, BuildID: payload.BuildID,
			ClientVersion: payload.ClientVersion, SourceIP: sourceIP,
			Reason: fmt.Sprintf("previous client %s/%s", previous.lastClientVersion, previous.lastBuildID),
		})
	}
}

// decodeAuthPayloadV3 解析并校验 Noise 解密后的 AuthV3 载荷。
// 校验顺序：结构 → bot_id → 请求上下文绑定 → Noise 公钥 ID → 时间窗口 → nonce 消费。
// nonce 消费放在最后，避免格式错误的请求也占用一次性 nonce。
func (h *UserHandler) decodeAuthPayloadV3(ctx context.Context, c fiber.Ctx, botID string) (AuthPayloadV3, *authResponseError) {
	body := c.Body()
	if len(body) == 0 {
		return AuthPayloadV3{}, &authResponseError{status: fiber.StatusBadRequest, message: ErrInvalidEncryptedData}
	}
	var payload AuthPayloadV3
	if err := msgpack.Unmarshal(body, &payload); err != nil {
		return AuthPayloadV3{}, &authResponseError{status: fiber.StatusBadRequest, message: ErrInvalidEncryptedData}
	}
	if payload.BotID != botID {
		return AuthPayloadV3{}, &authResponseError{status: fiber.StatusBadRequest, message: ErrBotIDMismatch}
	}
	if payload.Method != c.Method() || payload.Path != c.Path() {
		return AuthPayloadV3{}, &authResponseError{status: fiber.StatusBadRequest, message: ErrRequestBindingBroken}
	}
	if payload.NoiseKeyID != "" {
		if usedKeyID, _ := c.Locals(secure.LocalNoiseKeyID).(string); usedKeyID != payload.NoiseKeyID {
			return AuthPayloadV3{}, &authResponseError{status: fiber.StatusBadRequest, message: ErrNoiseKeyMismatch}
		}
	}
	now := time.Now().Unix()
	if payload.Timestamp < now-MaxAuthTimestampAge || payload.Timestamp > now+MaxAuthTimestampAge {
		return AuthPayloadV3{}, &authResponseError{status: fiber.StatusBadRequest, message: ErrAuthTimestampExpired}
	}
	nonce, err := hex.DecodeString(payload.Nonce)
	if err != nil || len(nonce) != AuthV3NonceSize {
		return AuthPayloadV3{}, &authResponseError{status: fiber.StatusBadRequest, message: ErrInvalidNonce}
	}
	isNew, err := h.svc.consumeNonceV3(ctx, botID, hex.EncodeToString(nonce))
	if err != nil {
		return AuthPayloadV3{}, &authResponseError{status: fiber.StatusInternalServerError}
	}
	if !isNew {
		return AuthPayloadV3{}, &authResponseError{status: fiber.StatusBadRequest, message: ErrReplayDetected, replay: true}
	}
	return payload, nil
}

// authV3NonceTTL 是已消费 nonce 的保留时长。时间戳可在 now±MaxAuthTimestampAge
// 内被接受，一条时间戳偏向未来的请求最晚在首次消费后 2×MaxAuthTimestampAge 时仍然
// 新鲜，因此 nonce 至少要保留这么久，否则过期后可以原样重放。新鲜度按整秒判断且
// 边界本身也接受，首次消费于 T 的请求会一直新鲜到 floor(T)+2×窗口+1s，略晚于
// T+2×窗口；额外的余量同时覆盖 Redis 往返与 Cloud 节点间的小幅时钟偏差。
const authV3NonceTTL = 2*MaxAuthTimestampAge*time.Second + authV3NonceTTLMargin

// authV3NonceTTLMargin 是 authV3NonceTTL 在 2×窗口之外的余量。
const authV3NonceTTLMargin = 5 * time.Second

// consumeNonceV3 以 bot_id + nonce 为键做一次性消费。使用 INCR 判定首次出现，
// 判定与写入是同一条原子操作，并发重放不会同时通过。
func (s *UserService) consumeNonceV3(ctx context.Context, botID string, nonceHex string) (bool, error) {
	key := fmt.Sprintf(RedisKeyNonceV3, botID, nonceHex)
	count, err := s.redisStore.Incr(ctx, key)
	if err != nil {
		return false, err
	}
	if count != 1 {
		return false, nil
	}
	if err := s.redisStore.Expire(ctx, key, authV3NonceTTL); err != nil {
		// 没有 TTL 的 nonce 会永久占位；清掉它让客户端下次重试能通过。
		_ = s.redisStore.Del(ctx, key)
		return false, fmt.Errorf("set nonce expiry: %w", err)
	}
	return true, nil
}

// recordLoginV3 记录登录时间、服务端观察到的客户端 IP，以及本次自报的
// 客户端版本 / build_id（用于下次登录的异常比对）。
// AuthV3 不再接受客户端自报的 IP / 地理位置。
func (h *UserHandler) recordLoginV3(ctx context.Context, userID int, clientIP string, payload AuthPayloadV3) {
	loginUpdate := h.svc.dbClient.User.UpdateOneID(userID).
		SetLastLoginAt(time.Now()).
		SetLastClientVersion(payload.ClientVersion).
		SetLastBuildID(payload.BuildID)
	if clientIP != "" {
		loginUpdate = loginUpdate.SetLastLoginIP(clientIP)
	}
	_ = loginUpdate.Exec(ctx)
}

// authV3SessionTTL 把配置的 AuthV3 session 有效期限制在 [1m, 30d]，默认 1h。
func authV3SessionTTL(ttl time.Duration) time.Duration {
	switch {
	case ttl <= 0:
		return DefaultAuthV3SessionTTL
	case ttl < MinAuthV3SessionTTL:
		return MinAuthV3SessionTTL
	case ttl > MaxAuthV3SessionTTL:
		return MaxAuthV3SessionTTL
	}
	return ttl
}

func randomHex(size int) (string, error) {
	buf := make([]byte, size)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}
