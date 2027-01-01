package snapshot

import (
	"context"
	"errors"
	"haruki-cloud/internal/pjsk/drawsite"

	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
)

var (
	ErrSnapshotUnavailable = errors.New("snapshot: snapshot is unavailable")
	ErrProviderUnavailable = errors.New("snapshot: snapshot provider is unavailable")
	ErrSnapshotNotFound    = errors.New("snapshot: snapshot not found")
)

// Snapshot is the stable read-only contract consumed by render controllers.
// It deliberately keeps the existing mature view-building methods, so new
// providers can plug in without forcing controller-specific rewrites.
type Snapshot interface {
	Require() error
	DetailedProfile(region renderregion.Value) *drawing.DetailedProfileCardRequest
	ProfileCard(region renderregion.Value) *drawing.ProfileCardRequest
	MusicResults(diff string) map[int]string
	GetMusicResult(musicID int, diff string) string
	ChallengeLive() *ChallengeLiveData
	RawBytes() ([]byte, error)
	RawValue(key string) ([]byte, error)
	RawFilePath() string
	RawData() *RawUserData
	MusicMetaBytes() []byte
	MusicMetaPath() string
}

// Selector identifies the caller whose snapshot should be resolved.
// PJSKUserID is optional and, when set, narrows resolution to a specific bound
// game account owned by the caller.
type Selector struct {
	IMPlatform string
	IMUserID   string
	Region     renderregion.Value
	PJSKUserID string
}

// ResolveOptions controls how the provider interprets the selector at runtime.
type ResolveOptions struct {
	PreferGlobalDefault bool
	NeedMySekai         bool
	// SuiteFields selects an audited command-specific subset of top-level Suite
	// fields. Empty means full Suite. MySekai is always fetched in full.
	SuiteFields []string
	// NeedMusicMeta is reserved for consumers that cannot access the shared
	// metadata loader directly. Normal suite/profile commands leave it false so
	// a large, process-wide payload is not copied into every live snapshot.
	NeedMusicMeta bool
}

// HarukiSnapshotProvider resolves request-scoped snapshots.
type HarukiSnapshotProvider interface {
	Resolve(ctx context.Context, selector Selector, opts ResolveOptions) (Snapshot, error)
}

// StaticSnapshotProvider always returns the same prebuilt snapshot. It is
// useful for local-file fixtures, development fallback and tests.
type StaticSnapshotProvider struct {
	snapshot Snapshot
}

func NewStaticSnapshotProvider(snapshot Snapshot) *StaticSnapshotProvider {
	return &StaticSnapshotProvider{snapshot: snapshot}
}

func (p *StaticSnapshotProvider) Resolve(ctx context.Context, _ Selector, _ ResolveOptions) (Snapshot, error) {
	// Nobody was asked for consent to this data.
	drawsite.KeepInChina(ctx)
	if p == nil || p.snapshot == nil {
		return nil, ErrSnapshotUnavailable
	}
	if err := p.snapshot.Require(); err != nil {
		return nil, err
	}
	return p.snapshot, nil
}

var _ Snapshot = (*Service)(nil)
