package provider

import (
	"context"

	"haruki-cloud/internal/pjsk/render/masterdata"
)

// MusicDifficultyPreloader optionally batches the difficulty reads used by
// full music lists and reward calculations.
type MusicDifficultyPreloader interface {
	PreloadDifficulties(ctx context.Context) error
}

// MusicLocalizedTitleIndexer optionally serves every music's localized
// titles from one shared index, for callers that scan the whole list (fuzzy
// search) instead of asking per music. The map and its slices are shared and
// must not be modified. ok is false when the provider cannot answer with the
// same result GetLocalizedTitles would give; callers then ask per music.
type MusicLocalizedTitleIndexer interface {
	LocalizedTitleIndex(ctx context.Context) (index map[int][]string, ok bool)
}

// MusicProvider exposes music-related masterdata queries.
type MusicProvider interface {
	Search(ctx context.Context, query string) (*masterdata.Music, error)
	GetByID(ctx context.Context, id int) (*masterdata.Music, error)
	GetByEventID(ctx context.Context, eventID int) (*masterdata.Music, error)
	GetAll(ctx context.Context) []*masterdata.Music
	GetLocalizedTitles(ctx context.Context, musicID int) ([]string, error)
	GetDifficulties(ctx context.Context, musicID int) ([]*masterdata.MusicDifficulty, error)
	GetVocals(ctx context.Context, musicID int) ([]*masterdata.MusicVocal, error)
	GetTags(ctx context.Context, musicID int) ([]string, error)
	GetOutsideCharacterByID(ctx context.Context, id int) (string, error)
	GetPrimaryEventByMusicID(ctx context.Context, musicID int) (*masterdata.Event, error)
	GetLimitedTimeMusics(ctx context.Context, musicID int) []*masterdata.LimitedTimeMusic
}
