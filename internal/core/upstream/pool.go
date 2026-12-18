package upstream

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
)

var (
	ErrNoTargetsConfigured = errors.New("upstream: no targets configured")
	ErrNoAvailableTargets  = errors.New("upstream: no available targets")
)

type TargetConfig struct {
	Name        string `yaml:"name"`
	BaseURL     string `yaml:"base_url"`
	Concurrency int    `yaml:"concurrency"`
	// Backup marks a standby target: it gets no traffic while a non-backup
	// target is healthy. AcquireHealthy honours it, and so does the Drawing
	// client's own tiered selection over AcquireFunc; the other Acquire
	// methods treat it like any target.
	Backup bool `yaml:"backup"`
}

type Lease struct {
	Target TargetConfig
	// Preferred reports that AcquireAffinity got the key's rendezvous
	// target rather than a least-pending fallback.
	Preferred bool
	release   func()
}

func (l *Lease) Release() {
	if l == nil || l.release == nil {
		return
	}
	l.release()
	l.release = nil
}

type targetSlot struct {
	target      TargetConfig
	resource    *resourceSlot
	resourceKey string
}

type Pool struct {
	targets []*targetSlot
	next    atomic.Uint64
}

type TargetPredicate func(TargetConfig) bool

type resourceSlot struct {
	sem     chan struct{}
	pending atomic.Int64
}

type SharedResources struct {
	mu        sync.Mutex
	resources map[string]*resourceSlot
}

func ResolveTargets(legacyBaseURL string, targets []TargetConfig, defaultNamePrefix string) []TargetConfig {
	resolved := make([]TargetConfig, 0, len(targets)+1)
	for index, target := range targets {
		baseURL := normalizeBaseURL(target.BaseURL)
		if baseURL == "" {
			continue
		}
		target.BaseURL = baseURL
		target.Name = strings.TrimSpace(target.Name)
		if target.Name == "" {
			target.Name = defaultTargetName(defaultNamePrefix, index+1)
		}
		if target.Concurrency < 0 {
			target.Concurrency = 0
		}
		resolved = append(resolved, target)
	}
	if len(resolved) > 0 {
		return resolved
	}

	legacyBaseURL = normalizeBaseURL(legacyBaseURL)
	if legacyBaseURL == "" {
		return nil
	}
	return []TargetConfig{{
		Name:    defaultTargetName(defaultNamePrefix, 1),
		BaseURL: legacyBaseURL,
	}}
}

func NewPool(targets []TargetConfig) *Pool {
	return NewPoolWithResources(targets, nil)
}

func NewPoolWithResources(targets []TargetConfig, shared *SharedResources) *Pool {
	slots := make([]*targetSlot, 0, len(targets))
	for index, target := range targets {
		baseURL := normalizeBaseURL(target.BaseURL)
		if baseURL == "" {
			continue
		}
		concurrency := target.Concurrency
		if concurrency < 0 {
			concurrency = 0
		}
		name := strings.TrimSpace(target.Name)
		if name == "" {
			name = defaultTargetName("target", index+1)
		}
		resourceKey := defaultResourceKey(name, baseURL)
		slots = append(slots, &targetSlot{
			target: TargetConfig{
				Name:        name,
				BaseURL:     baseURL,
				Concurrency: concurrency,
				Backup:      target.Backup,
			},
			resourceKey: resourceKey,
			resource:    shared.resolve(resourceKey, concurrency),
		})
	}
	if len(slots) == 0 {
		return nil
	}
	return &Pool{targets: slots}
}

func (p *Pool) Enabled() bool {
	return p != nil && len(p.targets) > 0
}

// Size is the number of targets in the pool.
func (p *Pool) Size() int {
	if p == nil {
		return 0
	}
	return len(p.targets)
}

func (p *Pool) Acquire(ctx context.Context) (*Lease, error) {
	return p.AcquireFunc(ctx, nil)
}

func (p *Pool) AcquireFunc(ctx context.Context, accept TargetPredicate) (*Lease, error) {
	if p == nil || len(p.targets) == 0 {
		return nil, ErrNoTargetsConfigured
	}
	if ctx == nil {
		ctx = context.Background()
	}

	slot := p.pickSlotFunc(accept)
	if slot == nil {
		return nil, ErrNoAvailableTargets
	}
	return slot.acquire(ctx, false)
}

// AcquireAffinity prefers the target that rendezvous hashing assigns to key
// among the targets accept admits, so repeated work on the same key (for
// example one userdata digest) lands where its per-target cache is warm.
// When that target is saturated (pending >= concurrency) it falls back to
// the least-pending accepted target, exactly like AcquireFunc. accept is
// called at most once per target. An empty key behaves like AcquireFunc.
func (p *Pool) AcquireAffinity(ctx context.Context, key []byte, accept TargetPredicate) (*Lease, error) {
	if len(key) == 0 {
		return p.AcquireFunc(ctx, accept)
	}
	if p == nil || len(p.targets) == 0 {
		return nil, ErrNoTargetsConfigured
	}
	if ctx == nil {
		ctx = context.Background()
	}
	slot, preferred := p.pickAffinitySlot(key, accept)
	if slot == nil {
		return nil, ErrNoAvailableTargets
	}
	return slot.acquire(ctx, preferred)
}

func (slot *targetSlot) acquire(ctx context.Context, preferred bool) (*Lease, error) {
	slot.resource.pending.Add(1)
	if slot.resource.sem == nil {
		return &Lease{
			Target:    slot.target,
			Preferred: preferred,
			release: func() {
				slot.resource.pending.Add(-1)
			},
		}, nil
	}
	select {
	case slot.resource.sem <- struct{}{}:
		return &Lease{
			Target:    slot.target,
			Preferred: preferred,
			release: func() {
				<-slot.resource.sem
				slot.resource.pending.Add(-1)
			},
		}, nil
	case <-ctx.Done():
		slot.resource.pending.Add(-1)
		return nil, ctx.Err()
	}
}

func (p *Pool) pickSlotFunc(accept TargetPredicate) *targetSlot {
	if len(p.targets) == 0 {
		return nil
	}
	start := int(p.next.Add(1)-1) % len(p.targets)
	var best *targetSlot
	var bestPending int64
	for offset := 0; offset < len(p.targets); offset++ {
		slot := p.targets[(start+offset)%len(p.targets)]
		if accept != nil && !accept(slot.target) {
			continue
		}
		pending := slot.resource.pending.Load()
		if best == nil || pending < bestPending {
			best = slot
			bestPending = pending
		}
	}
	return best
}

// pickAffinitySlot returns the accepted slot with the highest rendezvous
// score for key when it has a free slot, and otherwise the least-pending
// accepted slot (rotating start, as pickSlotFunc). preferred reports which.
func (p *Pool) pickAffinitySlot(key []byte, accept TargetPredicate) (*targetSlot, bool) {
	start := int(p.next.Add(1)-1) % len(p.targets)
	var (
		best, leastPending *targetSlot
		bestScore          uint64
		leastPendingCount  int64
	)
	for offset := 0; offset < len(p.targets); offset++ {
		slot := p.targets[(start+offset)%len(p.targets)]
		if accept != nil && !accept(slot.target) {
			continue
		}
		if score := rendezvousScore(key, slot.target.Name); best == nil || score > bestScore {
			best, bestScore = slot, score
		}
		if pending := slot.resource.pending.Load(); leastPending == nil || pending < leastPendingCount {
			leastPending, leastPendingCount = slot, pending
		}
	}
	if best == nil {
		return nil, false
	}
	if best.hasCapacity() {
		return best, true
	}
	return leastPending, leastPending == best
}

func (slot *targetSlot) hasCapacity() bool {
	return slot.resource.sem == nil || slot.resource.pending.Load() < int64(cap(slot.resource.sem))
}

// rendezvousScore is a highest-random-weight hash of (key, name): FNV-1a
// over both, finished with the splitmix64 mixer. It is deterministic across
// processes, so every Cloud node maps a key to the same target.
func rendezvousScore(key []byte, name string) uint64 {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	h := uint64(offset64)
	for _, b := range key {
		h ^= uint64(b)
		h *= prime64
	}
	h ^= 0xff
	h *= prime64
	for i := 0; i < len(name); i++ {
		h ^= uint64(name[i])
		h *= prime64
	}
	h ^= h >> 30
	h *= 0xbf58476d1ce4e5b9
	h ^= h >> 27
	h *= 0x94d049bb133111eb
	h ^= h >> 31
	return h
}

func normalizeBaseURL(raw string) string {
	return strings.TrimRight(strings.TrimSpace(raw), "/")
}

func defaultTargetName(prefix string, index int) string {
	prefix = strings.TrimSpace(prefix)
	if prefix == "" {
		prefix = "target"
	}
	return prefix + "-" + strconvItoa(index)
}

func defaultResourceKey(name string, baseURL string) string {
	name = strings.TrimSpace(name)
	if name != "" {
		return name
	}
	return baseURL
}

func (s *SharedResources) resolve(key string, concurrency int) *resourceSlot {
	if s == nil {
		return newResourceSlot(concurrency)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.resources == nil {
		s.resources = make(map[string]*resourceSlot)
	}
	if slot, ok := s.resources[key]; ok {
		return slot
	}
	slot := newResourceSlot(concurrency)
	s.resources[key] = slot
	return slot
}

func newResourceSlot(concurrency int) *resourceSlot {
	slot := &resourceSlot{}
	if concurrency > 0 {
		slot.sem = make(chan struct{}, concurrency)
	}
	return slot
}

func strconvItoa(value int) string {
	if value == 0 {
		return "0"
	}
	var buf [20]byte
	index := len(buf)
	for value > 0 {
		index--
		buf[index] = byte('0' + (value % 10))
		value /= 10
	}
	return string(buf[index:])
}
