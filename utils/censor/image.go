package censor

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/gif"  // register GIF for header-only dimension checks
	_ "image/jpeg" // register JPEG for header-only dimension checks
	_ "image/png"  // register PNG for header-only dimension checks
	"time"

	"haruki-cloud/database/censor/imagemodverdict"
	"haruki-cloud/internal/observability/commandtrace"
)

const (
	// DefaultImageVerdictTTL is how long an image verdict is reused for the
	// same bytes. It is bounded so moderation policy changes reach old content.
	DefaultImageVerdictTTL = 7 * 24 * time.Hour

	// MaxImageModerationBytes keeps the base64 FileContent under the Tencent
	// IMS 10 MB limit (base64 inflates by 4/3).
	MaxImageModerationBytes = 7 * 1024 * 1024
	// Tencent IMS requires 50 < width, height < 10000 and an aspect ratio
	// below 90:1; anything else is rejected by the API.
	imsMinImageSide     = 50
	imsMaxImageSide     = 10000
	imsMaxAspectRatio   = 90
	imsMinContentLength = 16
)

var (
	// ErrImageModerationUnavailable means no verdict could be obtained (IMS
	// error, timeout, cancellation). Callers must treat it as a rejection.
	ErrImageModerationUnavailable = errors.New("image moderation unavailable")
	// ErrImageTooLargeForModeration means the bytes exceed MaxImageModerationBytes.
	ErrImageTooLargeForModeration = errors.New("image is too large for moderation")
	// ErrImageUnsupportedForModeration means the image size or shape is outside
	// what IMS accepts, so it cannot be moderated.
	ErrImageUnsupportedForModeration = errors.New("image size is not supported by moderation")
)

// ImageModerationEnabled reports whether image moderation is configured.
func (s *Service) ImageModerationEnabled() bool {
	return s != nil && s.ImageCensorAPI != nil
}

// CensorImageContent moderates exactly content and reports whether it passed.
// The verdict is cached by the SHA-256 of content for ImageVerdictTTL, never by
// URL. It fails closed: any moderation failure returns (false, err) with err
// wrapping ErrImageModerationUnavailable, ErrImageTooLargeForModeration or
// ErrImageUnsupportedForModeration. A disabled image moderator passes.
func (s *Service) CensorImageContent(ctx context.Context, harukiUserID int, content []byte) (bool, error) {
	if !s.ImageModerationEnabled() {
		return true, nil
	}
	ctx = censorContext(ctx)
	if err := checkImageModerationLimits(content); err != nil {
		return false, err
	}
	digest := sha256.Sum256(content)
	hash := hex.EncodeToString(digest[:])

	cached, fresh := s.cachedImageVerdict(ctx, hash)
	if fresh {
		return cached.Result == string(IMSSuggestionPass), nil
	}

	suggestion, err := s.ImageCensorAPI.ImageModerationContent(ctx, content)
	if err != nil {
		s.Logger.ErrorContext(ctx, "image moderation request failed", "error_type", fmt.Sprintf("%T", err))
		return false, fmt.Errorf("%w: %w", ErrImageModerationUnavailable, err)
	}
	if suggestion == "" {
		return false, fmt.Errorf("%w: empty suggestion", ErrImageModerationUnavailable)
	}
	if suggestion != IMSSuggestionPass {
		s.Logger.DebugContext(ctx, "image moderation rejected", "suggestion", suggestion)
	}
	s.storeImageVerdict(ctx, cached, hash, harukiUserID, suggestion)
	return suggestion == IMSSuggestionPass, nil
}

func checkImageModerationLimits(content []byte) error {
	if len(content) > MaxImageModerationBytes {
		return ErrImageTooLargeForModeration
	}
	if len(content) < imsMinContentLength {
		return ErrImageUnsupportedForModeration
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(content))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrImageUnsupportedForModeration, err)
	}
	w, h := cfg.Width, cfg.Height
	if w <= imsMinImageSide || h <= imsMinImageSide || w >= imsMaxImageSide || h >= imsMaxImageSide {
		return ErrImageUnsupportedForModeration
	}
	long, short := max(w, h), min(w, h)
	if long >= imsMaxAspectRatio*short {
		return ErrImageUnsupportedForModeration
	}
	return nil
}

func (s *Service) imageVerdictTTL() time.Duration {
	if s.ImageVerdictTTL > 0 {
		return s.ImageVerdictTTL
	}
	return DefaultImageVerdictTTL
}

func (s *Service) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// cachedImageVerdict returns the stored row for hash (fresh or not) and whether
// it is still within the TTL. Lookup errors are treated as a miss.
func (s *Service) cachedImageVerdict(ctx context.Context, hash string) (*imageVerdictRow, bool) {
	if s.Client == nil {
		return nil, false
	}
	finish := commandtrace.MeasureOperation(ctx, censorCacheStage)
	existing, err := s.Client.ImageModVerdict.Query().
		Where(imagemodverdict.ContentSha256EQ(hash)).
		Only(ctx)
	finish()
	if err != nil || existing == nil {
		return nil, false
	}
	row := &imageVerdictRow{ID: existing.ID, Result: existing.Result}
	if s.clock().Sub(existing.CheckedAt) >= s.imageVerdictTTL() {
		return row, false
	}
	return row, true
}

type imageVerdictRow struct {
	ID     int
	Result string
}

func (s *Service) storeImageVerdict(ctx context.Context, stale *imageVerdictRow, hash string, harukiUserID int, suggestion IMSSuggestion) {
	if s.Client == nil {
		return
	}
	now := s.clock()
	finish := commandtrace.MeasureOperation(ctx, censorStoreStage)
	var err error
	if stale != nil {
		update := s.Client.ImageModVerdict.UpdateOneID(stale.ID).
			SetResult(string(suggestion)).
			SetCheckedAt(now)
		if harukiUserID > 0 {
			update = update.SetHarukiUserID(harukiUserID)
		}
		_, err = update.Save(ctx)
	} else {
		create := s.Client.ImageModVerdict.Create().
			SetContentSha256(hash).
			SetResult(string(suggestion)).
			SetCheckedAt(now)
		if harukiUserID > 0 {
			create = create.SetHarukiUserID(harukiUserID)
		}
		_, err = create.Save(ctx)
	}
	finish()
	if err != nil {
		s.Logger.ErrorContext(ctx, "image moderation cache store failed", "error_type", fmt.Sprintf("%T", err))
	}
}
