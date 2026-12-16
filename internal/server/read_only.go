package server

import harukiConfig "haruki-cloud/config"

// nodeReadOnly reports node.read_only, the single source of the read-only
// mode. Only the composition root reads it; every consumer receives the value
// by injection: renderapp.Config.ReadOnly (alias service, bot routes, birthday
// subscriptions), the services' SetReadOnly, botauth.BotAuthOptions.ReadOnly
// and realtime.Options.ReadOnly.
func nodeReadOnly() bool {
	return harukiConfig.Cfg.Node.ReadOnly
}
