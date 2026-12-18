package drawing

import (
	"context"
	"errors"
	"expvar"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"haruki-cloud/internal/core/upstream"
	"haruki-cloud/internal/core/upstreamerr"
	"haruki-cloud/internal/observability/commandtrace"
	"haruki-cloud/internal/observability/upstreamcall"

	"github.com/go-resty/resty/v2"
)

// backupMetrics is the expvar "drawing_backup" map (/debug/vars): attempts
// sent to a backup Drawing target (requests), the share of those that came
// from a failover inside the same render (failovers), and backup attempts
// sent with X-Haruki-Cache-Store: 0 because the backup's renderer epoch is not
// one the primaries run (uncacheable).
var backupMetrics = expvar.NewMap("drawing_backup")

// drawingNodeCooldown is how long a Drawing node that could not take a
// connection is skipped by later renders (it is still used when every node is
// cooling down).
const drawingNodeCooldown = 30 * time.Second

// nodeHealth remembers Drawing nodes that recently failed at the connection
// level. It is shared by every clone of a client.
type nodeHealth struct {
	mu       sync.Mutex
	until    map[string]time.Time
	cooldown time.Duration
	now      func() time.Time
}

func newNodeHealth(cooldown time.Duration) *nodeHealth {
	return &nodeHealth{until: make(map[string]time.Time), cooldown: cooldown, now: time.Now}
}

func (h *nodeHealth) markDown(name string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.until[name] = h.now().Add(h.cooldown)
	h.mu.Unlock()
}

func (h *nodeHealth) markUp(name string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	delete(h.until, name)
	h.mu.Unlock()
}

func (h *nodeHealth) healthy(name string) bool {
	if h == nil {
		return true
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	until, ok := h.until[name]
	if !ok {
		return true
	}
	if h.now().Before(until) {
		return false
	}
	delete(h.until, name)
	return true
}

// acquireTarget leases a node that is not in exclude, in tiers: primary
// nodes that are not cooling down, then backup nodes (drawing_targets[].backup)
// that are not, then cooling primaries, then cooling backups. Within a tier
// the pick is the least-pending node (rotating start); a busy primary queues
// rather than spilling onto a backup. A backup therefore only renders while
// every primary is excluded or cooling down, and traffic returns to the
// primaries as soon as one is out of its cooldown. Cooldowns alone never fail
// a render: the last tiers lease a node whatever its health, so a cooldown
// that expires between two scans cannot leave a target in neither tier.
func (c *HarukiDrawingClient) acquireTarget(ctx context.Context, exclude []string) (*upstream.Lease, error) {
	tiers := [...]struct{ healthyOnly, backup bool }{{true, false}, {true, true}, {false, false}, {false, true}}
	for _, tier := range tiers {
		lease, err := c.pool.AcquireFunc(ctx, func(target upstream.TargetConfig) bool {
			return target.Backup == tier.backup && (!tier.healthyOnly || c.health.healthy(target.Name)) &&
				!slices.Contains(exclude, target.Name)
		})
		if !errors.Is(err, upstream.ErrNoAvailableTargets) {
			return lease, err
		}
	}
	return nil, upstream.ErrNoAvailableTargets
}

// resolveDrawingTargets resolves drawing_targets (or the legacy base URL)
// the way the pool does. backup only means something next to a primary: when
// every target is a backup, all of them are treated as primaries.
func resolveDrawingTargets(legacyBaseURL string, targets []upstream.TargetConfig) []upstream.TargetConfig {
	resolved := upstream.ResolveTargets(legacyBaseURL, targets, "drawing")
	if slices.ContainsFunc(resolved, func(target upstream.TargetConfig) bool { return !target.Backup }) {
		return resolved
	}
	for i := range resolved {
		resolved[i].Backup = false
	}
	return resolved
}

// recordBackupAttempt counts an attempt leased to a backup target.
func recordBackupAttempt(ctx context.Context, failover bool) {
	backupMetrics.Add("requests", 1)
	commandtrace.RecordOperation(ctx, "drawing.backup_used", 0)
	if failover {
		backupMetrics.Add("failovers", 1)
	}
}

// drawingAttempt is the attempt whose response postPreparedOnce handles. Its
// lease, when set, is released by the caller after the response is used.
type drawingAttempt struct {
	lease   *upstream.Lease
	resp    *resty.Response
	elapsed time.Duration
}

// sendWithFailover posts the encoded render to one node. When that node
// fails in a way that proves it never processed the request (ConnTrace.NeverProcessed),
// the node is skipped for drawingNodeCooldown and the same request is sent
// once more to another node, while the request context is still live. Store
// and store-ref directives stay correct: the first node wrote nothing, and
// artifact keys are content hashes, so a node can only ever publish the same
// object under the same key.
func (c *HarukiDrawingClient) sendWithFailover(endpoint string, encodedBody []byte, directive *renderDirective) (drawingAttempt, error) {
	requestCtx := c.requestCtx
	pooled := c.pool != nil && c.pool.Enabled()
	var tried []string
	for {
		targetBaseURL, targetName := c.baseURL, drawingLegacyTargetName
		var lease *upstream.Lease
		if pooled {
			var err error
			finishUpstreamQueue := commandtrace.MeasureOperation(requestCtx, "drawing.upstream_queue")
			lease, err = c.acquireTarget(requestCtx, tried)
			finishUpstreamQueue()
			if err != nil {
				return drawingAttempt{}, upstreamerr.Tag(upstreamerr.ServiceRender, upstreamerr.KindUnavailable, "", fmt.Errorf("drawing upstream is unavailable: %w", err))
			}
			targetBaseURL, targetName = lease.Target.BaseURL, lease.Target.Name
			if lease.Target.Backup {
				recordBackupAttempt(requestCtx, len(tried) > 0)
			}
		}
		if strings.TrimSpace(targetBaseURL) == "" {
			lease.Release()
			return drawingAttempt{}, upstreamerr.Tag(upstreamerr.ServiceRender, upstreamerr.KindNotConfigured, "drawing client base_url is empty", nil)
		}

		tPost := time.Now()
		finishHTTP := commandtrace.MeasureOperation(requestCtx, "drawing.http")
		httpCtx, timing := upstreamcall.Start(requestCtx)
		httpCtx, trace := upstream.WithConnTrace(httpCtx)
		resp, err := c.sendPrepared(httpCtx, targetBaseURL, endpoint, encodedBody, directive)
		finishHTTP()
		elapsed := time.Since(tPost)
		recordDrawingCall(requestCtx, timing, targetName, endpoint, len(encodedBody), resp, err)
		if err == nil {
			if pooled {
				c.health.markUp(targetName)
			}
			return drawingAttempt{lease: lease, resp: resp, elapsed: elapsed}, nil
		}
		lease.Release()

		// NeverProcessed: the node never got the request, so it is safe to
		// send it to another node.
		safe := pooled && trace.NeverProcessed(err)
		if safe {
			c.health.markDown(targetName)
		}
		tried = append(tried, targetName)
		retry := safe && len(tried) == 1 && c.pool.Size() > 1 && contextLive(requestCtx)
		c.logger.WarnContext(requestCtx, "drawing request failed",
			"upstream", "drawing",
			"upstream_path", endpoint,
			"target", targetName,
			"backup", lease != nil && lease.Target.Backup,
			"duration_ms", commandtrace.Milliseconds(elapsed),
			"error_type", fmt.Sprintf("%T", err),
			"connection_failure", safe,
			"failover", retry,
		)
		if retry {
			commandtrace.RecordOperation(requestCtx, "drawing.failover", 0)
			continue
		}
		return drawingAttempt{}, upstreamerr.Transport(upstreamerr.ServiceRender, "drawing request failed: "+err.Error(), err)
	}
}

func contextLive(ctx context.Context) bool {
	return ctx == nil || ctx.Err() == nil
}
