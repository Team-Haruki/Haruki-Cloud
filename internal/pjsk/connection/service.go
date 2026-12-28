// Package connection runs the chat side of Toolbox connections: how a user of
// one of the chatapp platforms proves that a chat identity is theirs, confirms
// old grants, and disconnects.
//
// The Toolbox owns connections and decides every private read. Cloud adds what
// only it knows: which registered app the request comes from
// (chatapp.VerifiedApp). A request that does not prove its app is refused here in
// every app check mode, because a claim would bind the wrong identity.
package connection

import (
	"context"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"haruki-cloud/internal/core/chatapp"
	"haruki-cloud/internal/core/upstreamerr"
	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/pjsk/accountdata"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/utils/logger"
	"haruki-cloud/utils/usererror"
)

// Toolbox is the Toolbox client as this package uses it.
type Toolbox interface {
	ClaimConnectionLink(ctx context.Context, claim sekaiapi.ConnectionLinkClaim) (*sekaiapi.ConnectionLinkClaimed, error)
	ConfirmLegacyGrants(ctx context.Context, platform, platformUserID string, app sekaiapi.ConnectionApp) (sekaiapi.LegacyGrantConfirmation, error)
	ListConnections(ctx context.Context, platform, platformUserID string) ([]sekaiapi.ToolboxConnection, error)
	Disconnect(ctx context.Context, platform, platformUserID, id string) error
}

// Accounts are the Cloud bindings of an identity.
type Accounts interface {
	List(ctx context.Context, platform, platformUserID string) ([]accountdata.BindingListItem, error)
	ImportConfirmed(ctx context.Context, platform, platformUserID string) (accountdata.ImportResult, error)
}

// Requester is who sent the command, and where.
type Requester struct {
	Platform string
	UserID   string
	InGroup  bool
}

// key names the requester across platforms: a Telegram user and a Discord user
// may have the same number.
func (r Requester) key() string { return r.Platform + ":" + r.UserID }

// Service runs the connection commands. A nil Service means connections are
// off: its automatic parts do nothing.
type Service struct {
	toolbox  Toolbox
	accounts Accounts
	limiter  ReminderLimiter
	// The maps are keyed by Requester.key.
	//
	// linked holds the identities that claimed a short code and wait for their
	// accounts, with the time until which the claim can be confirmed.
	linked *expiringMap[time.Time]
	// shown holds the list a user chooses from by number. The Toolbox orders
	// connections by time, so the same number can mean another one a minute
	// later.
	shown *expiringMap[[]sekaiapi.ToolboxConnection]
}

// New returns the service. limiter may be nil: then no reminders are sent.
func New(toolbox Toolbox, accounts Accounts, limiter ReminderLimiter) *Service {
	return &Service{
		toolbox: toolbox, accounts: accounts, limiter: limiter,
		linked: newExpiringMap[time.Time](linkedTTL),
		shown:  newExpiringMap[[]sekaiapi.ToolboxConnection](shownTTL),
	}
}

const (
	// A short code has 8 characters today. The Toolbox decides; the range only
	// keeps other text from being sent there.
	minCodeLength = 6
	maxCodeLength = 16
	// maxAppNameBytes is the Toolbox's limit for a display name.
	maxAppNameBytes = 128
	// shownTTL is how long the numbers of a list can be used.
	shownTTL = 10 * time.Minute
)

// Link answers /关联. With a short code it claims the link request; without
// arguments it confirms old grants and binds confirmed accounts. Anything else
// changes nothing.
func (s *Service) Link(ctx context.Context, requester Requester, args string) (i18n.Message, error) {
	args = strings.TrimSpace(args)
	if !chatapp.Is(requester.Platform) {
		return i18n.M("connection.link.qq_use_web"), nil
	}
	app, err := verifiedApp(ctx)
	if err != nil {
		return i18n.Message{}, err
	}
	if args == "" {
		return s.syncIdentity(ctx, requester, app)
	}
	if !looksLikeCode(args) {
		return i18n.Message{}, usererror.Invalid(i18n.M("connection.link.code_invalid"))
	}
	claimed, err := s.toolbox.ClaimConnectionLink(ctx, sekaiapi.ConnectionLinkClaim{
		Code:           args,
		Platform:       requester.Platform,
		PlatformUserID: requester.UserID,
		ConnectionApp:  app,
		InGroup:        requester.InGroup,
	})
	if err != nil {
		return i18n.Message{}, userError(err)
	}
	s.linked.put(requester.key(), s.linked.now().Add(time.Duration(claimed.ExpiresIn)*time.Second))
	return i18n.M("connection.link.confirm_number", i18n.Data{
		"Number":  claimed.ConfirmNumber,
		"Minutes": max(1, claimed.ExpiresIn/60),
	}), nil
}

// syncIdentity is /关联 without a code.
func (s *Service) syncIdentity(ctx context.Context, requester Requester, app sekaiapi.ConnectionApp) (i18n.Message, error) {
	var grants sekaiapi.LegacyGrantConfirmation
	if requester.Platform == chatapp.QQBot {
		// No other platform had grants before connections.
		var err error
		if grants, err = s.toolbox.ConfirmLegacyGrants(ctx, requester.Platform, requester.UserID, app); err != nil {
			return i18n.Message{}, userError(err)
		}
	}
	imported, err := s.accounts.ImportConfirmed(ctx, requester.Platform, requester.UserID)
	if nothingToBind(err) {
		imported, err = accountdata.ImportResult{}, nil
	}
	if err != nil && grants.Confirmed == 0 {
		return i18n.Message{}, userError(err)
	}

	var lines []i18n.Message
	switch {
	case grants.Confirmed > 0:
		lines = append(lines, i18n.M("connection.link.legacy_confirmed", i18n.Data{"Count": grants.Confirmed}))
	case grants.Total > 0 && imported.Added == 0:
		lines = append(lines, i18n.M("connection.link.legacy_already_confirmed"))
	}
	if err != nil {
		logger.WarnContext(ctx, "accounts could not be bound after old grants were confirmed",
			"error", usererror.RedactForLog(usererror.LogText(err), usererror.DefaultLogMessageLimit))
		lines = append(lines, i18n.M("connection.link.import_failed"))
	}
	if imported.Added > 0 {
		s.linked.remove(requester.key())
		lines = append(lines, i18n.M("connection.link.imported", i18n.Data{"Count": imported.Added}))
	}
	if imported.Truncated {
		lines = append(lines, i18n.M("connection.link.import_truncated"))
	}
	if imported.Banned > 0 {
		lines = append(lines, i18n.M("connection.link.import_banned", i18n.Data{"Count": imported.Banned}))
	}
	if len(lines) > 0 {
		return i18n.M("connection.link.result", i18n.Data{"Lines": lines}), nil
	}
	if imported.Eligible > 0 {
		return i18n.M("connection.link.nothing_new"), nil
	}
	return i18n.M("connection.link.how_to", i18n.Data{"Platform": i18n.PlatformLabel(requester.Platform)}), nil
}

// Unlink answers /取消关联. number picks one of several connections from the list
// last shown to the user in a direct message.
func (s *Service) Unlink(ctx context.Context, requester Requester, number string) (i18n.Message, error) {
	if !chatapp.Is(requester.Platform) {
		return i18n.M("connection.unlink.qq_use_web"), nil
	}
	if _, err := verifiedApp(ctx); err != nil {
		return i18n.Message{}, err
	}
	index := 0
	if number = strings.TrimSpace(number); number != "" {
		parsed, err := strconv.Atoi(number)
		if err != nil || parsed < 1 {
			return i18n.Message{}, usererror.BadParam(number, i18n.M("connection.unlink.number_format"))
		}
		index = parsed
	}
	if index > 0 {
		shown, ok := s.shown.get(requester.key())
		switch {
		case !ok:
			return i18n.M("connection.unlink.list_expired", i18n.Data{"Minutes": int(shownTTL / time.Minute)}), nil
		case index > len(shown):
			return i18n.Message{}, usererror.OutOfRange(i18n.M("connection.param_name.number"), 1, len(shown))
		}
		return s.disconnect(ctx, requester, shown[index-1])
	}
	connections, err := s.toolbox.ListConnections(ctx, requester.Platform, requester.UserID)
	if err != nil {
		return i18n.Message{}, userError(err)
	}
	switch {
	case len(connections) == 0:
		return i18n.M("connection.unlink.none"), nil
	case len(connections) > 1:
		if requester.InGroup {
			// The list names who gave access.
			return i18n.M("connection.unlink.choose_in_private"), nil
		}
		s.shown.put(requester.key(), connections)
		return connectionList(connections), nil
	}
	return s.disconnect(ctx, requester, connections[0])
}

func (s *Service) disconnect(ctx context.Context, requester Requester, chosen sekaiapi.ToolboxConnection) (i18n.Message, error) {
	if err := s.toolbox.Disconnect(ctx, requester.Platform, requester.UserID, chosen.ID); err != nil {
		if upstreamerr.Is(err, upstreamerr.KindConnectionNotFound) {
			s.shown.remove(requester.key())
		}
		return i18n.Message{}, userError(err)
	}
	if requester.InGroup {
		return i18n.M("connection.unlink.done"), nil
	}
	return i18n.M("connection.unlink.done_owner", i18n.Data{"Owner": ownerName(chosen)}), nil
}

func connectionList(connections []sekaiapi.ToolboxConnection) i18n.Message {
	lines := make([]i18n.Message, 0, len(connections))
	for i, connection := range connections {
		data := i18n.Data{"Number": i + 1, "Owner": ownerName(connection), "Count": connection.AccountCount}
		if connection.NeedsConfirm {
			lines = append(lines, i18n.M("connection.unlink.list_line_legacy", data))
			continue
		}
		lines = append(lines, i18n.M("connection.unlink.list_line", data))
	}
	return i18n.M("connection.unlink.list", i18n.Data{"Lines": lines})
}

// ownerName is the masked Toolbox name on one short line.
func ownerName(connection sekaiapi.ToolboxConnection) any {
	name := strings.Join(strings.Fields(connection.OwnerName), " ")
	if name == "" {
		return i18n.M("connection.unlink.owner_unknown")
	}
	return truncate(name, 48)
}

// verifiedApp describes the registered app of the request. Without one the
// identity in the request is only a claim, whatever the app check mode is.
func verifiedApp(ctx context.Context) (sekaiapi.ConnectionApp, error) {
	app, ok := chatapp.VerifiedApp(ctx)
	if !ok {
		return sekaiapi.ConnectionApp{}, usererror.Forbidden(i18n.M("account.api.bot_app_unregistered"))
	}
	name := strings.TrimSpace(app.Name)
	if name == "" {
		// The website shows this name before the user agrees, and has nothing
		// else that tells one bot from another.
		name = "AppID " + app.ID
	}
	return sekaiapi.ConnectionApp{
		BotID:         app.BotID,
		DisplayName:   truncate(name, maxAppNameBytes),
		IdentityGroup: app.Platform + ":" + app.ID,
	}, nil
}

// looksLikeCode reports whether text can be a short code: ASCII letters and
// digits, optionally grouped with spaces or hyphens.
func looksLikeCode(text string) bool {
	length := 0
	for _, r := range text {
		switch {
		case r == ' ' || r == '-':
		case r >= '0' && r <= '9', r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
			length++
		default:
			return false
		}
	}
	return length >= minCodeLength && length <= maxCodeLength
}

// truncate cuts text to at most limit bytes without splitting a character.
func truncate(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit]
}

// userError classifies a Toolbox failure; typed errors pass.
func userError(err error) error {
	if _, ok := usererror.As(err); ok {
		return err
	}
	if typed := upstreamerr.UserError(err); typed != nil {
		return typed
	}
	return usererror.Unavailable(i18n.FeatureToolbox, err)
}
