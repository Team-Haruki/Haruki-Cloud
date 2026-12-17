package auth

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"testing"

	"github.com/gofiber/fiber/v3"
	noiseMP "github.com/shamaton/msgpack/v3"
)

type recordingBotRowCache struct {
	mu      sync.Mutex
	changed []int
}

func (c *recordingBotRowCache) BotChanged(botID int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.changed = append(c.changed, botID)
}

func (c *recordingBotRowCache) snapshot() []int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.changed)
}

// Login tells the owner guard cache about the bot row it read: a valid login
// (the row may have been re-provisioned) and an unknown bot (the row is gone)
// both drop the cached owner; a wrong credential does not.
func TestAuthenticateBotTellsBotRowCache(t *testing.T) {
	env := newAuthV3TestEnv(t)
	rows := &recordingBotRowCache{}
	env.svc.WithBotRowCache(rows)
	h := NewUserHandler(env.svc)
	ctx := context.Background()

	if _, authErr := h.authenticateBot(ctx, env.botID, env.botStr, env.credJWT); authErr != nil {
		t.Fatalf("valid login rejected: %+v", authErr)
	}
	wrong := signTestCredential(t, env.botStr, "not-the-credential")
	if _, authErr := h.authenticateBot(ctx, env.botID, env.botStr, wrong); authErr == nil {
		t.Fatal("wrong credential accepted")
	}
	const missing = 30049999
	if _, authErr := h.authenticateBot(ctx, missing, fmt.Sprint(missing), env.credJWT); authErr == nil {
		t.Fatal("unknown bot accepted")
	}
	if got, want := rows.snapshot(), []int{env.botID, missing}; !slices.Equal(got, want) {
		t.Fatalf("BotChanged calls = %v, want %v", got, want)
	}
}

// verify-session drops the cached owner of a bot whose row is gone.
func TestVerifySessionTellsBotRowCacheAboutDeletedBot(t *testing.T) {
	env := newAuthV3TestEnv(t)
	rows := &recordingBotRowCache{}
	env.internal.WithBotRowCache(rows)
	status, body := env.send(t, env.current, "", env.basePayload(t))
	if status != fiber.StatusOK {
		t.Fatalf("login: status %d body %q", status, body)
	}
	var login AuthResponseV3
	if err := noiseMP.Unmarshal(body, &login); err != nil {
		t.Fatalf("decode login: %v", err)
	}
	verify := fmt.Sprintf(`{"bot_id":"%s","session_token":"%s"}`, env.botStr, login.SessionToken)
	if got := env.verifySession(t, verify, http.StatusOK); !got.Valid {
		t.Fatalf("live bot refused: %+v", got)
	}
	if got := rows.snapshot(); len(got) != 0 {
		t.Fatalf("BotChanged on a live bot: %v", got)
	}
	if _, err := env.client.User.Delete().Exec(context.Background()); err != nil {
		t.Fatalf("delete bot: %v", err)
	}
	if got := env.verifySession(t, verify, http.StatusOK); got.Valid {
		t.Fatalf("deleted bot still valid: %+v", got)
	}
	if got := rows.snapshot(); !slices.Equal(got, []int{env.botID}) {
		t.Fatalf("BotChanged calls = %v, want [%d]", got, env.botID)
	}
}
