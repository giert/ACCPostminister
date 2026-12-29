package bot

import (
	"ACCPostminister/language"
	"testing"
)

func TestCommandRegistration(t *testing.T) {
	oldLang, oldCommands := lang, commands
	defer func() { lang, commands = oldLang, oldCommands }()

	lang = language.Language{}
	lang.Help.Command = "help"
	lang.Movies.Command = "movies"
	lang.BotChannel.Command = "set"
	lang.UnsetBotChannel.Command = "unset"
	lang.Cleanse.Command = "clean"
	lang.Language.Command = "language"
	lang.Role.Command = "role"
	initCommands()

	for _, key := range []string{"set", "unset", "clean", "language", "role"} {
		cmd := commands[key]
		if !cmd.adminOnly || cmd.response == nil || cmd.effect == nil {
			t.Errorf("%s must require administrator access before its handler and effect", key)
		}
	}
	for _, key := range []string{"ping", "pong", "help", "movies"} {
		cmd := commands[key]
		if cmd.adminOnly || cmd.response == nil || cmd.effect != nil {
			t.Errorf("%s must remain public and have no command effect", key)
		}
	}
}
