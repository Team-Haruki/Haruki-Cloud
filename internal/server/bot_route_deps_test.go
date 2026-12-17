package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	botPJSK "haruki-cloud/api/bot/pjsk"
	harukiConfig "haruki-cloud/config"
	pjskdb "haruki-cloud/database/pjsk"
	pjskenttest "haruki-cloud/database/pjsk/enttest"
	usersenttest "haruki-cloud/database/users/enttest"
	"haruki-cloud/internal/cluster"
	"haruki-cloud/internal/identity"
	"haruki-cloud/internal/pjsk/accountdata"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	"haruki-cloud/internal/pjsk/render/costume"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/internal/pjsk/subscription"
)

// A disabled render runtime registers no bot routes: the deps are zero.
func TestNewBotRouteDepsWithoutRenderRuntime(t *testing.T) {
	deps := newBotRouteDeps(nil)
	if deps.Commands != nil || deps.OwnerBans != nil || deps.Birthday.Subscriptions != nil || deps.Birthday.Events != nil {
		t.Fatalf("deps for a nil render runtime = %+v, want zero", deps)
	}
}

// Without a ban checker the owner guard stays off: OwnerBans is an untyped
// nil interface, not a typed-nil *BanService.
func TestNewBotRouteDepsLeavesOwnerGuardOffWithoutBanChecker(t *testing.T) {
	deps := newBotRouteDeps(&renderapp.App{})
	if deps.Commands == nil {
		t.Fatal("deps.Commands is nil for a configured render runtime")
	}
	if deps.OwnerBans != nil {
		t.Fatalf("deps.OwnerBans = %#v, want an untyped nil", deps.OwnerBans)
	}
	if deps.Birthday.Subscriptions == nil || deps.Birthday.Events == nil {
		t.Fatalf("birthday services = %+v, want both built", deps.Birthday)
	}
	if deps.Birthday.Subscriptions == deps.Birthday.Events {
		t.Fatal("the Toolbox-backed and the DB-only birthday services must be distinct")
	}
}

func TestNewBotRouteDepsCopiesRenderRuntimeSettings(t *testing.T) {
	usersClient := usersenttest.Open(t, "sqlite3", fmt.Sprintf("file:server_bot_route_deps_users_%d?mode=memory&cache=shared&_fk=1", time.Now().UnixNano()))
	t.Cleanup(func() { _ = usersClient.Close() })
	bans := accountdata.NewBanService(usersClient)
	deps := newBotRouteDeps(&renderapp.App{
		BanChecker: bans,
		Config: renderapp.Config{
			ReadOnly:  true,
			Preview3D: costume.Preview3DConfig{Enabled: true},
			HMES:      subscription.HMESConfig{PublicBaseURL: "https://hmes.example"},
		},
	})
	if !deps.ReadOnly || !deps.Preview3DEnabled {
		t.Fatalf("deps flags = read-only %v, preview3d %v; want both true", deps.ReadOnly, deps.Preview3DEnabled)
	}
	if deps.OwnerBans != bans {
		t.Fatalf("deps.OwnerBans = %#v, want the render runtime's ban checker", deps.OwnerBans)
	}
	if deps.Birthday.PublicBaseURL != "https://hmes.example" {
		t.Fatalf("deps.Birthday.PublicBaseURL = %q", deps.Birthday.PublicBaseURL)
	}
}

// birthdayDepsRegionValidator finds every probed UID only in region.
type birthdayDepsRegionValidator struct{ region string }

func (v birthdayDepsRegionValidator) GetUserProfile(server string, userID string) (*sekaiapi.GetAnotherProfileResponse, error) {
	if !strings.EqualFold(server, v.region) {
		return nil, sekaiapi.ErrUserNotFound
	}
	return &sekaiapi.GetAnotherProfileResponse{User: sekaiapi.AnotherUser{UserID: 1234567890, Name: userID}}, nil
}

// recordingStreamCloser records the realtime stream closes it is asked for.
type recordingStreamCloser struct {
	mu     sync.Mutex
	closed []string
}

func (c *recordingStreamCloser) CloseStreams(_ context.Context, subscriptionID int, version string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = append(c.closed, fmt.Sprintf("%d/%s", subscriptionID, version))
	return nil
}

func (c *recordingStreamCloser) calls() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.closed...)
}

// birthdayDepsFixture is a render runtime whose only binding is a CN account,
// with a Toolbox stub that accepts monitor upserts and deletes, a recording
// realtime closer and a legacy HMES close endpoint.
type birthdayDepsFixture struct {
	pjsk       *pjskdb.Client
	app        *renderapp.App
	streams    *recordingStreamCloser
	hmesCloses atomic.Int32
}

func newBirthdayDepsFixture(t *testing.T) *birthdayDepsFixture {
	t.Helper()
	ctx := context.Background()
	suffix := time.Now().UnixNano()
	pjskClient := pjskenttest.Open(t, "sqlite3", fmt.Sprintf("file:server_bot_route_birthday_pjsk_%d?mode=memory&cache=shared&_fk=1", suffix))
	t.Cleanup(func() { _ = pjskClient.Close() })
	usersClient := usersenttest.Open(t, "sqlite3", fmt.Sprintf("file:server_bot_route_birthday_users_%d?mode=memory&cache=shared&_fk=1", suffix))
	t.Cleanup(func() { _ = usersClient.Close() })

	bindings := accountdata.NewBindingService(pjskClient, identity.NewResolver(usersClient), birthdayDepsRegionValidator{region: "cn"})
	_, err := bindings.Bind(ctx, "qq", "user-1", "123456789012345678")
	if err != nil {
		t.Fatalf("bind CN account: %v", err)
	}
	if err := pjskClient.UserBinding.Update().SetVerified(true).Exec(ctx); err != nil {
		t.Fatalf("verify binding: %v", err)
	}

	toolbox := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut && r.Method != http.MethodDelete {
			http.Error(w, "unexpected method", http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(toolbox.Close)

	f := &birthdayDepsFixture{pjsk: pjskClient, streams: &recordingStreamCloser{}}
	hmes := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/close") {
			f.hmesCloses.Add(1)
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(hmes.Close)

	f.app = &renderapp.App{
		PJSK:         pjskClient,
		Bindings:     bindings,
		Toolbox:      sekaiapi.NewToolboxClient(&harukiConfig.ToolboxConfig{BaseURL: toolbox.URL, APIToken: "test"}),
		EventStreams: f.streams,
		HMES:         subscription.NewHMESClient(subscription.HMESConfig{InternalBaseURL: hmes.URL}),
	}
	return f
}

func (f *birthdayDepsFixture) subscribe(deps botPJSK.BotRouteDeps) (*subscription.BirthdayMonitorResult, error) {
	return deps.Birthday.Subscriptions.CreateOrUpdate(context.Background(),
		"qq", "user-1", "group-1", "bot-1", "self-1", "", false, "/烤森生日监听 钻石 10", false)
}

func (f *birthdayDepsFixture) subscriptionCount(t *testing.T) int {
	t.Helper()
	count, err := f.pjsk.MysekaiBirthdaySubscription.Query().Count(context.Background())
	if err != nil {
		t.Fatalf("count subscriptions: %v", err)
	}
	return count
}

// The production Toolbox-backed birthday service applies the CN MySekai
// region policy of the command runtime: a CN requester outside the allowlist
// cannot subscribe, an allowlisted one can.
func TestNewBotRouteDepsBirthdayServiceAppliesCNRegionPolicy(t *testing.T) {
	f := newBirthdayDepsFixture(t)

	_, err := f.subscribe(newBotRouteDeps(f.app))
	if !errors.Is(err, subscription.ErrRegionNotAllowed) {
		t.Fatalf("CN subscribe without allowlist err = %v, want ErrRegionNotAllowed", err)
	}
	if got := f.subscriptionCount(t); got != 0 {
		t.Fatalf("blocked CN subscribe stored %d subscriptions", got)
	}

	f.app.Config.AllowCNMySekai = []harukiConfig.MySekaiCNWhitelistEntry{{Platform: "qq", GroupID: "group-1"}}
	if _, err := f.subscribe(newBotRouteDeps(f.app)); err != nil {
		t.Fatalf("allowlisted CN subscribe: %v", err)
	}
	if got := f.subscriptionCount(t); got != 1 {
		t.Fatalf("allowlisted CN subscribe stored %d subscriptions, want 1", got)
	}
}

// Cancelling through the production Toolbox-backed service closes the old
// version's streams on the realtime closer and on the legacy HMES gateway.
func TestNewBotRouteDepsBirthdayServiceClosesEventStreamsAndHMES(t *testing.T) {
	f := newBirthdayDepsFixture(t)
	f.app.Config.AllowCNMySekai = []harukiConfig.MySekaiCNWhitelistEntry{{Platform: "qq", GroupID: "group-1"}}
	deps := newBotRouteDeps(f.app)

	result, err := f.subscribe(deps)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	cancelled, err := deps.Birthday.Subscriptions.Cancel(context.Background(),
		"qq", "user-1", "group-1", "bot-1", "self-1", "", false, "/烤森生日取消监听")
	if err != nil {
		t.Fatalf("cancel: %v", err)
	}
	want := fmt.Sprintf("%d/%s", cancelled.ID, result.SubscriptionVersion)
	if got := f.streams.calls(); len(got) != 1 || got[0] != want {
		t.Fatalf("realtime stream closes = %v, want [%s]", got, want)
	}
	if got := f.hmesCloses.Load(); got != 1 {
		t.Fatalf("HMES close calls = %d, want 1", got)
	}
}

// Both production birthday services honour the node's read-only flag.
func TestNewBotRouteDepsBirthdayServicesHonourReadOnly(t *testing.T) {
	f := newBirthdayDepsFixture(t)
	f.app.Config.ReadOnly = true
	deps := newBotRouteDeps(f.app)

	if _, err := f.subscribe(deps); !errors.Is(err, cluster.ErrReadOnly) {
		t.Fatalf("read-only subscribe err = %v, want cluster.ErrReadOnly", err)
	}
	if _, err := deps.Birthday.Events.StoreEvent(context.Background(), subscription.BirthdayEventPayload{SubscriptionID: "1"}); !errors.Is(err, cluster.ErrReadOnly) {
		t.Fatalf("read-only event store err = %v, want cluster.ErrReadOnly", err)
	}
	if got := f.subscriptionCount(t); got != 0 {
		t.Fatalf("read-only node stored %d subscriptions", got)
	}
}
