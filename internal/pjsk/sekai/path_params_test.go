package sekai

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"haruki-cloud/config"
	"haruki-cloud/internal/core/upstreamerr"
)

// injectionServers are server values a request could carry to steer an
// upstream URL; none of them is a game region.
var injectionServers = []string{"jp/../x", "jp?x=1", "jp#", "xx", "", "jp/", "%2e%2e", "jp%2F.."}

// pathRecorder is an upstream that records the escaped path and raw query of
// every request it receives.
type pathRecorder struct {
	mu       sync.Mutex
	requests []recordedRequest
}

type recordedRequest struct {
	path  string
	query string
}

func newPathRecorder(t *testing.T, body string) (*pathRecorder, *httptest.Server) {
	t.Helper()
	rec := &pathRecorder{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.mu.Lock()
		rec.requests = append(rec.requests, recordedRequest{path: r.URL.EscapedPath(), query: r.URL.RawQuery})
		rec.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return rec, server
}

func (r *pathRecorder) snapshot() []recordedRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]recordedRequest(nil), r.requests...)
}

func assertInvalidPathParam(t *testing.T, label string, err error, service upstreamerr.Service) {
	t.Helper()
	if !errors.Is(err, ErrInvalidPathParam) {
		t.Errorf("%s: error = %v, want ErrInvalidPathParam", label, err)
		return
	}
	class, ok := upstreamerr.Classify(err)
	if !ok || class.Service != service || class.Kind != upstreamerr.KindRejected {
		t.Errorf("%s: Classify = %+v (ok %v), want %s/%s", label, class, ok, service, upstreamerr.KindRejected)
	}
}

func TestSekaiAPIRefusesInvalidServerBeforeSending(t *testing.T) {
	rec, server := newPathRecorder(t, `{}`)
	client := NewSekaiAPIClient(&config.SekaiAPIConfig{BaseURL: server.URL})
	client.http.SetRetryCount(0)
	for _, bad := range injectionServers {
		calls := map[string]func() error{
			"profile":     func() error { _, err := client.GetUserProfile(bad, "1001"); return err },
			"system":      func() error { _, err := client.GetSystem(bad); return err },
			"information": func() error { _, err := client.GetInformation(bad); return err },
			"photo":       func() error { _, err := client.GetMySekaiImage(bad, "1/2"); return err },
			"housing list": func() error {
				_, err := client.GetMySekaiHousingCompetitionList(bad, 1, false)
				return err
			},
			"housing entry": func() error {
				_, err := client.EnterMySekaiHousingCompetitionEntry(bad, 1, 2, 3, false)
				return err
			},
			"housing top": func() error {
				_, err := client.GetMySekaiHousingCompetitionBackNumberTopList(bad)
				return err
			},
			"housing back": func() error {
				_, err := client.GetMySekaiHousingCompetitionBackNumberList(bad, 1)
				return err
			},
			"housing thumb": func() error { _, err := client.GetMySekaiHousingThumbnail(bad, "a/b"); return err },
			"card thumb":    func() error { _, err := client.GetCustomProfileCardThumbnail(bad, "a/b"); return err },
			"score search": func() error {
				_, err := client.GetCustomMusicScorePublished(bad, "abc")
				return err
			},
			"score": func() error { _, err := client.GetCustomMusicScore(bad, "a/b"); return err },
		}
		for name, call := range calls {
			assertInvalidPathParam(t, name+" "+bad, call(), upstreamerr.ServiceGameData)
		}
	}
	if got := rec.snapshot(); len(got) != 0 {
		t.Fatalf("invalid servers reached the upstream: %+v", got)
	}
}

func TestSekaiAPIProfileRefusesNonNumericUserID(t *testing.T) {
	rec, server := newPathRecorder(t, `{}`)
	client := NewSekaiAPIClient(&config.SekaiAPIConfig{BaseURL: server.URL})
	client.http.SetRetryCount(0)
	for _, bad := range []string{"", "1/../2", "1?x=1", "1#", "abc", "-1", "1 2", "123456789012345678901"} {
		if _, err := client.GetUserProfile("jp", bad); !errors.Is(err, ErrUserNotFound) {
			t.Errorf("GetUserProfile(jp, %q) error = %v, want ErrUserNotFound", bad, err)
		}
	}
	if got := rec.snapshot(); len(got) != 0 {
		t.Fatalf("invalid user ids reached the upstream: %+v", got)
	}

	if _, err := client.GetUserProfile(" JP ", " 1001 "); err != nil {
		t.Fatalf("GetUserProfile(valid) error = %v", err)
	}
	got := rec.snapshot()
	if len(got) != 1 || got[0].path != "/api/jp/1001/profile" || got[0].query != "" {
		t.Fatalf("profile request = %+v, want /api/jp/1001/profile", got)
	}
}

func TestSekaiAPIImagePathsStayUnderTheirPrefix(t *testing.T) {
	rec, server := newPathRecorder(t, `{}`)
	client := NewSekaiAPIClient(&config.SekaiAPIConfig{BaseURL: server.URL})
	client.http.SetRetryCount(0)
	for _, bad := range []string{"", "/", "../../api/jp/1/profile", "a/../b", "a/./b", "a//b", "a/"} {
		if _, err := client.GetMySekaiImage("jp", bad); !errors.Is(err, ErrInvalidPathParam) {
			t.Errorf("GetMySekaiImage(jp, %q) error = %v, want ErrInvalidPathParam", bad, err)
		}
		if _, err := client.GetCustomProfileCardThumbnail("jp", bad); !errors.Is(err, ErrInvalidPathParam) {
			t.Errorf("GetCustomProfileCardThumbnail(jp, %q) error = %v, want ErrInvalidPathParam", bad, err)
		}
		if _, err := client.GetMySekaiHousingThumbnail("jp", bad); !errors.Is(err, ErrInvalidPathParam) {
			t.Errorf("GetMySekaiHousingThumbnail(jp, %q) error = %v, want ErrInvalidPathParam", bad, err)
		}
		if _, err := client.GetCustomMusicScore("jp", bad); !errors.Is(err, ErrInvalidPathParam) {
			t.Errorf("GetCustomMusicScore(jp, %q) error = %v, want ErrInvalidPathParam", bad, err)
		}
	}
	if got := rec.snapshot(); len(got) != 0 {
		t.Fatalf("invalid image paths reached the upstream: %+v", got)
	}

	if _, err := client.GetMySekaiImage("jp", "12345/a?b=1#c"); err != nil {
		t.Fatalf("GetMySekaiImage(escaped) error = %v", err)
	}
	got := rec.snapshot()
	if len(got) != 1 || got[0].path != "/image/jp/mysekai/12345/a%3Fb=1%23c" || got[0].query != "" {
		t.Fatalf("photo request = %+v, want the query and fragment characters escaped into the path", got)
	}
}

func TestTrackerRefusesInvalidServerBeforeSending(t *testing.T) {
	rec, server := newPathRecorder(t, `{}`)
	client := NewTrackerClient(&config.TrackerConfig{BaseURL: server.URL})
	for _, bad := range injectionServers {
		calls := map[string]func() error{
			"status": func() error { _, err := client.GetEventStatus(bad, 1); return err },
			"query": func() error {
				_, err := client.GetCloudSKQuery(bad, 1, nil, []int{1}, nil, false, false, 0)
				return err
			},
			"profiles":   func() error { _, err := client.GetCloudSKRankProfiles(bad, 1, nil, []int{1}); return err },
			"check-room": func() error { _, err := client.GetCloudSKCheckRoom(bad, 1, nil, []int{1}, nil, false, 0); return err },
			"line":       func() error { _, err := client.GetCloudSKLine(bad, 1, nil, []int{1}, nil, false, 0); return err },
			"speed":      func() error { _, err := client.GetCloudSKSpeed(bad, 1, nil, []int{1}, 0, 0, false); return err },
			"trace":      func() error { _, err := client.GetCloudSKTrace(bad, 1, nil, "rank", "1", 0); return err },
		}
		for name, call := range calls {
			assertInvalidPathParam(t, name+" "+bad, call(), upstreamerr.ServiceRanking)
		}
	}
	if got := rec.snapshot(); len(got) != 0 {
		t.Fatalf("invalid servers reached the tracker: %+v", got)
	}

	if _, err := client.GetEventStatus("TW", 42); err != nil {
		t.Fatalf("GetEventStatus(valid) error = %v", err)
	}
	got := rec.snapshot()
	if len(got) != 1 || got[0].path != "/api/v2/cloud/events/tw/42/leaderboards/total/sk/status" {
		t.Fatalf("tracker request = %+v", got)
	}
}

func TestToolboxRefusesInvalidPathParamsBeforeSending(t *testing.T) {
	rec, server := newPathRecorder(t, `{"event_id":"e"}`)
	client := NewToolboxClient(&config.ToolboxConfig{BaseURL: server.URL})
	client.http.SetRetryCount(0)
	ctx := context.Background()
	for _, bad := range injectionServers {
		_, err := client.GetSuiteDataContext(t.Context(), bad, 1001, "qq", "1")
		assertInvalidPathParam(t, "suite "+bad, err, upstreamerr.ServiceToolbox)
		_, err = client.GetPrivateDataValueContext(ctx, bad, ToolboxDataTypeMySekai, 1001, "qq", "1", "upload_time")
		assertInvalidPathParam(t, "value "+bad, err, upstreamerr.ServiceToolbox)
	}
	_, err := client.GetSuiteDataContext(t.Context(), "jp", 0, "qq", "1")
	assertInvalidPathParam(t, "suite user 0", err, upstreamerr.ServiceToolbox)

	for _, bad := range []string{"", "1/../x", "1?x=1", "1#", "e1/ack", "..", "a b", "é"} {
		_, err := client.GetMysekaiBirthdayEvent(ctx, MysekaiBirthdayEventLookupRequest{EventID: bad, SubscriptionID: "7"})
		assertInvalidPathParam(t, "event "+bad, err, upstreamerr.ServiceToolbox)
		err = client.AckMysekaiBirthdayEvent(ctx, MysekaiBirthdayEventLookupRequest{EventID: bad, SubscriptionID: "7"})
		assertInvalidPathParam(t, "ack "+bad, err, upstreamerr.ServiceToolbox)
	}
	for _, bad := range []string{"", "7/../x", "7?x=1", "7#", "x", "-7"} {
		err := client.UpsertMysekaiBirthdayMonitor(ctx, MysekaiBirthdayMonitorUpsertRequest{SubscriptionID: bad})
		assertInvalidPathParam(t, "upsert "+bad, err, upstreamerr.ServiceToolbox)
		err = client.DeleteMysekaiBirthdayMonitor(ctx, bad, "v1")
		assertInvalidPathParam(t, "delete "+bad, err, upstreamerr.ServiceToolbox)
	}
	if got := rec.snapshot(); len(got) != 0 {
		t.Fatalf("invalid path params reached the toolbox: %+v", got)
	}

	// Toolbox event ids are opaque base36 tokens joined by '-'.
	if _, err := client.GetMysekaiBirthdayEvent(ctx, MysekaiBirthdayEventLookupRequest{EventID: "m1x2y3-4z5_A", SubscriptionID: "7"}); err != nil {
		t.Fatalf("GetMysekaiBirthdayEvent(valid) error = %v", err)
	}
	if err := client.DeleteMysekaiBirthdayMonitor(ctx, " 7 ", "v1"); err != nil {
		t.Fatalf("DeleteMysekaiBirthdayMonitor(valid) error = %v", err)
	}
	got := rec.snapshot()
	if len(got) != 2 ||
		got[0].path != "/internal/mysekai-birthday-events/m1x2y3-4z5_A" ||
		got[1].path != "/internal/mysekai-birthday-monitors/7" {
		t.Fatalf("toolbox requests = %+v", got)
	}
}

func TestSubPathSegmentsEscapesEachSegment(t *testing.T) {
	got, err := subPathSegments(upstreamerr.ServiceGameData, "p", "//a b/c;d/%2e%2e")
	if err != nil {
		t.Fatalf("subPathSegments error = %v", err)
	}
	if want := "a%20b/c%3Bd/%252e%252e"; got != want {
		t.Fatalf("subPathSegments = %q, want %q", got, want)
	}
}
