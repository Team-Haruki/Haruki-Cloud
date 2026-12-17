package chunithm

import (
	"context"
	"haruki-cloud/api"
	entchuniMain "haruki-cloud/database/chunithm/maindb"
	entchuniMusic "haruki-cloud/database/chunithm/music"
	"net/url"
	"strconv"

	"github.com/redis/go-redis/v9"
)

// ================= Service Constructors =================

func NewAliasService(client *entchuniMain.Client, redisClient *redis.Client) *AliasService {
	return &AliasService{client: client, redisClient: redisClient}
}

func NewMusicService(client *entchuniMusic.Client, redisClient *redis.Client) *MusicService {
	return &MusicService{client: client, redisClient: redisClient}
}

// ================= Handler Constructors =================

func NewAliasHandler(svc *AliasService) *AliasHandler {
	return &AliasHandler{svc: svc}
}

func NewMusicHandler(svc *MusicService) *MusicHandler {
	return &MusicHandler{svc: svc}
}

// ================= AliasService Methods =================

// ClearCache drops the cached public by-music-id and by-alias responses for
// one alias, for a writer that changes chunithm aliases.
func (s *AliasService) ClearCache(ctx context.Context, musicID int, alias string) {
	keys := []string{api.BuildCacheKey(CacheNSAlias, aliasByMusicIDRoute, aliasByMusicIDKeyParams(musicID))}
	if alias != "" {
		keys = append(keys, api.BuildCacheKey(CacheNSAlias, aliasByAliasRoute, aliasByAliasKeyParams(alias)))
	}
	_ = api.DeleteCacheKeys(ctx, s.redisClient, keys...) // best effort; entries expire on their TTL
}

// ================= Cache Keys =================

// Route pieces shared by registration and cache invalidation: responses are
// cached under their route template (api.CacheKey).
const (
	publicChunithmPrefix = "/api/v2/public/chunithm"
	aliasGroupPath       = "/alias"
	aliasByAliasPath     = "/music-id"
	aliasByMusicIDPath   = "/:music_id"

	aliasByAliasRoute   = publicChunithmPrefix + aliasGroupPath + aliasByAliasPath
	aliasByMusicIDRoute = publicChunithmPrefix + aliasGroupPath + aliasByMusicIDPath
)

func aliasByAliasKeyParams(alias string) url.Values {
	return url.Values{"alias": {alias}}
}

func aliasByMusicIDKeyParams(musicID int) url.Values {
	return musicIDKeyParams(musicID)
}

func musicIDKeyParams(musicID int) url.Values {
	return url.Values{"music_id": {strconv.Itoa(musicID)}}
}

// ================= Extract Helpers =================

func extractMusicIDs(rows []*entchuniMain.ChunithmMusicAlias) []int {
	ids := make([]int, len(rows))
	for i, r := range rows {
		ids[i] = r.MusicID
	}
	return ids
}

func extractAliasStrings(rows []*entchuniMain.ChunithmMusicAlias) []string {
	aliases := make([]string, len(rows))
	for i, r := range rows {
		aliases[i] = r.Alias
	}
	return aliases
}
