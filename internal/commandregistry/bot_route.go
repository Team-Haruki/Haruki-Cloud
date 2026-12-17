package commandregistry

import (
	"slices"
	"strings"
)

const DefaultBotCommandMode = "POST"

type BotRoute struct {
	Path              string
	Module            string
	Commands          []string
	CommandMode       string
	AdditionalParams  []string
	ClientPolicyScope string
}

type botRouteEntry struct {
	Path     string
	Module   string
	Commands map[string]struct{}
}

// ListBotRoutes returns the bot routes of every registered handler, sorted
// by path.
func (r *Registry) ListBotRoutes() []BotRoute {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()

	routes := make([]BotRoute, 0, len(r.routes))
	for _, route := range r.routes {
		commands := make([]string, 0, len(route.Commands))
		for command := range route.Commands {
			commands = append(commands, command)
		}
		slices.Sort(commands)
		routes = append(routes, BotRoute{
			Path:        route.Path,
			Module:      route.Module,
			Commands:    commands,
			CommandMode: DefaultBotCommandMode,
		})
	}
	slices.SortFunc(routes, func(a, b BotRoute) int {
		return strings.Compare(a.Path, b.Path)
	})
	return routes
}

func (r *Registry) registerBotRouteLocked(module string, handler CommandHandler) {
	if handler == nil || handler.IsDisabled() {
		return
	}
	module = strings.TrimSpace(module)
	path := strings.TrimSpace(handler.GetPath())
	if module == "" || path == "" {
		return
	}

	route := r.routes[path]
	if route == nil {
		route = &botRouteEntry{
			Path:     path,
			Module:   module,
			Commands: map[string]struct{}{},
		}
		r.routes[path] = route
	}
	for _, command := range handler.GetCommands() {
		route.Commands[command] = struct{}{}
	}
}
