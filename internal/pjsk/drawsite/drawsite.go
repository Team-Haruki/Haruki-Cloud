// Package drawsite decides at which site the pictures of one bot request are
// drawn and stored: in China, or overseas next to bots that run there.
//
// The client and the platform only express a wish. A picture leaves China only
// while nothing the request read forbids it: game data a player captured and
// uploaded may be sent overseas only when that player agreed, which Toolbox
// says in the answer to every read. A read without that answer keeps every
// later picture of the request in China.
package drawsite

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"

	"haruki-cloud/internal/core/chatapp"
)

// The values of a request's render_region. Anything else means Auto.
const (
	Auto     = "auto"
	China    = "cn"
	Overseas = "overseas"
)

const (
	// consentHeader is set on the answer to a read of captured game data when
	// the player allowed pictures of it to be drawn overseas.
	consentHeader  = "X-Haruki-Abroad-Render"
	consentAllowed = "allowed"
)

// request is the site state of one bot request, shared by everything that
// works for it.
type request struct {
	wantsOverseas  bool
	closedPlatform bool
	keepInChina    atomic.Bool
}

type requestKey struct{}

// WithRequest returns ctx for a bot request of platform whose client sent
// renderRegion. Work without a request draws in China.
func WithRequest(ctx context.Context, platform, renderRegion string) context.Context {
	return context.WithValue(ctx, requestKey{}, &request{
		wantsOverseas: wantsOverseas(platform, renderRegion), closedPlatform: chatapp.Closed(platform),
	})
}

func wantsOverseas(platform, renderRegion string) bool {
	switch strings.ToLower(strings.TrimSpace(renderRegion)) {
	case China:
		return false
	case Overseas:
		return true
	default:
		// Bots of a closed platform run overseas.
		return chatapp.Closed(platform)
	}
}

func from(ctx context.Context) *request {
	if ctx == nil {
		return nil
	}
	r, _ := ctx.Value(requestKey{}).(*request)
	return r
}

// IsOverseas reports whether a picture of the request of ctx may be drawn
// overseas now. Ask after everything the picture shows was read.
func IsOverseas(ctx context.Context) bool {
	r := from(ctx)
	return r != nil && r.wantsOverseas && !r.keepInChina.Load()
}

// IsClosedPlatform reports whether the request of ctx comes from a closed
// platform. Its pictures are kept for three days at most at either site, so in
// China they are stored apart from the others.
func IsClosedPlatform(ctx context.Context) bool {
	r := from(ctx)
	return r != nil && r.closedPlatform
}

// KeepInChina keeps every later picture of the request in China.
func KeepInChina(ctx context.Context) {
	if r := from(ctx); r != nil {
		r.keepInChina.Store(true)
	}
}

// NoteCapturedRead records a successful read of captured game data. Without
// the player's consent in the answer the pictures stay in China.
func NoteCapturedRead(ctx context.Context, answer http.Header) {
	if !strings.EqualFold(strings.TrimSpace(answer.Get(consentHeader)), consentAllowed) {
		KeepInChina(ctx)
	}
}
