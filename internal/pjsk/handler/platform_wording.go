package handler

import (
	"strings"

	"haruki-cloud/internal/core/chatapp"
	"haruki-cloud/internal/core/upstreamerr"
	"haruki-cloud/internal/i18n"
	"haruki-cloud/utils/usererror"
)

// withPlatformWording returns err with a reply that fits the requester's
// platform. The Toolbox replies ask the user to bind their QQ number, which
// users of the chatapp platforms do not have: an official bot's QID has to be
// granted access, and a Discord or Telegram user connects with a short code.
// The code and the logged cause stay the same; every other error is returned
// unchanged.
func withPlatformWording(platform string, err error) error {
	platform = strings.TrimSpace(platform)
	if err == nil || !chatapp.Is(platform) {
		return err
	}
	typed := upstreamerr.UserError(err)
	if typed == nil {
		return err
	}
	wording := shortCodeWording
	if platform == chatapp.QQBot {
		wording = qqBotWording
	}
	message, ok := wording(platform, typed.Message)
	if !ok {
		return err
	}
	return usererror.Wrap(typed.Code, message, typed.Cause)
}

// qqBotWording is the official-bot form of a reply that mentions the QQ
// number; ok is false when message has none.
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

// shortCodeWording is qqBotWording for a platform that never had anything but
// short codes.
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
