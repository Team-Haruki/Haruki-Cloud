package sekai

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"haruki-cloud/internal/core/chatapp"
	"haruki-cloud/internal/core/upstreamerr"
	"haruki-cloud/internal/observability/commandtrace"

	"github.com/go-resty/resty/v2"
	json "haruki-cloud/internal/jsonutil"
)

// Connections are how a Toolbox user lets a chat identity read selected game
// accounts. The Toolbox owns them and decides every read; Cloud only proves
// which identity is talking and passes on what the user asks for.

// ConnectionLinkClaim asks the Toolbox to hand the link request behind a
// short code to a chat identity.
type ConnectionLinkClaim struct {
	Code           string `json:"code"`
	Platform       string `json:"platform"`
	PlatformUserID string `json:"platform_user_id"`
	ConnectionApp
	InGroup bool `json:"in_group"`
}

// ConnectionLinkClaimed is a claimed link request. The user types
// ConfirmNumber into the web page to finish it.
type ConnectionLinkClaimed struct {
	ConfirmNumber string `json:"confirm_number"`
	ExpiresIn     int    `json:"expires_in"`
}

// ConnectionApp describes the app an identity belongs to, kept with what the
// identity confirms.
type ConnectionApp struct {
	BotID string `json:"bot_id"`
	// DisplayName is the registered name of the bot, not one the message
	// carries.
	DisplayName string `json:"display_name"`
	// IdentityGroup is "<platform>:<app ID>", shared by all identities of one
	// app; the Toolbox revokes by it when the app changes hands.
	IdentityGroup string `json:"identity_group"`
}

// LegacyGrantConfirmation counts the Toolbox users whose old grants an
// identity confirmed: Confirmed by this request, Total altogether.
type LegacyGrantConfirmation struct {
	Confirmed int `json:"confirmed"`
	Total     int `json:"total"`
}

// ToolboxConnection is one connection (or old grant) of a chat identity.
type ToolboxConnection struct {
	ID string `json:"id"`
	// OwnerName is the Toolbox name of the user who made it, masked by the
	// Toolbox.
	OwnerName    string `json:"owner_name"`
	AccountCount int    `json:"account_count"`
	Source       string `json:"source"`
	// NeedsConfirm marks an old grant the identity has not confirmed.
	NeedsConfirm bool `json:"needs_confirm"`
}

// ClaimConnectionLink claims a link request for the identity in claim. The
// Toolbox answers a repeated claim by the same identity with the same number,
// so the client's retries are safe.
func (c *HarukiToolboxClient) ClaimConnectionLink(ctx context.Context, claim ConnectionLinkClaim) (*ConnectionLinkClaimed, error) {
	var claimed ConnectionLinkClaimed
	if err := c.connectionCall(ctx, http.MethodPost, "/api/private/connection-links/claim", claim.Platform, claim.PlatformUserID, claim, &claimed); err != nil {
		return nil, err
	}
	if strings.TrimSpace(claimed.ConfirmNumber) == "" {
		return nil, upstreamerr.Tag(upstreamerr.ServiceToolbox, upstreamerr.KindBadResponse, "toolbox: link claim without a confirm number", nil)
	}
	return &claimed, nil
}

// ConfirmLegacyGrants confirms the old grants of an official-bot user.
// Repeating it changes nothing.
func (c *HarukiToolboxClient) ConfirmLegacyGrants(ctx context.Context, platform, platformUserID string, app ConnectionApp) (LegacyGrantConfirmation, error) {
	request := struct {
		Platform       string `json:"platform"`
		PlatformUserID string `json:"platform_user_id"`
		ConnectionApp
	}{platform, platformUserID, app}
	var confirmation LegacyGrantConfirmation
	err := c.connectionCall(ctx, http.MethodPost, "/api/private/connections/confirm-legacy", platform, platformUserID, request, &confirmation)
	return confirmation, err
}

// ListConnections returns the connections and old grants of an identity, the
// most recently confirmed first and unconfirmed old grants last.
func (c *HarukiToolboxClient) ListConnections(ctx context.Context, platform, platformUserID string) ([]ToolboxConnection, error) {
	var answer struct {
		Items []ToolboxConnection `json:"items"`
	}
	if err := c.connectionCall(ctx, http.MethodGet, "/api/private/connections", platform, platformUserID, nil, &answer); err != nil {
		return nil, err
	}
	return answer.Items, nil
}

// Disconnect revokes one connection of an identity by the ID ListConnections
// gave. Success means the connection is gone, also when it was gone before. An
// old grant that was confirmed meanwhile has a new ID and gives
// upstreamerr.KindConnectionNotFound.
func (c *HarukiToolboxClient) Disconnect(ctx context.Context, platform, platformUserID, id string) error {
	request := struct {
		Platform       string `json:"platform"`
		PlatformUserID string `json:"platform_user_id"`
		ID             string `json:"id"`
	}{platform, platformUserID, id}
	return c.connectionCall(ctx, http.MethodPost, "/api/private/connections/disconnect", platform, platformUserID, request, nil)
}

// ConnectionsEnabled reports whether the connection commands and the replies
// that point at them are open (toolbox.connections_enabled).
func (c *HarukiToolboxClient) ConnectionsEnabled() bool {
	return c != nil && c.config != nil && c.config.ConnectionsEnabled
}

// ConnectionsOpenToAll reports whether every user can use connections
// (toolbox.connections_open_to_all), not only those of a trial.
func (c *HarukiToolboxClient) ConnectionsOpenToAll() bool {
	return c.ConnectionsEnabled() && c.config.ConnectionsOpenToAll
}

// refusalOf is the typed error of a 403 body with a structured code, or nil
// when the message has to decide: without a code, and while connections are
// off here, because the codes lead to replies that need them.
func (c *HarukiToolboxClient) refusalOf(body []byte) error {
	if !c.ConnectionsEnabled() {
		return nil
	}
	switch kind := upstreamerr.MatchCode(upstreamerr.ServiceToolbox, parseErrorCode(body)); kind {
	case upstreamerr.KindOwnerBanned:
		return ErrAccountOwnerBanned
	case upstreamerr.KindConnectionRequired, upstreamerr.KindGrantNeedsConfirm,
		upstreamerr.KindAccountNotSelected, upstreamerr.KindDataTypeNotSelected:
		return &toolboxRefusal{kind: kind}
	default:
		return nil
	}
}

const (
	// legacyGrantHeader marks a private read allowed only by an old grant to an
	// official-bot user that the user has not confirmed.
	legacyGrantHeader = "X-Haruki-Grant"
	legacyGrantValue  = "legacy"
	// legacyGrantUntilHeader is when such grants stop (RFC 3339), sent once that
	// is decided.
	legacyGrantUntilHeader = "X-Haruki-Grant-Until"
)

// LegacyGrantWatch records whether a request read private data through an old,
// unconfirmed grant of one identity. It is safe for concurrent use.
type LegacyGrantWatch struct {
	platform, userID string

	mu    sync.Mutex
	used  bool
	until time.Time
}

type legacyGrantWatchKey struct{}

// WithLegacyGrantWatch returns ctx with a watch for reads made as (platform,
// platformUserID). Reads as anyone else, for example a mentioned user, are not
// recorded.
func WithLegacyGrantWatch(ctx context.Context, platform, platformUserID string) (context.Context, *LegacyGrantWatch) {
	watch := &LegacyGrantWatch{platform: platform, userID: platformUserID}
	return context.WithValue(ctx, legacyGrantWatchKey{}, watch), watch
}

// Used reports whether an old grant was used, and when such grants stop (zero
// while that is not decided).
func (w *LegacyGrantWatch) Used() (until time.Time, used bool) {
	if w == nil {
		return time.Time{}, false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.until, w.used
}

// noteLegacyGrant records an old grant announced by a 200 or 304 answer.
func noteLegacyGrant(ctx context.Context, header http.Header, platform, platformUserID string) {
	if ctx == nil || !strings.EqualFold(header.Get(legacyGrantHeader), legacyGrantValue) {
		return
	}
	watch, _ := ctx.Value(legacyGrantWatchKey{}).(*LegacyGrantWatch)
	if watch == nil || watch.platform != platform || watch.userID != platformUserID {
		return
	}
	until, err := time.Parse(time.RFC3339, header.Get(legacyGrantUntilHeader))
	watch.mu.Lock()
	defer watch.mu.Unlock()
	watch.used = true
	if err == nil {
		watch.until = until
	}
}

// connectionCall sends one connection request for an identity and decodes the
// updatedData of the answer into out (nil to ignore it). It refuses an identity
// outside the app of the request before anything leaves Cloud.
func (c *HarukiToolboxClient) connectionCall(ctx context.Context, method, path, platform, platformUserID string, body, out any) error {
	if err := chatapp.CheckIdentity(ctx, platform, platformUserID); err != nil {
		return err
	}
	request, err := c.internalRequest(ctx)
	if err != nil {
		return err
	}
	if body != nil {
		request.SetBody(body)
	} else {
		request.SetQueryParams(map[string]string{"platform": platform, "platform_user_id": platformUserID})
	}
	finishHTTP := commandtrace.MeasureOperation(ctx, toolboxHTTPStage)
	resp, err := request.Execute(method, strings.TrimRight(c.config.BaseURL, "/")+path)
	finishHTTP()
	if err != nil {
		if ctx != nil && ctx.Err() != nil {
			return requestContextError(upstreamerr.ServiceToolbox, ctx.Err())
		}
		return sanitizeNetworkError(upstreamerr.ServiceToolbox, "toolbox: connection request failed after retries", err)
	}
	if resp.StatusCode() < 200 || resp.StatusCode() >= 300 {
		return c.connectionStatusError(ctx, resp)
	}
	if out == nil {
		return nil
	}
	data, err := c.decompressContext(ctx, resp)
	if err != nil {
		return err
	}
	envelope := struct {
		UpdatedData any `json:"updatedData"`
	}{UpdatedData: out}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return upstreamerr.Tag(upstreamerr.ServiceToolbox, upstreamerr.KindBadResponse, "", fmt.Errorf("toolbox: failed to parse connection response: %w", err))
	}
	return nil
}

// connectionStatusError keeps the structured code. A 404 without one is a
// Toolbox that does not have the endpoint yet.
func (c *HarukiToolboxClient) connectionStatusError(ctx context.Context, resp *resty.Response) error {
	body := c.toolboxResponseBodyContext(ctx, resp)
	apiErr := &ToolboxAPIError{StatusCode: resp.StatusCode(), Message: parseMessage(body), Code: parseErrorCode(body)}
	if apiErr.StatusCode == http.StatusNotFound && apiErr.Code == "" {
		return upstreamerr.Tag(upstreamerr.ServiceToolbox, upstreamerr.KindIncompatible, "", apiErr)
	}
	return apiErr
}
