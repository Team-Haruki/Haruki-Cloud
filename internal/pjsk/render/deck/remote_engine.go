package deck

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"haruki-cloud/internal/core/upstream"
	"haruki-cloud/internal/core/upstreamerr"
	"haruki-cloud/internal/httpcoding"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/utils/logger"
)

func newRemoteEngineProvider(cfg RecommendConfig) engineProvider {
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 75 * time.Second
	}
	refreshInterval := cfg.MasterdataRefreshInterval
	if refreshInterval == 0 {
		refreshInterval = defaultMasterdataRefresh
	}
	targets := upstream.ResolveTargets(cfg.ServiceBaseURL, cfg.Targets, "deck-service")
	provider := &remoteEngineProvider{
		cfg:                       cfg,
		client:                    &http.Client{Timeout: timeout, Transport: upstream.NewTunedTransport(upstream.TunedTransportConfig{})},
		pool:                      upstream.NewPoolWithResources(targets, cfg.SharedResources),
		targets:                   targets,
		masterdataRefreshInterval: refreshInterval,
		registryURL:               strings.TrimRight(strings.TrimSpace(cfg.RegistryURL), "/"),
		lifecycle:                 cfg.Lifecycle,
		coding:                    httpcoding.NewNegotiator(),
		recommenders:              make(map[string]PjskDeckRecommender),
	}
	provider.startMasterdataRefreshLoop()
	return provider
}

func (p *remoteEngineProvider) Get(region string) (PjskDeckRecommender, error) {
	if p == nil {
		return nil, deckTagged(upstreamerr.KindNotConfigured, fmt.Errorf("deck remote engine provider is not initialized"))
	}
	region = strings.ToLower(strings.TrimSpace(region))
	if region == "" {
		region = "jp"
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if recommender, ok := p.recommenders[region]; ok && recommender != nil {
		return recommender, nil
	}

	masterdataDir := resolveDeckRemoteMasterdataDir(p.cfg.MasterdataDir)
	if masterdataDir == "" && p.registryURL == "" {
		return nil, deckTagged(upstreamerr.KindNotConfigured, fmt.Errorf("deck remote engine requires local masterdata dir or registry_url"))
	}
	if p.pool == nil || !p.pool.Enabled() || len(p.targets) == 0 {
		return nil, errDeckNotConfigured
	}

	algs := normalizeRecommendAlgorithmsForService(p.cfg.DefaultAlgs)
	if len(algs) == 0 {
		algs = []string{defaultRecommendAlgorithm}
	}

	// max_retries: unset (0) is the default, negative disables retries.
	maxRetries := p.cfg.MaxRetries
	switch {
	case maxRetries == 0:
		maxRetries = defaultMaxRetries
	case maxRetries < 0:
		maxRetries = 0
	}
	retryWait := p.cfg.RetryWaitTime
	if retryWait <= 0 {
		retryWait = defaultRetryWaitTime
	}

	recommender := &RemoteDeckRecommender{
		client:        p.client,
		pool:          p.pool,
		targetStates:  make(map[string]*remoteTargetState, len(p.targets)),
		defaultAlgs:   algs,
		masterdataDir: masterdataDir,
		registryURL:   p.registryURL,
		adminToken:    strings.TrimSpace(p.cfg.AdminToken),
		lifecycle:     p.lifecycle,
		region:        region,
		maxRetries:    maxRetries,
		retryWaitTime: retryWait,
		coding:        p.coding,
		logger:        logger.NewLoggerFromGlobal("DeckRemote"),
	}
	for _, target := range p.targets {
		recommender.targetStates[remoteTargetKey(target)] = &remoteTargetState{
			target:          target,
			masterdataReady: true,
		}
	}
	recommender.captureMasterdataSignature()
	p.recommenders[region] = recommender
	return recommender, nil
}

func (r *RemoteDeckRecommender) Enabled() bool {
	return r != nil && r.client != nil && r.pool != nil && r.pool.Enabled() && len(r.targetStates) > 0
}

func (r *RemoteDeckRecommender) Close() {
	// HTTP clients and the shared upstream pool are owned by the composition root.
}

func (r *RemoteDeckRecommender) ExpandAlgorithms(option map[string]any) []map[string]any {
	if option == nil {
		return nil
	}
	target := optionString(option, "target")
	alg, _ := option["algorithm"].(string)
	if normalized := normalizeRecommendAlgorithmForTarget(alg, target); normalized != "" && normalized != alg {
		option = cloneRecommendOption(option)
		option["algorithm"] = normalized
		alg = normalized
	} else {
		alg = strings.ToLower(strings.TrimSpace(alg))
	}
	if alg != "all" {
		return []map[string]any{sanitizeLocalRecommendOption(option)}
	}
	selected := r.defaultAlgorithmsForOption(option)
	if subset := selectRecommendAlgorithmSubset(option, selected); len(subset) > 0 {
		selected = subset
	}
	baseOption := sanitizeLocalRecommendOption(option)
	result := make([]map[string]any, 0, len(selected))
	for _, a := range selected {
		copied := cloneRecommendOption(baseOption)
		copied["algorithm"] = a
		result = append(result, copied)
	}
	return result
}

func (r *RemoteDeckRecommender) defaultAlgorithmsForOption(option map[string]any) []string {
	if len(r.defaultAlgs) == 0 {
		return nil
	}
	target := optionString(option, "target")

	filtered := make([]string, 0, len(r.defaultAlgs))
	seen := make(map[string]struct{}, len(r.defaultAlgs))
	for _, alg := range r.defaultAlgs {
		normalized := normalizeRecommendAlgorithmForTarget(alg, target)
		if normalized == "" || normalized == "all" {
			continue
		}
		if normalized == "dfs" {
			continue
		}
		if _, ok := seen[normalized]; ok {
			continue
		}
		seen[normalized] = struct{}{}
		filtered = append(filtered, normalized)
	}
	if len(filtered) == 0 {
		return normalizeRecommendAlgorithmsForService(r.defaultAlgs)
	}
	return filtered
}

func (r *RemoteDeckRecommender) acquireExecution(ctx context.Context) (*remoteExecution, error) {
	return r.acquireExecutionFor(ctx, nil, nil)
}

// acquireExecutionFor leases a deck target whose remoteTargetKey is not in
// exclude. With a userdata digest it prefers the target rendezvous hashing
// assigns to that digest, where the per-target userdata cache most likely
// already holds the upload; a full or circuit-open target falls back to
// least-pending.
func (r *RemoteDeckRecommender) acquireExecutionFor(ctx context.Context, userdataKey *[32]byte, exclude []string) (*remoteExecution, error) {
	ctx = normalizeRecommendContext(ctx)
	return r.acquireExecutionWith(ctx, userdataKey, func(target upstream.TargetConfig) bool {
		return !slices.Contains(exclude, remoteTargetKey(target)) && r.targetAcceptsAssignment(ctx, target, exclude)
	})
}

// acquireExecutionOn leases the target whose remoteTargetKey is key,
// whatever its failure count: it is the last resort of a command whose
// retries on that target were cut short for a failover that found no other
// target (RecommendBatchContext). The circuit breaker still applies
// (ensureCircuitClosed).
func (r *RemoteDeckRecommender) acquireExecutionOn(ctx context.Context, userdataKey *[32]byte, key string) (*remoteExecution, error) {
	return r.acquireExecutionWith(ctx, userdataKey, func(target upstream.TargetConfig) bool {
		return remoteTargetKey(target) == key
	})
}

func (r *RemoteDeckRecommender) acquireExecutionWith(ctx context.Context, userdataKey *[32]byte, accept upstream.TargetPredicate) (*remoteExecution, error) {
	if r == nil || r.client == nil || r.pool == nil || !r.pool.Enabled() {
		return nil, errDeckNotConfigured
	}
	ctx = normalizeRecommendContext(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	finishQueue := commandtrace.MeasureOperation(ctx, "deck.queue")
	var lease *upstream.Lease
	var err error
	if userdataKey != nil {
		lease, err = r.pool.AcquireAffinity(ctx, userdataKey[:], accept)
	} else {
		lease, err = r.pool.AcquireFunc(ctx, accept)
	}
	finishQueue()
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, deckTagged(upstreamerr.KindUnavailable, fmt.Errorf("deck-service upstream is unavailable: %w", err))
	}
	state := r.targetStates[remoteTargetKey(lease.Target)]
	if state == nil {
		lease.Release()
		return nil, deckTagged(upstreamerr.KindNotConfigured, fmt.Errorf("deck-service target state is not initialized: %s", lease.Target.Name))
	}
	exec := &remoteExecution{
		lease: lease,
		state: state,
	}
	if userdataKey != nil {
		exec.userdataKey = *userdataKey
		exec.hasUserdataKey = true
		if lease.Preferred {
			commandtrace.RecordOperation(ctx, "deck.target_affinity", 0)
		} else {
			commandtrace.RecordOperation(ctx, "deck.target_affinity_fallback", 0)
		}
	}
	return exec, nil
}

// targetAcceptsAssignment admits target unless a recent failure benches it.
// A benched target whose health probe is due is probed in the background
// when some other target outside exclude is healthy, so the command leases
// that one at once instead of waiting on the probe; a successful probe
// readmits the target for later commands. Only when no healthy target is
// left does the command probe inline, since it has nowhere else to go.
func (r *RemoteDeckRecommender) targetAcceptsAssignment(ctx context.Context, target upstream.TargetConfig, exclude []string) bool {
	if err := normalizeRecommendContext(ctx).Err(); err != nil {
		return false
	}
	key := remoteTargetKey(target)
	state := r.targetStates[key]
	if state == nil {
		return true
	}
	failures := state.consecutiveFailures.Load()
	if failures < targetAssignmentSkipFailures {
		return true
	}
	if r.tryResetCircuitBreakerAfterCooldown(state, failures) {
		return true
	}
	if r.shouldProbeTargetHealth(state) {
		if r.otherTargetHealthy(key, exclude) {
			r.probeTargetInBackground(ctx, state, failures)
			return false
		}
		if r.tryResetCircuitBreakerOnHealthyService(ctx, state, failures) {
			return true
		}
		if r.logger != nil {
			r.logger.WarnContext(ctx, "deck target health probe failed",
				"target", state.target.Name,
				"consecutive_failures", failures,
				"assignment_skipped", true,
			)
		}
		return false
	}
	if r.logger != nil {
		r.logger.DebugContext(ctx, "deck target assignment skipped",
			"target", state.target.Name,
			"consecutive_failures", failures,
		)
	}
	return false
}

// otherTargetHealthy reports that a target other than key and outside
// exclude has no recent failure, so a command can be served without key.
func (r *RemoteDeckRecommender) otherTargetHealthy(key string, exclude []string) bool {
	for other, state := range r.targetStates {
		if other == key || slices.Contains(exclude, other) {
			continue
		}
		if state == nil || state.consecutiveFailures.Load() < targetAssignmentSkipFailures {
			return true
		}
	}
	return false
}

// probeTargetInBackground starts the health probe of a benched target
// without holding up the command that found it due. At most one probe per
// target is in flight (probeInFlight); shouldProbeTargetHealth already
// spaces probes by targetHealthProbeInterval, and healthCheck bounds each
// one by circuitBreakerHealthCheckTimeout. The probe keeps the request's log
// attributes but not its cancellation or trace, and stops with the
// recommender's lifecycle.
func (r *RemoteDeckRecommender) probeTargetInBackground(ctx context.Context, state *remoteTargetState, failures int64) {
	if lifecycleEnded(r.lifecycle) || !state.probeInFlight.CompareAndSwap(false, true) {
		return
	}
	commandtrace.RecordOperation(ctx, "deck.target_probe_background", 0)
	probeCtx, cancel := context.WithCancel(logger.DetachedContext(ctx))
	stop := func() bool { return false }
	if r.lifecycle != nil {
		stop = context.AfterFunc(r.lifecycle, cancel)
	}
	go func() {
		defer state.probeInFlight.Store(false)
		defer cancel()
		defer stop()
		if r.tryResetCircuitBreakerOnHealthyService(probeCtx, state, failures) {
			return
		}
		if r.logger != nil && probeCtx.Err() == nil {
			r.logger.WarnContext(probeCtx, "deck target health probe failed",
				"target", state.target.Name,
				"consecutive_failures", failures,
				"assignment_skipped", true,
				"background", true,
			)
		}
	}()
}

// otherTargetMayAccept reports that some target outside exclude could take
// the command: targetAcceptsAssignment would admit it without a probe (few
// enough failures, or the breaker cooldown elapsed) or would probe it now.
// Unlike targetAcceptsAssignment it has no side effects: no probe, no
// breaker reset. A probe that then fails is handled by the caller.
func (r *RemoteDeckRecommender) otherTargetMayAccept(exclude []string) bool {
	if r == nil {
		return false
	}
	now := r.timeNow().UnixNano()
	for key, state := range r.targetStates {
		if slices.Contains(exclude, key) {
			continue
		}
		if state == nil || state.consecutiveFailures.Load() < targetAssignmentSkipFailures {
			return true
		}
		if last := state.lastFailureAtNanos.Load(); last > 0 && time.Duration(now-last) >= circuitBreakerCooldown {
			return true
		}
		if last := state.lastHealthProbeAtNanos.Load(); last <= 0 || time.Duration(now-last) >= targetHealthProbeInterval {
			return true
		}
	}
	return false
}

func (r *RemoteDeckRecommender) shouldProbeTargetHealth(state *remoteTargetState) bool {
	if state == nil {
		return false
	}
	nowNanos := r.timeNow().UnixNano()
	for {
		lastNanos := state.lastHealthProbeAtNanos.Load()
		if lastNanos > 0 && time.Duration(nowNanos-lastNanos) < targetHealthProbeInterval {
			return false
		}
		if state.lastHealthProbeAtNanos.CompareAndSwap(lastNanos, nowNanos) {
			return true
		}
	}
}

func sanitizeLocalRecommendOption(option map[string]any) map[string]any {
	if option == nil {
		return nil
	}
	if _, ok := option[recommendAlgorithmSubsetKey]; !ok {
		return option
	}
	copied := cloneRecommendOption(option)
	delete(copied, recommendAlgorithmSubsetKey)
	return copied
}
