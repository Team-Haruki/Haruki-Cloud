package censor

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	"image/color"
	"image/png"
	"testing"
	"time"

	"haruki-cloud/database/censor/imagemodverdict"
	"haruki-cloud/internal/observability/commandtrace"
)

func testImageBytes(t *testing.T, w, h int, shade uint8) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: shade, G: uint8(x), B: uint8(y), A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode test image: %v", err)
	}
	return buf.Bytes()
}

func contentHash(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

func TestCensorImageContentFailsClosedOnModerationError(t *testing.T) {
	ctx := context.Background()
	calls := 0
	service := newCensorTestService(t, fakeImageModerator{err: errors.New("request timeout"), calls: &calls})

	passed, err := service.CensorImageContent(ctx, 123, testImageBytes(t, 64, 64, 1))
	if passed {
		t.Fatal("CensorImageContent() passed when moderation request failed")
	}
	if !errors.Is(err, ErrImageModerationUnavailable) {
		t.Fatalf("CensorImageContent() error = %v, want ErrImageModerationUnavailable", err)
	}
	if calls != 1 {
		t.Fatalf("moderator calls = %d, want 1", calls)
	}
	if count, err := service.Client.ImageModVerdict.Query().Count(ctx); err != nil || count != 0 {
		t.Fatalf("image_mod_verdict count = %d, err=%v; failures must not be cached", count, err)
	}

	service.ImageCensorAPI = fakeImageModerator{suggestion: ""}
	if passed, err := service.CensorImageContent(ctx, 123, testImageBytes(t, 64, 64, 1)); passed || !errors.Is(err, ErrImageModerationUnavailable) {
		t.Fatalf("empty suggestion = (%v, %v), want fail closed", passed, err)
	}
}

func TestCensorImageContentSubmitsExactBytesAndCachesBlockByHash(t *testing.T) {
	ctx, trace := commandtrace.WithTrace(context.Background())
	content := testImageBytes(t, 64, 64, 2)
	calls := 0
	var seen [][]byte
	service := newCensorTestService(t, fakeImageModerator{suggestion: IMSSuggestionBlock, calls: &calls, seen: &seen})

	if passed, err := service.CensorImageContent(ctx, 456, content); passed || err != nil {
		t.Fatalf("CensorImageContent() = (%v, %v), want (false, nil) for Block", passed, err)
	}
	if len(seen) != 1 || !bytes.Equal(seen[0], content) {
		t.Fatal("moderator did not receive exactly the submitted bytes")
	}
	cached, err := service.Client.ImageModVerdict.Query().
		Where(imagemodverdict.ContentSha256EQ(contentHash(content))).
		Only(ctx)
	if err != nil {
		t.Fatalf("query image_mod_verdict: %v", err)
	}
	if cached.Result != string(IMSSuggestionBlock) {
		t.Fatalf("cached result = %q, want Block", cached.Result)
	}
	if cached.HarukiUserID == nil || *cached.HarukiUserID != 456 {
		t.Fatalf("cached haruki_user_id = %v, want 456", cached.HarukiUserID)
	}
	snapshot := trace.Snapshot()
	if got := operationCount(snapshot, "censor.cache"); got != 1 {
		t.Fatalf("censor.cache count = %d, want 1", got)
	}
	if got := operationCount(snapshot, "censor.store"); got != 1 {
		t.Fatalf("censor.store count = %d, want 1", got)
	}

	if passed, err := service.CensorImageContent(ctx, 456, content); passed || err != nil {
		t.Fatalf("cached Block = (%v, %v), want (false, nil)", passed, err)
	}
	if calls != 1 {
		t.Fatalf("moderator calls = %d, want 1 (cache hit)", calls)
	}
}

func TestCensorImageContentCacheIsKeyedByContentAndExpires(t *testing.T) {
	ctx := context.Background()
	disabled := newCensorTestService(t, nil)
	if passed, err := disabled.CensorImageContent(ctx, 0, []byte("not even an image")); !passed || err != nil {
		t.Fatalf("disabled moderator = (%v, %v), want pass", passed, err)
	}
	var nilService *Service
	if passed, err := nilService.CensorImageContent(ctx, 0, nil); !passed || err != nil {
		t.Fatalf("nil service = (%v, %v), want pass", passed, err)
	}

	calls := 0
	service := newCensorTestService(t, fakeImageModerator{suggestion: IMSSuggestionPass, calls: &calls})
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	service.now = func() time.Time { return now }
	service.ImageVerdictTTL = time.Hour
	first := testImageBytes(t, 64, 64, 3)
	if passed, err := service.CensorImageContent(ctx, 0, first); !passed || err != nil {
		t.Fatalf("passing image = (%v, %v)", passed, err)
	}
	if passed, err := service.CensorImageContent(ctx, 0, first); !passed || err != nil || calls != 1 {
		t.Fatalf("cached pass = (%v, %v), calls=%d; want cache hit", passed, err, calls)
	}

	// Different bytes (e.g. the same URL now serving other content) are
	// moderated on their own.
	service.ImageCensorAPI = fakeImageModerator{suggestion: IMSSuggestionBlock, calls: &calls}
	if passed, err := service.CensorImageContent(ctx, 0, testImageBytes(t, 64, 64, 4)); passed || err != nil || calls != 2 {
		t.Fatalf("new bytes = (%v, %v), calls=%d; want fresh Block", passed, err, calls)
	}

	// After the TTL the same bytes are moderated again and the row is refreshed.
	now = now.Add(2 * time.Hour)
	if passed, err := service.CensorImageContent(ctx, 9, first); passed || err != nil || calls != 3 {
		t.Fatalf("expired verdict = (%v, %v), calls=%d; want re-moderated Block", passed, err, calls)
	}
	row, err := service.Client.ImageModVerdict.Query().Where(imagemodverdict.ContentSha256EQ(contentHash(first))).Only(ctx)
	if err != nil {
		t.Fatalf("query refreshed verdict: %v", err)
	}
	if row.Result != string(IMSSuggestionBlock) || !row.CheckedAt.Equal(now) || row.HarukiUserID == nil || *row.HarukiUserID != 9 {
		t.Fatalf("refreshed verdict = %+v, want Block at %v by user 9", row, now)
	}
	if count, err := service.Client.ImageModVerdict.Query().Count(ctx); err != nil || count != 2 {
		t.Fatalf("verdict rows = %d, err=%v; want 2", count, err)
	}

	// An expired verdict whose re-check fails must not fall back to the old pass.
	now = now.Add(2 * time.Hour)
	service.ImageCensorAPI = fakeImageModerator{err: errors.New("down")}
	if passed, err := service.CensorImageContent(ctx, 0, first); passed || !errors.Is(err, ErrImageModerationUnavailable) {
		t.Fatalf("expired + outage = (%v, %v), want fail closed", passed, err)
	}
}

func TestCensorImageContentRejectsWhatIMSCannotModerate(t *testing.T) {
	ctx := context.Background()
	calls := 0
	service := newCensorTestService(t, fakeImageModerator{suggestion: IMSSuggestionPass, calls: &calls})

	cases := []struct {
		name    string
		content []byte
		want    error
	}{
		{"too large", make([]byte, MaxImageModerationBytes+1), ErrImageTooLargeForModeration},
		{"tiny payload", []byte("x"), ErrImageUnsupportedForModeration},
		{"not an image", bytes.Repeat([]byte("garbage!"), 8), ErrImageUnsupportedForModeration},
		{"too small", testImageBytes(t, 50, 200, 5), ErrImageUnsupportedForModeration},
		{"aspect ratio", testImageBytes(t, 9000, 60, 5), ErrImageUnsupportedForModeration},
	}
	for _, tc := range cases {
		passed, err := service.CensorImageContent(ctx, 0, tc.content)
		if passed || !errors.Is(err, tc.want) {
			t.Fatalf("%s: CensorImageContent() = (%v, %v), want %v", tc.name, passed, err, tc.want)
		}
	}
	if calls != 0 {
		t.Fatalf("moderator calls = %d, want 0 for locally rejected images", calls)
	}
}
