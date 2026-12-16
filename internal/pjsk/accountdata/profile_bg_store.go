package accountdata

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"strings"

	"haruki-cloud/config"
	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/pjsk/drawing"
	"haruki-cloud/internal/storage"
	"haruki-cloud/utils/usererror"
)

const (
	DefaultProfileBGRelativeDir = "user_upload/profile_bg"
	defaultProfileBGBlur        = 1
	defaultProfileBGAlpha       = 50
	maxProfileBGSizeBytes       = 1 * 1024 * 1024 // 1 MB
	// maxProfileBGDownloadBytes caps the raw source download before decode, so a
	// hostile server cannot stream an unbounded body into memory.
	maxProfileBGDownloadBytes = 16 * 1024 * 1024 // 16 MB
	// maxProfileBGPixels rejects pixel bombs (small compressed file declaring huge
	// dimensions) before image.Decode allocates the pixel buffer. ~24 MP allows
	// real phone photos while blocking e.g. a 30000x30000 (=900 MP) bomb.
	maxProfileBGPixels   int64 = 24_000_000
	profileBGContentType       = "image/jpeg"
)

// randomProfileBGToken uses an independent 128-bit object identity. Keys are
// never reused, so a retired key cannot become a later background reference.
func randomProfileBGToken() (string, error) {
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(token[:]), nil
}

// flattenToRGB composites src onto a white background so that transparent
// pixels become white rather than black when JPEG-encoding an RGBA image.
func flattenToRGB(src image.Image) image.Image {
	b := src.Bounds()
	dst := image.NewRGBA(b)
	draw.Draw(dst, b, &image.Uniform{C: color.White}, image.Point{}, draw.Src)
	draw.Draw(dst, b, src, b.Min, draw.Over)
	return dst
}

// encodeJPEGCompressedContext encodes img as JPEG, starting at quality 92 and
// reducing in steps (80 → 70 → 60) until the output is ≤ maxProfileBGSizeBytes.
// Transparency is flattened onto white before encoding.
func encodeJPEGCompressedContext(ctx context.Context, img image.Image) ([]byte, error) {
	ctx = profileBGContext(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	img = flattenToRGB(img)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for _, q := range []int{92, 80, 70, 60} {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: q}); err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		data := buf.Bytes()
		if len(data) <= maxProfileBGSizeBytes || q == 60 {
			return data, nil
		}
	}
	return nil, usererror.Invalid(i18n.M("profile.bg.image_too_large", i18n.Data{"MaxMB": 1}))
}

// decodeBoundedImage decodes raw image bytes, rejecting "pixel bombs": it first
// reads only the header via image.DecodeConfig and refuses to allocate the pixel
// buffer when width*height exceeds maxPixels. maxPixels <= 0 disables the check.
func decodeBoundedImage(raw []byte, maxPixels int64) (image.Image, error) {
	return decodeBoundedImageContext(context.Background(), raw, maxPixels)
}

func decodeBoundedImageContext(ctx context.Context, raw []byte, maxPixels int64) (image.Image, error) {
	ctx = profileBGContext(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, usererror.Invalid(i18n.M("profile.bg.image_invalid"))
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, usererror.Wrap(usererror.CodeInput, i18n.M("profile.bg.image_invalid"), fmt.Errorf("decode background image: %w", err))
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, usererror.Wrap(usererror.CodeInput, i18n.M("profile.bg.image_invalid"), errors.New("background image has no size"))
	}
	if maxPixels > 0 && int64(cfg.Width)*int64(cfg.Height) > maxPixels {
		return nil, usererror.Invalid(i18n.M("profile.bg.image_too_many_pixels", i18n.Data{"MaxPixels": i18n.Wan(float64(maxPixels))}))
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, usererror.Wrap(usererror.CodeInput, i18n.M("profile.bg.image_invalid"), fmt.Errorf("decode background image: %w", err))
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return img, nil
}

func profileBGContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

// ProfileBGStore saves and deletes custom profile backgrounds through a
// storage.Store (the user_upload slot). Objects are keyed by the persisted
// ProfileBgSettings.ImgPath ("user_upload/profile_bg/<server>/uid_*.jpg").
type ProfileBGStore struct {
	store       storage.Store
	relativeDir string
	client      *http.Client
}

// NewProfileBGStore returns a profile background store over store. A nil store
// is treated as storage.Disabled(), which reports "not configured" on save.
func NewProfileBGStore(store storage.Store) *ProfileBGStore {
	if store == nil {
		store = storage.Disabled()
	}
	return &ProfileBGStore{
		store:       store,
		relativeDir: DefaultProfileBGRelativeDir,
		// SSRF-safe client: refuses to connect to non-public addresses (incl. on
		// redirects) so an attacker-supplied image_url cannot reach loopback /
		// internal / cloud-metadata hosts.
		client: newSSRFSafeClient(config.ProfileBGStoreTimeout),
	}
}

// NewLocalProfileBGStore returns a store rooted at the local directory rootDir
// (a relative directory resolves against the working directory, as before). A
// blank or unusable root yields nil, which reports "not configured".
func NewLocalProfileBGStore(rootDir string) *ProfileBGStore {
	rootDir = strings.TrimSpace(rootDir)
	if rootDir == "" {
		return nil
	}
	local, err := storage.NewLocalAt(rootDir, 0)
	if err != nil {
		return nil
	}
	return NewProfileBGStore(local)
}

// NewLocalProfileBGStoreWithClient is like NewLocalProfileBGStore but uses the
// supplied HTTP client. It exists for tests that must fetch from a loopback
// server (which the production SSRF-safe client deliberately blocks). Production
// code MUST use NewLocalProfileBGStore or NewProfileBGStore.
func NewLocalProfileBGStoreWithClient(rootDir string, client *http.Client) *ProfileBGStore {
	s := NewLocalProfileBGStore(rootDir)
	if s != nil && client != nil {
		s.client = client
	}
	return s
}

func (s *ProfileBGStore) configured() bool {
	return s != nil && s.store != nil && s.store != storage.Disabled()
}

// PreparedProfileBG is a background image downloaded once (SSRF-safe, with
// size and pixel limits), decoded and re-encoded as JPEG. Data are exactly the
// bytes that are moderated and then stored, so the audited content and the
// served content cannot diverge.
type PreparedProfileBG struct {
	Data     []byte
	Vertical bool
}

// SaveProfileBackground downloads, re-encodes and stores imageURL without any
// moderation step. The binding service moderates between
// PrepareProfileBackground and StoreProfileBackgroundTracked instead.
func (s *ProfileBGStore) SaveProfileBackground(ctx context.Context, server string, userID string, imageURL string) (*drawing.ProfileBgSettings, error) {
	prepared, err := s.PrepareProfileBackground(ctx, imageURL)
	if err != nil {
		return nil, err
	}
	return s.StoreProfileBackgroundTracked(ctx, server, userID, prepared, nil)
}

// PrepareProfileBackground downloads imageURL exactly once through the
// SSRF-safe client, rejects oversized downloads and pixel bombs, and re-encodes
// the image as JPEG. Nothing is stored.
func (s *ProfileBGStore) PrepareProfileBackground(ctx context.Context, imageURL string) (*PreparedProfileBG, error) {
	if !s.configured() {
		return nil, errProfileBGNotConfigured(storage.ErrNotConfigured)
	}
	ctx = profileBGContext(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	imageURL = strings.TrimSpace(imageURL)
	if imageURL == "" {
		return nil, usererror.Misuse(i18n.M("profile.bg.image_required"))
	}
	parsedURL, err := url.ParseRequestURI(imageURL)
	if err != nil {
		return nil, usererror.Wrap(usererror.CodeInput, i18n.M("profile.bg.image_invalid"), fmt.Errorf("parse background image URL: %w", err))
	}
	if parsedURL.Scheme != "http" && parsedURL.Scheme != "https" {
		return nil, usererror.Wrap(usererror.CodeInput, i18n.M("profile.bg.image_invalid"), fmt.Errorf("background image URL scheme %q is not allowed", parsedURL.Scheme))
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, imageURL, nil)
	if err != nil {
		return nil, err
	}
	finishDownload := commandtrace.MeasureOperation(ctx, "profile_bg.download")
	resp, err := s.client.Do(req)
	finishDownload()
	if err != nil {
		return nil, usererror.Wrap(usererror.CodeInput, i18n.M("profile.bg.image_invalid"), fmt.Errorf("download background image: %w", err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, usererror.Wrap(usererror.CodeInput, i18n.M("profile.bg.image_invalid"), fmt.Errorf("download background image: HTTP %d", resp.StatusCode))
	}

	// Cap the raw download, then reject pixel bombs via a header-only dimension
	// check before image.Decode allocates the full pixel buffer.
	finishRead := commandtrace.MeasureOperation(ctx, "profile_bg.read")
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxProfileBGDownloadBytes+1))
	finishRead()
	if err != nil {
		return nil, usererror.Wrap(usererror.CodeInput, i18n.M("profile.bg.image_invalid"), fmt.Errorf("download background image: %w", err))
	}
	if len(raw) > maxProfileBGDownloadBytes {
		return nil, usererror.Invalid(i18n.M("profile.bg.image_too_large", i18n.Data{"MaxMB": maxProfileBGDownloadBytes / (1024 * 1024)}))
	}
	finishDecode := commandtrace.MeasureOperation(ctx, "profile_bg.decode")
	img, err := decodeBoundedImageContext(ctx, raw, maxProfileBGPixels)
	finishDecode()
	if err != nil {
		return nil, err
	}

	finishEncode := commandtrace.MeasureOperation(ctx, "profile_bg.encode")
	data, err := encodeJPEGCompressedContext(ctx, img)
	finishEncode()
	if err != nil {
		return nil, usererror.Wrap(usererror.CodeInput, i18n.M("profile.bg.image_invalid"), fmt.Errorf("encode background image: %w", err))
	}
	return &PreparedProfileBG{Data: data, Vertical: img.Bounds().Dy() > img.Bounds().Dx()}, nil
}

// StoreProfileBackgroundTracked stores exactly bg.Data under a fresh immutable
// key. beforePut reserves that key before any object PUT, so a failed
// reservation never creates an untracked object.
func (s *ProfileBGStore) StoreProfileBackgroundTracked(ctx context.Context, server, userID string, bg *PreparedProfileBG, beforePut func(*drawing.ProfileBgSettings) error) (*drawing.ProfileBgSettings, error) {
	if !s.configured() {
		return nil, errProfileBGNotConfigured(storage.ErrNotConfigured)
	}
	ctx = profileBGContext(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if bg == nil || len(bg.Data) == 0 {
		return nil, usererror.Invalid(i18n.M("profile.bg.image_invalid"))
	}

	server = strings.TrimSpace(strings.ToLower(server))
	userID = strings.TrimSpace(userID)
	token, err := randomProfileBGToken()
	if err != nil {
		return nil, fmt.Errorf("create background object identity: %w", err)
	}
	filename := fmt.Sprintf("uid_%s_%s.jpg", userID, token)
	relativePath := path.Join(s.relativeDir, server, filename)
	settings := &drawing.ProfileBgSettings{
		ImgPath: &relativePath, Blur: defaultProfileBGBlur, Alpha: defaultProfileBGAlpha,
		Vertical: bg.Vertical,
	}
	if beforePut != nil {
		if err := beforePut(cloneProfileBGSettings(settings)); err != nil {
			return nil, err
		}
	}
	finishStore := commandtrace.MeasureOperation(ctx, "profile_bg.store")
	err = s.put(ctx, relativePath, bg.Data)
	finishStore()
	if err != nil {
		return nil, err
	}

	return settings, nil
}

func (s *ProfileBGStore) put(ctx context.Context, relativePath string, data []byte) error {
	key, err := profileBGKey(relativePath)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	err = s.store.Put(ctx, key, data, storage.PutOptions{ContentType: profileBGContentType})
	switch {
	case err == nil:
		return nil
	case errors.Is(err, storage.ErrNotConfigured):
		return errProfileBGNotConfigured(err)
	default:
		return usererror.Wrap(usererror.CodeUnavailable, i18n.M("profile.bg.save_failed"), fmt.Errorf("store background image: %w", err))
	}
}

func (s *ProfileBGStore) DeleteProfileBackground(ctx context.Context, settings *drawing.ProfileBgSettings) error {
	ctx = profileBGContext(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if s == nil || settings == nil || settings.ImgPath == nil {
		return nil
	}
	key, err := profileBGKey(*settings.ImgPath)
	if err != nil {
		return err
	}
	if !s.configured() {
		return nil
	}
	finishStore := commandtrace.MeasureOperation(ctx, "profile_bg.store")
	err = s.store.Delete(ctx, key)
	finishStore()
	if err != nil && !errors.Is(err, storage.ErrNotExist) {
		return usererror.Wrap(usererror.CodeUnavailable, i18n.M("profile.bg.save_failed"), fmt.Errorf("delete background image: %w", err))
	}
	return nil
}

// profileBGKey turns a persisted relative image path into a storage key,
// rejecting absolute paths and parent-directory escapes.
func profileBGKey(relativePath string) (storage.Key, error) {
	trimmed := strings.ReplaceAll(strings.TrimSpace(relativePath), "\\", "/")
	if strings.HasPrefix(trimmed, "/") || filepath.IsAbs(trimmed) {
		return "", fmt.Errorf("background image path %q is not allowed", relativePath)
	}
	key, err := storage.CleanKey(path.Clean(trimmed))
	if err != nil {
		return "", fmt.Errorf("background image path %q is not allowed", relativePath)
	}
	return key, nil
}

func errProfileBGNotConfigured(err error) error {
	return usererror.Misconfigured(fmt.Errorf("pjsk: profile background storage is not configured: %w", err))
}
