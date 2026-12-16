package music

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/pjsk/drawing"
	"haruki-cloud/internal/pjsk/render/snapshot"
	"haruki-cloud/utils/usererror"
)

func (c *Controller) BuildMusicChartRequest(query ChartQuery) (*drawing.GenerateMusicChartRequest, error) {
	finishBuild := commandtrace.MeasureOperation(c.contextOrBackground(), payloadBuildStage)
	defer finishBuild()
	region, source, builder, err := c.resolveBuilder(query.Region)
	if err != nil {
		return nil, err
	}
	if IsCustomChartIDQuery(query.Query) {
		return c.buildCustomMusicChartRequest(query, source, builder, region)
	}
	searcher := c.newSearchService(source)
	info, musicInfo, err := searcher.SearchChart(query.Query)
	if err != nil {
		return nil, fmt.Errorf("failed to search music chart: %w", err)
	}
	if strings.TrimSpace(query.Difficulty) == "" && info != nil {
		query.Difficulty = info.Difficulty
	}
	req, err := builder.BuildMusicChartRequest(query, musicInfo, region)
	if err != nil {
		return nil, err
	}
	if query.Skill {
		req.MusicMeta = c.resolveMusicChartMeta(region, musicInfo.ID, query.Difficulty)
	}
	return req, nil
}

// RenderMusicChartRequestImage renders a chart through the normal render cache
// path, so an artifact-mode chart comes back as a ref instead of bytes.
func (c *Controller) RenderMusicChartRequestImage(payload *drawing.GenerateMusicChartRequest) (drawing.ImageResult, error) {
	if c == nil || c.drawing == nil {
		return drawing.ImageResult{}, drawing.ErrNotConfigured
	}
	if payload == nil {
		return drawing.ImageResult{}, fmt.Errorf("music chart payload is required")
	}
	return c.drawing.GenerateMusicChartImage(payload)
}

func (c *Controller) BuildMusicProgressRequest(query ProgressQuery) (*drawing.PlayProgressRequest, error) {
	region, source, builder, err := c.resolveBuilder(query.Region)
	if err != nil {
		return nil, err
	}
	diff := normalizeDifficulty(query.Difficulty)

	counts := slices.Clone(query.Counts)
	if len(counts) == 0 {
		if query.UserResults != nil {
			counts = c.buildProgressCountsFromResults(source, builder, diff, query.UserResults)
		} else if userCounts := c.buildUserProgressCounts(source, builder, diff); len(userCounts) > 0 {
			counts = userCounts
		} else {
			counts = c.buildDefaultProgressCounts(source, builder, diff)
		}
	}

	return &drawing.PlayProgressRequest{
		Counts:     counts,
		Difficulty: diff,
		Profile:    c.resolveProfileCard(query.Profile, region),
	}, nil
}

func (c *Controller) BuildMusicProgressRequestFromSnapshot(query ProgressQuery, snapshot snapshot.Snapshot, fallbackProfile *drawing.ProfileCardRequest) (*drawing.PlayProgressRequest, error) {
	if c == nil {
		return nil, usererror.Misconfigured(errors.New("music controller is not configured"))
	}
	controller := c
	if snapshot != nil {
		controller = c.WithSnapshot(snapshot)
		if query.Profile == nil {
			region := controller.resolveRegion(query.Region)
			if profile := snapshot.ProfileCard(region); profile != nil {
				query.Profile = profile
			}
		}
	}
	if query.Profile == nil {
		query.Profile = fallbackProfile
	}
	return controller.BuildMusicProgressRequest(query)
}

func (c *Controller) RenderMusicProgressFromSnapshotImage(query ProgressQuery, snapshot snapshot.Snapshot, fallbackProfile *drawing.ProfileCardRequest) (drawing.ImageResult, error) {
	if c == nil || c.drawing == nil {
		return drawing.ImageResult{}, drawing.ErrNotConfigured
	}
	finishBuild := commandtrace.MeasureOperation(c.contextOrBackground(), payloadBuildStage)
	payload, err := c.BuildMusicProgressRequestFromSnapshot(query, snapshot, fallbackProfile)
	finishBuild()
	if err != nil {
		return drawing.ImageResult{}, err
	}
	return c.drawing.GeneratePlayProgressImage(payload)
}
