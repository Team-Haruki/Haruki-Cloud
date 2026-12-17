package costume

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"

	"haruki-cloud/internal/core/upstream"
	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/storage"
	"haruki-cloud/utils/usererror"

	"golang.org/x/sync/singleflight"
)

const (
	defaultPreview3DStaticRelativeDir = "static_images/pjsk_3d_preview"
	compactRegistrySchemaVersion      = 1
)

const (
	preview3DRegistryMaxCompressedBytes = 32 << 20
	preview3DRegistryMaxDecodedBytes    = 128 << 20
	preview3DCaptureMaxResponseBytes    = 64 << 20
	preview3DCaptureAckMaxBytes         = 64 << 10
	preview3DErrorResponseMaxBytes      = 4 << 10
	preview3DCaptureCacheMaxEntries     = 8_192
	preview3DCaptureCacheSweepEvery     = 30 * time.Second
)

var preview3DImageIDUnsafe = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

type Preview3DConfig struct {
	Enabled           bool
	EngineBaseURL     string
	EngineBaseURLs    map[string]string
	StaticRelativeDir string
	StaticOutputDir   string
	// StaticStore is the static slot. It is used when StaticOutputDir is
	// empty; captures are keyed <StaticRelativeDir>/<id>.png.
	StaticStore           storage.Store
	Width                 int
	Height                int
	Scale                 float64
	Timeout               time.Duration
	RegistryCacheTTL      time.Duration
	CaptureExistsTTL      time.Duration
	CaptureMaxConcurrency int
	CaptureAcquireTimeout time.Duration
	TemporaryCaptureTTL   time.Duration
	CaptureCacheVersion   string
	CameraPreset          string
	CameraProfile         string
}

type Preview3DService struct {
	cfg    Preview3DConfig
	client *http.Client
	static preview3DStaticTarget

	registryFlight singleflight.Group
	captureFlight  singleflight.Group
	staticFlight   singleflight.Group
	captureSem     chan struct{}

	mu               sync.Mutex
	cached           map[string]*preview3DRegistry
	cachedAt         map[string]time.Time
	captures         map[string]time.Time
	captureNextSweep time.Time
}

type preview3DRegistryFlightToken byte

type preview3DRegistryFlightResult struct {
	registry   *preview3DRegistry
	err        error
	operations []commandtrace.Stats
	leader     *preview3DRegistryFlightToken
}

type preview3DFlightToken byte

type preview3DFlightResult struct {
	err        error
	operations []commandtrace.Stats
	leader     *preview3DFlightToken
}

type preview3DStaticFlightToken byte

type preview3DStaticFlightResult struct {
	err        error
	operations []commandtrace.Stats
	leader     *preview3DStaticFlightToken
}

// errPreview3DDisabled is returned when the 3D preview is not configured.
var errPreview3DDisabled = usererror.Wrap(usererror.CodeMisconfigured, i18n.M("costume.preview3d.disabled"), errors.New("3d preview service is not configured"))

// preview3DFailure gives an untyped failure of a 3D preview stage the
// stage's reply; typed errors (a query mistake, a busy queue) pass through.
func preview3DFailure(stage i18n.Message, err error) error {
	if err == nil {
		return nil
	}
	if _, ok := usererror.As(err); ok {
		return err
	}
	return usererror.Wrap(usererror.CodeUnavailable, stage, err)
}

func NewPreview3DService(cfg Preview3DConfig) *Preview3DService {
	cfg.EngineBaseURLs = normalizePreview3DEngineBaseURLs(cfg.EngineBaseURLs)
	if !cfg.Enabled || (strings.TrimSpace(cfg.EngineBaseURL) == "" && len(cfg.EngineBaseURLs) == 0) {
		return nil
	}
	if cfg.StaticRelativeDir == "" {
		cfg.StaticRelativeDir = defaultPreview3DStaticRelativeDir
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 15 * time.Second
	}
	if cfg.RegistryCacheTTL == 0 {
		cfg.RegistryCacheTTL = 5 * time.Minute
	}
	if cfg.CaptureExistsTTL == 0 {
		cfg.CaptureExistsTTL = 30 * time.Second
	}
	if cfg.CaptureMaxConcurrency <= 0 {
		cfg.CaptureMaxConcurrency = 1
	}
	if cfg.CaptureAcquireTimeout <= 0 {
		cfg.CaptureAcquireTimeout = 10 * time.Second
	}
	if cfg.TemporaryCaptureTTL == 0 {
		cfg.TemporaryCaptureTTL = 15 * 24 * time.Hour
	}
	cfg.CameraPreset = normalizePreview3DCameraPreset(cfg.CameraPreset)
	cfg.CameraProfile = normalizePreview3DCameraProfile(cfg.CameraProfile)
	service := &Preview3DService{
		cfg:        cfg,
		static:     resolvePreview3DStaticTarget(cfg),
		captureSem: make(chan struct{}, cfg.CaptureMaxConcurrency),
		cached:     make(map[string]*preview3DRegistry),
		cachedAt:   make(map[string]time.Time),
		captures:   make(map[string]time.Time),
		client: &http.Client{
			Timeout:   cfg.Timeout,
			Transport: upstream.NewTunedTransport(upstream.TunedTransportConfig{}),
		},
	}
	return service
}

func (s *Preview3DService) ResolvePreviewPath(ctx context.Context, region string, costume3DID int) (string, error) {
	return s.ResolveQueryPreviewPath(ctx, region, costume3DID, Query{})
}

func (s *Preview3DService) ResolveQueryPreviewPath(ctx context.Context, region string, costume3DID int, query Query) (string, error) {
	if s == nil || costume3DID <= 0 {
		return "", nil
	}
	endpoint, err := s.endpointForRegion(region)
	if err != nil {
		return "", err
	}
	registry, err := s.registry(ctx, endpoint)
	if err != nil {
		return "", preview3DFailure(i18n.M("costume.preview3d.registry_failed"), err)
	}
	finishPrepare := commandtrace.MeasureOperation(ctx, previewPrepareStage)
	selection, err := registry.resolveQuery(region, costume3DID, query, s.captureCacheSignature())
	finishPrepare()
	if err != nil {
		return "", err
	}
	return path.Join(strings.Trim(s.cfg.StaticRelativeDir, "/"), selection.ImageID+".png"), nil
}

func (s *Preview3DService) EnsurePreviewCapture(ctx context.Context, region string, costume3DID int) error {
	return s.EnsureQueryPreviewCapture(ctx, region, costume3DID, Query{})
}

func (s *Preview3DService) EnsureQueryPreviewCapture(ctx context.Context, region string, costume3DID int, query Query) error {
	if s == nil || costume3DID <= 0 {
		return nil
	}
	endpoint, err := s.endpointForRegion(region)
	if err != nil {
		return err
	}
	registry, err := s.registry(ctx, endpoint)
	if err != nil {
		return preview3DFailure(i18n.M("costume.preview3d.registry_failed"), err)
	}
	finishPrepare := commandtrace.MeasureOperation(ctx, previewPrepareStage)
	selection, err := registry.resolveQuery(region, costume3DID, query, s.captureCacheSignature())
	finishPrepare()
	if err != nil {
		return err
	}
	if err := s.ensureCapture(ctx, endpoint, selection, "persistent"); err != nil {
		return preview3DFailure(i18n.M("costume.preview3d.capture_failed"), err)
	}
	return preview3DFailure(i18n.M("costume.preview3d.capture_failed"), s.ensureStaticCaptureObject(ctx, endpoint, selection.ImageID))
}

func (s *Preview3DService) HairIDsForRole(ctx context.Context, region string, character3DID int) (map[int]int, error) {
	if s == nil {
		return nil, errPreview3DDisabled
	}
	endpoint, err := s.endpointForRegion(region)
	if err != nil {
		return nil, err
	}
	registry, err := s.registry(ctx, endpoint)
	if err != nil {
		return nil, preview3DFailure(i18n.M("costume.preview3d.registry_failed"), err)
	}
	finishPrepare := commandtrace.MeasureOperation(ctx, previewPrepareStage)
	defer finishPrepare()
	roles := registry.comboRoleCandidates(ComboQuery{Character3DID: character3DID})
	if len(roles) != 1 {
		return nil, usererror.Wrap(usererror.CodeInput, i18n.M("costume.preview3d.role_mismatch"), fmt.Errorf("3d combo role not found: character3d=%d", character3DID))
	}
	parts := registry.hairPartsForRole(roles[0])
	ids := make(map[int]int, len(parts))
	for index, part := range parts {
		ids[part.Costume3DID] = index + 1
	}
	return ids, nil
}

func (s *Preview3DService) AccessoryIDsForRole(ctx context.Context, region string, character3DID int) (map[int][]int, error) {
	if s == nil {
		return nil, errPreview3DDisabled
	}
	endpoint, err := s.endpointForRegion(region)
	if err != nil {
		return nil, err
	}
	registry, err := s.registry(ctx, endpoint)
	if err != nil {
		return nil, preview3DFailure(i18n.M("costume.preview3d.registry_failed"), err)
	}
	finishPrepare := commandtrace.MeasureOperation(ctx, previewPrepareStage)
	defer finishPrepare()
	roles := registry.comboRoleCandidates(ComboQuery{Character3DID: character3DID})
	if len(roles) != 1 {
		return nil, usererror.Wrap(usererror.CodeInput, i18n.M("costume.preview3d.role_mismatch"), fmt.Errorf("3d combo role not found: character3d=%d", character3DID))
	}
	return registry.accessoryIDsForRole(roles[0]), nil
}

func (s *Preview3DService) AccessoryCostume3DIDForRole(ctx context.Context, region string, accessoryID int, colorID int, character3DID int) (int, error) {
	if s == nil {
		return 0, errPreview3DDisabled
	}
	endpoint, err := s.endpointForRegion(region)
	if err != nil {
		return 0, err
	}
	registry, err := s.registry(ctx, endpoint)
	if err != nil {
		return 0, preview3DFailure(i18n.M("costume.preview3d.registry_failed"), err)
	}
	finishPrepare := commandtrace.MeasureOperation(ctx, previewPrepareStage)
	defer finishPrepare()
	roles := registry.comboRoleCandidates(ComboQuery{Character3DID: character3DID})
	if len(roles) != 1 {
		return 0, usererror.Wrap(usererror.CodeInput, i18n.M("costume.preview3d.role_mismatch"), fmt.Errorf("3d combo role not found: character3d=%d", character3DID))
	}
	part, ok := registry.accessoryPartForRole(accessoryID, colorID, roles[0])
	if !ok {
		return 0, registry.accessoryNotUsableError(accessoryID, colorID, character3DID, roles[0])
	}
	return part.Costume3DID, nil
}

func (s *Preview3DService) OutfitIDsForRole(ctx context.Context, region string, character3DID int) (map[int]int, error) {
	if s == nil {
		return nil, errPreview3DDisabled
	}
	endpoint, err := s.endpointForRegion(region)
	if err != nil {
		return nil, err
	}
	registry, err := s.registry(ctx, endpoint)
	if err != nil {
		return nil, preview3DFailure(i18n.M("costume.preview3d.registry_failed"), err)
	}
	finishPrepare := commandtrace.MeasureOperation(ctx, previewPrepareStage)
	defer finishPrepare()
	roles := registry.comboRoleCandidates(ComboQuery{Character3DID: character3DID})
	if len(roles) != 1 {
		return nil, usererror.Wrap(usererror.CodeInput, i18n.M("costume.preview3d.role_mismatch"), fmt.Errorf("3d combo role not found: character3d=%d", character3DID))
	}
	return registry.outfitIDsForRole(roles[0]), nil
}

func (s *Preview3DService) OutfitCostume3DIDForRole(ctx context.Context, region string, outfitID int, colorID int, character3DID int) (int, error) {
	if s == nil {
		return 0, errPreview3DDisabled
	}
	endpoint, err := s.endpointForRegion(region)
	if err != nil {
		return 0, err
	}
	registry, err := s.registry(ctx, endpoint)
	if err != nil {
		return 0, preview3DFailure(i18n.M("costume.preview3d.registry_failed"), err)
	}
	finishPrepare := commandtrace.MeasureOperation(ctx, previewPrepareStage)
	defer finishPrepare()
	roles := registry.comboRoleCandidates(ComboQuery{Character3DID: character3DID})
	if len(roles) != 1 {
		return 0, usererror.Wrap(usererror.CodeInput, i18n.M("costume.preview3d.role_mismatch"), fmt.Errorf("3d combo role not found: character3d=%d", character3DID))
	}
	part, ok := registry.outfitPartForRole(outfitID, colorID, roles[0])
	if !ok {
		return 0, usererror.Wrap(usererror.CodeInput, i18n.M("costume.preview3d.outfit_unusable"), fmt.Errorf("3d combo outfit not usable: outfit=%d character3d=%d color=%d", outfitID, character3DID, colorID))
	}
	return part.Costume3DID, nil
}

func (s *Preview3DService) HairCostume3DIDForRole(ctx context.Context, region string, hairID int, character3DID int) (int, error) {
	if s == nil {
		return 0, errPreview3DDisabled
	}
	endpoint, err := s.endpointForRegion(region)
	if err != nil {
		return 0, err
	}
	registry, err := s.registry(ctx, endpoint)
	if err != nil {
		return 0, preview3DFailure(i18n.M("costume.preview3d.registry_failed"), err)
	}
	finishPrepare := commandtrace.MeasureOperation(ctx, previewPrepareStage)
	defer finishPrepare()
	roles := registry.comboRoleCandidates(ComboQuery{Character3DID: character3DID})
	if len(roles) != 1 {
		return 0, usererror.Wrap(usererror.CodeInput, i18n.M("costume.preview3d.role_mismatch"), fmt.Errorf("3d combo role not found: character3d=%d", character3DID))
	}
	part, ok := registry.hairPartForRole(hairID, roles[0])
	if !ok {
		return 0, usererror.Wrap(usererror.CodeInput, i18n.M("costume.preview3d.hair_unusable"), fmt.Errorf("3d combo hair not usable: hair=%d character3d=%d", hairID, character3DID))
	}
	return part.Costume3DID, nil
}

func (s *Preview3DService) AccessoryCatalog(ctx context.Context, region string, character3DID int) ([]preview3DAccessoryCatalogEntry, error) {
	if s == nil {
		return nil, errPreview3DDisabled
	}
	endpoint, err := s.endpointForRegion(region)
	if err != nil {
		return nil, err
	}
	registry, err := s.registry(ctx, endpoint)
	if err != nil {
		return nil, preview3DFailure(i18n.M("costume.preview3d.registry_failed"), err)
	}
	finishPrepare := commandtrace.MeasureOperation(ctx, previewPrepareStage)
	defer finishPrepare()
	var roles []preview3DCharacterEntry
	if character3DID > 0 {
		roles = registry.comboRoleCandidates(ComboQuery{Character3DID: character3DID})
		if len(roles) != 1 {
			return nil, usererror.Wrap(usererror.CodeInput, i18n.M("costume.preview3d.role_mismatch"), fmt.Errorf("3d combo role not found: character3d=%d", character3DID))
		}
	} else {
		for id := 1; id <= 31; id++ {
			candidates := registry.comboRoleCandidates(ComboQuery{Character3DID: id})
			if len(candidates) == 1 {
				roles = append(roles, candidates[0])
			}
		}
	}
	return registry.accessoryCatalog(roles), nil
}

func (s *Preview3DService) url(endpoint preview3DEndpoint, requestPath string) string {
	base := strings.TrimRight(strings.TrimSpace(endpoint.baseURL), "/")
	return base + "/" + strings.TrimLeft(requestPath, "/")
}

func (s *Preview3DService) endpointForRegion(region string) (preview3DEndpoint, error) {
	normalized := normalizePreview3DRegion(region)
	baseURL := ""
	if len(s.cfg.EngineBaseURLs) > 0 {
		baseURL = strings.TrimSpace(s.cfg.EngineBaseURLs[normalized])
	} else {
		baseURL = strings.TrimSpace(s.cfg.EngineBaseURL)
	}
	if baseURL == "" {
		return preview3DEndpoint{}, usererror.Wrap(usererror.CodeMisconfigured, i18n.M("costume.preview3d.region_disabled", i18n.Data{"Region": i18n.RegionLabel(normalized)}), fmt.Errorf("3d preview engine is not configured for region %s", normalized))
	}
	return preview3DEndpoint{region: normalized, baseURL: baseURL}, nil
}

func (e preview3DEndpoint) key() string {
	return e.region + "|" + strings.TrimRight(strings.TrimSpace(e.baseURL), "/")
}

func (e preview3DEndpoint) captureKey(imageID string) string {
	return e.key() + "|" + imageID
}

func normalizePreview3DRegion(region string) string {
	normalized := strings.ToLower(strings.TrimSpace(region))
	if normalized == "" {
		return "jp"
	}
	return sanitizePreview3DImagePart(normalized)
}

func normalizePreview3DEngineBaseURLs(values map[string]string) map[string]string {
	if len(values) == 0 {
		return nil
	}
	normalized := make(map[string]string, len(values))
	for region, baseURL := range values {
		region = normalizePreview3DRegion(region)
		baseURL = strings.TrimSpace(baseURL)
		if region == "" {
			continue
		}
		normalized[region] = baseURL
	}
	if len(normalized) == 0 {
		return nil
	}
	return normalized
}

func (s *Preview3DService) captureCacheSignature() string {
	return preview3DCacheSignature(
		s.cfg.CaptureCacheVersion,
		s.cfg.Width,
		s.cfg.Height,
		s.cfg.Scale,
		s.cfg.CameraPreset,
		s.cfg.CameraProfile,
	)
}

func (s *Preview3DService) CacheSignature() string {
	if s == nil {
		return ""
	}
	return s.captureCacheSignature()
}

func preview3DCacheSignature(version string, width int, height int, scale float64, cameraPreset string, cameraProfile string) string {
	version = strings.TrimSpace(version)
	if version == "" {
		version = "v1"
	}
	cameraPreset = normalizePreview3DCameraPreset(cameraPreset)
	cameraProfile = normalizePreview3DCameraProfile(cameraProfile)
	material := fmt.Sprintf("%s|%d|%d|%.4f|%s|%s", version, width, height, scale, cameraPreset, cameraProfile)
	sum := sha256.Sum256([]byte(material))
	return "v" + hex.EncodeToString(sum[:])[:10]
}

func normalizePreview3DCameraPreset(value string) string {
	if strings.EqualFold(strings.TrimSpace(value), "default") {
		return "default"
	}
	return "capture"
}

func normalizePreview3DCameraProfile(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "official-default", "full-body", "legacy-cloud":
		return strings.ToLower(strings.TrimSpace(value))
	default:
		return "legacy-cloud"
	}
}
