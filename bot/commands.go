package bot

import (
	"ACCPostminister/language"
	"ACCPostminister/projektor"
	"fmt"
	"strings"

	"github.com/bwmarrin/discordgo"
)

// Capture arrival order and channel revision before any replies can overlap.
type commandRequest struct {
	id           string
	channel      channelSnapshot
	sequence     uint64
	roleReaction bool // id identifies the role menu for a reaction
}

var requestSequence uint64 // guarded by languageMenuMu

func captureRequest(id string) *commandRequest {
	languageMenuMu.Lock()
	defer languageMenuMu.Unlock()
	requestSequence++
	return &commandRequest{
		id: id, channel: channelSnapshot{persistent.Botchannel, channelRevision},
		sequence: requestSequence,
	}
}

type commandEffect func(s *discordgo.Session, reply *discordgo.Message, request *commandRequest) error

type command struct {
	adminOnly bool
	check     func(*discordgo.Session, string) string
	response  func(*discordgo.Session, *discordgo.MessageCreate) (string, bool)
	effect    commandEffect
}

var commands map[string]command

func commandsFor(l language.Language) (map[string]command, error) {
	definitions := []struct {
		feature, name string
		cmd           command
	}{
		{"Ping", "ping", command{response: ping}},
		{"Pong", "pong", command{response: pong}},
		{"Help", l.Help.Command, command{response: help}},
		{"BotChannel", l.BotChannel.Command, command{adminOnly: true, response: botChannel, effect: setBotchannel}},
		{"UnsetBotChannel", l.UnsetBotChannel.Command, command{adminOnly: true, response: unsetBotChannel, effect: unsetBotchannel}},
		{"Cleanse", l.Cleanse.Command, command{adminOnly: true, check: checkCleanseChannel, response: cleanse, effect: cleansing}},
		{"Language", l.Language.Command, command{adminOnly: true, response: languageChange, effect: languageReactions}},
		{"Role", l.Role.Command, command{adminOnly: true, check: checkRoleMenu, response: role, effect: roleReactions}},
		{"Movies", l.Movies.Command, command{response: movies}},
	}
	result := make(map[string]command, len(definitions))
	for _, d := range definitions {
		if strings.TrimSpace(d.name) == "" {
			return nil, fmt.Errorf("blank command name for %s", d.feature)
		}
		if _, exists := result[d.name]; exists {
			return nil, fmt.Errorf("duplicate command name %q for %s", d.name, d.feature)
		}
		result[d.name] = d.cmd
	}
	return result, nil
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

func checkCleanseChannel(s *discordgo.Session, channelID string) string {
	// messageCreate already filtered other channels. Check the configuration
	// again after the lookup in case the channel was unset while it ran.
	channel := configuredChannel()
	if channel.id != "" && channel.id == channelID && verifyChannel(s, channelID) == nil && configuredChannel() == channel {
		return ""
	}
	if strings.TrimSpace(lang.Cleanse.Error) != "" {
		return lang.Cleanse.Error
	}
	return "Bot channel not set or invalid"
}

func cleanse(_ *discordgo.Session, _ *discordgo.MessageCreate) (response string, isConfirmation bool) {
	return lang.Cleanse.Response, true
}

func languageChange(_ *discordgo.Session, _ *discordgo.MessageCreate) (response string, isConfirmation bool) {
	return lang.Language.Response, false
}

// Validate every choice before posting a menu or resuming a partial setup.
func checkRoleMenu(_ *discordgo.Session, _ string) string {
	first := make(map[string]int, len(roles))
	for i, choice := range roles {
		if strings.TrimSpace(choice.Emoji) == "" {
			return fmt.Sprintf("Role choice %d needs an emoji.", i+1)
		}
		j, ok := first[choice.Emoji]
		if !ok {
			first[choice.Emoji] = i
		} else if roles[j].Name != choice.Name {
			return fmt.Sprintf("Role choices %d and %d need different emoji.", j+1, i+1)
		}
	}
	return ""
}

func roleMenuLine(emoji, name string) string {
	return emoji + " - " + name
}

func roleMenuChoices() string {
	var choices strings.Builder
	for _, role := range roles {
		choices.WriteString("\n" + roleMenuLine(role.Emoji, role.Name))
	}
	return choices.String()
}

func role(_ *discordgo.Session, _ *discordgo.MessageCreate) (response string, isConfirmation bool) {
	if persistent.Role != "" {
		return lang.Role.Error, true
	}
	return lang.Role.Response + roleMenuChoices(), false
}
