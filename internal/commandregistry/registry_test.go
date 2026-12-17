package commandregistry

import (
	"strings"
	"testing"
)

func TestMatchCommandPrefixDoesNotCrossMessageSeparatorWithoutCommandSeparator(t *testing.T) {
	cases := []struct {
		name        string
		message     string
		command     string
		wantOK      bool
		wantArgText string
	}{
		{
			name:    "event saki is not events",
			message: "/event saki",
			command: "/events",
			wantOK:  false,
		},
		{
			name:        "events remains events",
			message:     "/events saki",
			command:     "/events",
			wantOK:      true,
			wantArgText: "saki",
		},
		{
			name:        "command separator accepts message separator",
			message:     "/pjsk event saki",
			command:     "/pjsk event",
			wantOK:      true,
			wantArgText: "saki",
		},
		{
			name:        "command separator can be omitted",
			message:     "/pjskevent saki",
			command:     "/pjsk event",
			wantOK:      true,
			wantArgText: "saki",
		},
		{
			name:        "dash command accepts space",
			message:     "/event list 1",
			command:     "/event-list",
			wantOK:      true,
			wantArgText: "1",
		},
		{
			name:    "plain command does not accept inserted separator",
			message: "/event list 1",
			command: "/eventlist",
			wantOK:  false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prefixLength, ok := MatchCommandPrefix(tc.message, tc.command)
			if ok != tc.wantOK {
				t.Fatalf("MatchCommandPrefix() ok = %v, want %v", ok, tc.wantOK)
			}
			if !ok {
				return
			}
			gotArgText := strings.TrimSpace(string([]rune(tc.message)[prefixLength:]))
			if gotArgText != tc.wantArgText {
				t.Fatalf("arg text = %q, want %q", gotArgText, tc.wantArgText)
			}
		})
	}
}

func TestMatchCommandHandlerTreatsMessageSeparatorAsArgumentBoundary(t *testing.T) {
	registry := New()
	eventHandler := &CommandHandlerBase{
		Commands: []string{"/event"},
		Path:     "event",
		Priority: DefaultPriority,
	}
	eventsHandler := &CommandHandlerBase{
		Commands: []string{"/events"},
		Path:     "event/list",
		Priority: DefaultPriority,
	}
	registry.Register("test", eventHandler)
	registry.Register("test", eventsHandler)

	matched := registry.Match("/event saki")
	if matched.Command != "/event" {
		t.Fatalf("matched command = %q, want /event", matched.Command)
	}
	if got := strings.TrimSpace(string(matched.ArgText)); got != "saki" {
		t.Fatalf("arg text = %q, want saki", got)
	}

	matched = registry.Match("/events saki")
	if matched.Command != "/events" {
		t.Fatalf("matched command = %q, want /events", matched.Command)
	}
	if got := strings.TrimSpace(string(matched.ArgText)); got != "saki" {
		t.Fatalf("arg text = %q, want saki", got)
	}
}

func TestRegistriesAreIndependent(t *testing.T) {
	first := New()
	second := New()
	first.Register("test", &CommandHandlerBase{Commands: []string{"/event"}, Path: "event", Priority: DefaultPriority})

	if first.Match("/event 1").Handler == nil {
		t.Fatal("first registry does not match its own command")
	}
	if second.Match("/event 1").Handler != nil {
		t.Fatal("second registry matched a command registered on the first")
	}
	if _, ok := second.Lookup("/event"); ok {
		t.Fatal("second registry looked up a command registered on the first")
	}
	if routes := first.ListBotRoutes(); len(routes) != 1 || routes[0].Path != "event" || routes[0].Module != "test" {
		t.Fatalf("first routes = %+v, want the event route", routes)
	}
	if routes := second.ListBotRoutes(); len(routes) != 0 {
		t.Fatalf("second routes = %+v, want none", routes)
	}
}

func TestNilRegistryMatchesNothing(t *testing.T) {
	var registry *Registry
	if registry.Match("/event").Handler != nil {
		t.Fatal("nil registry matched a command")
	}
	if _, ok := registry.Lookup("/event"); ok {
		t.Fatal("nil registry looked up a command")
	}
	if routes := registry.ListBotRoutes(); routes != nil {
		t.Fatalf("nil registry routes = %+v, want nil", routes)
	}
	registry.LogTree()
}
