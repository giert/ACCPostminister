package bot

import (
	"ACCPostminister/projektor"
	"fmt"

	"github.com/bwmarrin/discordgo"
)

type command struct {
	adminOnly bool
	response  func(*discordgo.Session, *discordgo.MessageCreate) (string, bool)
	effect    func(*discordgo.Session, *discordgo.Message) error
}

var commands map[string]command

func initCommands() {
	commands = map[string]command{
		"ping":                       {response: ping},
		"pong":                       {response: pong},
		lang.Help.Command:            {response: help},
		lang.BotChannel.Command:      {adminOnly: true, response: botChannel, effect: setBotchannel},
		lang.UnsetBotChannel.Command: {adminOnly: true, response: unsetBotChannel, effect: unsetBotchannel},
		lang.Cleanse.Command:         {adminOnly: true, response: cleanse, effect: cleansing},
		lang.Language.Command:        {adminOnly: true, response: languageChange, effect: languageReactions},
		lang.Role.Command:            {adminOnly: true, response: role, effect: roleReactions},
		lang.Movies.Command:          {response: movies},
	}
}

func ping(_ *discordgo.Session, _ *discordgo.MessageCreate) (response string, isConfirmation bool) {
	return "Pong!", true
}

func pong(_ *discordgo.Session, _ *discordgo.MessageCreate) (response string, isConfirmation bool) {
	return "Ping!", true
}

func help(_ *discordgo.Session, _ *discordgo.MessageCreate) (response string, isConfirmation bool) {
	return lang.Help.Response + lang.GetHelpStrings(), true
}

func movies(s *discordgo.Session, m *discordgo.MessageCreate) (response string, isConfirmation bool) {
	// Keep the movie package's existing signature. Access is set at registration.
	response, isConfirmation, _ = projektor.ListMovies(s, m)
	return response, isConfirmation
}

func botChannel(_ *discordgo.Session, _ *discordgo.MessageCreate) (response string, isConfirmation bool) {
	return lang.BotChannel.Response, true
}

func unsetBotChannel(_ *discordgo.Session, _ *discordgo.MessageCreate) (response string, isConfirmation bool) {
	return lang.UnsetBotChannel.Response, true
}

func cleanse(s *discordgo.Session, _ *discordgo.MessageCreate) (response string, isConfirmation bool) {
	if !validChannelID(s, persistent.Botchannel) {
		return lang.BotChannel.Error, true
	}
	return lang.Cleanse.Response, true
}

func languageChange(_ *discordgo.Session, _ *discordgo.MessageCreate) (response string, isConfirmation bool) {
	return lang.Language.Response, false
}

func role(s *discordgo.Session, m *discordgo.MessageCreate) (response string, isConfirmation bool) {
	if validMessageID(s, m.ChannelID, persistent.Role) {
		return lang.Role.Error, true
	}

	response = lang.Role.Response
	for _, role := range roles {
		rlstr := fmt.Sprintf("\n%s - %s", role.Emoji, role.Name)
		response += rlstr
	}

	return response, false
}
