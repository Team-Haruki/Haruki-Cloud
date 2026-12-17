package server

import (
	"haruki-cloud/api"
	harukiConfig "haruki-cloud/config"
)

// newInternalAuth builds the internal API authorization from the loaded
// config: backend.accept_authorization (or harukibot_db.internal_api_token),
// backend.accept_user_agent and backend.allow_insecure_internal_api. Config
// is loaded once at startup, so one value serves every internal route and
// Cloud's own calls between its roles.
func newInternalAuth() api.InternalAuth {
	return api.NewInternalAuth(api.InternalAuthConfig{
		AcceptAuthorization: harukiConfig.Cfg.Backend.AcceptAuthorization,
		InternalAPIToken:    harukiConfig.Cfg.HarukiBotDB.InternalAPIToken,
		AcceptUserAgent:     harukiConfig.Cfg.Backend.AcceptUserAgent,
		AllowInsecure:       harukiConfig.Cfg.Backend.AllowInsecureInternalAPI,
	})
}
