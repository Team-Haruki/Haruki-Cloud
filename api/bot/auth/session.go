package auth

import (
	"context"
	"strconv"

	"haruki-cloud/api"
	ent "haruki-cloud/database/bot"
	"haruki-cloud/database/bot/user"
	"haruki-cloud/internal/i18n"

	"github.com/gofiber/fiber/v3"
	"github.com/golang-jwt/jwt/v5"
)

// ================= Shared Auth Helpers =================

type authResponseError struct {
	status  int
	message string
	// replay marks a consumed nonce, reported as a replay rather than a
	// failed login.
	replay bool
	// reason is the internal cause reported to security events when it is
	// more specific than the client-facing message (for example which
	// credential check failed, which the response deliberately hides).
	reason string
}

// eventReason is the security-event reason of a rejection.
func (e *authResponseError) eventReason() string {
	if e.reason != "" {
		return e.reason
	}
	return e.message
}

// credentialRejected is the uniform reply to every credential failure: an
// unknown bot, a malformed or forged credential token, a token issued to
// another bot and a wrong credential all look the same to the client, so the
// response does not reveal which bot ids exist.
func credentialRejected(reason string) *authResponseError {
	return &authResponseError{status: fiber.StatusBadRequest, message: ErrAuthFailed, reason: reason}
}

type authenticatedBot struct {
	userID int
	// Previous-login facts used for anomaly reporting.
	lastLoginIP       string
	lastClientVersion string
	lastBuildID       string
}

func sendAuthResponseError(c fiber.Ctx, responseErr *authResponseError) error {
	if responseErr.message == "" {
		return c.SendStatus(responseErr.status)
	}
	return c.Status(responseErr.status).SendString(responseErr.message)
}

// authenticateBot 校验 credential JWT 并检查所有者封禁状态。
func (h *UserHandler) authenticateBot(ctx context.Context, botID int, botIDString string, credential string) (authenticatedBot, *authResponseError) {
	u, err := h.svc.dbClient.User.Query().
		Where(user.BotIDEQ(botID)).
		Only(ctx)
	if err != nil {
		if !ent.IsNotFound(err) {
			return authenticatedBot{}, &authResponseError{status: fiber.StatusInternalServerError}
		}
		// The bot row is gone (deleted or moved to another bot_id): the
		// owner guard must stop serving its cached owner.
		botRowChanged(h.svc.botRows, botID)
		return authenticatedBot{}, credentialRejected("unknown bot")
	}
	decoded, err := parseCredentialJWT(credential, h.svc.credentialSignToken)
	if err != nil || !decoded.Valid {
		return authenticatedBot{}, credentialRejected("invalid credential token")
	}
	claims, ok := decoded.Claims.(jwt.MapClaims)
	if !ok {
		return authenticatedBot{}, credentialRejected("invalid credential claims")
	}
	tokenBotID, _ := claims["bot_id"].(string)
	tokenCredential, _ := claims["credential"].(string)
	if tokenBotID != botIDString {
		return authenticatedBot{}, credentialRejected("credential issued to another bot")
	}
	if !verifyCredential(u.Credential, tokenCredential) {
		return authenticatedBot{}, credentialRejected("credential mismatch")
	}
	// A login with valid credentials starts a new session on the row just
	// read: provision_bot creates, re-binds and resets bots out of process,
	// so drop whatever owner the guard cached for this bot_id.
	botRowChanged(h.svc.botRows, botID)
	banned, err := ownerIsGloballyBanned(ctx, h.svc.globalBanChecker, u.OwnerUserID)
	if err != nil {
		return authenticatedBot{}, &authResponseError{status: fiber.StatusInternalServerError}
	}
	if banned {
		return authenticatedBot{}, &authResponseError{status: fiber.StatusForbidden, message: ErrOwnerBanned}
	}
	return authenticatedBot{
		userID:            u.ID,
		lastLoginIP:       u.LastLoginIP,
		lastClientVersion: u.LastClientVersion,
		lastBuildID:       u.LastBuildID,
	}, nil
}

func parseCredentialJWT(rawCredential string, signingToken string) (*jwt.Token, error) {
	return jwt.Parse(
		rawCredential,
		func(_ *jwt.Token) (any, error) {
			return []byte(signingToken), nil
		},
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
	)
}

// ================= Logout =================

// Logout 注销 - 验证 session token 后删除 Redis session
func (h *UserHandler) Logout(c fiber.Ctx) error {
	ctx := c.Context()
	botIDStr := c.Params("bot_id")
	if _, err := strconv.Atoi(botIDStr); err != nil {
		return c.Status(fiber.StatusBadRequest).SendString(ErrAuthFailed)
	}

	// 验证请求携带的 session token 与 Redis 中存储的一致
	sessionToken := c.Get(api.HeaderBotSessionToken)
	if sessionToken == "" {
		return api.JSONResponse(c, fiber.StatusUnauthorized, i18n.T("account.api.logout_token_missing"))
	}
	stored, err := h.svc.getRedisKey(ctx, RedisKeySessionToken, botIDStr)
	if err != nil || stored != sessionToken {
		return api.JSONResponse(c, fiber.StatusUnauthorized, ErrSessionExpired)
	}

	if err := h.svc.deleteSession(ctx, botIDStr); err != nil {
		return c.SendStatus(fiber.StatusInternalServerError)
	}

	return api.JSONResponse(c, fiber.StatusOK, i18n.T("account.api.logged_out"))
}

// deleteSession 从 Redis 删除指定 bot_id 的 session
func (s *UserService) deleteSession(ctx context.Context, botID string) error {
	return s.delRedisKey(ctx, RedisKeySessionToken, botID)
}
