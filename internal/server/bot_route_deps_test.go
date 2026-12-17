package server

import (
	"fmt"
	"testing"
	"time"

	usersenttest "haruki-cloud/database/users/enttest"
	"haruki-cloud/internal/pjsk/accountdata"
	renderapp "haruki-cloud/internal/pjsk/render/app"
	"haruki-cloud/internal/pjsk/render/costume"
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
