package api

import (
	"context"
	"errors"
	"fmt"
	"time"

	"haruki-cloud/internal/core/buildpolicy"
	"haruki-cloud/internal/core/secevent"
	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/observability/commandtrace"

	"github.com/gofiber/fiber/v3"
	"github.com/golang-jwt/jwt/v5"
	"github.com/redis/go-redis/v9"
)

const (
	// HeaderBotID is sent by the Bot client on every authenticated request.
	HeaderBotID = "X-Haruki-Bot-Id"
	// HeaderBotSessionToken carries the JWT session token issued by POST /bot/:bot_id/auth.
	HeaderBotSessionToken = "X-Haruki-Bot-Session-Token"
)

// BotSessionVerifier authenticates bot sessions. Redis holds the issued
// sessions (revocation), Policy and Reporter re-check the build identity
// pinned in the token (both may be nil), and SigningKey is
// harukibot_db.session_sign_token, the HS256 key of the session JWT.
type BotSessionVerifier struct {
	Redis      *redis.Client
	Policy     SessionPolicy
	Reporter   secevent.Reporter
	SigningKey []byte
}

// Middleware returns a Fiber middleware that authenticates Bot requests by:
//  1. Requiring X-Haruki-Bot-Id and X-Haruki-Bot-Session-Token headers
//  2. Checking X-Haruki-Bot-Id matches the :botId URL parameter
//  3. Validating the JWT session token signature and expiry
//  4. Confirming the JWT bot_id claim matches X-Haruki-Bot-Id
//  5. Looking up the session token in Redis to ensure it has not been revoked
//
// If Redis is nil the middleware returns 503 Service Unavailable.
// Use VerifyBotSessionTestBypass for testing without Redis.
func (v BotSessionVerifier) Middleware() fiber.Handler {
	return func(c fiber.Ctx) error {
		finish := commandtrace.MeasurePhase(c.Context(), "session_auth")
		defer finish()
		if failure := v.validateHeaders(c); failure != nil {
			finish()
			return JSONResponse(c, failure.Status, failure.Message)
		}
		MarkBotSessionVerified(c)
		finish()
		return c.Next()
	}
}

const localBotSessionVerified = "haruki.bot_session_verified"

// MarkBotSessionVerified records that the request has a valid session of the bot
// in its path.
func MarkBotSessionVerified(c fiber.Ctx) { c.Locals(localBotSessionVerified, true) }

// BotSessionVerified reports whether MarkBotSessionVerified was called.
func BotSessionVerified(c fiber.Ctx) bool {
	verified, _ := c.Locals(localBotSessionVerified).(bool)
	return verified
}

// SessionPolicy re-checks an issued session against build-policy revocations
// (bot, version, build). *buildpolicy.Store implements it; nil means no policy.
type SessionPolicy interface {
	SessionAllowed(botID, clientVersion, buildID string, now time.Time) buildpolicy.Decision
}

// ErrSessionRevokedByPolicy is returned when the build policy has revoked the
// bot, client version or build a live session was issued to.
var ErrSessionRevokedByPolicy = i18n.T("account.api.session_revoked")

// ErrBotSessionMissing is the message returned when a request carries no
// session token at all (header or payload, depending on the route).
var ErrBotSessionMissing = i18n.T("account.api.session_token_missing")

// BotSessionFailure describes why a session token was rejected.
type BotSessionFailure struct {
	Status  int
	Message string
}

type botSessionFailure = BotSessionFailure

// VerifyToken validates a session token against a bot id: JWT signature
// and expiry, bot_id claim equality, the Redis-stored session (revocation),
// then the policy revocation check on the build identity pinned in the token
// (`bid`, `cv` claims); a revoked session is refused with 403 and reported.
// It is transport agnostic so both the header-based manifest route and the
// Noise-payload-based command routes share one rule set.
func (v BotSessionVerifier) VerifyToken(ctx context.Context, botID, sessionToken string) *BotSessionFailure {
	if v.Redis == nil {
		return &BotSessionFailure{Status: fiber.StatusServiceUnavailable, Message: i18n.T("account.api.session_store_unavailable")}
	}
	if botID == "" || sessionToken == "" {
		return &BotSessionFailure{Status: fiber.StatusUnauthorized, Message: ErrBotSessionMissing}
	}
	finishClaims := commandtrace.MeasureOperation(ctx, "session.jwt_verify")
	claims, failure := parseBotSessionClaims(sessionToken, v.SigningKey)
	finishClaims()
	if failure != nil {
		return failure
	}
	if claims.botID != botID {
		return &BotSessionFailure{Status: fiber.StatusForbidden, Message: i18n.T("account.api.token_bot_mismatch")}
	}
	if failure := validateStoredBotSession(ctx, v.Redis, botID, sessionToken); failure != nil {
		return failure
	}
	return checkSessionPolicy(ctx, v.Policy, v.Reporter, claims)
}

// CheckBotSessionPolicy re-checks the build identity pinned in an already
// verified session token (`bid`, `cv` claims) against the policy revocations.
// Every session check (command routes, manifest, internal verify-session)
// shares it so a revoked bot, version or build is refused everywhere. A nil
// policy or an unavailable policy passes.
func CheckBotSessionPolicy(ctx context.Context, policy SessionPolicy, reporter secevent.Reporter, botID, clientVersion, buildID string) *BotSessionFailure {
	return checkSessionPolicy(ctx, policy, reporter, botSessionClaims{botID: botID, clientVersion: clientVersion, buildID: buildID})
}

func checkSessionPolicy(ctx context.Context, policy SessionPolicy, reporter secevent.Reporter, claims botSessionClaims) *BotSessionFailure {
	finish := commandtrace.MeasureOperation(ctx, "session.policy_check")
	defer finish()
	if policy == nil {
		return nil
	}
	decision := policy.SessionAllowed(claims.botID, claims.clientVersion, claims.buildID, time.Now())
	if decision.Passed || decision.Code == buildpolicy.CodePolicyUnavailable {
		return nil
	}
	secevent.Report(ctx, reporter, secevent.Event{
		Kind: secevent.KindSessionRevoked, BotID: claims.botID, BuildID: claims.buildID,
		ClientVersion: claims.clientVersion, Reason: decision.Code + ": " + decision.Reason, Enforced: !decision.Allowed,
	})
	if decision.Allowed {
		return nil
	}
	return &BotSessionFailure{Status: fiber.StatusForbidden, Message: ErrSessionRevokedByPolicy}
}

func (v BotSessionVerifier) validateHeaders(c fiber.Ctx) *botSessionFailure {
	if v.Redis == nil {
		return &botSessionFailure{Status: fiber.StatusServiceUnavailable, Message: i18n.T("account.api.session_store_unavailable")}
	}
	headerBotID, sessionToken, failure := botSessionHeaders(c)
	if failure != nil {
		return failure
	}
	return v.VerifyToken(c.Context(), headerBotID, sessionToken)
}

func botSessionHeaders(c fiber.Ctx) (string, string, *botSessionFailure) {
	headerBotID := c.Get(HeaderBotID)
	sessionToken := c.Get(HeaderBotSessionToken)
	if headerBotID == "" || sessionToken == "" {
		return "", "", &botSessionFailure{Status: fiber.StatusUnauthorized, Message: i18n.T("account.api.headers_missing", i18n.Data{"BotIDHeader": HeaderBotID, "TokenHeader": HeaderBotSessionToken})}
	}
	if c.Params("botId") != headerBotID {
		return "", "", &botSessionFailure{Status: fiber.StatusForbidden, Message: i18n.T("account.api.header_bot_mismatch")}
	}
	return headerBotID, sessionToken, nil
}

// botSessionClaims is the subset of session JWT claims the middleware uses.
type botSessionClaims struct {
	botID         string
	buildID       string
	clientVersion string
}

func parseBotSessionClaims(sessionToken string, signingKey []byte) (botSessionClaims, *botSessionFailure) {
	decoded, err := jwt.Parse(sessionToken, botSessionSigningKey(signingKey), jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}))
	if err != nil || !decoded.Valid {
		return botSessionClaims{}, &botSessionFailure{Status: fiber.StatusUnauthorized, Message: i18n.T("account.api.token_invalid")}
	}
	claims, ok := decoded.Claims.(jwt.MapClaims)
	if !ok {
		return botSessionClaims{}, &botSessionFailure{Status: fiber.StatusUnauthorized, Message: i18n.T("account.api.claims_invalid")}
	}
	botID, _ := claims["bot_id"].(string)
	buildID, _ := claims["bid"].(string)
	clientVersion, _ := claims["cv"].(string)
	return botSessionClaims{botID: botID, buildID: buildID, clientVersion: clientVersion}, nil
}

func botSessionSigningKey(signingKey []byte) jwt.Keyfunc {
	return func(token *jwt.Token) (any, error) {
		if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, errors.New("unexpected signing method")
		}
		return signingKey, nil
	}
}

func validateStoredBotSession(ctx context.Context, redisClient *redis.Client, botID, sessionToken string) *botSessionFailure {
	finish := commandtrace.MeasureOperation(ctx, "session.store_lookup")
	defer finish()
	stored, err := redisClient.Get(ctx, fmt.Sprintf(RedisKeyBotSession, botID)).Result()
	if errors.Is(err, redis.Nil) {
		return &botSessionFailure{Status: fiber.StatusUnauthorized, Message: i18n.T("account.api.session_missing")}
	}
	if err != nil {
		return &botSessionFailure{Status: fiber.StatusInternalServerError, Message: ErrInternalServer}
	}
	if stored != sessionToken {
		return &botSessionFailure{Status: fiber.StatusUnauthorized, Message: i18n.T("account.api.token_mismatch")}
	}
	return nil
}

// VerifyBotSessionTestBypass returns a no-op middleware that skips session
// validation. Use ONLY in test code where no Redis connection is available.
func VerifyBotSessionTestBypass() fiber.Handler {
	return func(c fiber.Ctx) error {
		finish := commandtrace.MeasurePhase(c.Context(), "session_auth")
		finish()
		return c.Next()
	}
}
