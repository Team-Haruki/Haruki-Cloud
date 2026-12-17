package pjsk

import (
	"haruki-cloud/api"
	"haruki-cloud/database/pjsk"
	"haruki-cloud/database/pjsk/alias"

	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
)

func (h *AliasHandler) GetGlobalAliasToID(c fiber.Ctx) error {
	params := getAliasParams(c)
	opts := aliasCacheOptions(h.svc.cache, aliasByAliasKeyParams(params.AliasType, params.AliasStr))
	return api.WithCacheOptions(c, h.svc.redisClient, CacheNSAlias, opts, func(_ string) (any, error) {
		rows, err := h.svc.client.Alias.Query().
			Where(
				alias.AliasTypeEQ(params.AliasType),
				alias.AliasEQ(params.AliasStr),
			).
			All(c.Context())
		if err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			return nil, &api.CacheableStatusError{Status: fiber.StatusNotFound, Message: api.ErrAliasNotFound}
		}
		ids := extractGlobalAliasTypeIDs(rows)
		return AliasToObjectIdResponse{MatchIDs: ids}, nil
	})
}

func (h *AliasHandler) GetGlobalAliasesByID(c fiber.Ctx) error {
	params := getAliasParams(c)
	opts := aliasCacheOptions(h.svc.cache, aliasByIDKeyParams(params.AliasType, params.AliasTypeID))
	return api.WithCacheOptions(c, h.svc.redisClient, CacheNSAlias, opts, func(_ string) (any, error) {
		rows, err := h.svc.client.Alias.Query().
			Where(
				alias.AliasTypeEQ(params.AliasType),
				alias.AliasTypeIDEQ(params.AliasTypeID),
			).
			All(c.Context())
		if err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			return nil, &api.CacheableStatusError{Status: fiber.StatusNotFound, Message: api.ErrAliasNotFound}
		}
		aliases := extractGlobalAliasStrings(rows)
		return AllAliasesResponse{Aliases: aliases}, nil
	})
}

func registerAliasRoutes(router fiber.Router, client *pjsk.Client, redisClient *redis.Client, cache AliasCacheConfig) {
	svc := NewAliasService(client, redisClient)
	svc.cache = cache
	h := NewAliasHandler(svc)
	r := router.Group(aliasGroupPath)

	// Group alias and all alias mutation/audit operations are intentionally moved out of public API.
	r.Get(aliasByAliasPath,
		parseAliasParams(false, true),
		h.GetGlobalAliasToID)
	r.Get(aliasByIDPath,
		parseAliasParams(true, false),
		h.GetGlobalAliasesByID)
}
