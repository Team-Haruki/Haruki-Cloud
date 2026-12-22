package snapshot

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/pjsk/accountdata"
	renderregion "haruki-cloud/internal/pjsk/region"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
)

type MySekaiPayloadProvider interface {
	Resolve(ctx context.Context, selector Selector, preferGlobalDefault bool) ([]byte, error)
}

type ToolboxMySekaiPayloadProvider struct {
	bindings     bindingLookup
	client       privateDataClient
	privateCache *PrivateDataCache
	denials      *PrivateDataDenialCache
}

func NewToolboxMySekaiPayloadProvider(bindings bindingLookup, client privateDataClient) *ToolboxMySekaiPayloadProvider {
	return &ToolboxMySekaiPayloadProvider{
		bindings: bindings,
		client:   client,
	}
}

// WithPrivateDataCache attaches the shared, upload_time-validated private-data
// cache. Because mysekai payloads are keyed identically here and in the snapshot
// provider (server, "mysekai", uid), the two paths share cached payloads. A nil
// cache leaves the direct-fetch behavior unchanged.
func (p *ToolboxMySekaiPayloadProvider) WithPrivateDataCache(cache *PrivateDataCache) *ToolboxMySekaiPayloadProvider {
	if p == nil {
		return nil
	}
	p.privateCache = cache
	return p
}

// WithDenialCache attaches the process-wide cache of Toolbox denials, shared
// with the snapshot provider (both key mysekai reads identically). A nil
// cache asks Toolbox every time.
func (p *ToolboxMySekaiPayloadProvider) WithDenialCache(cache *PrivateDataDenialCache) *ToolboxMySekaiPayloadProvider {
	if p == nil {
		return nil
	}
	p.denials = cache
	return p
}

func (p *ToolboxMySekaiPayloadProvider) Resolve(ctx context.Context, selector Selector, preferGlobalDefault bool) ([]byte, error) {
	if p == nil || p.bindings == nil || p.client == nil {
		return nil, ErrProviderUnavailable
	}

	platform := strings.TrimSpace(selector.IMPlatform)
	imUserID := strings.TrimSpace(selector.IMUserID)
	if platform == "" || imUserID == "" {
		return nil, fmt.Errorf("snapshot: mysekai selector is incomplete")
	}

	region := renderregion.WithDefault(selector.Region)
	finishBinding := commandtrace.MeasureOperation(ctx, "snapshot.binding")
	binding, err := resolveMySekaiPayloadBinding(ctx, p.bindings, platform, imUserID, region, selector.PJSKUserID, preferGlobalDefault)
	finishBinding()
	if err != nil {
		return nil, err
	}

	uid, err := strconv.ParseInt(binding.PJSKUserID, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("snapshot: invalid bound pjsk user id %q: %w", binding.PJSKUserID, err)
	}

	requestKey := privateDataCacheKey{Server: binding.Server, DataType: "mysekai", UserID: uid, Platform: platform, PlatformUserID: imUserID}
	data, err := p.read(ctx, requestKey)
	if errors.Is(err, errCachedBodyUndecodable) {
		// The undecodable cached body is dropped; read it again in full.
		commandtrace.RecordOperation(ctx, "snapshot.raw_cache_corrupt_refetch", 0)
		data, err = p.read(ctx, requestKey)
	}
	return data, err
}

// read fetches the MySekai payload for key and copies it out.
func (p *ToolboxMySekaiPayloadProvider) read(ctx context.Context, key privateDataCacheKey) ([]byte, error) {
	finishFetch := commandtrace.MeasureOperation(ctx, "snapshot.private_data")
	payload, _, err := p.denials.fetch(ctx, key, func() (privateDataPayload, error) {
		payload, _, err := p.privateCache.fetchPayloadWithFallback(
			ctx,
			PrivateDataKey{Server: key.Server, DataType: key.DataType, UID: key.UserID},
			0,
			func(knownUploadTime int64) (sekaiapi.PrivateDataBody, bool, error) {
				return p.client.GetMySekaiDataBodyConditionalContext(ctx, key.Server, key.UserID, key.Platform, key.PlatformUserID, knownUploadTime)
			},
		)
		return payload, err
	})
	finishFetch()
	if err != nil {
		return nil, err
	}
	if payload.size() == 0 {
		return nil, ErrSnapshotUnavailable
	}
	finishCopy := commandtrace.MeasureOperation(ctx, "snapshot.payload_copy")
	data, err := payload.ownedBytes(ctx)
	finishCopy()
	return data, err
}

type FallbackMySekaiPayloadProvider struct {
	providers []MySekaiPayloadProvider
}

func NewFallbackMySekaiPayloadProvider(providers ...MySekaiPayloadProvider) *FallbackMySekaiPayloadProvider {
	available := make([]MySekaiPayloadProvider, 0, len(providers))
	for _, provider := range providers {
		if provider != nil {
			available = append(available, provider)
		}
	}
	return &FallbackMySekaiPayloadProvider{providers: available}
}

func (p *FallbackMySekaiPayloadProvider) Resolve(ctx context.Context, selector Selector, preferGlobalDefault bool) ([]byte, error) {
	if p == nil || len(p.providers) == 0 {
		return nil, ErrProviderUnavailable
	}

	var lastErr error
	for _, provider := range p.providers {
		payload, err := provider.Resolve(ctx, selector, preferGlobalDefault)
		if err == nil && len(payload) > 0 {
			return payload, nil
		}
		if err != nil {
			lastErr = err
		}
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, ErrSnapshotUnavailable
}

func resolveMySekaiPayloadBinding(
	ctx context.Context,
	bindings bindingLookup,
	platform, imUserID string,
	region renderregion.Value,
	pjskUserID string,
	preferGlobalDefault bool,
) (*accountdata.ResolvedBinding, error) {
	if bindings == nil {
		return nil, ErrProviderUnavailable
	}
	if strings.TrimSpace(pjskUserID) != "" {
		return resolveExplicitMySekaiPayloadBinding(ctx, bindings, platform, imUserID, region, pjskUserID)
	}

	regionStr := region.String()
	if preferGlobalDefault {
		_, binding, err := bindings.ResolveUserBinding(ctx, platform, imUserID, accountdata.GlobalDefaultBindingScope)
		if err == nil && mySekaiPayloadBindingAllowed(binding) {
			return binding, nil
		}
	}

	_, binding, err := bindings.ResolveUserBinding(ctx, platform, imUserID, regionStr)
	if err != nil {
		return nil, err
	}
	if !mySekaiPayloadBindingAllowed(binding) {
		return nil, fmt.Errorf("snapshot: binding does not expose mysekai payload")
	}
	return binding, nil
}

func resolveExplicitMySekaiPayloadBinding(
	ctx context.Context,
	bindings bindingLookup,
	platform, imUserID string,
	region renderregion.Value,
	pjskUserID string,
) (*accountdata.ResolvedBinding, error) {
	items, err := bindings.List(ctx, platform, imUserID)
	if err != nil {
		return nil, err
	}

	var match *accountdata.BindingListItem
	for i := range items {
		item := items[i]
		if strings.TrimSpace(item.UserID) != strings.TrimSpace(pjskUserID) {
			continue
		}
		if !region.IsZero() && !strings.EqualFold(item.Server, region.String()) {
			continue
		}
		if match != nil {
			return nil, fmt.Errorf("snapshot: multiple bindings match pjsk user id %s; region is required", pjskUserID)
		}
		match = new(item)
	}
	if match == nil {
		return nil, fmt.Errorf("snapshot: binding %s not found", pjskUserID)
	}

	binding := &accountdata.ResolvedBinding{
		BindingID:      match.BindingID,
		PJSKUserID:     match.UserID,
		Server:         match.Server,
		Visibility:     match.Visibility,
		SuiteVisible:   match.SuiteVisible,
		MySekaiVisible: match.MySekaiVisible,
		Verified:       match.Verified,
		Bg:             match.Bg,
	}
	if !mySekaiPayloadBindingAllowed(binding) {
		return nil, fmt.Errorf("snapshot: binding %s does not expose mysekai payload", pjskUserID)
	}
	return binding, nil
}

func mySekaiPayloadBindingAllowed(binding *accountdata.ResolvedBinding) bool {
	return binding != nil && binding.MySekaiVisible
}
