package pjsk

import "haruki-cloud/internal/onebot11"

// BotCommandRequest is the unified POST body for per-feature bot endpoints.
// All fields that were previously split across query params and request headers
// are now carried in a single JSON (transitioning to MsgPack) body.
type BotCommandRequest struct {
	Platform        string           `json:"platform" msgpack:"platform"`
	PlatformUserID  string           `json:"platform_user_id" msgpack:"platform_user_id"`
	PlatformGroupID string           `json:"platform_group_id,omitempty" msgpack:"platform_group_id,omitempty"`
	SelfID          string           `json:"self_id,omitempty" msgpack:"self_id,omitempty"`
	Server          string           `json:"server,omitempty" msgpack:"server,omitempty"`
	NotifyEmpty     bool             `json:"notify_empty,omitempty" msgpack:"notify_empty,omitempty"`
	MatchedCommand  string           `json:"matched_command" msgpack:"matched_command"`
	Message         onebot11.Message `json:"message" msgpack:"message"`
	// EnableParamEcho allows clients to opt in to receiving the concrete
	// parameter text in error replies (invalid or failed commands). The
	// default is false: such replies then show no user input (the query,
	// argument values, typed names or aliases); see AGENTS.md §12.
	EnableParamEcho bool `json:"enableParamEcho,omitempty" msgpack:"enableParamEcho,omitempty"`
	// EventTime is the platform-side event timestamp (OneBot `time`, unix
	// seconds). Every bot observing the same group message reports the same
	// value, while a user re-sending the same command produces a new one, so it
	// discriminates duplicate delivery from a genuine repeat. Optional: 0 keeps
	// the legacy short content-dedup window.
	EventTime int64 `json:"event_time,omitempty" msgpack:"event_time,omitempty"`
	// EventID optionally carries a platform-shared message identifier (e.g. the
	// QQ group message_seq). Reserved for exact event identity; not yet used in
	// dedup decisions.
	EventID string `json:"event_id,omitempty" msgpack:"event_id,omitempty"`
	// RenderRegion says where the operator of the bot wants pictures drawn:
	// "cn", "overseas" or "auto" (also for an absent or unknown value). It is
	// a wish (see internal/pjsk/drawsite) and not part of the dedup decisions:
	// bots in one group may differ, and the one that executes decides.
	RenderRegion string `json:"render_region,omitempty" msgpack:"render_region,omitempty"`
	// Timestamp (unix seconds) and Nonce provide replay protection for the
	// Noise-encrypted channel: the server validates the timestamp window and
	// rejects a reused Nonce. Both are required unless
	// bot.allow_requests_without_nonce is enabled. Nonce must be a fresh
	// random value (>=16 bytes, hex/base64) per request.
	Timestamp int64  `json:"timestamp,omitempty" msgpack:"timestamp,omitempty"`
	Nonce     string `json:"nonce,omitempty" msgpack:"nonce,omitempty"`
	// SessionToken is the AuthV3 session token. It travels inside the Noise
	// ciphertext instead of the X-Haruki-Bot-Session-Token header so it is
	// never visible to intermediaries; the server validates it after
	// decryption. Every POST under /pjsk must carry it at the top level.
	SessionToken string `json:"session_token,omitempty" msgpack:"session_token,omitempty"`
}

// BotCommandErrorResponse is returned when a bot endpoint cannot process the request.
type BotCommandErrorResponse struct {
	Error          string `json:"error" msgpack:"error"`
	Mode           string `json:"mode,omitempty" msgpack:"mode,omitempty"`
	ExpectedModule string `json:"expected_module,omitempty" msgpack:"expected_module,omitempty"`
	ExpectedMode   string `json:"expected_mode,omitempty" msgpack:"expected_mode,omitempty"`
	ExpectedPath   string `json:"expected_path,omitempty" msgpack:"expected_path,omitempty"`
	MatchedCommand string `json:"matched_command,omitempty" msgpack:"matched_command,omitempty"`
}

// ManifestEntry describes one feature endpoint served by the Bot API.
// The Bot client downloads the full manifest at startup and uses it to
// pre-match user commands to the correct endpoint path without a server round-trip.
type ManifestEntry struct {
	// CommandPrefixes is the list of text prefixes (or patterns) that trigger this endpoint,
	// e.g. ["/查卡", "/card", "/cards"].
	CommandPrefixes []string `json:"command_prefixes" msgpack:"command_prefixes"`

	// CommandPriority controls matching order; higher value is matched first.
	CommandPriority int `json:"command_priority" msgpack:"command_priority"`

	// CommandMode is the accepted HTTP method, e.g. "GET".
	CommandMode string `json:"command_mode" msgpack:"command_mode"`

	// CommandModule is the top-level game module, e.g. "pjsk", "chunithm".
	CommandModule string `json:"command_module" msgpack:"command_module"`

	// CommandPath is the path relative to the module base (no leading slash),
	// e.g. "card/detail". Full URL: /api/v2/bot/{botId}/{module}/{path}.
	CommandPath string `json:"command_path" msgpack:"command_path"`

	// CommandAdditionalParams is an optional list of extra query parameter names
	// the endpoint accepts beyond the standard command payload protocol.
	CommandAdditionalParams []string `json:"command_additional_params,omitempty" msgpack:"command_additional_params,omitempty"`

	// ClientPolicyScope is an optional client-side policy key for feature-level
	// blacklists/whitelists. Commands still belong to CommandModule for routing.
	ClientPolicyScope string `json:"client_policy_scope,omitempty" msgpack:"client_policy_scope,omitempty"`

	// MenuName, MenuCommand and MenuDescription are set together, for commands
	// shown in the menus of Discord and Telegram. MenuName is the Latin name for
	// Telegram, unique in the manifest and never a trigger: the client replaces
	// it with MenuCommand, one of CommandPrefixes. MenuCommand without the slash
	// is the name on Discord.
	MenuName        string `json:"menu_name,omitempty" msgpack:"menu_name,omitempty"`
	MenuCommand     string `json:"menu_command,omitempty" msgpack:"menu_command,omitempty"`
	MenuDescription string `json:"menu_description,omitempty" msgpack:"menu_description,omitempty"`

	// PrivateReply marks a command whose reply is only for the requester. Where
	// a platform cannot do that in a group, the client asks the user to send the
	// command in a private chat.
	PrivateReply bool `json:"private_reply,omitempty" msgpack:"private_reply,omitempty"`
}

// ManifestResponse is returned by GET /api/v2/bot/:botId/command/manifests.
type ManifestResponse struct {
	Entries                   []ManifestEntry `json:"entries" msgpack:"entries"`
	CurrentHarukiCloudVersion string          `json:"currentHarukiCloudVersion" msgpack:"currentHarukiCloudVersion"`
	LatestHarukiClientVersion string          `json:"latestHarukiClientVersion" msgpack:"latestHarukiClientVersion"`
	Profile                   string          `json:"profile" msgpack:"profile"`
}
