package handler

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"haruki-cloud/internal/i18n"
)

func TestCommandMenusFitBothPlatforms(t *testing.T) {
	telegramName := regexp.MustCompile(`^[a-z0-9_]{1,32}$`)
	discordName := regexp.MustCompile(`^[-_\p{L}\p{N}]{1,32}$`)
	prefixes := map[string][]string{}
	for _, route := range Commands().ListBotRoutes() {
		prefixes[route.Path] = route.Commands
	}
	menus := CommandMenus()
	// A command without a usable description is left out.
	if len(menus) != len(menuCommands) {
		t.Fatalf("%d menu entries, %d declared", len(menus), len(menuCommands))
	}
	if len(menus) > menuCommandLimit {
		t.Fatalf("%d menu entries, the platforms allow %d", len(menus), menuCommandLimit)
	}
	names, commands := map[string]string{"start": "the client", "haruki": "the client"}, map[string]string{}
	for path, menu := range menus {
		if !telegramName.MatchString(menu.Name) {
			t.Errorf("%s: %q is no Telegram command name", path, menu.Name)
		}
		if other, taken := names[menu.Name]; taken {
			t.Errorf("%s: the name %q is used by %s", path, menu.Name, other)
		}
		names[menu.Name] = path

		name, slash := strings.CutPrefix(menu.Command, "/")
		if !slash || !discordName.MatchString(name) || name != strings.ToLower(name) {
			t.Errorf("%s: %q is no Discord command name", path, menu.Command)
		}
		if other, taken := commands[menu.Command]; taken {
			t.Errorf("%s: the command %q is used by %s", path, menu.Command, other)
		}
		commands[menu.Command] = path
		if !slices.Contains(prefixes[path], menu.Command) {
			t.Errorf("%s: %q is not one of its commands", path, menu.Command)
		}
		if matched := Commands().Match(menu.Command); matched.Handler == nil || matched.Handler.GetPath() != path {
			t.Errorf("%s: %q runs another command", path, menu.Command)
		}
		// Users who know a Latin command must not get another one from the menu.
		if known, ok := Commands().Lookup("/" + menu.Name); ok && known.Handler.GetPath() != path {
			t.Errorf("%s: /%s is a command of %s", path, menu.Name, known.Handler.GetPath())
		}

		if n := utf8.RuneCountInString(menu.Description); n == 0 || n > menuDescriptionLimit {
			t.Errorf("%s: the description has %d characters", path, n)
		}
		if strings.ContainsAny(menu.Description, "`*#[]\n") || strings.HasSuffix(menu.Description, "：") {
			t.Errorf("%s: description %q", path, menu.Description)
		}
	}
}

// Everyday words are menu names only: as commands they would also trigger the
// bot in ordinary groups, where other bots use them.
func TestMenuNamesAreNoNewTriggers(t *testing.T) {
	for _, name := range []string{"bind", "deck", "link", "unlink", "chart", "power", "area"} {
		if matched, ok := Commands().Lookup("/" + name); ok {
			t.Errorf("/%s triggers %s", name, matched.Handler.GetPath())
		}
	}
}

func TestMenuDescriptionIsTitleAndFirstSentence(t *testing.T) {
	want := i18n.T("usage.menu.line", i18n.Data{"Title": "查卡", "Summary": "查看一张卡的详细信息；写筛选条件时列出符合条件的卡牌"})
	if got := menuDescription("card/detail"); got != want {
		t.Fatalf("description = %q, want %q", got, want)
	}
	if got := menuDescription("no/such/route"); got != "" {
		t.Fatalf("description of an unknown route = %q", got)
	}
}
