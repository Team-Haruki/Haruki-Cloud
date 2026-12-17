package sekai

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"haruki-cloud/internal/observability/commandtrace"
)

func TestProfileCacheMissReportsStaleAvailability(t *testing.T) {
	client, hits := newProfileCacheTestClient(t, profileOK)
	cache := NewProfileCache(ProfileCacheConfig{TTL: time.Minute})
	clock := time.Now()
	cache.now = func() time.Time { return clock }

	lookup := func() *commandtrace.Trace {
		t.Helper()
		ctx, trace := commandtrace.WithNewTrace(context.Background())
		resp, err := cache.GetUserProfile(ctx, client, "jp", "1001")
		if err != nil || resp.User.Name != "fresh" {
			t.Fatalf("lookup = %+v, %v", resp, err)
		}
		return trace
	}
	staleOps := func(trace *commandtrace.Trace) map[string]int {
		found := map[string]int{}
		for _, op := range trace.Snapshot().Operations {
			if strings.HasPrefix(op.Name, "sekai.profile_stale_available.") {
				found[op.Name] = op.Count
			}
		}
		return found
	}

	if got := staleOps(lookup()); len(got) != 0 {
		t.Fatalf("first miss reported stale %v", got)
	}
	clock = clock.Add(30 * time.Second)
	if got := staleOps(lookup()); len(got) != 0 {
		t.Fatalf("fresh hit reported stale %v", got)
	}
	clock = clock.Add(10 * time.Minute) // expired; last fetch 10.5 minutes ago
	if got := staleOps(lookup()); got["sekai.profile_stale_available.lt30m"] != 1 || len(got) != 1 {
		t.Fatalf("expired miss stale ops = %v, want lt30m", got)
	}
	clock = clock.Add(7 * time.Hour) // refetched above; now 7 h old
	if got := staleOps(lookup()); len(got) != 0 {
		t.Fatalf("miss past the shadow age reported stale %v", got)
	}
	if hits.Load() != 3 {
		t.Fatalf("upstream calls = %d, want 3 (the shadow must not serve anything)", hits.Load())
	}
}

func TestProfileStaleOperationBuckets(t *testing.T) {
	for age, want := range map[time.Duration]string{
		0:                            "sekai.profile_stale_available.lt5m",
		4 * time.Minute:              "sekai.profile_stale_available.lt5m",
		5 * time.Minute:              "sekai.profile_stale_available.lt30m",
		59 * time.Minute:             "sekai.profile_stale_available.lt1h",
		5*time.Hour + 59*time.Minute: "sekai.profile_stale_available.lt6h",
	} {
		if got := profileStaleOperation(age); got != want {
			t.Errorf("profileStaleOperation(%v) = %s, want %s", age, got, want)
		}
	}
}

func TestProfileStaleShadowIsBounded(t *testing.T) {
	shadow := newProfileStaleShadow()
	now := time.Now()
	for i := range profileStaleShadowMaxKeys + 10 {
		shadow.record(fmt.Sprintf("jp:%d", i), now)
	}
	if len(shadow.entries) != profileStaleShadowMaxKeys || shadow.order.Len() != profileStaleShadowMaxKeys {
		t.Fatalf("shadow size = %d/%d, want %d", len(shadow.entries), shadow.order.Len(), profileStaleShadowMaxKeys)
	}
	if _, ok := shadow.age("jp:0", now); ok {
		t.Fatal("oldest key should have been evicted")
	}
	if _, ok := shadow.age(fmt.Sprintf("jp:%d", profileStaleShadowMaxKeys+9), now); !ok {
		t.Fatal("newest key missing")
	}
	shadow.record("jp:old", now.Add(-profileStaleShadowMaxAge))
	if _, ok := shadow.age("jp:old", now); ok {
		t.Fatal("key at the max age must not be reported")
	}
	if _, ok := shadow.entries["jp:old"]; ok {
		t.Fatal("expired key must be dropped on lookup")
	}
	var nilShadow *profileStaleShadow
	nilShadow.record("k", now)
	if _, ok := nilShadow.age("k", now); ok {
		t.Fatal("nil shadow reported an age")
	}
}
