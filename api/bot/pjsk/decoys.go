package pjsk

import (
	"slices"
	"strings"
	"sync"
	"time"

	"haruki-cloud/api"
	"haruki-cloud/internal/core/buildpolicy"
	"haruki-cloud/internal/core/secevent"
	"haruki-cloud/internal/onebot11"
	"haruki-cloud/utils/logger"

	"github.com/gofiber/fiber/v3"
)

// decoyWatch reports requests that use a decoy of the build policy
// (buildpolicy.Decoys).
type decoyWatch struct {
	policy   *buildpolicy.Store
	reporter secevent.Reporter

	mu sync.Mutex
	// realPaths are the paths below /pjsk that belong to a command, lower-case
	// and without parameters. They win over a decoy of the same name.
	realPaths []string
	doc       *buildpolicy.Document
	active    buildpolicy.Decoys
}

// current returns the decoys of the current policy without those that a real
// command has taken.
func (w *decoyWatch) current(c fiber.Ctx) buildpolicy.Decoys {
	doc, err := w.policy.Document()
	if err != nil || doc.ExpiredAt(time.Now()) {
		return buildpolicy.Decoys{}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if doc == w.doc {
		return w.active
	}
	w.doc = doc
	w.active = buildpolicy.Decoys{Headers: doc.Decoys.Headers}
	for _, decoy := range doc.Decoys.Paths {
		if !slices.Contains(w.realPaths, strings.TrimPrefix(decoy.Path, buildpolicy.DecoyPathPrefix)) {
			w.active.Paths = append(w.active.Paths, decoy)
			continue
		}
		w.send(c, secevent.Event{
			Kind: secevent.KindDecoyIgnored, Reason: "decoy " + decoy.ID + " has the path of a command",
			Daily: &secevent.DailyAlert{Subject: decoy.ID},
		})
	}
	return w.active
}

// pathOf returns the decoy the request asks for. The router ignores letter case
// and a trailing slash, so this does too.
func pathOf(c fiber.Ctx, decoys buildpolicy.Decoys) (buildpolicy.DecoyPath, bool) {
	for _, decoy := range decoys.Paths {
		path := strings.Replace(decoy.Path, "{bot_id}", c.Params("botId"), 1)
		if c.Method() == decoy.Method && strings.EqualFold(strings.TrimRight(c.Path(), "/"), path) {
			return decoy, true
		}
	}
	return buildpolicy.DecoyPath{}, false
}

// report runs around the whole request. Only afterwards is it known whether the
// session was checked: without that the bot ID in the path is a claim, and
// anybody could raise an alert about a bot of somebody else.
func (w *decoyWatch) report(c fiber.Ctx) error {
	decoys := w.current(c)
	var hits []string
	if decoy, ok := pathOf(c, decoys); ok {
		hits = append(hits, decoy.ID)
	}
	for _, decoy := range decoys.Headers {
		if value := c.Get(decoy.Name); value != "" && decoy.Matches(value) {
			hits = append(hits, decoy.ID)
		}
	}
	if len(hits) == 0 {
		return c.Next()
	}
	botID := strings.Clone(c.Params("botId"))
	err := c.Next()
	if api.BotSessionVerified(c) {
		w.send(c, secevent.Event{
			Kind: secevent.KindDecoyHit, BotID: botID, SourceIP: c.IP(), Reason: "decoy " + strings.Join(hits, ", "),
			Daily: &secevent.DailyAlert{Subject: botID},
		})
		return err
	}
	// Whoever has no session has any number of addresses, so the alerts are
	// counted by decoy.
	for _, id := range hits {
		w.send(c, secevent.Event{
			Kind: secevent.KindDecoyHit, SourceIP: c.IP(), Reason: "decoy " + id + ", without a valid session",
			Daily: &secevent.DailyAlert{Subject: "unverified:" + id},
		})
	}
	return err
}

// send reports event without the bot ID that the log context has from the path:
// only event.BotID is proven.
func (w *decoyWatch) send(c fiber.Ctx, event secevent.Event) {
	secevent.Report(logger.WithoutContextAttr(c.Context(), "bot_id"), w.reporter, event)
}

// answer replies to a decoy path like a command that has nothing to say. It is
// registered after the commands.
func (w *decoyWatch) answer(c fiber.Ctx) error {
	if _, ok := pathOf(c, w.current(c)); ok {
		return botResponse(c, fiber.StatusOK, api.ResponseOK, make(onebot11.Message, 0))
	}
	return c.Next()
}

// protect sets the paths that no decoy may take: those of router and also
// commands, which includes those that are switched off: a client may still ask
// for one.
func (w *decoyWatch) protect(app *fiber.App, commands []string) {
	paths := slices.Clone(commands)
	for _, route := range app.GetRoutes(true) {
		if name, ok := strings.CutPrefix(route.Path, botRouteBase+"/:botId/pjsk/"); ok {
			paths = append(paths, name)
		}
	}
	for i, path := range paths {
		paths[i] = strings.ToLower(strings.TrimRight(path, "/"))
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.realPaths = paths
}
