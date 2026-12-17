package accountdata

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	censorenttest "haruki-cloud/database/censor/enttest"
	"haruki-cloud/internal/storage"
	"haruki-cloud/internal/testutil"
	"haruki-cloud/utils/censor"
	"haruki-cloud/utils/logger"
)

// fakeIMS records every byte slice submitted for moderation.
type fakeIMS struct {
	suggestion censor.IMSSuggestion
	err        error
	seen       [][]byte
}

func (f *fakeIMS) ImageModerationContent(_ context.Context, content []byte) (censor.IMSSuggestion, error) {
	f.seen = append(f.seen, append([]byte(nil), content...))
	return f.suggestion, f.err
}

func moderationTestCensor(t *testing.T, ims censor.ImageModerator) *censor.Service {
	t.Helper()
	client := censorenttest.Open(t, "sqlite3", fmt.Sprintf("file:accountdata_bg_censor_%d?mode=memory&cache=shared&_fk=1", time.Now().UnixNano()))
	t.Cleanup(func() { _ = client.Close() })
	return &censor.Service{Client: client, ImageCensorAPI: ims, Logger: logger.NewLogger("BGModerationTest", "ERROR", io.Discard)}
}

func shadedPNG(t *testing.T, w, h int, shade uint8) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: shade, G: uint8(x * 3), B: uint8(y * 5), A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// switchingImageClient serves first on the first request and second on every
// later one, like a host that shows the moderator a clean image and Cloud
// another one.
func switchingImageClient(first, second []byte, requests *atomic.Int32) *http.Client {
	return &http.Client{Transport: profileBGRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		body := second
		if requests.Add(1) == 1 {
			body = first
		}
		return profileBGResponse(req, http.StatusOK, io.NopCloser(bytes.NewReader(body))), nil
	})}
}

func noncompliantCount(t *testing.T, service *BindingService, harukiUserID int) int {
	t.Helper()
	settings, err := GetUserSettings(t.Context(), service.pjskDB, harukiUserID)
	if errors.Is(err, ErrUserSettingsNotFound) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return settings.NoncompliantBGCount
}

func TestProfileBGUploadModeratesAndStoresTheSameBytes(t *testing.T) {
	service, _, binding, store := backgroundLedgerFixture(t)
	var requests atomic.Int32
	bg := service.bgStorage.(*ProfileBGStore)
	bg.client = switchingImageClient(shadedPNG(t, 80, 120, 10), shadedPNG(t, 80, 120, 200), &requests)
	ims := &fakeIMS{suggestion: censor.IMSSuggestionPass}
	service.SetCensorService(moderationTestCensor(t, ims))

	item, err := service.setBindingProfileBG(t.Context(), "qq", "42", binding, "https://example.test/bg.png")
	if err != nil {
		t.Fatalf("setBindingProfileBG() error = %v", err)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("image downloads = %d, want exactly 1", got)
	}
	if len(ims.seen) != 1 {
		t.Fatalf("IMS submissions = %d, want 1", len(ims.seen))
	}
	if item == nil || item.Bg == nil || item.Bg.ImgPath == nil {
		t.Fatalf("binding item has no background: %+v", item)
	}
	stored, err := store.Get(t.Context(), storage.Key(*item.Bg.ImgPath))
	if err != nil {
		t.Fatalf("read stored background: %v", err)
	}
	if !bytes.Equal(stored, ims.seen[0]) {
		t.Fatal("stored background differs from the bytes IMS moderated")
	}
	if !item.Bg.Vertical {
		t.Fatalf("Vertical = false for an 80x120 image")
	}
}

func TestProfileBGUploadFailsClosedWhenModerationUnavailable(t *testing.T) {
	service, db, binding, _ := backgroundLedgerFixture(t)
	service.bgStorage.(*ProfileBGStore).client = profileBGImageClient(shadedPNG(t, 80, 80, 1))
	ims := &fakeIMS{err: errors.New("ims timeout")}
	service.SetCensorService(moderationTestCensor(t, ims))

	_, err := service.setBindingProfileBG(t.Context(), "qq", "42", binding, "https://example.test/bg.png")
	if !errors.Is(err, censor.ErrImageModerationUnavailable) || testutil.MessageID(err) != "profile.bg.moderation_unavailable" {
		t.Fatalf("setBindingProfileBG() error = %v (%s), want moderation_unavailable", err, testutil.MessageID(err))
	}
	if n := noncompliantCount(t, service, binding.HarukiUserID); n != 0 {
		t.Fatalf("noncompliant count = %d, want 0 for an outage", n)
	}
	if n, err := db.ProfileBGCleanup.Query().Count(t.Context()); err != nil || n != 0 {
		t.Fatalf("upload intents = %d, err=%v; nothing may be stored", n, err)
	}
}

func TestProfileBGUploadRejectsBlockedAndUnsupportedImages(t *testing.T) {
	service, db, binding, _ := backgroundLedgerFixture(t)
	bg := service.bgStorage.(*ProfileBGStore)
	bg.client = profileBGImageClient(shadedPNG(t, 80, 80, 2))
	ims := &fakeIMS{suggestion: censor.IMSSuggestionBlock}
	service.SetCensorService(moderationTestCensor(t, ims))

	_, err := service.setBindingProfileBG(t.Context(), "qq", "42", binding, "https://example.test/bad.png")
	if testutil.MessageID(err) != "profile.bg.rejected" {
		t.Fatalf("blocked upload error = %v (%s), want profile.bg.rejected", err, testutil.MessageID(err))
	}
	if n := noncompliantCount(t, service, binding.HarukiUserID); n != 1 {
		t.Fatalf("noncompliant count = %d, want 1", n)
	}

	submissions := len(ims.seen)
	bg.client = profileBGImageClient(shadedPNG(t, 20, 20, 3))
	_, err = service.setBindingProfileBG(t.Context(), "qq", "42", binding, "https://example.test/tiny.png")
	if !errors.Is(err, censor.ErrImageUnsupportedForModeration) || testutil.MessageID(err) != "profile.bg.image_size_unsupported" {
		t.Fatalf("tiny upload error = %v (%s), want image_size_unsupported", err, testutil.MessageID(err))
	}
	if len(ims.seen) != submissions {
		t.Fatal("an image IMS cannot accept was still submitted")
	}
	if n := noncompliantCount(t, service, binding.HarukiUserID); n != 1 {
		t.Fatalf("noncompliant count = %d, want unchanged 1", n)
	}
	if n, err := db.ProfileBGCleanup.Query().Count(t.Context()); err != nil || n != 0 {
		t.Fatalf("upload intents = %d, err=%v; nothing may be stored", n, err)
	}
}

// With Tencent IMS credentials configured but no censor service (unset or
// unreachable censor DB) uploads fail closed: refused before download, no
// strike, nothing stored.
func TestProfileBGUploadRefusedWhenModerationRequiredButCensorMissing(t *testing.T) {
	service, db, binding, _ := backgroundLedgerFixture(t)
	var requests atomic.Int32
	img := shadedPNG(t, 80, 80, 4)
	service.bgStorage.(*ProfileBGStore).client = switchingImageClient(img, img, &requests)
	service.SetImageModerationRequired(true)

	_, err := service.setBindingProfileBG(t.Context(), "qq", "42", binding, "https://example.test/bg.png")
	if !errors.Is(err, censor.ErrImageModerationUnavailable) || testutil.MessageID(err) != "profile.bg.moderation_unavailable" {
		t.Fatalf("setBindingProfileBG() error = %v (%s), want moderation_unavailable", err, testutil.MessageID(err))
	}
	if got := requests.Load(); got != 0 {
		t.Fatalf("image downloads = %d, want 0 when moderation cannot run", got)
	}
	if n := noncompliantCount(t, service, binding.HarukiUserID); n != 0 {
		t.Fatalf("noncompliant count = %d, want 0 for an unavailable moderator", n)
	}
	if n, err := db.ProfileBGCleanup.Query().Count(t.Context()); err != nil || n != 0 {
		t.Fatalf("upload intents = %d, err=%v; nothing may be stored", n, err)
	}

	// A censor service without an image moderator is not enough either.
	service.SetCensorService(moderationTestCensor(t, nil))
	if _, err := service.setBindingProfileBG(t.Context(), "qq", "42", binding, "https://example.test/bg.png"); testutil.MessageID(err) != "profile.bg.moderation_unavailable" {
		t.Fatalf("censor without IMS error = %v (%s), want moderation_unavailable", err, testutil.MessageID(err))
	}
	if err := service.moderateProfileBG(t.Context(), binding, 0, &PreparedProfileBG{Data: img}); testutil.MessageID(err) != "profile.bg.moderation_unavailable" {
		t.Fatalf("moderateProfileBG() error = %v, want moderation_unavailable", err)
	}
}

// Without credentials (moderation not required) a missing censor service
// keeps the old behaviour: the background is stored unmoderated.
func TestProfileBGUploadUnmoderatedWhenModerationNotRequired(t *testing.T) {
	service, _, binding, _ := backgroundLedgerFixture(t)
	service.bgStorage.(*ProfileBGStore).client = profileBGImageClient(shadedPNG(t, 80, 80, 5))
	if service.ImageModerationRequired() {
		t.Fatal("moderation must not be required by default")
	}
	item, err := service.setBindingProfileBG(t.Context(), "qq", "42", binding, "https://example.test/bg.png")
	if err != nil || item == nil || item.Bg == nil || item.Bg.ImgPath == nil {
		t.Fatalf("setBindingProfileBG() = %+v, %v; want a stored background", item, err)
	}
}
