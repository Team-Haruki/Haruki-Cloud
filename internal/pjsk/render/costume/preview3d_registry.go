package costume

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/utils/logger"

	"github.com/andybalholm/brotli"
	"github.com/shamaton/msgpack/v3"
)

type preview3DEndpoint struct {
	region  string
	baseURL string
}

type preview3DRegistry struct {
	characters          []preview3DCharacterEntry
	parts               []preview3DPartEntry
	rules               []preview3DCompatibilityRule
	partRegistryVersion int
}

type preview3DRoleCatalog struct {
	Version       int                       `json:"version" msgpack:"version"`
	MasterVersion string                    `json:"masterVersion" msgpack:"masterVersion"`
	Roles         []preview3DCharacterEntry `json:"roles" msgpack:"roles"`
}

type preview3DCharacterEntry struct {
	Character3DID   int    `json:"roleId" msgpack:"roleId"`
	CharacterID     int    `json:"characterId" msgpack:"characterId"`
	Unit            string `json:"unit" msgpack:"unit"`
	BodyCostume3DID int    `json:"bodyCostume3dId" msgpack:"bodyCostume3dId"`
	HeadCostume3DID int    `json:"headCostume3dId" msgpack:"headCostume3dId"`
	HairCostume3DID int    `json:"hairCostume3dId" msgpack:"hairCostume3dId"`
	RoleRuntimePath string `json:"roleRuntimePath" msgpack:"roleRuntimePath"`
	Status          string `json:"-" msgpack:"-"`
}

type preview3DPartRegistry struct {
	Version int                  `json:"version"`
	Entries []preview3DPartEntry `json:"entries"`
}

type preview3DCompactPartRegistry struct {
	SchemaVersion   int
	RegistryVersion int
	Entries         []preview3DPartEntry
}

type preview3DPartEntry struct {
	Costume3DID                  int      `json:"costume3dId"`
	PartType                     string   `json:"partType"`
	CharacterID                  int      `json:"characterId"`
	Unit                         string   `json:"unit"`
	ColorID                      int      `json:"colorId"`
	Costume3DGroupID             int      `json:"costume3dGroupId"`
	OutfitID                     int      `json:"outfitId"`
	AccessoryID                  int      `json:"accessoryId"`
	BaseSourceKey                string   `json:"baseSourceKey"`
	BundlePath                   string   `json:"bundlePath"`
	ColorVariationBundlePath     string   `json:"colorVariationBundlePath"`
	HeadCostume3DAssetbundleType string   `json:"headCostume3dAssetbundleType"`
	PackagePath                  string   `json:"packagePath"`
	Status                       string   `json:"status"`
	Warnings                     []string `json:"warnings"`
}

type preview3DCompatibilityRegistry struct {
	Rules []preview3DCompatibilityRule `json:"rules"`
}

type preview3DCompactCompatibilityRegistry struct {
	SchemaVersion int
	Rules         []preview3DCompatibilityRule
}

type preview3DCompatibilityRule struct {
	Unit            string `json:"unit"`
	HeadCostume3DID int    `json:"headCostume3dId"`
	HairCostume3DID int    `json:"hairCostume3dId"`
	State           string `json:"state"`
	IsDefault       bool   `json:"isDefault"`
}

type preview3DSelection struct {
	ImageID                 string
	RoleID                  string
	BodyCostume3DID         int
	HeadCostume3DID         int
	HeadPackagePath         string
	HairCostume3DID         int
	HeadOptionalCostume3DID *int
	AccessoryID             int
	CharacterID             int
	Unit                    string
	Costume3DGroupID        int
	ColorID                 int
}

type preview3DAccessoryCatalogEntry struct {
	AccessoryID               int
	RepresentativeCostume3DID int
	Costume3DIDs              []int
	Character3DIDs            []int
}

func (s *Preview3DService) registry(ctx context.Context, endpoint preview3DEndpoint) (*preview3DRegistry, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	key := endpoint.key()
	finishLookup := commandtrace.MeasureOperation(ctx, "preview3d.registry_lookup")
	s.mu.Lock()
	cached := s.validCachedRegistryLocked(endpoint, time.Now())
	s.mu.Unlock()
	finishLookup()
	if cached != nil {
		return cached, nil
	}

	callerToken := new(preview3DRegistryFlightToken)
	resultCh := s.registryFlight.DoChan(key, func() (any, error) {
		timeout := 3 * s.cfg.Timeout
		if timeout <= 0 {
			timeout = 45 * time.Second
		}
		// Shared work: the singleflight registry load serves every waiting requester.
		detached := logger.WithContextAttrs(context.Background(), slog.Bool("shared_work", true))
		sharedBase, cancel := context.WithTimeout(detached, timeout)
		defer cancel()
		sharedCtx, trace := commandtrace.WithNewTrace(sharedBase)
		complete := func(result preview3DRegistryFlightResult) preview3DRegistryFlightResult {
			result.operations = trace.Snapshot().Operations
			return result
		}

		finishLookup := commandtrace.MeasureOperation(sharedCtx, "preview3d.registry_lookup")
		s.mu.Lock()
		cached := s.validCachedRegistryLocked(endpoint, time.Now())
		s.mu.Unlock()
		finishLookup()
		if cached != nil {
			return complete(preview3DRegistryFlightResult{registry: cached, leader: callerToken}), nil
		}

		registry, err := s.fetchRegistry(sharedCtx, endpoint)

		if err == nil {
			s.mu.Lock()
			s.cached[key] = registry
			s.cachedAt[key] = time.Now()
			s.mu.Unlock()
		}
		return complete(preview3DRegistryFlightResult{registry: registry, err: err, leader: callerToken}), nil
	})

	finishWait := commandtrace.MeasureOperation(ctx, "preview3d.registry_wait")
	select {
	case <-ctx.Done():
		finishWait()
		return nil, ctx.Err()
	case completed := <-resultCh:
		finishWait()
		if completed.Err != nil {
			return nil, completed.Err
		}
		result, ok := completed.Val.(preview3DRegistryFlightResult)
		if !ok {
			return nil, fmt.Errorf("3d preview registry returned unexpected shared result %T", completed.Val)
		}
		commandtrace.MergeOperations(ctx, result.operations)
		if result.leader != callerToken {
			commandtrace.RecordOperation(ctx, "preview3d.registry_shared", 0)
		}
		return result.registry, result.err
	}
}

func (s *Preview3DService) validCachedRegistryLocked(endpoint preview3DEndpoint, now time.Time) *preview3DRegistry {
	key := endpoint.key()
	cached := s.cached[key]
	if cached == nil {
		return nil
	}
	if s.cfg.RegistryCacheTTL < 0 || now.Sub(s.cachedAt[key]) <= s.cfg.RegistryCacheTTL {
		return cached
	}
	return nil
}

func (s *Preview3DService) fetchRegistry(ctx context.Context, endpoint preview3DEndpoint) (*preview3DRegistry, error) {
	var roleCatalog preview3DRoleCatalog
	if err := s.getMessagePackRegistry(ctx, endpoint, "/runtime/runtime-role-catalog.msgpack.br", &roleCatalog, false); err != nil {
		return nil, err
	}
	if err := validatePreview3DRoleCatalog(roleCatalog); err != nil {
		return nil, err
	}
	partRegistry, err := s.getPartRegistry(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	compatibility, err := s.getCompatibilityRegistry(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	registry := &preview3DRegistry{
		characters:          roleCatalog.Roles,
		parts:               partRegistry.Entries,
		rules:               compatibility.Rules,
		partRegistryVersion: partRegistry.Version,
	}
	if err := registry.validateAccessoryIdentity(); err != nil {
		return nil, err
	}
	return registry, nil
}

func validatePreview3DRoleCatalog(catalog preview3DRoleCatalog) error {
	if strings.TrimSpace(catalog.MasterVersion) == "" || len(catalog.Roles) != 31 {
		return fmt.Errorf("3d preview role catalog is invalid: version=%d master=%q roles=%d", catalog.Version, catalog.MasterVersion, len(catalog.Roles))
	}
	seen := make(map[int]struct{}, len(catalog.Roles))
	for _, role := range catalog.Roles {
		expectedCharacterID, expectedUnit, ok := preview3DExpectedRoleIdentity(role.Character3DID)
		expectedRuntimePath := fmt.Sprintf("roles/%d/%s/role-runtime.msgpack.br", expectedCharacterID, expectedUnit)
		if role.Character3DID < 1 || role.Character3DID > 31 || role.CharacterID <= 0 ||
			role.BodyCostume3DID <= 0 || role.HeadCostume3DID <= 0 || role.HairCostume3DID <= 0 ||
			!ok || role.CharacterID != expectedCharacterID || role.Unit != expectedUnit ||
			role.RoleRuntimePath != expectedRuntimePath {
			return fmt.Errorf("3d preview role catalog contains an invalid role: %+v", role)
		}
		if _, ok := seen[role.Character3DID]; ok {
			return fmt.Errorf("3d preview role catalog duplicates role %d", role.Character3DID)
		}
		seen[role.Character3DID] = struct{}{}
	}
	return nil
}

func preview3DExpectedRoleIdentity(roleID int) (int, string, bool) {
	if roleID < 1 || roleID > 31 {
		return 0, "", false
	}
	if roleID <= 20 {
		switch {
		case roleID <= 4:
			return roleID, "light_sound", true
		case roleID <= 8:
			return roleID, "idol", true
		case roleID <= 12:
			return roleID, "street", true
		case roleID <= 16:
			return roleID, "theme_park", true
		default:
			return roleID, "school_refusal", true
		}
	}
	if roleID <= 26 {
		units := [...]string{"piapro", "idol", "light_sound", "street", "theme_park", "school_refusal"}
		return 21, units[roleID-21], true
	}
	return roleID - 5, "piapro", true
}

func (s *Preview3DService) getPartRegistry(ctx context.Context, endpoint preview3DEndpoint) (preview3DPartRegistry, error) {
	const requestPath = "/runtime/parts/part-registry-compact.msgpack.br"
	var compact preview3DCompactPartRegistry
	if err := s.getMessagePackRegistry(ctx, endpoint, requestPath, &compact, true); err != nil {
		return preview3DPartRegistry{}, err
	}
	if compact.SchemaVersion != compactRegistrySchemaVersion {
		return preview3DPartRegistry{}, fmt.Errorf("3d preview registry %s has unsupported compact schema %d", requestPath, compact.SchemaVersion)
	}
	return preview3DPartRegistry{Version: compact.RegistryVersion, Entries: compact.Entries}, nil
}

func (s *Preview3DService) getCompatibilityRegistry(ctx context.Context, endpoint preview3DEndpoint) (preview3DCompatibilityRegistry, error) {
	const requestPath = "/runtime/parts/head-hair-compatibility-compact.msgpack.br"
	var compact preview3DCompactCompatibilityRegistry
	if err := s.getMessagePackRegistry(ctx, endpoint, requestPath, &compact, true); err != nil {
		return preview3DCompatibilityRegistry{}, err
	}
	if compact.SchemaVersion != compactRegistrySchemaVersion {
		return preview3DCompatibilityRegistry{}, fmt.Errorf("3d preview registry %s has unsupported compact schema %d", requestPath, compact.SchemaVersion)
	}
	return preview3DCompatibilityRegistry{Rules: compact.Rules}, nil
}

func (s *Preview3DService) getRegistryResponse(
	ctx context.Context,
	endpoint preview3DEndpoint,
	requestPath string,
) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.url(endpoint, requestPath), nil)
	if err != nil {
		return nil, err
	}
	finishHTTP := commandtrace.MeasureOperation(ctx, "preview3d.registry_http")
	resp, err := s.client.Do(req)
	finishHTTP()
	if err != nil {
		return nil, fmt.Errorf("3d preview registry request failed: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		resp.Body.Close()
		return nil, fmt.Errorf("3d preview registry %s returned HTTP %d", requestPath, resp.StatusCode)
	}
	return resp, nil
}

func (s *Preview3DService) getMessagePackRegistry(
	ctx context.Context,
	endpoint preview3DEndpoint,
	requestPath string,
	out any,
	asArray bool,
) error {
	resp, err := s.getRegistryResponse(ctx, endpoint, requestPath)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	finishDecode := commandtrace.MeasureOperation(ctx, "preview3d.registry_decode")
	if resp.ContentLength > preview3DRegistryMaxCompressedBytes {
		finishDecode()
		return fmt.Errorf("3d preview registry response exceeds %d bytes", preview3DRegistryMaxCompressedBytes)
	}
	resp.Body = io.NopCloser(brotli.NewReader(resp.Body))
	packed, err := readPreview3DResponse(resp, preview3DRegistryMaxDecodedBytes, "3d preview registry")
	if err == nil {
		var decodeErr error
		if asArray {
			decodeErr = msgpack.UnmarshalAsArray(packed, out)
		} else {
			decodeErr = msgpack.Unmarshal(packed, out)
		}
		if decodeErr != nil {
			err = fmt.Errorf("3d preview registry %s decode failed: %w", requestPath, decodeErr)
		}
	}
	finishDecode()
	return err
}
