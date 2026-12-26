package handler

import (
	"strings"

	"haruki-cloud/internal/core/upstreamerr"
	"haruki-cloud/internal/i18n"
	"haruki-cloud/utils/usererror"
)

// platformQQBot is the platform of requests that reach users through
// Tencent's official bot API. Its users are known by a QID, not a QQ number.
const platformQQBot = "qqbot"

// withPlatformWording returns err with a reply that fits the requester's
// platform. The Toolbox replies ask the user to bind their QQ number, which
// does nothing for an official bot: there the QID has to be granted access.
// The code and the logged cause stay the same; every other error is returned
// unchanged.
func withPlatformWording(platform string, err error) error {
	if err == nil || strings.TrimSpace(platform) != platformQQBot {
		return err
	}
	typed := upstreamerr.UserError(err)
	if typed == nil {
		return err
	}
	message, ok := qqBotWording(typed.Message)
	if !ok {
		return err
	}
	return usererror.Wrap(typed.Code, message, typed.Cause)
}

// qqBotWording is the official-bot form of a reply that mentions the QQ
// number; ok is false when message has none.
func qqBotWording(message i18n.Message) (i18n.Message, bool) {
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
		return i18n.M("upstream.toolbox.connection_required_qqbot"), true
	}
	return i18n.Message{}, false
}
