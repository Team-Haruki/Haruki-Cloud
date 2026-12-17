package groupguard

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"haruki-cloud/config"
	json "haruki-cloud/internal/jsonutil"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
)

func newTestHandler(t *testing.T, handler http.Handler) *Handler {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return &Handler{toolbox: sekaiapi.NewToolboxClient(&config.ToolboxConfig{BaseURL: server.URL})}
}

func TestLookupBindingsBoundsConcurrency(t *testing.T) {
	var inFlight, peak, calls atomic.Int32
	handler := newTestHandler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		current := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			observed := peak.Load()
			if current <= observed || peak.CompareAndSwap(observed, current) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		_ = json.NewEncoder(w).Encode([]map[string]string{
			{"server": "jp", "gameUserId": r.URL.Query().Get("platform_user_id")},
		})
	}))

	ids := make([]string, 40)
	for i := range ids {
		ids[i] = strconv.Itoa(i + 1)
	}
	results, err := handler.lookupBindings(t.Context(), "qq", ids)
	if err != nil {
		t.Fatalf("lookupBindings() error = %v", err)
	}
	if len(results) != len(ids) || calls.Load() != int32(len(ids)) {
		t.Fatalf("results=%d calls=%d, want %d", len(results), calls.Load(), len(ids))
	}
	for _, id := range ids {
		item := results[id]
		if !item.Bound || len(item.Bindings) != 1 || item.Bindings[0].GameUserID != id {
			t.Fatalf("result for %s mismatched: %+v", id, item)
		}
	}
	if got := peak.Load(); got > maxBindingCheckBatchConcurrency {
		t.Fatalf("peak in-flight lookups = %d, limit %d", got, maxBindingCheckBatchConcurrency)
	}
	if got := peak.Load(); got < 2 {
		t.Fatalf("expected concurrent lookups, peak in-flight = %d", got)
	}
}

func TestLookupBindingsStopsWhenRequestContextEnds(t *testing.T) {
	var calls atomic.Int32
	handler := newTestHandler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		<-r.Context().Done()
	}))

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	ids := make([]string, maxBindingCheckBatchPlatformUserIDs)
	for i := range ids {
		ids[i] = strconv.Itoa(i + 1)
	}
	started := time.Now()
	_, err := handler.lookupBindings(ctx, "qq", ids)
	if err == nil {
		t.Fatal("expected lookupBindings to fail once the request context ends")
	}
	if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
		t.Fatalf("expected a context error, got %v", err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("lookupBindings ignored cancellation, took %s", elapsed)
	}
	if got := calls.Load(); got > maxBindingCheckBatchConcurrency {
		t.Fatalf("toolbox calls after cancellation = %d, want at most %d", got, maxBindingCheckBatchConcurrency)
	}
}

func TestLookupBindingsReturnsFirstFailure(t *testing.T) {
	handler := newTestHandler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("platform_user_id") == "bad" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"message":"bad"}`))
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]string{})
	}))

	_, err := handler.lookupBindings(t.Context(), "qq", []string{"1", "bad", "2"})
	var toolboxErr *sekaiapi.ToolboxAPIError
	if !errors.As(err, &toolboxErr) {
		t.Fatalf("expected toolbox API error, got %v", err)
	}
}

func TestUniquePlatformUserIDsTrimsAndDeduplicates(t *testing.T) {
	got := uniquePlatformUserIDs([]string{" 1 ", "", "2", "1", "  ", "3", "2"})
	want := []string{"1", "2", "3"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}
