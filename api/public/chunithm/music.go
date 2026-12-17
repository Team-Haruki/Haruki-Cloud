package chunithm

import (
	"haruki-cloud/api"
	"haruki-cloud/internal/observability/commandtrace"
	"sort"
	"time"

	entchuniMusic "haruki-cloud/database/chunithm/music"
	"haruki-cloud/database/chunithm/music/chunithmchartdata"
	"haruki-cloud/database/chunithm/music/chunithmmusic"
	"haruki-cloud/database/chunithm/music/chunithmmusicdifficulty"

	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
)

// maxQueryBatchMusicIDs caps the unauthenticated /music/query-batch input so a
// single request cannot amplify DB/memory load with an unbounded music_ids list.
const maxQueryBatchMusicIDs = 200

const errInvalidMusicID = "invalid music_id"

func (h *MusicHandler) GetAllMusic(c fiber.Ctx) error {
	now := time.Now()
	return api.WithCacheOptions(c, h.svc.redisClient, CacheNSMusic, api.CacheOptions{TTL: h.svc.cache.TTL, FallbackTTL: h.svc.cache.FallbackTTL}, func(_ string) (any, error) {
		rows, err := h.svc.client.ChunithmMusic.
			Query().
			Where(
				chunithmmusic.Or(
					chunithmmusic.ReleaseDateLTE(now),
					chunithmmusic.ReleaseDateIsNil(),
				),
			).
			All(c.Context())
		if err != nil {
			return nil, err
		}
		result := make([]MusicInfoSchema, len(rows))
		for i, row := range rows {
			result[i] = MusicInfoSchema{
				MusicID:        row.MusicID,
				Title:          row.Title,
				Artist:         row.Artist,
				Category:       row.Category,
				Version:        row.Version,
				ReleaseDate:    row.ReleaseDate,
				IsDeleted:      new(row.IsDeleted),
				DeletedVersion: row.DeletedVersion,
			}
		}
		return result, nil
	})
}

func (h *MusicHandler) GetDifficultyInfo(c fiber.Ctx) error {
	ctx := c.Context()
	musicID := fiber.Params[int](c, "music_id", -1)
	if musicID <= 0 {
		return api.JSONResponse(c, fiber.StatusBadRequest, errInvalidMusicID)
	}
	version := c.Query("version")
	if version == "" {
		return api.JSONResponse(c, fiber.StatusBadRequest, "version required")
	}
	keyParams := musicIDKeyParams(musicID)
	keyParams.Set("version", version)
	key, cached, hit, err := api.CacheQuery(ctx, c, h.svc.redisClient, CacheNSMusic, keyParams)
	if err != nil {
		return api.InternalError(c)
	}
	if hit {
		return api.SendCachedJSON(c, fiber.StatusOK, cached)
	}
	record, err := h.svc.client.ChunithmMusicDifficulty.
		Query().
		Where(chunithmmusicdifficulty.MusicIDEQ(musicID), chunithmmusicdifficulty.VersionEQ(version)).
		First(ctx)
	if err == nil {
		payload := MusicDifficultySchema{
			MusicID: record.MusicID,
			Version: record.Version,
			Diff0:   record.Diff0Const,
			Diff1:   record.Diff1Const,
			Diff2:   record.Diff2Const,
			Diff3:   record.Diff3Const,
			Diff4:   record.Diff4Const,
		}
		return api.CachedJSONResponse(ctx, c, h.svc.redisClient, h.svc.cache.TTL, key, fiber.StatusOK, api.ResponseOK, payload)
	}
	if !entchuniMusic.IsNotFound(err) {
		return api.InternalError(c)
	}
	// No row for the requested version: the answer is the latest version's
	// whatever was asked for, so it is cached once per music_id rather than
	// once per arbitrary version string.
	key, cached, hit, err = api.CacheQuery(ctx, c, h.svc.redisClient, CacheNSMusic, musicIDKeyParams(musicID))
	if err != nil {
		return api.InternalError(c)
	}
	if hit {
		return api.SendCachedJSON(c, fiber.StatusOK, cached)
	}
	latest, err := h.svc.client.ChunithmMusicDifficulty.
		Query().
		Where(chunithmmusicdifficulty.MusicIDEQ(musicID)).
		Order(entchuniMusic.Desc(chunithmmusicdifficulty.FieldVersion)).
		First(ctx)
	if err == nil {
		payload := MusicDifficultySchema{
			MusicID: latest.MusicID,
			Version: latest.Version,
			Diff0:   latest.Diff0Const,
			Diff1:   latest.Diff1Const,
			Diff2:   latest.Diff2Const,
			Diff3:   latest.Diff3Const,
			Diff4:   latest.Diff4Const,
		}
		return api.CachedJSONResponse(ctx, c, h.svc.redisClient, h.svc.cache.TTL, key, fiber.StatusOK, api.ResponseOK, payload)
	}
	if entchuniMusic.IsNotFound(err) {
		return api.JSONResponse(c, fiber.StatusNotFound, "No difficulty data")
	}
	return api.InternalError(c)
}

func (h *MusicHandler) GetBasicInfo(c fiber.Ctx) error {
	ctx := c.Context()
	musicID := fiber.Params[int](c, "music_id", -1)
	if musicID <= 0 {
		return api.JSONResponse(c, fiber.StatusBadRequest, errInvalidMusicID)
	}
	key, cached, hit, err := api.CacheQuery(ctx, c, h.svc.redisClient, CacheNSMusic, musicIDKeyParams(musicID))
	if err != nil {
		return api.InternalError(c)
	}
	if hit {
		return api.SendCachedJSON(c, fiber.StatusOK, cached)
	}
	row, err := h.svc.client.ChunithmMusic.
		Query().
		Where(chunithmmusic.MusicIDEQ(musicID)).
		First(ctx)
	if entchuniMusic.IsNotFound(err) {
		return api.JSONResponse(c, fiber.StatusNotFound, "Music not found")
	}
	if err != nil {
		return api.InternalError(c)
	}
	return api.CachedJSONResponse(ctx, c, h.svc.redisClient, h.svc.cache.TTL, key, fiber.StatusOK, api.ResponseOK, MusicInfoSchema{
		MusicID:        row.MusicID,
		Title:          row.Title,
		Artist:         row.Artist,
		Category:       row.Category,
		Version:        row.Version,
		ReleaseDate:    row.ReleaseDate,
		IsDeleted:      new(row.IsDeleted),
		DeletedVersion: row.DeletedVersion,
	})
}

func (h *MusicHandler) GetChartData(c fiber.Ctx) error {
	ctx := c.Context()
	musicID := fiber.Params[int](c, "music_id", -1)
	if musicID <= 0 {
		return api.JSONResponse(c, fiber.StatusBadRequest, errInvalidMusicID)
	}
	key, cached, hit, err := api.CacheQuery(ctx, c, h.svc.redisClient, CacheNSMusic, musicIDKeyParams(musicID))
	if err != nil {
		return api.InternalError(c)
	}
	if hit {
		return api.SendCachedJSON(c, fiber.StatusOK, cached)
	}
	rows, err := h.svc.client.ChunithmChartData.
		Query().
		Where(chunithmchartdata.MusicIDEQ(musicID)).
		All(ctx)
	if err != nil {
		return api.InternalError(c)
	}
	if len(rows) == 0 {
		return api.JSONResponse(c, fiber.StatusNotFound, "No chart data found")
	}
	result := make([]ChartDataSchema, len(rows))
	for i, r := range rows {
		result[i] = ChartDataSchema{
			Difficulty: r.Difficulty,
			Creator:    r.Creator,
			BPM:        r.Bpm,
			TapCount:   r.TapCount,
			HoldCount:  r.HoldCount,
			SlideCount: r.SlideCount,
			AirCount:   r.AirCount,
			FlickCount: r.FlickCount,
			TotalCount: r.TotalCount,
		}
	}
	return api.CachedJSONResponse(ctx, c, h.svc.redisClient, h.svc.cache.TTL, key, fiber.StatusOK, api.ResponseOK, result)
}

func (h *MusicHandler) QueryBatch(c fiber.Ctx) error {
	ctx := c.Context()
	var req struct {
		MusicIDs []int  `json:"music_ids"`
		Version  string `json:"version"`
	}
	finishDecode := commandtrace.MeasureOperation(ctx, "request.body_decode")
	err := c.Bind().Body(&req)
	finishDecode()
	if err != nil {
		return api.JSONResponse(c, fiber.StatusBadRequest, api.ErrInvalidRequest)
	}
	// Bound the unauthenticated batch so a huge music_ids list cannot amplify
	// DB load / memory (IN() lists + per-id map allocations).
	if len(req.MusicIDs) > maxQueryBatchMusicIDs {
		return api.JSONResponse(c, fiber.StatusBadRequest, "music_ids too large")
	}
	musicRows, err := h.svc.client.ChunithmMusic.
		Query().
		Where(chunithmmusic.MusicIDIn(req.MusicIDs...)).
		All(ctx)
	if err != nil {
		return api.InternalError(c)
	}
	musicMap := make(map[int]*entchuniMusic.ChunithmMusic)
	for _, m := range musicRows {
		musicMap[m.MusicID] = m
	}
	diffRows, err := h.svc.client.ChunithmMusicDifficulty.
		Query().
		Where(chunithmmusicdifficulty.MusicIDIn(req.MusicIDs...)).
		All(ctx)
	if err != nil {
		return api.InternalError(c)
	}
	sort.Slice(diffRows, func(i, j int) bool {
		return diffRows[i].Version > diffRows[j].Version
	})
	diffMap := make(map[int]*entchuniMusic.ChunithmMusicDifficulty)
	for _, d := range diffRows {
		if _, ok := diffMap[d.MusicID]; !ok || d.Version == req.Version {
			diffMap[d.MusicID] = d
		}
	}
	result := make(map[int]MusicBatchItemSchema)
	for _, mid := range req.MusicIDs {
		music := musicMap[mid]
		diff := diffMap[mid]
		var diffList []*float64
		if diff != nil {
			diffList = []*float64{
				diff.Diff0Const, diff.Diff1Const, diff.Diff2Const,
				diff.Diff3Const, diff.Diff4Const,
			}
		} else {
			diffList = []*float64{nil, nil, nil, nil, nil}
		}
		var info MusicInfoSchema
		var version *string
		if music != nil {
			info = MusicInfoSchema{
				MusicID:        music.MusicID,
				Title:          music.Title,
				Artist:         music.Artist,
				Category:       music.Category,
				Version:        music.Version,
				ReleaseDate:    music.ReleaseDate,
				IsDeleted:      new(music.IsDeleted),
				DeletedVersion: music.DeletedVersion,
			}
			version = music.Version
		} else {
			title := "Unknown"
			artist := "Unknown"
			info = MusicInfoSchema{
				MusicID:   mid,
				Title:     title,
				Artist:    artist,
				Category:  new("Unknown"),
				IsDeleted: new(false),
			}
			version = nil
		}
		result[mid] = MusicBatchItemSchema{
			Version:    version,
			Difficulty: diffList,
			Info:       info,
		}
	}
	return api.JSONResponse(c, fiber.StatusOK, "success", result)
}

func registerMusicRoutes(r fiber.Router, client *entchuniMusic.Client, redisClient *redis.Client, cache CacheConfig) {
	svc := NewMusicService(client, redisClient)
	svc.cache = cache
	h := NewMusicHandler(svc)
	apiGroup := r.Group("/music")

	// Expose Chunithm music query-only APIs without authorization.
	apiGroup.Get("/all-music", h.GetAllMusic)
	apiGroup.Get("/:music_id/difficulty-info", h.GetDifficultyInfo)
	apiGroup.Get("/:music_id/basic-info", h.GetBasicInfo)
	apiGroup.Get("/:music_id/chart-data", h.GetChartData)
	apiGroup.Post("/query-batch", h.QueryBatch)
	// Compatibility alias for clients using /chunithm/query-batch.
	r.Post("/query-batch", h.QueryBatch)
}
