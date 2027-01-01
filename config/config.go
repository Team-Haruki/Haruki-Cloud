package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"haruki-cloud/internal/core/dbpool"
	"haruki-cloud/internal/core/upstream"
	"haruki-cloud/internal/storage"
	"haruki-cloud/utils/logger"

	"gopkg.in/yaml.v3"
)

// Profile represents the deployment environment.
type Profile string

const (
	ProfileProduction Profile = "production"
	ProfileBeta       Profile = "beta"
	ProfileTemp       Profile = "temp"
	ProfileDev        Profile = "dev"
)

// ================= Log Levels =================

const (
	LogLevelDebug = "DEBUG"
	LogLevelInfo  = "INFO"
	LogLevelWarn  = "WARN"
)

// ParseProfile normalises a raw string into a known Profile.
// Empty string defaults to "dev".
func ParseProfile(raw string) (Profile, error) {
	switch strings.TrimSpace(strings.ToLower(raw)) {
	case "production", "prod":
		return ProfileProduction, nil
	case "beta", "test", "staging":
		return ProfileBeta, nil
	case "temp", "temporary":
		return ProfileTemp, nil
	case "dev", "development", "":
		return ProfileDev, nil
	default:
		return "", fmt.Errorf("unknown profile %q (must be production, beta, temp, or dev)", raw)
	}
}

func (p Profile) IsProduction() bool { return p == ProfileProduction }
func (p Profile) IsBeta() bool       { return p == ProfileBeta }
func (p Profile) IsTemp() bool       { return p == ProfileTemp }
func (p Profile) IsDev() bool        { return p == ProfileDev }

// envStr overrides dst with the value of the named env var if set and non-empty.
func envStr(name string, dst *string) {
	if v := os.Getenv(name); v != "" {
		*dst = v
	}
}

// envStrPtr sets *dst to the named env var whenever it is present, including
// an explicit empty value, so an unset variable keeps the YAML (or nil default)
// and an empty one can switch a non-empty default off.
func envStrPtr(name string, dst **string) {
	if v, ok := os.LookupEnv(name); ok {
		*dst = &v
	}
}

// envInt overrides dst with the integer value of the named env var if set and valid.
func envInt(name string, dst *int) {
	if v := os.Getenv(name); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			*dst = n
		}
	}
}

// envInt64 overrides dst with the 64-bit integer value of the named env var if set and valid.
func envInt64(name string, dst *int64) {
	if v := os.Getenv(name); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			*dst = n
		}
	}
}

// envSnapshotCache applies the <prefix>_MAX_BYTES / _MAX_ENTRIES / _IDLE_TTL
// overrides of one snapshot cache.
func envSnapshotCache(prefix string, dst *SnapshotCacheConfig) {
	envInt64(prefix+"_MAX_BYTES", &dst.MaxBytes)
	envInt(prefix+"_MAX_ENTRIES", &dst.MaxEntries)
	envDuration(prefix+"_IDLE_TTL", &dst.IdleTTL)
}

// envFloat overrides dst with the float value of the named env var if set and valid.
func envFloat(name string, dst *float64) {
	if v := os.Getenv(name); v != "" {
		if n, err := strconv.ParseFloat(v, 64); err == nil {
			*dst = n
		}
	}
}

// envBool overrides dst with the bool value of the named env var if set and valid ("true"/"1"/"false"/"0").
func envBool(name string, dst *bool) {
	if v := os.Getenv(name); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			*dst = b
		}
	}
}

// envDuration overrides dst with the duration value of the named env var if set and valid.
func envDuration(name string, dst *time.Duration) {
	if v := os.Getenv(name); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			*dst = d
		}
	}
}

// envDurationSlice parses a comma-separated list of durations; an explicit
// empty value sets an empty (non-nil) slice so a default list can be
// disabled from the environment.
func envDurationSlice(name string, dst *[]time.Duration) {
	v, ok := os.LookupEnv(name)
	if !ok {
		return
	}
	out := make([]time.Duration, 0)
	for _, part := range strings.Split(v, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		d, err := time.ParseDuration(part)
		if err != nil {
			return
		}
		out = append(out, d)
	}
	*dst = out
}

func envStringMap(name string, dst *map[string]string) error {
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		return nil
	}
	var parsed map[string]string
	if strings.HasPrefix(v, "{") {
		if err := json.Unmarshal([]byte(v), &parsed); err != nil {
			return fmt.Errorf("invalid %s: %w", name, err)
		}
	} else {
		parsed = make(map[string]string)
		for _, item := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ';' || r == '\n' }) {
			key, value, ok := strings.Cut(strings.TrimSpace(item), "=")
			key = strings.TrimSpace(key)
			value = strings.TrimSpace(value)
			if !ok || key == "" || value == "" {
				return fmt.Errorf("invalid %s entry %q: expected key=value", name, item)
			}
			parsed[key] = value
		}
	}
	for key, value := range parsed {
		if strings.TrimSpace(key) == "" || strings.TrimSpace(value) == "" {
			return fmt.Errorf("invalid %s entry %q: key and value must not be empty", name, key)
		}
	}
	*dst = parsed
	return nil
}

// envBoolPtr sets *dst to the bool value of the named env var only when the
// variable is present and valid, so an unset variable keeps a nil default.
func envBoolPtr(name string, dst **bool) {
	if v := os.Getenv(name); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			*dst = &b
		}
	}
}

// applyAuthIPBanEnv applies the HARUKI_SECURITY_AUTH_IP_BAN_* overrides.
func applyAuthIPBanEnv(dst *AuthIPBanConfig) error {
	const prefix = "HARUKI_SECURITY_AUTH_IP_BAN_"
	envBoolPtr(prefix+"ENABLED", &dst.Enabled)
	envInt(prefix+"THRESHOLD", &dst.Threshold)
	envDuration(prefix+"WINDOW", &dst.Window)
	envDuration(prefix+"DURATION", &dst.BanDuration)
	envDuration(prefix+"MAX_DURATION", &dst.MaxBanDuration)
	envDuration(prefix+"ESCALATION_WINDOW", &dst.EscalationWindow)
	envBoolPtr(prefix+"COUNT_BUILD_REJECTED", &dst.CountBuildRejected)
	envBoolPtr(prefix+"EXEMPT_KNOWN_BOTS", &dst.ExemptKnownBots)
	envDuration(prefix+"KNOWN_BOT_TTL", &dst.KnownBotTTL)
	envBool(prefix+"BLOCK_BOT_ROUTES", &dst.BlockBotRoutes)
	return envStringSlice(prefix+"NEVER_BAN_CIDRS", &dst.NeverBanCIDRs)
}

// envPool overrides a pool block from <prefix>_MAX_OPEN, _MAX_IDLE,
// _CONN_MAX_LIFETIME and _CONN_MAX_IDLE_TIME.
func envPool(prefix string, dst *dbpool.Config) {
	envInt(prefix+"_MAX_OPEN", &dst.MaxOpen)
	envInt(prefix+"_MAX_IDLE", &dst.MaxIdle)
	envDuration(prefix+"_CONN_MAX_LIFETIME", &dst.ConnMaxLifetime)
	envDuration(prefix+"_CONN_MAX_IDLE_TIME", &dst.ConnMaxIdleTime)
}

// Storage slot env prefixes, one per fixed slot.
const (
	storageEnvPrefix         = "HARUKI_PJSK_RENDER_STORAGE_"
	storageUserUploadEnvSlot = "USER_UPLOAD"
)

// applyStorageProviderEnv overrides one provider block from
// <prefix>_PROVIDER, _SCHEME, _ENDPOINT, _ENDPOINTS, _ENDPOINT_NAMES, _TLS, _BUCKET, _ROOT,
// _PREFIX, _REGION, _ACCESS_KEY_ID, _SECRET_ACCESS_KEY, _PUBLIC_READ,
// _PATH_STYLE, _BASE_URL and _OPTIONS.
func applyStorageProviderEnv(prefix string, dst *storage.ProviderConfig) error {
	envStr(prefix+"_PROVIDER", &dst.Provider)
	envStr(prefix+"_SCHEME", &dst.Scheme)
	envStr(prefix+"_ENDPOINT", &dst.Endpoint)
	if err := envStringSlice(prefix+"_ENDPOINTS", &dst.Endpoints); err != nil {
		return err
	}
	if err := envEndpointNames(prefix+"_ENDPOINT_NAMES", &dst.EndpointNames); err != nil {
		return err
	}
	envBoolPtr(prefix+"_TLS", &dst.TLS)
	envStr(prefix+"_BUCKET", &dst.Bucket)
	envStr(prefix+"_ROOT", &dst.Root)
	envStr(prefix+"_PREFIX", &dst.Prefix)
	envStr(prefix+"_REGION", &dst.Region)
	envStr(prefix+"_ACCESS_KEY_ID", &dst.AccessKeyID)
	envStr(prefix+"_SECRET_ACCESS_KEY", &dst.SecretAccessKey)
	envBool(prefix+"_PUBLIC_READ", &dst.PublicRead)
	envBoolPtr(prefix+"_PATH_STYLE", &dst.PathStyle)
	envStr(prefix+"_BASE_URL", &dst.BaseURL)
	return envStringMap(prefix+"_OPTIONS", &dst.Options)
}

// applyStorageMirrorEnv overrides the user_upload mirror block from
// <prefix>_MIRROR_SCHEME, _MIRROR_ROOT, _MIRROR_BUCKET, _MIRROR_ENDPOINTS, _MIRROR_ENDPOINT_NAMES and
// _MIRROR_MODE. The mirror is created only when one of them is set.
func applyStorageMirrorEnv(prefix string, dst *storage.ProviderConfig) error {
	mirror := storage.ProviderConfig{}
	if dst.Mirror != nil {
		mirror = *dst.Mirror
	}
	envStr(prefix+"_MIRROR_SCHEME", &mirror.Scheme)
	envStr(prefix+"_MIRROR_ROOT", &mirror.Root)
	envStr(prefix+"_MIRROR_BUCKET", &mirror.Bucket)
	if err := envStringSlice(prefix+"_MIRROR_ENDPOINTS", &mirror.Endpoints); err != nil {
		return err
	}
	if err := envEndpointNames(prefix+"_MIRROR_ENDPOINT_NAMES", &mirror.EndpointNames); err != nil {
		return err
	}
	envStr(prefix+"_MIRROR_MODE", &dst.MirrorMode)
	if dst.Mirror != nil || !mirror.IsZero() {
		dst.Mirror = &mirror
	}
	return nil
}

func applyStorageEnvOverrides(cfg *storage.SetConfig) error {
	envInt("HARUKI_PJSK_RENDER_STORAGE_IO_MAX_CONCURRENT", &cfg.IO.MaxConcurrent)
	envInt("HARUKI_PJSK_RENDER_STORAGE_IO_MAX_PER_ORIGIN", &cfg.IO.MaxPerOrigin)
	envInt("HARUKI_PJSK_RENDER_STORAGE_IO_MAX_BACKGROUND", &cfg.IO.MaxBackground)
	for _, slot := range storage.Slots {
		prefix := storageEnvPrefix + strings.ToUpper(string(slot))
		provider := cfg.Provider(slot)
		if err := applyStorageProviderEnv(prefix, provider); err != nil {
			return err
		}
		if strings.HasSuffix(prefix, storageUserUploadEnvSlot) {
			if err := applyStorageMirrorEnv(prefix, provider); err != nil {
				return err
			}
		}
	}
	return nil
}

func envStringSlice(name string, dst *[]string) error {
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		return nil
	}
	var parsed []string
	if strings.HasPrefix(v, "[") {
		if err := json.Unmarshal([]byte(v), &parsed); err != nil {
			return fmt.Errorf("invalid %s: %w", name, err)
		}
	} else {
		parsed = strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ';' || r == '\n' })
	}
	result := make([]string, 0, len(parsed))
	for _, item := range parsed {
		if item = strings.TrimSpace(item); item != "" {
			result = append(result, item)
		}
	}
	*dst = result
	return nil
}

// Endpoint node names are positional; unlike ordinary option lists, empty
// entries must stay in place so an unnamed node cannot shift later mappings.
func envEndpointNames(name string, dst *[]string) error {
	raw, present := os.LookupEnv(name)
	if !present {
		return nil
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		*dst = nil
		return nil
	}
	var parsed []string
	if strings.HasPrefix(raw, "[") {
		if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
			return fmt.Errorf("invalid %s: %w", name, err)
		}
	} else {
		parsed = strings.Split(strings.NewReplacer(";", ",", "\n", ",").Replace(raw), ",")
	}
	for i := range parsed {
		parsed[i] = strings.TrimSpace(parsed[i])
	}
	*dst = parsed
	return nil
}

// envNoiseKeys overrides dst with an ordered Noise key list. Accepted forms:
//
//	key_id=hexprivkey,key_id2=hexprivkey2        (also ';' or newline separated)
//	[{"key_id":"...","private_key":"..."}, ...]  (JSON array)
//
// Order is preserved so the first entry keeps its rotation priority.
func envNoiseKeys(name string, dst *[]NoiseStaticKeyConfig) error {
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		return nil
	}
	parsed, err := parseNoiseKeyList(name, v)
	if err != nil {
		return err
	}
	for i, key := range parsed {
		if strings.TrimSpace(key.KeyID) == "" || strings.TrimSpace(key.PrivateKey) == "" {
			return fmt.Errorf("invalid %s entry %d: key_id and private_key must not be empty", name, i)
		}
	}
	*dst = parsed
	return nil
}

// parseNoiseKeyList decodes either the JSON array form or the
// key_id=hex,key_id2=hex list form accepted by envNoiseKeys.
func parseNoiseKeyList(name, v string) ([]NoiseStaticKeyConfig, error) {
	var parsed []NoiseStaticKeyConfig
	if strings.HasPrefix(v, "[") {
		if err := json.Unmarshal([]byte(v), &parsed); err != nil {
			return nil, fmt.Errorf("invalid %s: %w", name, err)
		}
		return parsed, nil
	}
	for _, item := range strings.FieldsFunc(v, isNoiseKeyListSeparator) {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		id, priv, ok := strings.Cut(item, "=")
		id = strings.TrimSpace(id)
		priv = strings.TrimSpace(priv)
		if !ok || id == "" || priv == "" {
			return nil, fmt.Errorf("invalid %s entry %q: expected key_id=hex_private_key", name, item)
		}
		parsed = append(parsed, NoiseStaticKeyConfig{KeyID: id, PrivateKey: priv})
	}
	return parsed, nil
}

func isNoiseKeyListSeparator(r rune) bool {
	return r == ',' || r == ';' || r == '\n'
}

// ApplyEnvOverrides replaces key config fields with environment variables when set.
// Env var names follow the pattern HARUKI_<SECTION>_<FIELD> (all upper-snake).
func ApplyEnvOverrides(cfg *Config) error {
	// Profile (env override parsed into typed field). An unknown value is an
	// error rather than silently keeping the YAML profile.
	if p, ok, err := envProfile(); err != nil {
		return err
	} else if ok {
		cfg.Profile = p
	}

	// Node
	envStr("HARUKI_NODE_NAME", &cfg.Node.Name)
	envStr("HARUKI_NODE_ROLE", &cfg.Node.Role)
	envBool("HARUKI_NODE_READ_ONLY", &cfg.Node.ReadOnly)

	// Backend
	envStr("HARUKI_BACKEND_HOST", &cfg.Backend.Host)
	envInt("HARUKI_BACKEND_PORT", &cfg.Backend.Port)
	envBool("HARUKI_BACKEND_SSL", &cfg.Backend.SSL)
	envStr("HARUKI_BACKEND_SSL_CERT", &cfg.Backend.SSLCert)
	envStr("HARUKI_BACKEND_SSL_KEY", &cfg.Backend.SSLKey)
	envStr("HARUKI_BACKEND_LOG_LEVEL", &cfg.Backend.LogLevel)
	envStr("HARUKI_BACKEND_MAIN_LOG_FILE", &cfg.Backend.MainLogFile)
	envBool("HARUKI_BACKEND_ACCESS_LOG_PROBES", &cfg.Backend.AccessLogProbes)
	envStr("HARUKI_BACKEND_ACCEPT_AUTHORIZATION", &cfg.Backend.AcceptAuthorization)
	envStr("HARUKI_BACKEND_ACCEPT_USER_AGENT", &cfg.Backend.AcceptUserAgent)
	envBool("HARUKI_BACKEND_ALLOW_INSECURE_INTERNAL_API", &cfg.Backend.AllowInsecureInternalAPI)
	envStr("HARUKI_LATEST_CLIENT_VERSION", &cfg.Backend.LatestHarukiClientVersion)
	envDuration("HARUKI_BACKEND_ALIAS_API_CACHE_TTL", &cfg.Backend.AliasAPICacheTTL)
	envDuration("HARUKI_BACKEND_ALIAS_API_NOT_FOUND_CACHE_TTL", &cfg.Backend.AliasAPINotFoundCacheTTL)
	envDuration("HARUKI_BACKEND_READ_TIMEOUT", &cfg.Backend.ReadTimeout)
	envDuration("HARUKI_BACKEND_WRITE_TIMEOUT", &cfg.Backend.WriteTimeout)
	envDuration("HARUKI_BACKEND_IDLE_TIMEOUT", &cfg.Backend.IdleTimeout)

	// Redis
	envStr("HARUKI_REDIS_HOST", &cfg.Redis.Host)
	envInt("HARUKI_REDIS_PORT", &cfg.Redis.Port)
	envStr("HARUKI_REDIS_PASSWORD", &cfg.Redis.Password)

	// PJSK
	envBool("HARUKI_PJSK_ENABLED", &cfg.PJSK.Enabled)
	envStr("HARUKI_PJSK_DB_TYPE", &cfg.PJSK.DBType)
	envStr("HARUKI_PJSK_DB_URL", &cfg.PJSK.DBURL)
	envDuration("HARUKI_PJSK_CN_MYSEKAI_BAN_DURATION", &cfg.PJSK.CNMySekaiBanDuration)
	envPool("HARUKI_PJSK_DB", &cfg.PJSK.Pool)

	// Sekai
	envBool("HARUKI_SEKAI_ENABLED", &cfg.Sekai.Enabled)
	envStr("HARUKI_SEKAI_DB_TYPE", &cfg.Sekai.DBType)
	envStr("HARUKI_SEKAI_DB_URL", &cfg.Sekai.DBURL)
	envBool("HARUKI_SEKAI_AUTO_MIGRATE", &cfg.Sekai.AutoMigrate)
	envPool("HARUKI_SEKAI_DB", &cfg.Sekai.Pool)
	envPool("HARUKI_SEKAI_PROVIDER_DB", &cfg.Sekai.ProviderPool)
	envBool("HARUKI_SEKAI_DB_SYNC_ENABLED", &cfg.Sekai.RemoteSync.Enabled)
	envStr("HARUKI_SEKAI_DB_SYNC_SOURCE_DB_TYPE", &cfg.Sekai.RemoteSync.SourceDBType)
	envStr("HARUKI_SEKAI_DB_SYNC_SOURCE_DB_URL", &cfg.Sekai.RemoteSync.SourceDBURL)
	envDuration("HARUKI_SEKAI_DB_SYNC_INTERVAL", &cfg.Sekai.RemoteSync.Interval)
	envDuration("HARUKI_SEKAI_DB_SYNC_TIMEOUT", &cfg.Sekai.RemoteSync.Timeout)
	envBool("HARUKI_SEKAI_DB_SYNC_INITIAL", &cfg.Sekai.RemoteSync.Initial)
	envBool("HARUKI_SEKAI_DB_SYNC_FAIL_STARTUP", &cfg.Sekai.RemoteSync.FailStartup)
	envStr("HARUKI_SEKAI_DB_SYNC_PG_DUMP_PATH", &cfg.Sekai.RemoteSync.PgDumpPath)
	envStr("HARUKI_SEKAI_DB_SYNC_PG_RESTORE_PATH", &cfg.Sekai.RemoteSync.PgRestorePath)

	// Chunithm
	envBool("HARUKI_CHUNITHM_ENABLED", &cfg.Chunithm.Enabled)
	envStr("HARUKI_CHUNITHM_MUSIC_DB_TYPE", &cfg.Chunithm.MusicDBType)
	envStr("HARUKI_CHUNITHM_MUSIC_DB_URL", &cfg.Chunithm.MusicDBURL)
	envStr("HARUKI_CHUNITHM_BINDING_DB_TYPE", &cfg.Chunithm.BindingDBType)
	envStr("HARUKI_CHUNITHM_BINDING_DB_URL", &cfg.Chunithm.BindingDBURL)
	envPool("HARUKI_CHUNITHM_MUSIC_DB", &cfg.Chunithm.MusicDBPool)
	envPool("HARUKI_CHUNITHM_BINDING_DB", &cfg.Chunithm.BindingDBPool)

	// Shared ent database settings
	envBoolPtr("HARUKI_DB_AUTO_MIGRATE", &cfg.Database.AutoMigrate)

	// Users DB
	envStr("HARUKI_USERS_DB_TYPE", &cfg.UsersDB.DBType)
	envStr("HARUKI_USERS_DB_URL", &cfg.UsersDB.DBURL)
	envPool("HARUKI_USERS_DB", &cfg.UsersDB.Pool)
	if err := envStringSlice("HARUKI_MODERATION_ADMIN_QQ_IDS", &cfg.Moderation.AdminQQIDs); err != nil {
		return err
	}

	// Haruki Bot
	envStr("HARUKI_BOT_DB_TYPE", &cfg.HarukiBotDB.DBType)
	envStr("HARUKI_BOT_DB_URL", &cfg.HarukiBotDB.DBURL)
	envPool("HARUKI_BOT_DB", &cfg.HarukiBotDB.Pool)
	envStr("HARUKI_BOT_CREDENTIAL_SIGN_TOKEN", &cfg.HarukiBotDB.CredentialSignToken)
	envStr("HARUKI_BOT_SESSION_SIGN_TOKEN", &cfg.HarukiBotDB.SessionSignToken)
	envStr("HARUKI_BOT_INTERNAL_API_TOKEN", &cfg.HarukiBotDB.InternalAPIToken)
	envStr("HARUKI_BOT_NOISE_PRIVATE_KEY", &cfg.HarukiBotDB.NoisePrivateKey)
	if err := envNoiseKeys("HARUKI_BOT_NOISE_KEYS", &cfg.HarukiBotDB.NoiseKeys); err != nil {
		return err
	}
	envDuration("HARUKI_BOT_AUTH_V3_SESSION_TTL", &cfg.HarukiBotDB.AuthV3SessionTTL)
	envStr("HARUKI_BOT_MANIFEST_SIGNING_KEY", &cfg.HarukiBotDB.ManifestSigningKey)
	envStr("HARUKI_BOT_MANIFEST_SIGNING_KEY_ID", &cfg.HarukiBotDB.ManifestSigningKeyID)
	envStr("HARUKI_BOT_TRUST_KEYSET_PATH", &cfg.HarukiBotDB.TrustKeysetPath)
	envStr("HARUKI_BOT_BUILD_POLICY_PATH", &cfg.HarukiBotDB.BuildPolicyPath)
	envStr("HARUKI_BOT_BUILD_POLICY_MODE", &cfg.HarukiBotDB.BuildPolicyMode)
	envStr("HARUKI_BOT_BUILD_POLICY_ROOT_PUBLIC_KEY", &cfg.HarukiBotDB.BuildPolicyRootPublicKey)
	envStr("HARUKI_BOT_BUILD_PROOF_MODULE_DIR", &cfg.HarukiBotDB.BuildProofModuleDir)
	envStr("HARUKI_BOT_BUILD_PROOF_FAILURE_ACTION", &cfg.HarukiBotDB.BuildProofFailureAction)
	envInt("HARUKI_BOT_BUILD_PROOF_TAMPERED_ALERT_LIMIT", &cfg.HarukiBotDB.BuildProofTamperedAlertLimit)
	envStr("HARUKI_SECURITY_ALERT_WEBHOOK_URL", &cfg.Security.AlertWebhookURL)
	envStr("HARUKI_SECURITY_ALERT_WEBHOOK_TOKEN", &cfg.Security.AlertWebhookToken)
	envInt("HARUKI_SECURITY_ALERT_THRESHOLD", &cfg.Security.AlertThreshold)
	envDuration("HARUKI_SECURITY_ALERT_WINDOW", &cfg.Security.AlertWindow)
	if err := applyAuthIPBanEnv(&cfg.Security.AuthIPBan); err != nil {
		return err
	}
	envStr("HARUKI_DIAGNOSTICS_LISTEN_ADDR", &cfg.Diagnostics.ListenAddr)
	envBool("HARUKI_DIAGNOSTICS_ALLOW_NON_LOOPBACK", &cfg.Diagnostics.AllowNonLoopback)
	envStr("HARUKI_BOT_QQBOT_APP_CHECK_MODE", &cfg.HarukiBotDB.QQBotAppCheckMode)
	if err := envStringSlice("HARUKI_BOT_QQBOT_APP_CHECK_LOG_ONLY_BOTS", &cfg.HarukiBotDB.QQBotAppCheckLogOnlyBots); err != nil {
		return err
	}
	envDuration("HARUKI_BOT_RESPONSE_ELECTION_WINDOW", &cfg.HarukiBotDB.ResponseElectionWindow)
	envInt("HARUKI_BOT_COMMAND_LOG_RETENTION_DAYS", &cfg.HarukiBotDB.CommandLogRetention.Days)
	envInt("HARUKI_BOT_COMMAND_LOG_RETENTION_BATCH", &cfg.HarukiBotDB.CommandLogRetention.Batch)
	envDuration("HARUKI_BOT_COMMAND_LOG_RETENTION_BATCH_PAUSE", &cfg.HarukiBotDB.CommandLogRetention.BatchPause)
	envDuration("HARUKI_BOT_COMMAND_LOG_RETENTION_INTERVAL", &cfg.HarukiBotDB.CommandLogRetention.Interval)
	envDuration("HARUKI_BOT_COMMAND_LOG_RETENTION_INITIAL_DELAY", &cfg.HarukiBotDB.CommandLogRetention.InitialDelay)
	envBool("HARUKI_BOT_RESPONSE_ELECTION_ROSTER", &cfg.HarukiBotDB.ResponseElectionRoster)
	envBool("HARUKI_BOT_ALLOW_REQUESTS_WITHOUT_NONCE", &cfg.HarukiBotDB.AllowRequestsWithoutNonce)
	envDuration("HARUKI_BOT_REQUEST_NONCE_WINDOW", &cfg.HarukiBotDB.RequestNonceWindow)

	// Sekai API
	envStr("HARUKI_SEKAI_API_BASE_URL", &cfg.SekaiAPI.BaseURL)
	envStr("HARUKI_SEKAI_API_BACKUP_BASE_URL", &cfg.SekaiAPI.BackupBaseURL)
	envStr("HARUKI_SEKAI_API_TOKEN", &cfg.SekaiAPI.Token)
	envRetry("HARUKI_SEKAI_API", &cfg.SekaiAPI.Retry)
	envInt("HARUKI_SEKAI_API_PROFILE_CACHE_MAX_ENTRIES", &cfg.SekaiAPI.ProfileCache.MaxEntries)
	envDuration("HARUKI_SEKAI_API_PROFILE_CACHE_NOT_FOUND_TTL", &cfg.SekaiAPI.ProfileCache.NotFoundTTL)
	envDuration("HARUKI_SEKAI_API_PROFILE_CACHE_FAILURE_TTL", &cfg.SekaiAPI.ProfileCache.FailureTTL)
	envDuration("HARUKI_SEKAI_API_PROFILE_CACHE_SOFT_DEADLINE", &cfg.SekaiAPI.ProfileCache.SoftDeadline)

	// Toolbox
	envStr("HARUKI_TOOLBOX_BASE_URL", &cfg.Toolbox.BaseURL)
	envStr("HARUKI_TOOLBOX_API_TOKEN", &cfg.Toolbox.APIToken)
	envStr("HARUKI_TOOLBOX_USER_AGENT", &cfg.Toolbox.UserAgent)
	envBool("HARUKI_TOOLBOX_CONDITIONAL_FETCH", &cfg.Toolbox.ConditionalFetch)
	envDuration("HARUKI_TOOLBOX_TIMEOUT", &cfg.Toolbox.Timeout)
	envStrPtr("HARUKI_TOOLBOX_SUITE_PROFILE", &cfg.Toolbox.SuiteProfile)
	envBool("HARUKI_TOOLBOX_CONNECTIONS_ENABLED", &cfg.Toolbox.ConnectionsEnabled)
	envBool("HARUKI_TOOLBOX_CONNECTIONS_OPEN_TO_ALL", &cfg.Toolbox.ConnectionsOpenToAll)
	envRetry("HARUKI_TOOLBOX", &cfg.Toolbox.Retry)

	// HMES
	envStr("HARUKI_HMES_PUBLIC_BASE_URL", &cfg.HMES.PublicBaseURL)
	envStr("HARUKI_HMES_INTERNAL_BASE_URL", &cfg.HMES.InternalBaseURL)
	envStr("HARUKI_HMES_INTERNAL_TOKEN", &cfg.HMES.InternalToken)
	envStr("HARUKI_HMES_USER_AGENT", &cfg.HMES.UserAgent)

	// Realtime events role
	applyEventsEnvOverrides(&cfg.Events)

	// Tracker
	envStr("HARUKI_TRACKER_BASE_URL", &cfg.Tracker.BaseURL)
	envStr("HARUKI_TRACKER_TOKEN", &cfg.Tracker.Token)
	envStr("HARUKI_TRACKER_USER_AGENT", &cfg.Tracker.UserAgent)
	envDuration("HARUKI_TRACKER_TIMEOUT", &cfg.Tracker.Timeout)
	envDuration("HARUKI_TRACKER_TRACE_BATCH_WINDOW", &cfg.Tracker.TraceBatchWindow)
	envDuration("HARUKI_TRACKER_TRACE_BATCH_MAX_WAIT", &cfg.Tracker.TraceBatchMaxWait)
	envInt("HARUKI_TRACKER_TRACE_BATCH_FLUSH_RANKS", &cfg.Tracker.TraceBatchFlushRanks)
	envInt("HARUKI_TRACKER_TRACE_LEADERBOARD_MAX_CONCURRENCY", &cfg.Tracker.TraceLeaderboardMaxConcurrency)
	envInt("HARUKI_TRACKER_LATEST_LEADERBOARD_MAX_CONCURRENCY", &cfg.Tracker.LatestLeaderboardMaxConcurrency)
	envDuration("HARUKI_TRACKER_ACQUIRE_TIMEOUT", &cfg.Tracker.AcquireTimeout)
	envRetry("HARUKI_TRACKER", &cfg.Tracker.Retry)

	// Censor
	envStr("HARUKI_CENSOR_BAIDU_API_KEY", &cfg.Censor.BaiduAPIKey)
	envStr("HARUKI_CENSOR_BAIDU_SECRET", &cfg.Censor.BaiduSecret)
	envStr("HARUKI_CENSOR_TENCENT_SECRET_ID", &cfg.Censor.TencentSecretID)
	envStr("HARUKI_CENSOR_TENCENT_SECRET_KEY", &cfg.Censor.TencentSecretKey)
	envStr("HARUKI_CENSOR_TENCENT_REGION", &cfg.Censor.TencentRegion)
	envStr("HARUKI_CENSOR_TENCENT_BIZ_TYPE", &cfg.Censor.TencentBizType)
	envStr("HARUKI_CENSOR_DB_TYPE", &cfg.Censor.CensorDBType)
	envStr("HARUKI_CENSOR_DB_URL", &cfg.Censor.CensorDBURL)
	envPool("HARUKI_CENSOR_DB", &cfg.Censor.CensorDBPool)

	// PJSK Render
	envBool("HARUKI_PJSK_RENDER_ENABLED", &cfg.PJSKRender.Enabled)
	envStr("HARUKI_PJSK_RENDER_DRAWING_BASE_URL", &cfg.PJSKRender.DrawingBaseURL)
	envDuration("HARUKI_PJSK_RENDER_DRAWING_TIMEOUT", &cfg.PJSKRender.DrawingTimeout)
	envInt("HARUKI_PJSK_RENDER_DRAWING_RETRY_COUNT", &cfg.PJSKRender.DrawingRetryCount)
	envStr("CACHE_STORAGE_DIR", &cfg.PJSKRender.DrawingCache.StorageDir)
	envStr("HARUKI_PJSK_RENDER_DRAWING_CACHE_STORAGE_DIR", &cfg.PJSKRender.DrawingCache.StorageDir)
	envDuration("HARUKI_PJSK_RENDER_DRAWING_CACHE_TTL", &cfg.PJSKRender.DrawingCache.TTL)
	envDuration("HARUKI_PJSK_RENDER_DRAWING_CACHE_FORCE_COOLDOWN", &cfg.PJSKRender.DrawingCache.ForceCooldown)
	envDuration("HARUKI_PJSK_RENDER_DRAWING_CACHE_PLACEHOLDER_TTL", &cfg.PJSKRender.DrawingCache.PlaceholderTTL)
	envInt("HARUKI_PJSK_RENDER_DRAWING_SK_MAX_CONCURRENCY", &cfg.PJSKRender.DrawingSKMaxConcurrency)
	envDuration("HARUKI_PJSK_RENDER_DRAWING_SK_ACQUIRE_TIMEOUT", &cfg.PJSKRender.DrawingSKAcquireTimeout)
	envInt("HARUKI_PJSK_RENDER_DRAWING_MAX_CONCURRENCY", &cfg.PJSKRender.DrawingMaxConcurrency)
	if err := envStringSlice("HARUKI_PJSK_RENDER_DRAWING_ARTIFACT_ENDPOINTS", &cfg.PJSKRender.DrawingArtifact.Endpoints); err != nil {
		return err
	}
	if err := envStringSlice("HARUKI_PJSK_RENDER_DRAWING_ARTIFACT_NO_STORE_PATHS", &cfg.PJSKRender.DrawingArtifact.NoStorePaths); err != nil {
		return err
	}
	envBool("HARUKI_PJSK_RENDER_DRAWING_ARTIFACT_STORE_REF_ENABLED", &cfg.PJSKRender.DrawingArtifact.StoreRef.Enabled)
	if err := envStringSlice("HARUKI_PJSK_RENDER_DRAWING_ARTIFACT_STORE_REF_PATHS", &cfg.PJSKRender.DrawingArtifact.StoreRef.Paths); err != nil {
		return err
	}
	envBool("HARUKI_PJSK_RENDER_DRAWING_ARTIFACT_CACHE_REF_ENABLED", &cfg.PJSKRender.DrawingArtifact.CacheRef.Enabled)
	if err := envStringSlice("HARUKI_PJSK_RENDER_DRAWING_ARTIFACT_CACHE_REF_PATHS", &cfg.PJSKRender.DrawingArtifact.CacheRef.Paths); err != nil {
		return err
	}
	envDuration("HARUKI_PJSK_RENDER_DRAWING_ARTIFACT_FETCH_TIMEOUT", &cfg.PJSKRender.DrawingArtifact.FetchTimeout)
	envDuration("HARUKI_PJSK_RENDER_DRAWING_ARTIFACT_ARTIFACT_TIMEOUT", &cfg.PJSKRender.DrawingArtifact.ArtifactTimeout)
	envBool("HARUKI_PJSK_RENDER_OVERSEAS_ENABLED", &cfg.PJSKRender.Overseas.Enabled)
	envStr("HARUKI_PJSK_RENDER_OVERSEAS_PG_URL", &cfg.PJSKRender.Overseas.PGURL)
	envStr("HARUKI_PJSK_RENDER_OVERSEAS_CHINA_STORE_PG_URL", &cfg.PJSKRender.Overseas.ChinaStore.PGURL)
	envStr("HARUKI_PJSK_RENDER_IMAGE_CACHE_URI", &cfg.PJSKRender.ImageCache.URI)
	envStr("HARUKI_PJSK_RENDER_IMAGE_CACHE_DIR", &cfg.PJSKRender.ImageCache.Dir)
	envStr("HARUKI_PJSK_RENDER_IMAGE_CACHE_PG_URL", &cfg.PJSKRender.ImageCache.PGURL)
	envInt("HARUKI_PJSK_RENDER_IMAGE_CACHE_PG_MAX_OPEN", &cfg.PJSKRender.ImageCache.PGMaxOpen)
	envBool("HARUKI_PJSK_RENDER_IMAGE_CACHE_RENDER_INDEX_REQUIRE_PG", &cfg.PJSKRender.ImageCache.RenderIndex.RequirePG)
	envBool("HARUKI_PJSK_RENDER_IMAGE_CACHE_RENDER_INDEX_DDL_ENABLED", &cfg.PJSKRender.ImageCache.RenderIndex.DDLEnabled)
	envBool("HARUKI_PJSK_RENDER_IMAGE_CACHE_RENDER_INDEX_LOOKUP_ENABLED", &cfg.PJSKRender.ImageCache.RenderIndex.LookupEnabled)
	envDuration("HARUKI_PJSK_RENDER_IMAGE_CACHE_RENDER_INDEX_TOUCH_INTERVAL", &cfg.PJSKRender.ImageCache.RenderIndex.TouchInterval)
	if err := envStringMap("HARUKI_PJSK_RENDER_IMAGE_CACHE_HOSTS", &cfg.PJSKRender.ImageCache.Hosts); err != nil {
		return err
	}
	if err := envStringSlice("HARUKI_PJSK_RENDER_IMAGE_CACHE_HOST_ORDER", &cfg.PJSKRender.ImageCache.HostOrder); err != nil {
		return err
	}
	envStr("HARUKI_PJSK_RENDER_IMAGE_CACHE_HOSTS_PROBE_PATH", &cfg.PJSKRender.ImageCache.HostsProbePath)
	envDuration("HARUKI_PJSK_RENDER_IMAGE_CACHE_HOSTS_PROBE_INTERVAL", &cfg.PJSKRender.ImageCache.HostsProbeInterval)
	envBool("HARUKI_PJSK_RENDER_IMAGE_CACHE_GC_OBJECT_DELETE_ENABLED", &cfg.PJSKRender.ImageCache.GC.ObjectDeleteEnabled)
	envBool("HARUKI_PJSK_RENDER_IMAGE_CACHE_GC_ENABLED", &cfg.PJSKRender.ImageCache.GC.Enabled)
	envBoolPtr("HARUKI_PJSK_RENDER_IMAGE_CACHE_GC_DRY_RUN", &cfg.PJSKRender.ImageCache.GC.DryRun)
	envDuration("HARUKI_PJSK_RENDER_IMAGE_CACHE_GC_INTERVAL", &cfg.PJSKRender.ImageCache.GC.Interval)
	envInt("HARUKI_PJSK_RENDER_IMAGE_CACHE_GC_BATCH", &cfg.PJSKRender.ImageCache.GC.Batch)
	envInt("HARUKI_PJSK_RENDER_IMAGE_CACHE_GC_OBJECT_RETENTION_DAYS", &cfg.PJSKRender.ImageCache.GC.ObjectRetentionDays)
	envInt64("HARUKI_PJSK_RENDER_IMAGE_CACHE_GC_MAX_TOTAL_BYTES", &cfg.PJSKRender.ImageCache.GC.MaxTotalBytes)
	envDuration("HARUKI_PJSK_RENDER_IMAGE_CACHE_GC_SIZE_CAP_MIN_AGE", &cfg.PJSKRender.ImageCache.GC.SizeCapMinAge)
	envDuration("HARUKI_PJSK_RENDER_IMAGE_CACHE_GC_STORE_REF_RETENTION", &cfg.PJSKRender.ImageCache.GC.StoreRefRetention)
	envBool("HARUKI_PJSK_RENDER_IMAGE_CACHE_LEGACY_REDIRECT_ENABLED", &cfg.PJSKRender.ImageCache.LegacyRedirect.Enabled)
	envStr("HARUKI_PJSK_RENDER_ASSETS_BASE_URL", &cfg.PJSKRender.AssetDirs.AssetsBaseURL)
	if err := envStringSlice("HARUKI_PJSK_RENDER_ASSETS_BASE_URLS", &cfg.PJSKRender.AssetDirs.AssetsBaseURLs); err != nil {
		return err
	}
	envBool("HARUKI_PJSK_RENDER_ASSET_INDEX_ENABLED", &cfg.PJSKRender.AssetIndex.Enabled)
	envDuration("HARUKI_PJSK_RENDER_ASSET_INDEX_POLL_INTERVAL", &cfg.PJSKRender.AssetIndex.PollInterval)
	envDuration("HARUKI_PJSK_RENDER_ASSET_INDEX_TIMEOUT", &cfg.PJSKRender.AssetIndex.Timeout)
	envDuration("HARUKI_PJSK_RENDER_ASSET_INDEX_MAX_STALE", &cfg.PJSKRender.AssetIndex.MaxStale)
	envInt("HARUKI_PJSK_RENDER_ASSET_INDEX_MAX_OBJECTS", &cfg.PJSKRender.AssetIndex.MaxObjects)
	envBool("HARUKI_PJSK_RENDER_DRAWING_CACHE_VERSIONS_ENABLED", &cfg.PJSKRender.DrawingCacheVersions.Enabled)
	envDuration("HARUKI_PJSK_RENDER_DRAWING_CACHE_VERSIONS_POLL_INTERVAL", &cfg.PJSKRender.DrawingCacheVersions.PollInterval)
	envDuration("HARUKI_PJSK_RENDER_DRAWING_CACHE_VERSIONS_MAX_STALE", &cfg.PJSKRender.DrawingCacheVersions.MaxStale)
	envStr("HARUKI_PJSK_RENDER_DRAWING_CACHE_VERSIONS_RENDERER_EPOCH", &cfg.PJSKRender.DrawingCacheVersions.RendererEpoch)
	envStr("HARUKI_PJSK_RENDER_CACHE_PERSISTENCE_NAMESPACE", &cfg.PJSKRender.CachePersistenceNamespace)
	envDuration("HARUKI_PJSK_RENDER_ASSET_PROBE_POSITIVE_TTL", &cfg.PJSKRender.AssetProbe.PositiveTTL)
	envDuration("HARUKI_PJSK_RENDER_ASSET_PROBE_NEGATIVE_TTL", &cfg.PJSKRender.AssetProbe.NegativeTTL)
	envDuration("HARUKI_PJSK_RENDER_ASSET_PROBE_LISTING_TTL", &cfg.PJSKRender.AssetProbe.ListingTTL)
	envDuration("HARUKI_PJSK_RENDER_ASSET_PROBE_TIMEOUT", &cfg.PJSKRender.AssetProbe.Timeout)
	if err := envStringSlice("HARUKI_PJSK_RENDER_ASSET_PROBE_WARM_PREFIXES", &cfg.PJSKRender.AssetProbe.WarmPrefixes); err != nil {
		return err
	}
	envDuration("HARUKI_PJSK_RENDER_ASSET_PROBE_WARM_INTERVAL", &cfg.PJSKRender.AssetProbe.WarmInterval)
	envDuration("HARUKI_PJSK_RENDER_ASSET_PROBE_REQUEST_BUDGET", &cfg.PJSKRender.AssetProbe.RequestBudget)
	envInt("HARUKI_PJSK_RENDER_ASSET_PROBE_REQUEST_MAX_STORE_CALLS", &cfg.PJSKRender.AssetProbe.RequestMaxStoreCalls)
	envInt("HARUKI_PJSK_RENDER_ASSET_PROBE_REQUEST_CONCURRENCY", &cfg.PJSKRender.AssetProbe.RequestConcurrency)
	envDuration("HARUKI_PJSK_RENDER_SPONSOR_FRAME_CACHE_TTL", &cfg.PJSKRender.SponsorFrame.CacheTTL)
	envDuration("HARUKI_PJSK_RENDER_SPONSOR_FRAME_NOT_FOUND_TTL", &cfg.PJSKRender.SponsorFrame.NotFoundTTL)
	envSnapshotCache("HARUKI_PJSK_RENDER_USER_SNAPSHOT_PRIVATE_DATA_CACHE", &cfg.PJSKRender.UserSnapshot.PrivateDataCache)
	envSnapshotCache("HARUKI_PJSK_RENDER_USER_SNAPSHOT_BUILT_CACHE", &cfg.PJSKRender.UserSnapshot.BuiltCache)
	envDuration("HARUKI_PJSK_RENDER_USER_SNAPSHOT_NEGATIVE_CACHE_TTL", &cfg.PJSKRender.UserSnapshot.NegativeCacheTTL)
	envDuration("HARUKI_PJSK_RENDER_MUSIC_META_REFRESH_INTERVAL", &cfg.PJSKRender.MusicMeta.RefreshInterval)
	envStr("HARUKI_PJSK_RENDER_MUSIC_META_OUTPUT_DIR", &cfg.PJSKRender.MusicMeta.OutputDir)
	envStr("HARUKI_PJSK_RENDER_MUSIC_META_SOURCE", &cfg.PJSKRender.MusicMeta.Source)
	envStr("HARUKI_PJSK_RENDER_MUSIC_META_BASE_URL", &cfg.PJSKRender.MusicMeta.BaseURL)
	envStr("HARUKI_PJSK_RENDER_SK_FORECAST_LOCAL_BASE_URL", &cfg.PJSKRender.SKForecast.LocalBaseURL)
	envStr("HARUKI_PJSK_RENDER_SK_FORECAST_PROXY_URL", &cfg.PJSKRender.SKForecast.ProxyURL)
	envStr("HARUKI_PJSK_RENDER_SK_FORECAST_CACHE_PATH", &cfg.PJSKRender.SKForecast.CachePath)
	envStr("HARUKI_PJSK_RENDER_MYSEKAI_HOUSING_COMPETITION_CACHE_PATH", &cfg.PJSKRender.MySekaiHousingCompetition.CachePath)
	envDuration("HARUKI_PJSK_RENDER_MYSEKAI_HOUSING_COMPETITION_REFRESH_INTERVAL", &cfg.PJSKRender.MySekaiHousingCompetition.RefreshInterval)
	envStr("HARUKI_PJSK_RENDER_SK_FORECAST_THIRTY_THREE_KIT_URL", &cfg.PJSKRender.SKForecast.ThirtyThreeKitURL)
	envStr("HARUKI_PJSK_RENDER_SK_FORECAST_THIRTY_THREE_KIT_CHEERFUL_URL", &cfg.PJSKRender.SKForecast.ThirtyThreeKitCheerfulURL)
	envStr("HARUKI_PJSK_RENDER_SK_FORECAST_MOESEKAI_BASE_URL", &cfg.PJSKRender.SKForecast.MoesekaiBaseURL)
	envStr("HARUKI_PJSK_RENDER_SK_FORECAST_SNOWY_LEGACY_BASE_URL", &cfg.PJSKRender.SKForecast.SnowyLegacyBaseURL)
	envStr("HARUKI_PJSK_RENDER_SK_FORECAST_SEKARUN_BASE_URL", &cfg.PJSKRender.SKForecast.SekaRunBaseURL)
	envBool("HARUKI_PJSK_RENDER_MYSEKAI_FIXTURE_FRIENDCODES_DISABLED", &cfg.PJSKRender.MySekaiFixtureFriendcodes.Disabled)
	envStr("HARUKI_PJSK_RENDER_MYSEKAI_FIXTURE_FRIENDCODES_URL", &cfg.PJSKRender.MySekaiFixtureFriendcodes.URL)
	envStr("HARUKI_PJSK_RENDER_MYSEKAI_FIXTURE_FRIENDCODES_LABEL", &cfg.PJSKRender.MySekaiFixtureFriendcodes.Label)
	envDuration("HARUKI_PJSK_RENDER_MYSEKAI_FIXTURE_FRIENDCODES_TTL", &cfg.PJSKRender.MySekaiFixtureFriendcodes.TTL)
	envDuration("HARUKI_PJSK_RENDER_MYSEKAI_FIXTURE_FRIENDCODES_FAILURE_TTL", &cfg.PJSKRender.MySekaiFixtureFriendcodes.FailureTTL)
	envDuration("HARUKI_PJSK_RENDER_MYSEKAI_FIXTURE_FRIENDCODES_TIMEOUT", &cfg.PJSKRender.MySekaiFixtureFriendcodes.Timeout)
	envStr("HARUKI_PJSK_RENDER_DECK_RECOMMEND_SERVICE_BASE_URL", &cfg.PJSKRender.DeckRecommend.ServiceBaseURL)
	envStr("HARUKI_PJSK_RENDER_DECK_RECOMMEND_MASTERDATA_DIR", &cfg.PJSKRender.DeckRecommend.MasterdataDir)
	envDuration("HARUKI_PJSK_RENDER_DECK_RECOMMEND_MASTERDATA_REFRESH_INTERVAL", &cfg.PJSKRender.DeckRecommend.MasterdataRefreshInterval)
	envStr("HARUKI_PJSK_RENDER_DECK_RECOMMEND_REGISTRY_URL", &cfg.PJSKRender.DeckRecommend.RegistryURL)
	envStr("HARUKI_PJSK_RENDER_DECK_RECOMMEND_ADMIN_TOKEN", &cfg.PJSKRender.DeckRecommend.AdminToken)
	envBool("HARUKI_PJSK_RENDER_DECK_RECOMMEND_DISABLE", &cfg.PJSKRender.DeckRecommend.Disable)
	envStr("HARUKI_PJSK_RENDER_DECK_RECOMMEND_DISABLE_REASON", &cfg.PJSKRender.DeckRecommend.DisableReason)
	envBool("HARUKI_PJSK_RENDER_LOCAL_MASTERDATA_ENABLED", &cfg.PJSKRender.LocalMasterdata.Enabled)
	envBool("HARUKI_PJSK_RENDER_LOCAL_MASTERDATA_ALLOW_FALLBACK", &cfg.PJSKRender.LocalMasterdata.AllowFallback)
	envDuration("HARUKI_PJSK_RENDER_LOCAL_MASTERDATA_REFRESH_INTERVAL", &cfg.PJSKRender.LocalMasterdata.RefreshInterval)
	envBool("HARUKI_PJSK_RENDER_LOCAL_MASTERDATA_ALLOW_LEAKS", &cfg.PJSKRender.LocalMasterdata.AllowLeaks)
	envStr("HARUKI_PJSK_RENDER_MASTERDATA_REGISTRY_URL", &cfg.PJSKRender.MasterdataRegistry.URL)
	envDuration("HARUKI_PJSK_RENDER_MASTERDATA_REGISTRY_POLL_INTERVAL", &cfg.PJSKRender.MasterdataRegistry.PollInterval)
	envDurationSlice("HARUKI_PJSK_RENDER_MASTERDATA_REGISTRY_SETTLE_DELAYS", &cfg.PJSKRender.MasterdataRegistry.SettleDelays)
	envBool("HARUKI_PJSK_RENDER_3D_PREVIEW_ENABLED", &cfg.PJSKRender.Preview3D.Enabled)
	envStr("HARUKI_PJSK_RENDER_3D_PREVIEW_ENGINE_BASE_URL", &cfg.PJSKRender.Preview3D.EngineBaseURL)
	if err := envStringMap("HARUKI_PJSK_RENDER_3D_PREVIEW_ENGINE_BASE_URLS", &cfg.PJSKRender.Preview3D.EngineBaseURLs); err != nil {
		return err
	}
	envStr("HARUKI_PJSK_RENDER_3D_PREVIEW_STATIC_RELATIVE_DIR", &cfg.PJSKRender.Preview3D.StaticRelativeDir)
	envStr("HARUKI_PJSK_RENDER_3D_PREVIEW_STATIC_OUTPUT_DIR", &cfg.PJSKRender.Preview3D.StaticOutputDir)
	envInt("HARUKI_PJSK_RENDER_3D_PREVIEW_WIDTH", &cfg.PJSKRender.Preview3D.Width)
	envInt("HARUKI_PJSK_RENDER_3D_PREVIEW_HEIGHT", &cfg.PJSKRender.Preview3D.Height)
	envFloat("HARUKI_PJSK_RENDER_3D_PREVIEW_SCALE", &cfg.PJSKRender.Preview3D.Scale)
	envDuration("HARUKI_PJSK_RENDER_3D_PREVIEW_TIMEOUT", &cfg.PJSKRender.Preview3D.Timeout)
	envDuration("HARUKI_PJSK_RENDER_3D_PREVIEW_REGISTRY_CACHE_TTL", &cfg.PJSKRender.Preview3D.RegistryCacheTTL)
	envDuration("HARUKI_PJSK_RENDER_3D_PREVIEW_CAPTURE_EXISTS_TTL", &cfg.PJSKRender.Preview3D.CaptureExistsTTL)
	envInt("HARUKI_PJSK_RENDER_3D_PREVIEW_CAPTURE_MAX_CONCURRENCY", &cfg.PJSKRender.Preview3D.CaptureMaxConcurrency)
	envDuration("HARUKI_PJSK_RENDER_3D_PREVIEW_CAPTURE_ACQUIRE_TIMEOUT", &cfg.PJSKRender.Preview3D.CaptureAcquireTimeout)
	envDuration("HARUKI_PJSK_RENDER_3D_PREVIEW_TEMPORARY_CAPTURE_TTL", &cfg.PJSKRender.Preview3D.TemporaryCaptureTTL)
	envStr("HARUKI_PJSK_RENDER_3D_PREVIEW_CAPTURE_CACHE_VERSION", &cfg.PJSKRender.Preview3D.CaptureCacheVersion)
	envStr("HARUKI_PJSK_RENDER_3D_PREVIEW_CAMERA_PRESET", &cfg.PJSKRender.Preview3D.CameraPreset)
	envStr("HARUKI_PJSK_RENDER_3D_PREVIEW_CAMERA_PROFILE", &cfg.PJSKRender.Preview3D.CameraProfile)
	return applyStorageEnvOverrides(&cfg.PJSKRender.Storage)
}

type BackendConfig struct {
	Host        string        `yaml:"host"`
	Port        int           `yaml:"port"`
	SSL         bool          `yaml:"ssl"`
	SSLCert     string        `yaml:"ssl_cert"`
	SSLKey      string        `yaml:"ssl_key"`
	LogLevel    string        `yaml:"log_level"`
	MainLogFile string        `yaml:"main_log_file"`
	AccessLog   string        `yaml:"access_log"`
	APICacheTTL time.Duration `yaml:"api_cache_ttl"`
	// AliasAPICacheTTL caches public alias lookups (hdb:pjsk:alias). It must
	// outlast the external crawl interval; approvals and deletions clear the
	// affected keys. 0 = default (12h), negative = api_cache_ttl.
	AliasAPICacheTTL time.Duration `yaml:"alias_api_cache_ttl"`
	// AliasAPINotFoundCacheTTL caches public alias 404s, cleared on approval.
	// 0 = default (10m), negative = not cached; capped at
	// MaxAPINegativeCacheTTL.
	AliasAPINotFoundCacheTTL time.Duration `yaml:"alias_api_not_found_cache_ttl"`
	AccessLogPath            string        `yaml:"access_log_path"`
	// AccessLogProbes also logs successful readiness probes (/readyz).
	// Default false: a 7 req/s poller otherwise fills most of the access
	// log. Failed probes (status >= 400) are always logged.
	AccessLogProbes           bool     `yaml:"access_log_probes"`
	AcceptAuthorization       string   `yaml:"accept_authorization"`
	AcceptUserAgent           string   `yaml:"accept_user_agent"`
	AllowInsecureInternalAPI  bool     `yaml:"allow_insecure_internal_api"`
	EnableTrustProxy          bool     `yaml:"enable_trust_proxy"`
	TrustProxies              []string `yaml:"trusted_proxies"`
	ProxyHeader               string   `yaml:"proxy_header"`
	LatestHarukiClientVersion string   `yaml:"latest_haruki_client_version"`
	// ReadTimeout / WriteTimeout / IdleTimeout bound the main HTTP listener's
	// connections (see HTTPServerTimeouts). 0 = default, negative = no limit.
	ReadTimeout  time.Duration `yaml:"read_timeout"`
	WriteTimeout time.Duration `yaml:"write_timeout"`
	IdleTimeout  time.Duration `yaml:"idle_timeout"`
}

// HTTPServerTimeouts resolves the main listener's read, write and idle
// timeouts: 0 takes the default (HTTPServerReadTimeout and friends), a
// negative value disables that limit (returned as 0, Fiber's "unlimited").
func (b BackendConfig) HTTPServerTimeouts() (read, write, idle time.Duration) {
	resolve := func(v, def time.Duration) time.Duration {
		switch {
		case v == 0:
			return def
		case v < 0:
			return 0
		}
		return v
	}
	return resolve(b.ReadTimeout, HTTPServerReadTimeout),
		resolve(b.WriteTimeout, HTTPServerWriteTimeout),
		resolve(b.IdleTimeout, HTTPServerIdleTimeout)
}

type NodeConfig struct {
	Name     string `yaml:"name"`
	Role     string `yaml:"role"`
	ReadOnly bool   `yaml:"read_only"`
}

type ChunithmConfig struct {
	Enabled       bool          `yaml:"enabled"`
	MusicDBType   string        `yaml:"music_db_type"`
	MusicDBURL    string        `yaml:"music_db_url"`
	MusicDBPool   dbpool.Config `yaml:"music_db_pool"`
	BindingDBType string        `yaml:"binding_db_type"`
	BindingDBURL  string        `yaml:"binding_db_url"`
	BindingDBPool dbpool.Config `yaml:"binding_db_pool"`
}

type PJSKConfig struct {
	Enabled        bool                      `yaml:"enabled"`
	DBType         string                    `yaml:"db_type"`
	DBURL          string                    `yaml:"db_url"`
	Pool           dbpool.Config             `yaml:"pool"`
	AllowCNMySekai []MySekaiCNWhitelistEntry `yaml:"allow_cn_mysekai"`
	// CNMySekaiBanDuration is retained for config compatibility and ignored.
	// Blocked CN MySekai requests now warn three times, then stay silent.
	CNMySekaiBanDuration time.Duration `yaml:"cn_mysekai_ban_duration"`
}

type SekaiConfig struct {
	Enabled bool   `yaml:"enabled"`
	DBType  string `yaml:"db_type"`
	DBURL   string `yaml:"db_url"`
	// Pool bounds the main ent client (default 16: master loads hold a
	// connection for up to ~2 s, so a small cap would queue command queries).
	Pool dbpool.Config `yaml:"pool"`
	// ProviderPool bounds each region's render provider raw-row pool, which
	// also serves the MySekai master tables (default 3).
	ProviderPool dbpool.Config         `yaml:"provider_pool"`
	AutoMigrate  bool                  `yaml:"auto_migrate"`
	RemoteSync   SekaiRemoteSyncConfig `yaml:"remote_sync"`
}

type SekaiRemoteSyncConfig struct {
	Enabled       bool          `yaml:"enabled"`
	SourceDBType  string        `yaml:"source_db_type"`
	SourceDBURL   string        `yaml:"source_db_url"`
	Interval      time.Duration `yaml:"interval"`
	Timeout       time.Duration `yaml:"timeout"`
	Initial       bool          `yaml:"initial"`
	FailStartup   bool          `yaml:"fail_startup"`
	PgDumpPath    string        `yaml:"pg_dump_path"`
	PgRestorePath string        `yaml:"pg_restore_path"`
}

// AssetProbeConfig tunes the store-backed asset path probe (startapp /
// ondemand choice and case correction against the assets slot when no local
// asset root is configured). Zero values select the defaults.
type AssetProbeConfig struct {
	PositiveTTL time.Duration `yaml:"positive_ttl"` // resolved keys (default 6h)
	ListingTTL  time.Duration `yaml:"listing_ttl"`  // directory listings (default 30m)
	NegativeTTL time.Duration `yaml:"negative_ttl"` // misses; a miss in a listing older than this re-lists it once (default 5m)
	Timeout     time.Duration `yaml:"timeout"`      // one HEAD or one directory listing (default 3s)
	// WarmPrefixes are directories listed in the background at startup and
	// every WarmInterval. Empty selects the defaults (card thumbnails, home
	// banners and event directories of every region); ["none"] disables.
	WarmPrefixes []string      `yaml:"warm_prefixes"`
	WarmInterval time.Duration `yaml:"warm_interval"` // re-list period (default 3/4 of listing_ttl; negative = startup only)
	// Per-request cap on uncached probes: wait budget from the first miss
	// (default 5s), store calls (default 128), concurrent probes (default
	// 8). Past it lookups fall back to the first candidate path. Negative
	// disables that limit.
	RequestBudget        time.Duration `yaml:"request_budget"`
	RequestMaxStoreCalls int           `yaml:"request_max_store_calls"`
	RequestConcurrency   int           `yaml:"request_concurrency"`
}

// AssetIndexConfig consumes complete inventories published by Asset-Updater.
type AssetIndexConfig struct {
	Enabled      bool          `yaml:"enabled"`
	PollInterval time.Duration `yaml:"poll_interval"`
	Timeout      time.Duration `yaml:"timeout"`
	MaxStale     time.Duration `yaml:"max_stale"`
	MaxObjects   int           `yaml:"max_objects"`
}

// DrawingCacheVersionsConfig enables the renderer identity and resource revision contract.
type DrawingCacheVersionsConfig struct {
	Enabled       bool          `yaml:"enabled"`
	PollInterval  time.Duration `yaml:"poll_interval"`
	MaxStale      time.Duration `yaml:"max_stale"`
	RendererEpoch string        `yaml:"renderer_epoch"`
}

type AssetDirsConfig struct {
	Primary       string   `yaml:"primary"`
	Legacy        []string `yaml:"legacy"`
	AssetsBaseURL string   `yaml:"assets_base_url"` // legacy single public asset base URL; accepted as a one-element assets_base_urls
	// AssetsBaseURLs is the ordered list of per-node public asset base URLs
	// (required: an empty list after the assets_base_url derivation fails startup).
	AssetsBaseURLs []string `yaml:"assets_base_urls"`
}

type LocalMasterdataConfig struct {
	Enabled         bool          `yaml:"enabled"`
	AllowFallback   bool          `yaml:"allow_fallback"` // legacy/dev only; when true, DB gaps may fall back to local files
	AllowLeaks      bool          `yaml:"allow_leaks"`    // legacy/dev only; when true, unopened event/worldbloom deck queries may fall back to local masterdata
	Dir             string        `yaml:"dir"`
	RefreshInterval time.Duration `yaml:"refresh_interval"`
}

// MasterdataRegistryConfig is pjsk_render.masterdata_registry: the master
// registry Cloud polls to reset DB-backed masterdata caches after an ingest.
type MasterdataRegistryConfig struct {
	URL          string          `yaml:"url"`           // registry base URL; empty derives from deck_recommend.registry_url, then music_meta.base_url when music_meta.source=registry
	PollInterval time.Duration   `yaml:"poll_interval"` // how often /v1/master/{region}/current is polled; 0 = default 3m, negative disables
	SettleDelays []time.Duration `yaml:"settle_delays"` // follow-up cache resets after a change (the DB ingest lands after the registry pointer moves); unset = [5m, 15m], [] disables
}

type UserSnapshotConfig struct {
	Provider      string `yaml:"provider"`
	AllowFallback bool   `yaml:"allow_fallback"` // when false, Toolbox failure is fatal (production); when true, fallback to local snapshot (dev/test)
	UserJSON      string `yaml:"user_json"`
	MusicMetaJSON string `yaml:"music_meta_json"`
	MySekaiJSON   string `yaml:"mysekai_json"`
	// PrivateDataCache bounds the process-wide Toolbox private-data cache
	// (compressed bodies); BuiltCache bounds the built-snapshot memo.
	PrivateDataCache SnapshotCacheConfig `yaml:"private_data_cache"`
	BuiltCache       SnapshotCacheConfig `yaml:"built_cache"`
	// NegativeCacheTTL reuses a Toolbox private-data denial (unbound, invalid
	// platform user, banned owner; never not-uploaded) for the same requester
	// and account; 0 = 20s, negative disables.
	NegativeCacheTTL time.Duration `yaml:"negative_cache_ttl"`
}

// SponsorFrameConfig is pjsk_render.sponsor_frame: how long Toolbox
// sponsor-frame answers are reused. Zero or negative fields select the
// defaults (60s with a frame, 30s without one); failed lookups are kept 10s at
// most and never longer than NotFoundTTL.
type SponsorFrameConfig struct {
	CacheTTL    time.Duration `yaml:"cache_ttl"`
	NotFoundTTL time.Duration `yaml:"not_found_ttl"`
}

// SnapshotCacheConfig bounds one process-wide snapshot cache. Zero or
// negative fields select the cache's defaults.
type SnapshotCacheConfig struct {
	MaxBytes   int64         `yaml:"max_bytes"`
	MaxEntries int           `yaml:"max_entries"`
	IdleTTL    time.Duration `yaml:"idle_ttl"` // dropped this long after the last store or use
}

type DeckRecommendConfig struct {
	Enabled                   bool                    `yaml:"enabled"`
	Disable                   bool                    `yaml:"disable"`
	DisableReason             string                  `yaml:"disable_reason"`
	ServiceBaseURL            string                  `yaml:"service_base_url"`
	Targets                   []upstream.TargetConfig `yaml:"targets"`
	MasterdataDir             string                  `yaml:"masterdata_dir"`
	MasterdataRefreshInterval time.Duration           `yaml:"masterdata_refresh_interval"`
	RegistryURL               string                  `yaml:"registry_url"` // Haruki master registry base URL; when set, deck-service loads master data from it and masterdata_dir is not needed
	AdminToken                string                  `yaml:"admin_token"`  // bearer token for deck-service /update/* (its DECK_ADMIN_TOKEN); empty sends no Authorization header
	Timeout                   time.Duration           `yaml:"timeout"`
	MaxRetries                int                     `yaml:"max_retries"`
	RetryWaitTime             time.Duration           `yaml:"retry_wait_time"`
	DefaultAlgs               []string                `yaml:"default_algs"`
}

// RenderCacheConfig is pjsk_render.drawing_cache. The SQLite /cache service
// and its keys (base_url, db_path, gc_interval, require_auth) are gone; TTL is
// the render cache fallback TTL and StorageDir only seeds the legacy
// derivation of the cache storage slot.
type RenderCacheConfig struct {
	StorageDir string        `yaml:"storage_dir"`
	TTL        time.Duration `yaml:"ttl"`
	// ForceCooldown is how often one user may force a fresh render of one
	// command; 0 selects the default (60s), a negative value disables --force.
	ForceCooldown time.Duration `yaml:"force_cooldown"`
	// PlaceholderTTL is the fixed (never extended on a hit) lifetime of a
	// render Drawing flagged with X-Haruki-Render-Missing-Assets, capped by
	// the endpoint's own TTL. 0 (the default) or a negative value keeps such
	// renders out of every cache.
	PlaceholderTTL time.Duration `yaml:"placeholder_ttl"`
}

type ImageCacheConfig struct {
	URI       string `yaml:"uri"`
	Dir       string `yaml:"dir"`
	PGURL     string `yaml:"pg_url"`      // PostgreSQL DSN for deduplication store (optional)
	PGMaxOpen int    `yaml:"pg_max_open"` // index pool bound; 0 = default (8)
	// RenderIndex tunes the image cache index startup policy.
	RenderIndex ImageCacheRenderIndexConfig `yaml:"render_index"`
	// Hosts maps a Drawing node name to its public image-cache base URL; empty
	// derives {"default": uri}.
	Hosts              map[string]string `yaml:"hosts"`
	HostOrder          []string          `yaml:"host_order"`           // preferred order; empty = name sort
	HostsProbePath     string            `yaml:"hosts_probe_path"`     // "" = no probing
	HostsProbeInterval time.Duration     `yaml:"hosts_probe_interval"` // default 30s
	// GC is the render index / garage object collector (keys gc_*, inlined).
	GC ImageCacheGCConfig `yaml:",inline"`
	// LegacyRedirect turns the /ic/* static route into 301s to the image hosts.
	LegacyRedirect ImageCacheLegacyRedirectConfig `yaml:"legacy_redirect"`
}

// ImageCacheGCConfig is pjsk_render.image_cache.gc_*. Collection deletes
// expired render_cache_index rows, then unreferenced garage
// image_cache_entries rows past the retention window, unreferenced store-ref
// rows past gc_store_ref_retention (and, with gc_max_total_bytes, the oldest
// unreferenced rows over the size cap), then their objects, and finally
// render_cache_index rows that never expire and were unused for the
// retention window.
type ImageCacheGCConfig struct {
	// Enable physical deletes only after every Cloud/Drawing writer uses the shared lifecycle protocol.
	ObjectDeleteEnabled bool `yaml:"gc_object_delete_enabled"`
	Enabled             bool `yaml:"gc_enabled"` // default false
	// DryRun defaults to true when unset: only the SELECTs run.
	DryRun              *bool         `yaml:"gc_dry_run"`
	Interval            time.Duration `yaml:"gc_interval"`              // 0 = default (1h)
	Batch               int           `yaml:"gc_batch"`                 // 0 = default (500)
	ObjectRetentionDays int           `yaml:"gc_object_retention_days"` // 0 = default (30)
	// MaxTotalBytes caps the summed size_bytes of garage rows; 0 = no cap.
	// Above it, unreferenced rows still inside the retention window are
	// retired oldest-first, never one used within SizeCapMinAge and never one
	// a render_cache_index row references.
	MaxTotalBytes int64         `yaml:"gc_max_total_bytes"`
	SizeCapMinAge time.Duration `yaml:"gc_size_cap_min_age"` // 0 = default (24h), floor 2h (1h touch throttle + 1h margin)
	// StoreRefRetention keeps an unreferenced store-ref row (a no-store
	// per-user render Drawing uploaded) this long after its last reference.
	// 0 = default (72h); a positive value below 1h is raised to 1h; < 0
	// turns the short retention off (gc_object_retention_days applies).
	StoreRefRetention time.Duration `yaml:"gc_store_ref_retention"`
}

// DryRunEnabled reports gc_dry_run, defaulting to true.
func (c ImageCacheGCConfig) DryRunEnabled() bool {
	return c.DryRun == nil || *c.DryRun
}

// ImageCacheLegacyRedirectConfig is pjsk_render.image_cache.legacy_redirect.
type ImageCacheLegacyRedirectConfig struct {
	// Enabled answers /ic/* with a 301 to the image hosts instead of serving
	// image_cache.dir. Keep it on for at least 30 days after the cutover.
	Enabled bool `yaml:"enabled"`
}

// DrawingArtifactConfig is pjsk_render.drawing_artifact: the rollout dial for
// Drawing artifact mode (C13 directive headers, ArtifactRef responses).
type DrawingArtifactConfig struct {
	// Endpoints lists normalised api paths ("api/pjsk/card/box"); ["*"]
	// enables every image endpoint. Empty = artifact mode off.
	Endpoints []string `yaml:"endpoints"`
	// FetchTimeout bounds reading a ref's bytes back; 0 = default (10s).
	FetchTimeout time.Duration `yaml:"fetch_timeout"`
	// ArtifactTimeout extends the render budget for Drawing's upload; 0 = default (15s).
	ArtifactTimeout time.Duration `yaml:"artifact_timeout"`
	// NoStorePaths lists api path prefixes ("api/pjsk/sk", matched per path
	// segment) that skip the artifact store: X-Haruki-Cache-Store: 0, no
	// render_cache_index lookup; the bytes still reach the bot as an
	// image-cache URL. Absent = DefaultDrawingArtifactNoStorePaths; [] = none.
	NoStorePaths []string `yaml:"no_store_paths"`
	// StoreRef lets Drawing deliver those Cache-Store: 0 renders itself.
	StoreRef DrawingArtifactStoreRefConfig `yaml:"store_ref"`
	// CacheRef moves the render index write of stored renders from Drawing
	// to Cloud.
	CacheRef DrawingArtifactCacheRefConfig `yaml:"cache_ref"`
}

// DrawingArtifactCacheRefConfig is pjsk_render.drawing_artifact.cache_ref.
//
// For a matching render sent with X-Haruki-Cache-Store: 1, Cloud also sends
// X-Haruki-Artifact-Mode: cache-ref. Drawing then uploads the image as for a
// store-ref and makes no render index round trip; Cloud, next to the
// database, writes the image_cache_entries and render_cache_index rows in one
// content-locked transaction. Renders Drawing may not cache (missing assets,
// stale renderer) are answered store0 as before, so the placeholder rule is
// unchanged.
//
// This removes Drawing's index round trips from every cached render. A
// Drawing without the mode writes the rows itself (today's path). It needs a
// remote (non-local) image_cache slot and render_index.lookup_enabled.
type DrawingArtifactCacheRefConfig struct {
	// Enabled is the master switch; default false.
	Enabled bool `yaml:"enabled"`
	// Paths lists api path prefixes (matched per path segment) to roll out
	// gradually. Absent = every artifact endpoint; [] = none. no_store_paths
	// are never affected.
	Paths []string `yaml:"paths"`
}

// EffectiveCacheRefPaths is the cache-ref path list in force: nil while
// cache_ref is disabled, ["*"] (every artifact endpoint) while
// cache_ref.paths is absent.
func (c DrawingArtifactConfig) EffectiveCacheRefPaths() []string {
	if !c.CacheRef.Enabled {
		return nil
	}
	if c.CacheRef.Paths == nil {
		return []string{"*"}
	}
	return c.CacheRef.Paths
}

// DrawingArtifactStoreRefConfig is pjsk_render.drawing_artifact.store_ref.
//
// For a matching render whose directive already carries
// X-Haruki-Cache-Store: 0, Cloud also sends X-Haruki-Artifact-Mode: store-ref.
// Drawing then uploads the image to the image-cache bucket itself, under
// Cloud's key layout, and answers a small ref. Cloud records the same
// image_cache_entries row it writes for its own uploads, so retention and GC
// are unchanged, and sends the bot the URL.
//
// This removes the WAN transfer of the image bytes and Cloud's own PUT. Any
// fallback (a Drawing without the mode, or a failed upload answered with
// X-Haruki-Artifact-Degraded: 1) is today's path. It needs a remote
// (non-local) image_cache slot.
type DrawingArtifactStoreRefConfig struct {
	// Enabled is the master switch; default false.
	Enabled bool `yaml:"enabled"`
	// Paths lists api path prefixes (matched per path segment) to roll out
	// gradually. Absent = the effective no_store_paths plus
	// DefaultDrawingArtifactStoreRefUncachedPaths; [] = none. Only renders
	// sent with Cache-Store: 0 (no_store_paths and the uncached endpoints
	// event/detail and misc/alias-list) are affected.
	Paths []string `yaml:"paths"`
}

// EffectiveStoreRefPaths is the store-ref path list in force: nil while
// store_ref is disabled; while store_ref.paths is absent, the effective
// no_store_paths followed by DefaultDrawingArtifactStoreRefUncachedPaths.
func (c DrawingArtifactConfig) EffectiveStoreRefPaths() []string {
	if !c.StoreRef.Enabled {
		return nil
	}
	if c.StoreRef.Paths == nil {
		uncached := DefaultDrawingArtifactStoreRefUncachedPaths()
		paths := make([]string, 0, len(c.NoStorePaths)+len(uncached))
		paths = append(paths, c.NoStorePaths...)
		return append(paths, uncached...)
	}
	return c.StoreRef.Paths
}

// DefaultDrawingArtifactStoreRefUncachedPaths are the uncached endpoints that
// store_ref covers when store_ref.paths is absent. They are never stored, so
// every render is already sent with Cache-Store: 0 and they are not part of
// no_store_paths. event/detail answers a 270-350 KB JPEG that otherwise
// crosses the WAN to Cloud only to be PUT back to the image cache.
// misc/alias-list stays opt-in.
func DefaultDrawingArtifactStoreRefUncachedPaths() []string {
	return []string{"api/pjsk/event/detail"}
}

// DefaultDeckRecommendAlgorithms is the deck_recommend.default_algs default:
// the algorithms an explicit "all" expands to. Requests without an algorithm
// run xbb regardless of this list.
func DefaultDeckRecommendAlgorithms() []string {
	return []string{"xbb"}
}

// DefaultDrawingArtifactNoStorePaths are the per-user renders whose render
// index rows were almost never reused (2026-10-01: sk 1/543, mysekai
// map/resource/talk-list/music-record/door-upgrade 1/215, deck 0/37,
// event planner 0/2), so the artifact upload is pure latency for them.
func DefaultDrawingArtifactNoStorePaths() []string {
	return []string{
		"api/pjsk/deck",
		"api/pjsk/event/planner",
		"api/pjsk/sk",
		"api/pjsk/mysekai/map",
		"api/pjsk/mysekai/resource",
		"api/pjsk/mysekai/talk-list",
		"api/pjsk/mysekai/music-record",
		"api/pjsk/mysekai/door-upgrade",
	}
}

// ImageCacheRenderIndexConfig is pjsk_render.image_cache.render_index.
type ImageCacheRenderIndexConfig struct {
	// RequirePG makes an unavailable image cache index fatal at startup
	// instead of an ERROR log.
	RequirePG bool `yaml:"require_pg"`
	// DDLEnabled runs the render index DDL (widen image_cache_entries, create
	// render_cache_index) at startup. The ALTERs take a brief ACCESS EXCLUSIVE
	// lock, so schedule the first enabled start off-peak.
	DDLEnabled bool `yaml:"ddl_enabled"`
	// LookupEnabled makes the render cache read the render index.
	LookupEnabled bool `yaml:"lookup_enabled"`
	// TouchInterval is the per-key sliding-TTL throttle; 0 = default (60s).
	TouchInterval time.Duration `yaml:"touch_interval"`
}

type MusicMetaConfig struct {
	RefreshInterval time.Duration `yaml:"refresh_interval"` // default: 30m
	OutputDir       string        `yaml:"output_dir"`       // optional directory to persist fetched music_metas JSON
	Source          string        `yaml:"source"`           // legacy (default, sekai-data.3-3.dev layout) or registry (Haruki master registry /v1/metas)
	BaseURL         string        `yaml:"base_url"`         // upstream host; required for source=registry, optional mirror for legacy
}

type SKForecastConfig struct {
	LocalBaseURL string `yaml:"local_base_url"`
	ProxyURL     string `yaml:"proxy_url"` // HTTP proxy for the third-party forecast sources only
	CachePath    string `yaml:"cache_path"`
	// Third-party forecast source locations; empty selects the built-in
	// defaults. Both 33Kit settings are full URLs, the others
	// are base URLs.
	ThirtyThreeKitURL         string `yaml:"thirty_three_kit_url"`
	ThirtyThreeKitCheerfulURL string `yaml:"thirty_three_kit_cheerful_url"`
	MoesekaiBaseURL           string `yaml:"moesekai_base_url"`
	SnowyLegacyBaseURL        string `yaml:"snowy_legacy_base_url"`
	SekaRunBaseURL            string `yaml:"sekarun_base_url"`
}

type MySekaiHousingCompetitionConfig struct {
	CachePath       string        `yaml:"cache_path"`
	RefreshInterval time.Duration `yaml:"refresh_interval"`
}

// MySekaiFixtureFriendcodesConfig configures the third-party fixture
// friend-code source shown on MySekai fixture cards. Zero values select the
// built-in defaults (pjsk-static.8823.eu.org, 3h TTL, 5m failure TTL, 10s
// timeout).
type MySekaiFixtureFriendcodesConfig struct {
	Disabled   bool          `yaml:"disabled"`
	URL        string        `yaml:"url"`
	Label      string        `yaml:"label"`
	TTL        time.Duration `yaml:"ttl"`
	FailureTTL time.Duration `yaml:"failure_ttl"`
	Timeout    time.Duration `yaml:"timeout"`
}

type Preview3DConfig struct {
	Enabled               bool              `yaml:"enabled"`
	EngineBaseURL         string            `yaml:"engine_base_url"`
	EngineBaseURLs        map[string]string `yaml:"engine_base_urls"`
	StaticRelativeDir     string            `yaml:"static_relative_dir"`
	StaticOutputDir       string            `yaml:"static_output_dir"`
	Width                 int               `yaml:"width"`
	Height                int               `yaml:"height"`
	Scale                 float64           `yaml:"scale"`
	Timeout               time.Duration     `yaml:"timeout"`
	RegistryCacheTTL      time.Duration     `yaml:"registry_cache_ttl"`
	CaptureExistsTTL      time.Duration     `yaml:"capture_exists_ttl"`
	CaptureMaxConcurrency int               `yaml:"capture_max_concurrency"`
	CaptureAcquireTimeout time.Duration     `yaml:"capture_acquire_timeout"`
	TemporaryCaptureTTL   time.Duration     `yaml:"temporary_capture_ttl"`
	CaptureCacheVersion   string            `yaml:"capture_cache_version"`
	CameraPreset          string            `yaml:"camera_preset"`
	CameraProfile         string            `yaml:"camera_profile"`
}

// MySekaiCNWhitelistEntry defines a platform+group pair allowed to use
// MySekai features on the CN region.
type MySekaiCNWhitelistEntry struct {
	Platform string `yaml:"platform"`
	GroupID  string `yaml:"group_id"`
	BotID    string `yaml:"bot_id"`
}

// OverseasRenderConfig is pjsk_render.overseas: a second render chain for
// pictures that may be drawn outside China (see internal/pjsk/drawsite). It
// has its own Drawing nodes, image bucket, image cache database and public
// hosts, and shares nothing with the chain in China, which takes over when it
// fails.
type OverseasRenderConfig struct {
	Enabled        bool                    `yaml:"enabled"` // default false
	DrawingTargets []upstream.TargetConfig `yaml:"drawing_targets"`
	// DrawingTimeout bounds one render before China takes over; 0 = default (12s).
	DrawingTimeout time.Duration `yaml:"drawing_timeout"`
	// DialTimeout bounds connecting to a node; 0 = default (3s).
	DialTimeout time.Duration `yaml:"dial_timeout"`
	// PGURL is the image cache database of this chain. It must not be the one
	// of image_cache.pg_url: a picture has one location per database.
	PGURL     string `yaml:"pg_url"`
	PGMaxOpen int    `yaml:"pg_max_open"` // 0 = default (8)
	// Storage is the image bucket next to the nodes (an s3 block). It must
	// belong to this chain alone: whatever is in it is deleted once it is
	// three days old (imagecache.AgeLimit).
	Storage storage.ProviderConfig `yaml:"storage"`
	// Hosts maps a Drawing node name to the public base URL of the bucket.
	Hosts     map[string]string `yaml:"hosts"`
	HostOrder []string          `yaml:"host_order"`
	// AssetsBaseURLs serve the game assets that are sent as a link to requests
	// of this chain; empty = asset_dirs.assets_base_urls.
	AssetsBaseURLs []string `yaml:"assets_base_urls"`
	// ChinaStore keeps the pictures for closed platforms that are drawn in
	// China, because overseas failed or the picture needs something that exists
	// only there. They follow the three days of this chain too, so they must
	// not share files with the image cache in China, which keeps what is used.
	ChinaStore ShortLivedStoreConfig `yaml:"china_store"`
}

// ShortLivedStoreConfig is an image store whose pictures are deleted once they
// are three days old (imagecache.AgeLimit). Its database and its bucket must
// belong to it alone.
type ShortLivedStoreConfig struct {
	PGURL     string                 `yaml:"pg_url"`
	PGMaxOpen int                    `yaml:"pg_max_open"` // 0 = default (8)
	Storage   storage.ProviderConfig `yaml:"storage"`
	// Hosts maps a name to a public base URL of the bucket. They must not be
	// cached by a CDN for longer than the three days.
	Hosts     map[string]string `yaml:"hosts"`
	HostOrder []string          `yaml:"host_order"`
}

// Validate refuses a half-configured chain, and a store that is also used for
// something else: everything in it is deleted after three days.
func (c OverseasRenderConfig) Validate(chinaPGURL string, china StorageConfig) error {
	if !c.Enabled {
		return nil
	}
	if len(c.DrawingTargets) == 0 {
		return errors.New("pjsk_render.overseas.drawing_targets is empty")
	}
	overseas := ShortLivedStoreConfig{PGURL: c.PGURL, Storage: c.Storage, Hosts: c.Hosts}
	if err := overseas.validate("pjsk_render.overseas", chinaPGURL, china); err != nil {
		return err
	}
	if err := c.ChinaStore.validate("pjsk_render.overseas.china_store", chinaPGURL, china); err != nil {
		return err
	}
	if strings.TrimSpace(c.ChinaStore.PGURL) == strings.TrimSpace(c.PGURL) {
		return errors.New("pjsk_render.overseas.china_store.pg_url must not be the database of overseas.pg_url")
	}
	if strings.TrimSpace(c.ChinaStore.Storage.Bucket) == strings.TrimSpace(c.Storage.Bucket) {
		return errors.New("pjsk_render.overseas.china_store.storage.bucket must not have the name of overseas.storage.bucket")
	}
	return nil
}

func (c ShortLivedStoreConfig) validate(name, chinaPGURL string, china StorageConfig) error {
	pgURL := strings.TrimSpace(c.PGURL)
	switch {
	case pgURL == "":
		return fmt.Errorf("%s.pg_url is empty", name)
	case pgURL == strings.TrimSpace(chinaPGURL):
		return fmt.Errorf("%s.pg_url must not be the database of image_cache.pg_url", name)
	case c.Storage.IsZero():
		return fmt.Errorf("%s.storage is empty", name)
	case len(c.Hosts) == 0:
		return fmt.Errorf("%s.hosts is empty", name)
	case strings.Trim(c.Storage.Root+c.Storage.Prefix, "/ ") != "":
		return fmt.Errorf("%s.storage must have neither root nor prefix: it needs a bucket of its own", name)
	}
	bucket := strings.TrimSpace(c.Storage.Bucket)
	for _, slot := range storage.Slots {
		for provider := china.Provider(slot); provider != nil; provider = provider.Mirror {
			if bucket != "" && strings.TrimSpace(provider.Bucket) == bucket {
				return fmt.Errorf("%s.storage.bucket %q is also the bucket of storage.%s", name, bucket, slot)
			}
		}
	}
	return nil
}

type PJSKRenderConfig struct {
	PlayerFrameOverrides      []PlayerFrameOverride           `yaml:"player_frame_overrides"`
	SponsorFrame              SponsorFrameConfig              `yaml:"sponsor_frame"`
	AssetIndex                AssetIndexConfig                `yaml:"asset_index"`
	DrawingCacheVersions      DrawingCacheVersionsConfig      `yaml:"drawing_cache_versions"`
	CachePersistenceNamespace string                          `yaml:"cache_persistence_namespace"`
	Enabled                   bool                            `yaml:"enabled"`
	DrawingBaseURL            string                          `yaml:"drawing_base_url"`
	DrawingTargets            []upstream.TargetConfig         `yaml:"drawing_targets"`
	DrawingTimeout            time.Duration                   `yaml:"drawing_timeout"`
	DrawingRetryCount         int                             `yaml:"drawing_retry_count"`
	DrawingCache              RenderCacheConfig               `yaml:"drawing_cache"`
	DrawingSKMaxConcurrency   int                             `yaml:"drawing_sk_max_concurrency"`
	DrawingSKAcquireTimeout   time.Duration                   `yaml:"drawing_sk_acquire_timeout"`
	DrawingMaxConcurrency     int                             `yaml:"drawing_max_concurrency"`
	DrawingArtifact           DrawingArtifactConfig           `yaml:"drawing_artifact"`
	ImageCache                ImageCacheConfig                `yaml:"image_cache"`
	AssetDirs                 AssetDirsConfig                 `yaml:"asset_dirs"`
	LocalMasterdata           LocalMasterdataConfig           `yaml:"local_masterdata"`
	MasterdataRegistry        MasterdataRegistryConfig        `yaml:"masterdata_registry"`
	UserSnapshot              UserSnapshotConfig              `yaml:"user_snapshot"`
	MusicMeta                 MusicMetaConfig                 `yaml:"music_meta"`
	SKForecast                SKForecastConfig                `yaml:"sk_forecast"`
	MySekaiHousingCompetition MySekaiHousingCompetitionConfig `yaml:"mysekai_housing_competition"`
	MySekaiFixtureFriendcodes MySekaiFixtureFriendcodesConfig `yaml:"mysekai_fixture_friendcodes"`
	Preview3D                 Preview3DConfig                 `yaml:"preview_3d"`
	DeckRecommend             DeckRecommendConfig             `yaml:"deck_recommend"`
	Storage                   StorageConfig                   `yaml:"storage"`
	AssetProbe                AssetProbeConfig                `yaml:"asset_probe"`
	Overseas                  OverseasRenderConfig            `yaml:"overseas"`
}

// ValidateCacheVersions rejects a partial protocol rollout: Drawing only reads
// resource revision headers inside its C13 artifact directive.
func (c PJSKRenderConfig) ValidateCacheVersions() error {
	if !c.DrawingCacheVersions.Enabled {
		return nil
	}
	for _, endpoint := range c.DrawingArtifact.Endpoints {
		if strings.TrimSpace(endpoint) == "*" {
			return nil
		}
	}
	return fmt.Errorf("pjsk_render.drawing_cache_versions.enabled requires drawing_artifact.endpoints to contain '*'")
}

// Validate refuses settings that contradict each other.
func (c PJSKRenderConfig) Validate() error {
	return errors.Join(c.ValidateCacheVersions(), c.Overseas.Validate(c.ImageCache.PGURL, c.Storage))
}

// StorageConfig is pjsk_render.storage: one Asset-Updater style provider
// block per fixed slot (assets, user_upload, static, cache, image_cache).
type StorageConfig = storage.SetConfig

type CensorConfig struct {
	// Text censor — Baidu AI Content Censor (TextCensor)
	BaiduAPIKey string `yaml:"baidu_api_key"`
	BaiduSecret string `yaml:"baidu_secret"`
	// Image censor — Tencent Cloud Image Moderation Service (IMS)
	TencentSecretID  string `yaml:"tencent_secret_id"`
	TencentSecretKey string `yaml:"tencent_secret_key"`
	TencentRegion    string `yaml:"tencent_region"`   // default: ap-guangzhou
	TencentBizType   string `yaml:"tencent_biz_type"` // optional Biz type tag
	// Censor result database
	CensorDBType string        `yaml:"censor_db_type"`
	CensorDBURL  string        `yaml:"censor_db_url"`
	CensorDBPool dbpool.Config `yaml:"censor_db_pool"`
}

// NoiseStaticKeyConfig names one Noise static key pair by a stable identifier.
type NoiseStaticKeyConfig struct {
	KeyID      string `yaml:"key_id" json:"key_id"`
	PrivateKey string `yaml:"private_key" json:"private_key"` // hex-encoded 32-byte X25519 private key
}

type HarukiBotDBConfig struct {
	DBType              string        `yaml:"db_type"`
	DBURL               string        `yaml:"db_url"`
	Pool                dbpool.Config `yaml:"pool"`
	CredentialSignToken string        `yaml:"credential_sign_token"`
	SessionSignToken    string        `yaml:"session_sign_token"`
	InternalAPIToken    string        `yaml:"internal_api_token"`
	// AuthV3SessionTTL bounds sessions issued by the Noise-wrapped AuthV3
	// endpoint. 0 = default (1h); clamped to [1m, 30d].
	AuthV3SessionTTL time.Duration `yaml:"auth_v3_session_ttl"`
	// NoisePrivateKey is the legacy single Noise static key (hex, 32 bytes).
	// It joins the ring under key id "default" and stays primary when set.
	NoisePrivateKey string `yaml:"noise_private_key"`
	// NoiseKeys lists additional Noise static keys accepted during rotation,
	// each with a stable key_id clients can reference. Order matters: the
	// first accepted key (noise_private_key if set, else noise_keys[0]) is
	// the primary key advertised to clients.
	NoiseKeys []NoiseStaticKeyConfig `yaml:"noise_keys"`
	// ManifestSigningKey is the hex-encoded 32-byte Ed25519 seed of the ONLINE
	// key that signs command manifests. It is delegated by the offline root
	// through the trust keyset; rotate it by publishing a new keyset first.
	// Empty disables manifest signing (dev only; warned in production).
	ManifestSigningKey   string `yaml:"manifest_signing_key"`
	ManifestSigningKeyID string `yaml:"manifest_signing_key_id"`
	// TrustKeysetPath points at the offline-signed keyset envelope produced by
	// cmd/trust-signer. It is served verbatim at GET /api/v3/trust/keyset and,
	// when BuildPolicyRootPublicKey is set, verified against that root so its
	// release_signing_keys may sign the build policy in the root's place.
	TrustKeysetPath        string        `yaml:"trust_keyset_path"`
	ResponseElectionWindow time.Duration `yaml:"response_election_window"`
	// ResponseElectionRoster enables the learned per-group bot roster: groups
	// with a single known bot skip the election window entirely, and members
	// that stop joining are demoted after repeated absences.
	ResponseElectionRoster bool `yaml:"response_election_roster"`
	// AllowRequestsWithoutNonce relaxes replay protection: when true, bot
	// command requests missing timestamp+nonce are accepted (nonces are still
	// validated whenever present). Default false: every request must carry a
	// fresh nonce. This Cloud line only serves AuthV3 clients, which always
	// send the fields; the switch exists as an emergency rollback lever.
	AllowRequestsWithoutNonce bool `yaml:"allow_requests_without_nonce"`
	// RequestNonceWindow is the accepted clock skew for the request timestamp
	// and the single-use TTL of the nonce. 0 = default (5m).
	RequestNonceWindow time.Duration `yaml:"request_nonce_window"`
	// BuildPolicyPath points at the client build policy document (release
	// allowlist + revocations). Plain JSON, or a trustsign envelope with
	// domain haruki-cloud/release/v1 when BuildPolicyRootPublicKey is set.
	// The file is re-read when its mtime changes (checked every 30s).
	BuildPolicyPath string `yaml:"build_policy_path"`
	// BuildPolicyMode is "off", "log-only" or "enforce". Empty means
	// "log-only" when BuildPolicyPath is set and "off" otherwise, so a new
	// policy file starts by measuring before it starts rejecting logins.
	BuildPolicyMode string `yaml:"build_policy_mode"`
	// BuildPolicyRootPublicKey (hex, 32 bytes) makes the Cloud verify the
	// policy file's signature: directly against the offline root, or against
	// a release key the root delegated through the keyset at TrustKeysetPath.
	// Without it the file is trusted as-is (host filesystem integrity only).
	BuildPolicyRootPublicKey string `yaml:"build_policy_root_public_key"`
	// BuildProofModuleDir holds the private modules that check the build
	// proofs the policy asks for, each named <sha256>.wasm. Without a module
	// logins are admitted and reported.
	BuildProofModuleDir string `yaml:"build_proof_module_dir"`
	// BuildProofFailureAction is what a failed proof of a build in "require"
	// does: "alert" (the default) lets the login through, "reject" refuses it.
	BuildProofFailureAction string `yaml:"build_proof_failure_action"`
	// BuildProofTamperedAlertLimit is how many bots of one build raise a
	// proof_tampered alert of their own in a day; the next one is a summary.
	// 0 = no limit.
	BuildProofTamperedAlertLimit int `yaml:"build_proof_tampered_alert_limit"`
	// QQBotAppCheckMode checks requests of official QQ bots against the apps
	// registered in bot_app: "off", "log-only" or "enforce". Empty means
	// "log-only": failures are logged and the request runs. Discord and
	// Telegram requests are enforced in every mode.
	QQBotAppCheckMode string `yaml:"qqbot_app_check_mode"`
	// QQBotAppCheckLogOnlyBots are bot IDs that stay in log-only while the
	// mode is enforce.
	QQBotAppCheckLogOnlyBots []string `yaml:"qqbot_app_check_log_only_bots"`
	// CommandLogRetention prunes old command_logs rows on writable API nodes.
	CommandLogRetention CommandLogRetentionConfig `yaml:"command_log_retention"`
}

// CommandLogRetentionConfig is haruki_bot.command_log_retention. The job
// deletes command_logs rows older than Days in batches, once per Interval,
// on writable API nodes only (never on node.read_only).
type CommandLogRetentionConfig struct {
	// Days keeps this many days of command logs. 0 = default (180);
	// negative disables the job.
	Days int `yaml:"days"`
	// Batch is the row count of one DELETE. 0 = default (5000), max 10000.
	Batch int `yaml:"batch"`
	// BatchPause is the sleep between batches. 0 = default (1s).
	BatchPause time.Duration `yaml:"batch_pause"`
	// Interval is the time between runs. 0 = default (24h).
	Interval time.Duration `yaml:"interval"`
	// InitialDelay is the wait before the first run after startup.
	// 0 = default (10m).
	InitialDelay time.Duration `yaml:"initial_delay"`
}

// SecurityConfig tunes security event alerting (login failures, replays,
// rejected builds, credential anomalies).
type SecurityConfig struct {
	// AlertWebhookURL receives one JSON POST when an event kind crosses
	// AlertThreshold occurrences for the same bot / source inside
	// AlertWindow. Empty logs the alert at ERROR level only.
	AlertWebhookURL string `yaml:"alert_webhook_url"`
	// AlertWebhookToken, when set, is sent as "Authorization: Bearer <token>"
	// on every alert POST. It is a secret: never log it.
	AlertWebhookToken string `yaml:"alert_webhook_token"`
	// AlertThreshold is the occurrence count that triggers an alert. 0 = 5.
	AlertThreshold int `yaml:"alert_threshold"`
	// AlertWindow is the counting window. 0 = 10m.
	AlertWindow time.Duration `yaml:"alert_window"`
	// AuthIPBan bans a source address from AuthV3 login after repeated
	// failures (docs/build-policy.cn.md).
	AuthIPBan AuthIPBanConfig `yaml:"auth_ip_ban"`
}

// AuthIPBanConfig tunes the automatic login ban per source address. Zero
// values take the defaults noted on each field.
type AuthIPBanConfig struct {
	// Enabled switches the ban on. nil = false: it ships dark.
	Enabled *bool `yaml:"enabled"`
	// Threshold is the number of counted failures inside Window that bans
	// the address. 0 = 10.
	Threshold int `yaml:"threshold"`
	// Window is the fixed counting window, started by the first failure.
	// 0 = 10m.
	Window time.Duration `yaml:"window"`
	// BanDuration is the first ban's length. 0 = 6h.
	BanDuration time.Duration `yaml:"ban_duration"`
	// MaxBanDuration caps escalation: each repeat ban inside
	// EscalationWindow doubles the previous length up to this value.
	// 0 = 24h; a value at or below BanDuration disables escalation.
	MaxBanDuration time.Duration `yaml:"max_ban_duration"`
	// EscalationWindow is how long an address's ban count is remembered
	// after its latest ban. 0 = 168h.
	EscalationWindow time.Duration `yaml:"escalation_window"`
	// CountBuildRejected counts enforced build-policy rejections as
	// failures. nil = true.
	CountBuildRejected *bool `yaml:"count_build_rejected"`
	// ExemptKnownBots lets a bot that logged in successfully from the banned
	// address within KnownBotTTL (and has not failed from it since) keep
	// logging in. nil = true.
	ExemptKnownBots *bool `yaml:"exempt_known_bots"`
	// KnownBotTTL is how long a successful login keeps its bot known for
	// that address. 0 = 168h.
	KnownBotTTL time.Duration `yaml:"known_bot_ttl"`
	// BlockBotRoutes also rejects every other bot route (commands, manifest,
	// logout) from a banned address. Off by default: one address often
	// hosts several bots.
	BlockBotRoutes bool `yaml:"block_bot_routes"`
	// NeverBanCIDRs adds addresses or CIDRs that are never banned to the
	// built-in loopback, private, link-local and shared (100.64.0.0/10)
	// ranges.
	NeverBanCIDRs []string `yaml:"never_ban_cidrs"`
}

// DiagnosticsConfig is diagnostics: an opt-in plain-HTTP listener, separate
// from the public Fiber server, that serves net/http/pprof, expvar and a
// runtime/GC summary for operators. It carries no authentication, so it must
// stay on a loopback address and be reached via docker exec, an SSH tunnel or
// a 127.0.0.1-only port publish.
type DiagnosticsConfig struct {
	// ListenAddr is host:port for the diagnostics server. Empty disables it.
	ListenAddr string `yaml:"listen_addr"`
	// AllowNonLoopback permits a non-loopback host in ListenAddr. Without it a
	// non-loopback address is refused at startup and the service runs on
	// without diagnostics.
	AllowNonLoopback bool `yaml:"allow_non_loopback"`
}

type UsersDBConfig struct {
	DBType string        `yaml:"db_type"`
	DBURL  string        `yaml:"db_url"`
	Pool   dbpool.Config `yaml:"pool"`
}

// DatabaseConfig holds settings shared by every ent database the API role
// opens (users, pjsk, chunithm, censor, bot). The sekai database keeps its own
// sekai.auto_migrate because SekaiAPI owns that schema.
type DatabaseConfig struct {
	// AutoMigrate runs Schema.Create (and the data steps that follow it) for
	// every ent database at API startup. nil keeps the default (enabled).
	// Production sets it to false and applies schema changes with the
	// `migrate` role once per deploy, which keeps startup free of the schema
	// inspection round-trips.
	AutoMigrate *bool `yaml:"auto_migrate"`
}

// AutoMigrateEnabled reports whether the API role migrates the ent databases
// at startup; unset means enabled.
func (c DatabaseConfig) AutoMigrateEnabled() bool {
	return c.AutoMigrate == nil || *c.AutoMigrate
}

type ModerationConfig struct {
	AdminQQIDs []string `yaml:"admin_qq_ids"`
}

type RedisConfig struct {
	Host     string `yaml:"host"`
	Port     int    `yaml:"port"`
	Password string `yaml:"password"`
}

type SekaiAPIConfig struct {
	BaseURL string `yaml:"base_url"`
	// BackupBaseURL is a standby entry used only when targets is not set:
	// the effective targets are then base_url plus this URL as a backup.
	BackupBaseURL string                  `yaml:"backup_base_url"`
	Token         string                  `yaml:"token"`
	Targets       []upstream.TargetConfig `yaml:"targets"`
	Retry         UpstreamRetryConfig     `yaml:"retry"`
	// ProfileCache tunes the in-process public profile cache, whose TTL is
	// backend.api_cache_ttl.
	ProfileCache SekaiProfileCacheConfig `yaml:"profile_cache"`
}

// SekaiProfileCacheConfig tunes the SekaiAPI public profile cache. Zero
// picks the default of each field; a negative duration turns the feature
// off (max_entries <= 0 keeps the default).
type SekaiProfileCacheConfig struct {
	// MaxEntries bounds the cached profiles and failures (LRU). Default 4096.
	MaxEntries int `yaml:"max_entries"`
	// NotFoundTTL caches a 404 (no such player). Default 30m.
	NotFoundTTL time.Duration `yaml:"not_found_ttl"`
	// FailureTTL caches a transport failure, timeout or 5xx answer.
	// Default 2m, capped at backend.api_cache_ttl.
	FailureTTL time.Duration `yaml:"failure_ttl"`
	// SoftDeadline is how long commands that can fall back to the suite
	// snapshot wait for an uncached profile. Default 1.5s.
	SoftDeadline time.Duration `yaml:"soft_deadline"`
}

// uniqueTargetNames renames every repeat of a target name to "<name>#<n>"
// (n = 2, 3, ... in config order, skipping names already in use) and logs one
// warning per repeated name. The first occurrence keeps its name.
func uniqueTargetNames(targets []upstream.TargetConfig, section string) []upstream.TargetConfig {
	used := make(map[string]bool, len(targets))
	for _, target := range targets {
		used[target.Name] = true
	}
	seen := make(map[string]int, len(targets))
	var warned []string
	for i := range targets {
		name := targets[i].Name
		seen[name]++
		if seen[name] == 1 {
			continue
		}
		if !slices.Contains(warned, name) {
			warned = append(warned, name)
			logger.NewLoggerFromGlobal("Config").Warn("duplicate upstream target name renamed",
				"section", section,
				"target", name,
			)
		}
		n := seen[name]
		renamed := name + "#" + strconv.Itoa(n)
		for used[renamed] {
			n++
			renamed = name + "#" + strconv.Itoa(n)
		}
		used[renamed] = true
		targets[i].Name = renamed
	}
	return targets
}

// SekaiAPIBackupTargetName names the backup target built from
// backup_base_url.
const SekaiAPIBackupTargetName = "sekai-api-backup"

// EffectiveTargets resolves the Sekai API targets: targets when any has a
// base_url, else base_url, plus backup_base_url as a backup target in that
// case. Target names key failover health, so a repeated name is made unique
// (see uniqueTargetNames).
func (c SekaiAPIConfig) EffectiveTargets() []upstream.TargetConfig {
	const prefix = "sekai-api"
	if explicit := upstream.ResolveTargets("", c.Targets, prefix); len(explicit) > 0 {
		return uniqueTargetNames(explicit, "sekai_api.targets")
	}
	if strings.TrimSpace(c.BackupBaseURL) == "" {
		return upstream.ResolveTargets(c.BaseURL, nil, prefix)
	}
	return upstream.ResolveTargets("", []upstream.TargetConfig{
		{BaseURL: c.BaseURL},
		{Name: SekaiAPIBackupTargetName, BaseURL: c.BackupBaseURL, Backup: true},
	}, prefix)
}

type TrackerConfig struct {
	BaseURL                         string              `yaml:"base_url"`
	Token                           string              `yaml:"token"`
	UserAgent                       string              `yaml:"user_agent"`
	Timeout                         time.Duration       `yaml:"timeout"`
	TraceBatchWindow                time.Duration       `yaml:"trace_batch_window"`
	TraceBatchMaxWait               time.Duration       `yaml:"trace_batch_max_wait"`
	TraceBatchFlushRanks            int                 `yaml:"trace_batch_flush_ranks"`
	TraceLeaderboardMaxConcurrency  int                 `yaml:"trace_leaderboard_max_concurrency"`
	LatestLeaderboardMaxConcurrency int                 `yaml:"latest_leaderboard_max_concurrency"`
	AcquireTimeout                  time.Duration       `yaml:"acquire_timeout"`
	Retry                           UpstreamRetryConfig `yaml:"retry"`
}

type ToolboxConfig struct {
	BaseURL   string `yaml:"base_url"`
	APIToken  string `yaml:"api_token"`
	UserAgent string `yaml:"user_agent"`
	// ConditionalFetch sends known_upload_time on private game-data reads so an
	// unchanged snapshot answers 304 without a payload. Requires a Toolbox
	// deployment with conditional read support; when false the same semantics
	// are emulated with the legacy upload_time probe.
	ConditionalFetch bool `yaml:"conditional_fetch"`
	// Timeout bounds one HTTP attempt, response body included; zero or
	// negative means DefaultToolboxTimeout.
	Timeout time.Duration `yaml:"timeout"`
	// SuiteProfile is the Toolbox profile requested on whole-Suite reads
	// (?profile=). Toolbox renders it as the full document minus keys Cloud
	// never reads. nil (unset) means DefaultToolboxSuiteProfile; an explicit
	// empty string reads the whole document (the pre-profile behaviour).
	// Field projections (?key=) and MySekai reads never carry a profile.
	SuiteProfile *string `yaml:"suite_profile"`
	// ConnectionsEnabled opens the connection commands (/关联, /取消关联) with
	// everything that goes with them: automatic binding of confirmed accounts,
	// the replies that point at /关联, and the reminder about old grants.
	// Requires a Toolbox with the connection endpoints. The Toolbox has its own
	// switch per user; until that is open nothing changes for them.
	ConnectionsEnabled bool `yaml:"connections_enabled"`
	// ConnectionsOpenToAll says that the Toolbox has opened connections to every
	// user. Replies about missing data or access then name the new page and
	// /关联. Until then most users cannot see that page. Has no effect without
	// ConnectionsEnabled.
	ConnectionsOpenToAll bool                `yaml:"connections_open_to_all"`
	Retry                UpstreamRetryConfig `yaml:"retry"`
}

// DefaultToolboxTimeout is the per-attempt Toolbox timeout used when
// toolbox.timeout is unset.
const DefaultToolboxTimeout = 5 * time.Second

// DefaultToolboxSuiteProfile is the Suite profile used when
// toolbox.suite_profile is unset.
const DefaultToolboxSuiteProfile = "cloud"

// toolboxSuiteProfiles lists the profiles Cloud may request. Toolbox answers
// 400 to an unknown name, which would fail every whole-Suite read, so an
// unsupported value is rejected at startup instead.
var toolboxSuiteProfiles = map[string]bool{"": true, DefaultToolboxSuiteProfile: true}

// ResolvedSuiteProfile returns the profile to request on whole-Suite reads,
// or "" for the whole document. A nil receiver means no profile.
func (c *ToolboxConfig) ResolvedSuiteProfile() string {
	if c == nil {
		return ""
	}
	if c.SuiteProfile == nil {
		return DefaultToolboxSuiteProfile
	}
	return strings.TrimSpace(*c.SuiteProfile)
}

// ValidateSuiteProfile rejects a toolbox.suite_profile Cloud does not support.
func (c *ToolboxConfig) ValidateSuiteProfile() error {
	if profile := c.ResolvedSuiteProfile(); !toolboxSuiteProfiles[profile] {
		return fmt.Errorf("toolbox.suite_profile: unsupported profile %q (use %q, or \"\" for the whole document)", profile, DefaultToolboxSuiteProfile)
	}
	return nil
}

type HMESConfig struct {
	PublicBaseURL   string `yaml:"public_base_url"`
	InternalBaseURL string `yaml:"internal_base_url"`
	InternalToken   string `yaml:"internal_token"`
	UserAgent       string `yaml:"user_agent"`
}

type Config struct {
	Profile     Profile           `yaml:"profile"`
	Node        NodeConfig        `yaml:"node"`
	Backend     BackendConfig     `yaml:"backend"`
	Chunithm    ChunithmConfig    `yaml:"chunithm"`
	PJSK        PJSKConfig        `yaml:"pjsk"`
	Sekai       SekaiConfig       `yaml:"sekai"`
	PJSKRender  PJSKRenderConfig  `yaml:"pjsk_render"`
	Censor      CensorConfig      `yaml:"censor"`
	HarukiBotDB HarukiBotDBConfig `yaml:"haruki_bot"`
	Security    SecurityConfig    `yaml:"security"`
	Diagnostics DiagnosticsConfig `yaml:"diagnostics"`
	UsersDB     UsersDBConfig     `yaml:"users_db"`
	Database    DatabaseConfig    `yaml:"database"`
	Moderation  ModerationConfig  `yaml:"moderation"`
	Redis       RedisConfig       `yaml:"redis"`
	Toolbox     ToolboxConfig     `yaml:"toolbox"`
	HMES        HMESConfig        `yaml:"hmes"`
	Events      EventsConfig      `yaml:"events"`
	SekaiAPI    SekaiAPIConfig    `yaml:"sekai_api"`
	Tracker     TrackerConfig     `yaml:"tracker"`
}

var Cfg Config

// The public alias-by-id crawler sweeps every 6 hours; a 12h TTL keeps one
// sweep's keys alive through the next. 404s expire sooner because a pending
// alias can be approved at any time (approvals also clear the key), and
// because every distinct miss is a new key in the shared Redis.
const (
	DefaultAliasAPICacheTTL         = 12 * time.Hour
	DefaultAliasAPINotFoundCacheTTL = 10 * time.Minute
)

// MaxAPINegativeCacheTTL caps how long a public API keeps a negative answer
// (404 or empty result) in Redis, whatever the configured TTL. Misses are
// cheap to produce with arbitrary inputs, so they must not pile up for hours.
const MaxAPINegativeCacheTTL = 10 * time.Minute

// profileEnvVar selects the deployment profile and overrides the YAML profile.
const profileEnvVar = "HARUKI_PROFILE"

// envProfile parses HARUKI_PROFILE. ok is false when the variable is unset or
// blank; an unknown value returns an error.
func envProfile() (Profile, bool, error) {
	v := os.Getenv(profileEnvVar)
	if strings.TrimSpace(v) == "" {
		return "", false, nil
	}
	p, err := ParseProfile(v)
	if err != nil {
		return "", false, fmt.Errorf("%s: %w", profileEnvVar, err)
	}
	return p, true, nil
}

// resolveProfile settles the effective profile before any profile-dependent
// defaults run: the YAML value first, then HARUKI_PROFILE on top.
func resolveProfile(cfg *Config) error {
	p, err := ParseProfile(string(cfg.Profile))
	if err != nil {
		return fmt.Errorf("invalid profile in config: %w", err)
	}
	envP, ok, err := envProfile()
	if err != nil {
		return fmt.Errorf("invalid environment override: %w", err)
	}
	if ok {
		p = envP
	}
	cfg.Profile = p
	return nil
}

// ApplyProfileDefaults fills in zero-value fields with profile-aware defaults.
// ReadConfig resolves the final profile (YAML, then HARUKI_PROFILE) before
// calling it and applies env overrides afterwards, so explicit YAML values and
// env vars always take precedence. Production safety rules are not defaults:
// they live in enforceProfilePolicy, which runs after env overrides.
func ApplyProfileDefaults(cfg *Config) {
	p := cfg.Profile

	// LogLevel — only set when the YAML field is empty.
	if cfg.Backend.LogLevel == "" {
		switch {
		case p.IsProduction():
			cfg.Backend.LogLevel = LogLevelWarn
		case p.IsBeta(), p.IsTemp():
			cfg.Backend.LogLevel = LogLevelInfo
		default:
			cfg.Backend.LogLevel = LogLevelDebug
		}
	}

	// APICacheTTL — only set when unspecified (zero).
	if cfg.Backend.APICacheTTL == 0 {
		switch {
		case p.IsProduction():
			cfg.Backend.APICacheTTL = 120 * time.Second
		case p.IsBeta(), p.IsTemp():
			cfg.Backend.APICacheTTL = 60 * time.Second
		default:
			cfg.Backend.APICacheTTL = 10 * time.Second
		}
	}

	if cfg.Backend.AliasAPICacheTTL == 0 {
		cfg.Backend.AliasAPICacheTTL = DefaultAliasAPICacheTTL
	}
	if cfg.Backend.AliasAPINotFoundCacheTTL == 0 {
		cfg.Backend.AliasAPINotFoundCacheTTL = DefaultAliasAPINotFoundCacheTTL
	}

	if len(cfg.PJSKRender.DeckRecommend.DefaultAlgs) == 0 {
		cfg.PJSKRender.DeckRecommend.DefaultAlgs = DefaultDeckRecommendAlgorithms()
	}

	// Absent (nil) keeps the default list; an explicit [] disables it.
	if cfg.PJSKRender.DrawingArtifact.NoStorePaths == nil {
		cfg.PJSKRender.DrawingArtifact.NoStorePaths = DefaultDrawingArtifactNoStorePaths()
	}

}

// enforceProfilePolicy applies the profile's non-negotiable safety rules. It
// runs last, after env overrides, so neither YAML nor env can re-enable a flag
// the profile forbids. It returns the names of the settings it forced off.
func enforceProfilePolicy(cfg *Config) []string {
	var forced []string
	if cfg.Profile.IsProduction() && cfg.Backend.AllowInsecureInternalAPI {
		cfg.Backend.AllowInsecureInternalAPI = false
		forced = append(forced, "backend.allow_insecure_internal_api")
	}
	return forced
}

func ReadConfig(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("failed to read config file: %w", err)
	}

	var cfg Config
	err = yaml.Unmarshal(data, &cfg)
	if err != nil {
		return Config{}, fmt.Errorf("failed to unmarshal config file: %w", err)
	}

	if err := ValidatePlayerFrameOverrides(cfg.PJSKRender.PlayerFrameOverrides); err != nil {
		return Config{}, err
	}

	// Order matters: the profile (YAML, then HARUKI_PROFILE) must be final
	// before its defaults are filled in, env overrides then win over those
	// defaults, and the profile's safety policy runs last so env cannot undo it.
	if err := resolveProfile(&cfg); err != nil {
		return Config{}, err
	}
	ApplyProfileDefaults(&cfg)
	if err := ApplyEnvOverrides(&cfg); err != nil {
		return Config{}, fmt.Errorf("invalid environment override: %w", err)
	}
	for _, setting := range enforceProfilePolicy(&cfg) {
		logger.NewLoggerFromGlobal("Config").Warn("setting forced off by profile policy",
			"profile", string(cfg.Profile),
			"setting", setting,
		)
	}
	if err := cfg.Toolbox.ValidateSuiteProfile(); err != nil {
		return Config{}, err
	}
	if err := validateUpstreamRetryModes(&cfg); err != nil {
		return Config{}, err
	}
	if cfg.PJSKRender.Enabled {
		if err := cfg.PJSKRender.Validate(); err != nil {
			return Config{}, err
		}
	}
	return cfg, nil
}

func LoadConfig(path string) {
	cfg, err := ReadConfig(path)
	if err != nil {
		logger.NewLoggerFromGlobal("Config").Error("configuration load failed",
			"error_type", fmt.Sprintf("%T", err),
		)
		os.Exit(1)
	}
	Cfg = cfg
}
