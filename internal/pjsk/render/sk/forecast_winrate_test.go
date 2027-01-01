package sk

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/masterdata"
	"haruki-cloud/utils/usererror"
)

type winRateEventSource struct {
	*testEventSource
	teams []masterdata.CheerfulTeam
}

func (s *winRateEventSource) GetCheerfulTeams(int) ([]masterdata.CheerfulTeam, error) {
	return s.teams, nil
}

func winRateFixture(now int64) *winRateEventSource {
	return &winRateEventSource{
		testEventSource: &testEventSource{region: renderregion.JP, events: []*masterdata.Event{{
			ID: 232, EventType: "cheerful_carnival", Name: "New Year", AssetBundleName: "newyear",
			StartAt: now - 3600000, AggregateAt: now + 3600000,
		}}},
		teams: []masterdata.CheerfulTeam{
			{ID: 85, EventID: 232, Name: "Shrine", AssetBundleName: "shrine"},
			{ID: 86, EventID: 232, Name: "Sunrise", AssetBundleName: "sunrise"},
		},
	}
}

func TestWinRateFetchAndValidation(t *testing.T) {
	now := time.Now().UnixMilli()
	const good = `{"eventId":232,"teams":[86,85],"timestamp":%d,"predictRates":{"85":0.45,"86":0.55},"status":{"85":"none","86":"recruite"}}`
	for _, tc := range []struct{ name, from, to string }{
		{"ok", "", ""}, {"wrong event", "232", "231"}, {"duplicate team", "86,85", "85,85"},
		{"missing rate", `,"86":0.55`, ""}, {"null rate", "0.45", "null"}, {"out of range", "0.55", "1.1"},
		{"wrong total", "0.45", "0.25"}, {"old timestamp", "%d", "1"}, {"malformed", "{", "!"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := strings.Replace(good, tc.from, tc.to, 1)
			body = strings.Replace(body, "%d", fmt.Sprint(now), 1)
			var calls atomic.Int32
			proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.URL.String() != "http://mirror.invalid/cheerful_predict.json" {
					t.Errorf("unexpected forecast URL %s", r.URL)
				}
				_, _ = w.Write([]byte(body))
			}))
			defer proxy.Close()
			c := NewControllerWithConfig(nil, ForecastConfig{ProxyURL: proxy.URL, Sources: ForecastSourceURLs{ThirtyThreeKitCheerful: "http://mirror.invalid/cheerful_predict.json"}})
			c.RegisterEventSource(winRateFixture(now))
			for range 2 {
				req, err := c.WithContext(t.Context()).BuildWinRateRequest(drawing.WinRateRequest{})
				if tc.name != "ok" {
					if req != nil || usererror.CodeOf(err) != usererror.CodeUnavailable {
						t.Fatalf("req=%+v err=%v", req, err)
					}
					continue
				}
				if err != nil || req.EventID != 232 || req.Region != "jp" || req.EventName != "New Year" || req.UpdatedAt != now || len(req.TeamInfo) != 2 || req.BannerImgPath == nil {
					t.Fatalf("req=%+v err=%v", req, err)
				}
				a, b := req.TeamInfo[0], req.TeamInfo[1]
				if a.TeamName != "Shrine" || a.WinRate != 0.45 || a.IsRecruiting || b.TeamID != 86 || b.WinRate != 0.55 || !b.IsRecruiting || b.TeamIconPath == nil || !strings.HasSuffix(*b.TeamIconPath, "/event/newyear/team_image/sunrise.png") {
					t.Fatalf("teams=%+v", req.TeamInfo)
				}
			}
			want := int32(2)
			if tc.name == "ok" {
				want = 1
			}
			if calls.Load() != want {
				t.Fatalf("calls=%d want=%d", calls.Load(), want)
			}
		})
	}
}

func TestWinRateRejectsInactiveOrUnsupportedQueries(t *testing.T) {
	now := time.Now().UnixMilli()
	source := winRateFixture(now)
	c := NewController(nil)
	c.RegisterEventSource(source)
	event := source.events[0]
	for _, tc := range []struct {
		kind       string
		start, end int64
	}{
		{"marathon", now - 60000, now + 60000},
		{"cheerful_carnival", now + 60000, now + 120000},
		{"cheerful_carnival", now - 120000, now - 60000},
	} {
		event.EventType, event.StartAt, event.AggregateAt = tc.kind, tc.start, tc.end
		if _, err := c.BuildWinRateRequest(drawing.WinRateRequest{}); usererror.CodeOf(err) != usererror.CodeNotFound {
			t.Fatalf("%+v: %v", tc, err)
		}
	}
	if _, err := c.BuildWinRateRequest(drawing.WinRateRequest{Region: "cn"}); err == nil {
		t.Fatal("accepted CN")
	}
	if _, err := c.BuildWinRateRequest(drawing.WinRateRequest{TeamInfo: []drawing.TeamInfo{{TeamID: 85}}}); err == nil {
		t.Fatal("accepted a single team")
	}
}

func TestWinRateSharedRefreshAndEventRollover(t *testing.T) {
	now := time.Now().UnixMilli()
	source := winRateFixture(now)
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := calls.Add(1)
		if n == 1 {
			close(started)
			<-release
		}
		_, _ = fmt.Fprintf(w, `{"eventId":%d,"teams":[85,86],"timestamp":%d,"predictRates":{"85":0,"86":1}}`, 231+n, now)
	}))
	defer server.Close()
	p := NewRemoteForecastProviderWithConfig(ForecastConfig{Sources: ForecastSourceURLs{ThirtyThreeKitCheerful: server.URL}})
	event := source.events[0]
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	finished := make(chan error, 1)
	go func() { _, err := p.fetchWinRate(ctx, event); finished <- err }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("forecast request did not start")
	}
	cancel()
	err := <-finished
	close(release)
	if err != context.Canceled {
		t.Fatalf("canceled waiter returned %v", err)
	}
	f, err := p.fetchWinRate(t.Context(), event)
	if err != nil || f.EventID != 232 || calls.Load() != 1 {
		t.Fatalf("shared forecast=%+v err=%v calls=%d", f, err, calls.Load())
	}
	next := *event
	next.ID++
	f, err = p.fetchWinRate(t.Context(), &next)
	if err != nil || f.EventID != 233 || calls.Load() != 2 {
		t.Fatalf("next forecast=%+v err=%v calls=%d", f, err, calls.Load())
	}
}
