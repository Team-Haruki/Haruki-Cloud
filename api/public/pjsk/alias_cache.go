package pjsk

import (
	"context"
	"net/url"
	"strconv"

	"haruki-cloud/api"
	"haruki-cloud/config"
	pjskalias "haruki-cloud/internal/pjsk/alias"

	"github.com/redis/go-redis/v9"
)

// Route pieces shared by registration and cache invalidation: a public
// alias response is cached under its route template (api.CacheKey), so the
// invalidator must rebuild exactly the templates the routes are registered
// with.
const (
	publicPJSKPrefix = "/api/v2/public/pjsk"
	aliasGroupPath   = "/alias"
	aliasByAliasPath = "/:alias_type/by-alias"
	aliasByIDPath    = "/:alias_type/:alias_type_id"

	aliasByAliasRoute = publicPJSKPrefix + aliasGroupPath + aliasByAliasPath
	aliasByIDRoute    = publicPJSKPrefix + aliasGroupPath + aliasByIDPath
)

func aliasCacheOptions(keyParams url.Values) api.CacheOptions {
	return api.CacheOptions{
		TTL:         config.Cfg.Backend.AliasAPICacheTTL,
		NotFoundTTL: config.Cfg.Backend.AliasAPINotFoundCacheTTL,
		KeyParams:   keyParams,
	}
}

func aliasByAliasKeyParams(aliasType, aliasText string) url.Values {
	return url.Values{"alias_type": {aliasType}, "alias": {aliasText}}
}

func aliasByIDKeyParams(aliasType string, aliasTypeID int) url.Values {
	return url.Values{"alias_type": {aliasType}, "alias_type_id": {strconv.Itoa(aliasTypeID)}}
}

// AliasCacheInvalidator returns a listener that drops the cached public
// by-id and by-alias responses (including cached 404s) for every changed
// alias, so an approval or deletion is visible immediately despite the long
// alias cache TTL.
func AliasCacheInvalidator(redisClient *redis.Client) pjskalias.ChangeListener {
	if redisClient == nil {
		return nil
	}
	return func(ctx context.Context, changes []pjskalias.AliasChange) {
		InvalidateAliasCache(ctx, redisClient, changes)
	}
}

// InvalidateAliasCache deletes the hdb:pjsk:alias keys the public routes
// would read for changes.
func InvalidateAliasCache(ctx context.Context, redisClient *redis.Client, changes []pjskalias.AliasChange) {
	if redisClient == nil || len(changes) == 0 {
		return
	}
	keys := make([]string, 0, 2*len(changes))
	for _, change := range changes {
		keys = append(keys, api.BuildCacheKey(CacheNSAlias, aliasByIDRoute, aliasByIDKeyParams(change.AliasType, change.AliasTypeID)))
		if change.Alias == "" {
			continue
		}
		keys = append(keys, api.BuildCacheKey(CacheNSAlias, aliasByAliasRoute, aliasByAliasKeyParams(change.AliasType, change.Alias)))
	}
	_ = api.DeleteCacheKeys(ctx, redisClient, keys...) // best effort; entries expire on their TTL
}
