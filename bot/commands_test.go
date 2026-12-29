package bot

import (
	"ACCPostminister/language"
	"strings"
	"testing"
)

func testCommandLanguage() language.Language {
	var lang language.Language
	lang.Help.Command = "help"
	lang.Movies.Command = "movies"
	lang.BotChannel.Command = "set"
	lang.UnsetBotChannel.Command = "unset"
	lang.Cleanse.Command = "clean"
	lang.Language.Command = "language"
	lang.Role.Command = "role"
	return lang
}

func TestCommandRegistration(t *testing.T) {
	commands, err := commandsFor(testCommandLanguage())
	if err != nil {
		t.Fatal(err)
	}
	checkCommandAccess(t, commands, "")
}

func checkCommandAccess(t *testing.T, commands map[string]command, prefix string) {
	t.Helper()
	if len(commands) != 9 {
		t.Fatalf("got %d commands, want 9", len(commands))
	}
	for _, name := range []string{"set", "unset", "clean", "language", "role"} {
		key := prefix + name
		cmd := commands[key]
		if !cmd.adminOnly || cmd.response == nil || cmd.effect == nil {
			t.Fatalf("%s must require administrator access before its handler and effect", key)
		}
	}
	for _, key := range []string{"ping", "pong", prefix + "help", prefix + "movies"} {
		cmd := commands[key]
		if cmd.adminOnly || cmd.response == nil || cmd.effect != nil {
			t.Fatalf("%s must remain public and have no command effect", key)
		}
	}
}

func TestInvalidCommandNames(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*language.Language)
		want   string
	}{
		{"empty", func(l *language.Language) { l.Role.Command = "" }, "blank command name for Role"},
		{"whitespace", func(l *language.Language) { l.Cleanse.Command = " \t" }, "blank command name for Cleanse"},
		{"restricted shadows help", func(l *language.Language) { l.Cleanse.Command = l.Help.Command }, "duplicate command name"},
		{"public shadows restricted", func(l *language.Language) { l.Movies.Command = l.Cleanse.Command }, "duplicate command name"},
		{"builtin", func(l *language.Language) { l.Role.Command = "ping" }, "duplicate command name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			next := testCommandLanguage()
			tc.change(&next)
			got, err := commandsFor(next)
			if err == nil || !strings.Contains(err.Error(), tc.want) || got != nil {
				t.Fatalf("got %d commands and %v, want no map and %q", len(got), err, tc.want)
			}
		})
	}
}
