package drawing

import (
	"expvar"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/go-resty/resty/v2"

	"haruki-cloud/internal/core/upstream"
	"haruki-cloud/internal/observability/commandtrace"
)

// backupClient builds a pool of primaries followed by backups, in that order.
func backupClient(t *testing.T, primaries, backups []string, options ...ClientOption) *HarukiDrawingClient {
	t.Helper()
	targets := make([]upstream.TargetConfig, 0, len(primaries)+len(backups))
	for i, url := range primaries {
		targets = append(targets, upstream.TargetConfig{Name: "primary-" + string(rune('1'+i)), BaseURL: url})
	}
	for i, url := range backups {
		targets = append(targets, upstream.TargetConfig{Name: "backup-" + string(rune('1'+i)), BaseURL: url, Backup: true})
	}
	client := NewHarukiDrawingClientWithTargets("", targets, options...)
	if client == nil {
		t.Fatal("client not built")
	}
	return client
}

func backupMetric(name string) int64 {
	if value, ok := backupMetrics.Get(name).(*expvar.Int); ok {
		return value.Value()
	}
	return 0
}

func renderOnce(t *testing.T, client *HarukiDrawingClient) map[string]int {
	t.Helper()
	ctx, trace := commandtrace.WithNewTrace(t.Context())
	if _, err := client.WithContext(ctx).postPrepared("/render", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	return traceOps(trace)
}

func TestBackupTargetGetsNoTrafficWhilePrimariesAreHealthy(t *testing.T) {
	first, second, backup := okServer(t), okServer(t), okServer(t)
	client := backupClient(t, []string{first.URL, second.URL}, []string{backup.URL})
	before := backupMetric("requests")
	for range 8 {
		if ops := renderOnce(t, client); ops["drawing.backup_used"] != 0 {
			t.Fatalf("trace ops = %v", ops)
		}
	}
	if backup.hits.Load() != 0 || first.hits.Load() == 0 || second.hits.Load() == 0 || first.hits.Load()+second.hits.Load() != 8 {
		t.Fatalf("hits primary %d/%d backup %d", first.hits.Load(), second.hits.Load(), backup.hits.Load())
	}
	if got := backupMetric("requests") - before; got != 0 {
		t.Fatalf("backup requests delta = %d", got)
	}
}

// A primary that never received the request fails over to the backup inside
// the same render, and stays skipped for the cooldown.
func TestRefusedPrimaryFailsOverToTheBackup(t *testing.T) {
	backup := okServer(t)
	client := backupClient(t, []string{refusedURL(t)}, []string{backup.URL})
	requests, failovers := backupMetric("requests"), backupMetric("failovers")
	ops := renderOnce(t, client)
	if ops["drawing.failover"] != 1 || ops["drawing.backup_used"] != 1 || ops["drawing.http"] != 2 || backup.hits.Load() != 1 {
		t.Fatalf("trace ops = %v, backup hits = %d", ops, backup.hits.Load())
	}
	if client.health.healthy("primary-1") {
		t.Fatal("refusing primary not marked down")
	}
	if backupMetric("requests")-requests != 1 || backupMetric("failovers")-failovers != 1 {
		t.Fatalf("metrics requests +%d failovers +%d", backupMetric("requests")-requests, backupMetric("failovers")-failovers)
	}
}

// Any HTTP answer, 5xx included, is not a failover: the primary may have
// processed the request. The backup is not tried.
func TestPrimaryServerErrorDoesNotFailOverToTheBackup(t *testing.T) {
	failing := newCountingServer(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	})
	backup := okServer(t)
	client := backupClient(t, []string{failing.URL}, []string{backup.URL})
	if _, err := client.WithContext(t.Context()).postPrepared("/render", map[string]any{}); err == nil {
		t.Fatal("5xx answered as success")
	}
	if backup.hits.Load() != 0 || !client.health.healthy("primary-1") {
		t.Fatalf("backup hits = %d, primary healthy = %v", backup.hits.Load(), client.health.healthy("primary-1"))
	}
}

// While every primary cools down the backup takes the traffic; once a
// primary's cooldown ends, traffic returns to it.
func TestBackupServesUntilAPrimaryRecovers(t *testing.T) {
	primary, backup := okServer(t), okServer(t)
	client := backupClient(t, []string{primary.URL}, []string{backup.URL})
	now := time.Unix(1_700_000_000, 0)
	client.health.now = func() time.Time { return now }
	client.health.markDown("primary-1")

	for range 3 {
		if ops := renderOnce(t, client); ops["drawing.backup_used"] != 1 || ops["drawing.failover"] != 0 {
			t.Fatalf("during cooldown: trace ops = %v", ops)
		}
	}
	if backup.hits.Load() != 3 || primary.hits.Load() != 0 {
		t.Fatalf("during cooldown: primary %d backup %d", primary.hits.Load(), backup.hits.Load())
	}

	now = now.Add(drawingNodeCooldown)
	for range 3 {
		if ops := renderOnce(t, client); ops["drawing.backup_used"] != 0 {
			t.Fatalf("after recovery: trace ops = %v", ops)
		}
	}
	if primary.hits.Load() != 3 || backup.hits.Load() != 3 {
		t.Fatalf("after recovery: primary %d backup %d", primary.hits.Load(), backup.hits.Load())
	}
}

// When the backup is cooling down too, a cooling primary is tried before it.
func TestEverythingCoolingDownPrefersAPrimary(t *testing.T) {
	primary, backup := okServer(t), okServer(t)
	client := backupClient(t, []string{primary.URL}, []string{backup.URL})
	client.health.markDown("primary-1")
	client.health.markDown("backup-1")
	if ops := renderOnce(t, client); ops["drawing.backup_used"] != 0 || primary.hits.Load() != 1 {
		t.Fatalf("trace ops = %v, primary hits = %d", ops, primary.hits.Load())
	}
	if !client.health.healthy("primary-1") {
		t.Fatal("answering primary stayed down")
	}
}

// A refused backup still fails over to a cooling primary, so the backup's own
// failure never fails a render a primary could serve.
func TestRefusedBackupFailsOverToACoolingPrimary(t *testing.T) {
	primary := okServer(t)
	client := backupClient(t, []string{primary.URL}, []string{refusedURL(t)})
	client.health.markDown("primary-1")
	if ops := renderOnce(t, client); ops["drawing.failover"] != 1 || ops["drawing.backup_used"] != 1 || primary.hits.Load() != 1 {
		t.Fatalf("trace ops = %v, primary hits = %d", ops, primary.hits.Load())
	}
}

func TestAllBackupTargetsActAsPrimaries(t *testing.T) {
	targets := []upstream.TargetConfig{{Name: "a", BaseURL: "http://a", Backup: true}, {Name: "b", BaseURL: "http://b", Backup: true}}
	for _, target := range resolveDrawingTargets("", targets) {
		if target.Backup {
			t.Fatalf("target %s kept backup without any primary", target.Name)
		}
	}
	if !targets[0].Backup {
		t.Fatal("caller's targets were modified")
	}
	mixed := resolveDrawingTargets("", []upstream.TargetConfig{{Name: "a", BaseURL: "http://a"}, {Name: "b", BaseURL: "http://b", Backup: true}})
	if mixed[0].Backup || !mixed[1].Backup {
		t.Fatalf("mixed targets = %+v", mixed)
	}

	server := okServer(t)
	client := backupClient(t, nil, []string{server.URL})
	if ops := renderOnce(t, client); ops["drawing.backup_used"] != 0 || server.hits.Load() != 1 {
		t.Fatalf("trace ops = %v", ops)
	}
}

func versionHeaders(t *testing.T, s *versionSnapshot, base string) (http.Header, *renderDirective, map[string]int) {
	t.Helper()
	ctx, trace := commandtrace.WithNewTrace(attachVersions(t.Context(), s))
	request := resty.New().R()
	directive := &renderDirective{Store: true}
	(&HarukiDrawingClient{}).applyVersionHeaders(ctx, base, request, directive)
	return request.Header, directive, traceOps(trace)
}

// Backups are probed and their epoch is sent to them, but the key and its
// readiness come from the primaries alone; a backup's render is stored only
// when it runs one of the primaries' epochs.
func TestBackupRendererEpochIsNotFoldedIntoTheKey(t *testing.T) {
	primaryEpoch, otherEpoch := strings.Repeat("a", 64), strings.Repeat("b", 64)
	targets := []upstream.TargetConfig{{BaseURL: "http://primary"}, {BaseURL: "http://backup", Backup: true}}
	v := versionFixture(targets, map[string]string{"http://primary": primaryEpoch})
	down := v.snapshot(nil)
	if !down.ready {
		t.Fatal("a backup with no known epoch turned caching off")
	}
	primaryOnly := versionFixture(targets[:1], map[string]string{"http://primary": primaryEpoch}).snapshot(nil)
	if down.renderer != primaryOnly.renderer {
		t.Fatal("the backup changed the renderer key")
	}
	headers, directive, ops := versionHeaders(t, down, "http://backup")
	if headers.Get(headerCacheStore) != "0" || directive.Store || ops["drawing.backup_uncacheable"] != 1 || headers.Get("X-Haruki-Renderer-Epoch") != "" {
		t.Fatalf("unknown-epoch backup: headers %v store %v ops %v", headers, directive.Store, ops)
	}

	v.current.Load().epochs["http://backup"] = otherEpoch
	v.current.Load().checked["http://backup"] = time.Now()
	other := v.snapshot(nil)
	if other.renderer != primaryOnly.renderer {
		t.Fatal("a backup epoch churned the key")
	}
	uncacheable := backupMetric("uncacheable")
	headers, directive, _ = versionHeaders(t, other, "http://backup/")
	if headers.Get(headerCacheStore) != "0" || directive.Store || headers.Get("X-Haruki-Renderer-Epoch") != otherEpoch {
		t.Fatalf("other-epoch backup: headers %v store %v", headers, directive.Store)
	}
	if backupMetric("uncacheable")-uncacheable != 1 {
		t.Fatal("uncacheable backup render not counted")
	}

	v.current.Load().epochs["http://backup"] = primaryEpoch
	same := v.snapshot(nil)
	headers, directive, ops = versionHeaders(t, same, "http://backup")
	if headers.Get(headerCacheStore) != "" || !directive.Store || ops["drawing.backup_uncacheable"] != 0 || headers.Get("X-Haruki-Renderer-Epoch") != primaryEpoch {
		t.Fatalf("same-epoch backup: headers %v store %v ops %v", headers, directive.Store, ops)
	}
	headers, directive, _ = versionHeaders(t, same, "http://primary")
	if headers.Get(headerCacheStore) != "" || !directive.Store {
		t.Fatalf("primary: headers %v store %v", headers, directive.Store)
	}

	// A stale primary still turns caching off, whatever the backup runs.
	delete(v.current.Load().epochs, "http://primary")
	if v.snapshot(nil).ready {
		t.Fatal("unknown primary identity must bypass caches")
	}
}

// Without a directive Drawing answers with plain bytes and no no-store signal,
// so the client itself keeps a mismatched backup's image out of the caches.
func TestBackupRenderWithoutDirectiveIsNotStoredUnlessEpochMatches(t *testing.T) {
	primaryEpoch := strings.Repeat("a", 64)
	for name, tc := range map[string]struct {
		backupEpoch string
		noStore     bool
	}{
		"unknown epoch": {"", true},
		"other epoch":   {strings.Repeat("b", 64), true},
		"same epoch":    {primaryEpoch, false},
	} {
		t.Run(name, func(t *testing.T) {
			primaryURL, backup := refusedURL(t), okServer(t)
			client := backupClient(t, []string{primaryURL}, []string{backup.URL})
			targets := []upstream.TargetConfig{{BaseURL: primaryURL}, {BaseURL: backup.URL, Backup: true}}
			epochs := map[string]string{primaryURL: primaryEpoch}
			if tc.backupEpoch != "" {
				epochs[backup.URL] = tc.backupEpoch
			}
			snapshot := versionFixture(targets, epochs).snapshot(nil)
			if !snapshot.ready {
				t.Fatal("snapshot not ready")
			}
			ctx, trace := commandtrace.WithNewTrace(withResponseCacheability(attachVersions(t.Context(), snapshot)))
			if _, err := client.WithContext(ctx).postPrepared("/render", map[string]any{}); err != nil {
				t.Fatal(err)
			}
			ops := traceOps(trace)
			if backup.hits.Load() != 1 || ops["drawing.backup_used"] != 1 {
				t.Fatalf("backup hits %d ops %v", backup.hits.Load(), ops)
			}
			if got := renderNoStore(ctx); got != tc.noStore {
				t.Fatalf("no-store = %v, want %v", got, tc.noStore)
			}
			if want := map[bool]int{true: 1, false: 0}[tc.noStore]; ops["drawing.backup_uncacheable"] != want {
				t.Fatalf("backup_uncacheable = %d, want %d", ops["drawing.backup_uncacheable"], want)
			}
		})
	}
}

// A primary never marks its render no-store on this path.
func TestPrimaryRenderWithoutDirectiveStaysCacheable(t *testing.T) {
	primary := okServer(t)
	client := backupClient(t, []string{primary.URL}, nil)
	snapshot := versionFixture([]upstream.TargetConfig{{BaseURL: primary.URL}}, map[string]string{primary.URL: strings.Repeat("a", 64)}).snapshot(nil)
	ctx := withResponseCacheability(attachVersions(t.Context(), snapshot))
	if _, err := client.WithContext(ctx).postPrepared("/render", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if renderNoStore(ctx) {
		t.Fatal("primary render marked no-store")
	}
}

// A placeholder render by a backup outside the key is not kept even in the
// short-lived placeholder cache; a primary's placeholder still is.
func TestForeignBackupRenderSkipsThePlaceholderCache(t *testing.T) {
	cache := newLocalRenderCache(time.Hour)
	cache.placeholderTTL = time.Minute
	foreign := withResponseCacheability(t.Context())
	recordBackupUncacheable(foreign)
	cache.setPlaceholder(foreign, "backup", []byte("x"), time.Hour, false)
	if _, ok := cache.get("backup"); ok {
		t.Fatal("foreign backup placeholder was cached")
	}
	own := withResponseCacheability(t.Context())
	markRenderNoStore(own)
	cache.setPlaceholder(own, "primary", []byte("x"), time.Hour, false)
	if _, ok := cache.get("primary"); !ok {
		t.Fatal("primary placeholder was not cached")
	}
}

// A cooldown that ends between two tier scans must not leave the target in
// neither tier: the cooling tiers lease it whatever its health by then.
func TestCooldownEndingBetweenTiersStillLeasesTheTarget(t *testing.T) {
	primary := okServer(t)
	client := backupClient(t, []string{primary.URL}, nil)
	start := time.Now()
	calls := 0
	client.health.now = func() time.Time {
		calls++
		if calls <= 2 { // markDown, then the healthy tier's check
			return start
		}
		return start.Add(time.Hour)
	}
	client.health.markDown("primary-1")
	lease, err := client.acquireTarget(t.Context(), nil)
	if err != nil {
		t.Fatalf("acquireTarget: %v", err)
	}
	lease.Release()
}
