package apps

import (
	"context"
	"fmt"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	botDB "haruki-cloud/database/bot"
	"haruki-cloud/database/bot/botapp"
	"haruki-cloud/internal/core/chatapp"
	"haruki-cloud/internal/core/loglimit"
	"haruki-cloud/utils/logger"
)

const (
	// registryTTL is how long a loaded registry is used: a new or changed
	// row takes effect within this time.
	registryTTL = 30 * time.Second
	// registryRetry is the wait after a failed load. Meanwhile the previous
	// registry stays in use.
	registryRetry = 5 * time.Second
	// registryLogInterval is how often a failing load is logged; it is retried
	// more often.
	registryLogInterval = time.Minute
	// registryLoadTimeout bounds one load.
	registryLoadTimeout = 3 * time.Second
)

// App is one registered app.
type App struct {
	BotID   int
	Name    string
	Enabled bool
}

// AppKey names an app: the ID is unique on its platform.
type AppKey struct {
	Platform string
	ID       string
}

// Source reads all registered apps of the chatapp platforms.
type Source func(ctx context.Context) (map[AppKey]App, error)

// DatabaseSource reads the bot_app table.
func DatabaseSource(client *botDB.Client) Source {
	return func(ctx context.Context) (map[AppKey]App, error) {
		rows, err := client.BotApp.Query().Where(botapp.PlatformIn(chatapp.Platforms()...)).All(ctx)
		if err != nil {
			return nil, err
		}
		apps := make(map[AppKey]App, len(rows))
		for _, row := range rows {
			apps[AppKey{Platform: row.Platform, ID: row.AppID}] = App{BotID: row.BotID, Name: row.DisplayName, Enabled: row.Enabled}
		}
		return apps, nil
	}
}

// registry caches a Source.
type registry struct {
	source Source
	now    func() time.Time
	load   singleflight.Group
	logged *loglimit.Limiter

	mu sync.Mutex
	// apps is nil until the first load succeeds.
	apps map[AppKey]App
	// err is the last load's error; it matters only while apps is nil.
	err error
	// next is when the registry is loaded again.
	next time.Time
}

func newRegistry(source Source) *registry {
	return &registry{source: source, now: time.Now, logged: loglimit.New(registryLogInterval, 1, nil)}
}

// lookup returns the app registered as key. It fails only when the
// registry has never been loaded.
func (r *registry) lookup(ctx context.Context, key AppKey) (app App, found bool, err error) {
	apps, err := r.current(ctx)
	if err != nil {
		return App{}, false, err
	}
	app, found = apps[key]
	return app, found, nil
}

func (r *registry) current(ctx context.Context) (map[AppKey]App, error) {
	if apps, fresh, err := r.cached(); fresh {
		return apps, err
	}
	_, _, _ = r.load.Do("", func() (any, error) {
		// A caller that waited for the previous load finds its result here.
		if _, fresh, _ := r.cached(); fresh {
			return nil, nil
		}
		r.refresh(ctx)
		return nil, nil
	})
	apps, _, err := r.cached()
	return apps, err
}

// cached returns the last result and whether it is still in use.
func (r *registry) cached() (apps map[AppKey]App, fresh bool, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.apps != nil {
		return r.apps, r.now().Before(r.next), nil
	}
	return nil, r.now().Before(r.next), r.err
}

// refresh loads the registry once. The load is shared by every waiting
// request, so it does not end with the one that started it.
func (r *registry) refresh(ctx context.Context) {
	loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), registryLoadTimeout)
	defer cancel()
	apps, err := r.source(loadCtx)
	r.mu.Lock()
	defer r.mu.Unlock()
	if err != nil {
		r.err = err
		r.next = r.now().Add(registryRetry)
		if r.logged.Allow("") {
			logger.WarnContext(ctx, "bot app registry could not be read",
				"error_type", fmt.Sprintf("%T", err), "using_previous", r.apps != nil)
		}
		return
	}
	if apps == nil {
		apps = map[AppKey]App{}
	}
	r.apps, r.err = apps, nil
	r.next = r.now().Add(registryTTL)
}
