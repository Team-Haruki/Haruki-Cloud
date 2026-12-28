package handler

import (
	"strings"

	"haruki-cloud/internal/core/chatapp"
	"haruki-cloud/internal/core/upstreamerr"
	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/pjsk/accountdata"
	"haruki-cloud/utils/usererror"
)

// withPlatformWording returns err with a reply that fits the requester's
// platform. The Toolbox replies ask the user to bind their QQ number, which
// users of the chatapp platforms do not have: an official bot's QID has to be
// granted access, and a Discord or Telegram user connects with a short code.
// Once connections are open to all (connectionsOpen), an official bot uses short
// codes too, and an ordinary QQ user is sent to the page that replaces binding.
// The code and the logged cause stay the same; every other error is returned
// unchanged.
func withPlatformWording(platform string, connectionsOpen bool, err error) error {
	if err == nil {
		return nil
	}
	platform = strings.TrimSpace(platform)
	if connectionsOpen {
		platform = strings.ToLower(platform)
	}
	var wording func(string, i18n.Message) (i18n.Message, bool)
	switch {
	case platform == chatapp.QQBot && !connectionsOpen:
		wording = qqBotWording
	case chatapp.Is(platform):
		wording = shortCodeWording
	case connectionsOpen && platform == accountdata.PlatformQQ:
		wording = qqNumberWording
	default:
		return err
	}
	typed := upstreamerr.UserError(err)
	if typed == nil {
		return err
	}
	message, ok := wording(platform, typed.Message)
	if !ok {
		return err
	}
	return usererror.Wrap(typed.Code, message, typed.Cause)
}

// qqBotWording is the official-bot form of a reply that mentions the QQ
// number, for the time before short codes; ok is false when message has none.
func qqBotWording(platform string, message i18n.Message) (i18n.Message, bool) {
	account, data, link := message.Data["Account"], message.Data["Data"], message.Data["ToolboxLink"]
	switch message.ID {
	case "binding.data.not_found":
		return i18n.M("binding.data.not_found_qqbot", i18n.Data{"Data": data, "ToolboxLink": link}), true
	case "binding.data.not_found_account":
		return i18n.M("binding.data.not_found_account_qqbot", i18n.Data{"Account": account, "Data": data, "ToolboxLink": link}), true
	case "binding.toolbox.access_denied":
		return i18n.M("binding.toolbox.access_denied_qqbot", i18n.Data{"Data": data, "ToolboxLink": link}), true
	case "binding.toolbox.access_denied_account":
		return i18n.M("binding.toolbox.access_denied_account_qqbot", i18n.Data{"Account": account, "Data": data, "ToolboxLink": link}), true
	case "upstream.toolbox.access_denied":
		return i18n.M("upstream.toolbox.access_denied_qqbot"), true
	case "upstream.toolbox.connection_required":
		return i18n.M("upstream.toolbox.connection_required_code", i18n.Data{"Platform": i18n.PlatformLabel(platform)}), true
	}
	return i18n.Message{}, false
}

// shortCodeWording is the form for a platform whose users connect with a short
// code.
func shortCodeWording(platform string, message i18n.Message) (i18n.Message, bool) {
	account, data, link := message.Data["Account"], message.Data["Data"], message.Data["ToolboxLink"]
	label := i18n.PlatformLabel(platform)
	switch message.ID {
	case "binding.data.not_found":
		return i18n.M("binding.data.not_found_code", i18n.Data{"Data": data, "Platform": label, "ToolboxLink": link}), true
	case "binding.data.not_found_account":
		return i18n.M("binding.data.not_found_account_code", i18n.Data{"Account": account, "Data": data, "Platform": label, "ToolboxLink": link}), true
	case "binding.toolbox.access_denied":
		return i18n.M("binding.toolbox.access_denied_code", i18n.Data{"Data": data, "Platform": label, "ToolboxLink": link}), true
	case "binding.toolbox.access_denied_account":
		return i18n.M("binding.toolbox.access_denied_account_code", i18n.Data{"Account": account, "Data": data, "Platform": label, "ToolboxLink": link}), true
	case "upstream.toolbox.access_denied", "upstream.toolbox.connection_required":
		return i18n.M("upstream.toolbox.connection_required_code", i18n.Data{"Platform": label}), true
	}
	return i18n.Message{}, false
}

// qqNumberWording is the form for ordinary QQ users once connections are open to
// all: the page to bind a QQ number is gone, the number is added to the
// connections instead.
func qqNumberWording(_ string, message i18n.Message) (i18n.Message, bool) {
	switch message.ID {
	case "binding.data.not_found":
		return i18n.M("binding.data.not_found_connect", message.Data), true
	case "binding.data.not_found_account":
		return i18n.M("binding.data.not_found_account_connect", message.Data), true
	case "binding.toolbox.access_denied":
		return i18n.M("binding.toolbox.access_denied_connect", message.Data), true
	case "binding.toolbox.access_denied_account":
		return i18n.M("binding.toolbox.access_denied_account_connect", message.Data), true
	case "upstream.toolbox.access_denied":
		return i18n.M("upstream.toolbox.connection_required"), true
	}
	return i18n.Message{}, false
}
