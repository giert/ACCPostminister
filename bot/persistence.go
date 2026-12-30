package bot

import (
	"github.com/bwmarrin/discordgo"
	"github.com/pkg/errors"
)

type roleMenuSetup struct {
	MessageID string
	ChannelID string
	Count     int
	Next      int
}

type persistentData struct {
	Language       string
	Botchannel     string
	AdminUsers     []string
	Confirmation   string
	User           string
	Help           string
	LangMSG        string
	Role           string
	PendingRole    *roleMenuSetup `json:",omitempty"`
	PendingHelpPin bool           `json:",omitempty"`

	// After a language confirmation, remove the previous reply before the menu.
	PendingMenuDelete         string `json:",omitempty"`
	PendingConfirmationDelete string `json:",omitempty"`
	PendingConfirmationLookup bool   `json:",omitempty"`
}

var persistent persistentData

// A clear followed by a return to the same channel invalidates old history too.
type channelSnapshot struct {
	id       string
	revision uint64
}

var channelRevision uint64 // guarded by languageMenuMu

// The caller holds languageMenuMu while checking related message IDs.
func (c channelSnapshot) currentLocked() bool {
	return c.id == persistent.Botchannel && c.revision == channelRevision
}

func configuredChannel() channelSnapshot {
	languageMenuMu.Lock()
	defer languageMenuMu.Unlock()
	return channelSnapshot{persistent.Botchannel, channelRevision}
}

func changeBotChannel(id string) {
	languageMenuMu.Lock()
	defer languageMenuMu.Unlock()
	if persistent.Botchannel != id {
		persistent.Botchannel = id
		channelRevision++
	}
}

func (p *persistentData) contains(messageID string) bool {
	switch messageID {
	case p.Botchannel:
		return true
	case p.Confirmation:
		return true
	case p.User:
		return true
	case p.Help:
		return true
	case p.LangMSG:
		return true
	case p.Role:
		return true
	default:
		return p.PendingRole != nil && p.PendingRole.MessageID == messageID
	}
}

// Startup has no language text yet. Load only explicit IDs and verify the
// original posts in the channel where a command or reaction arrives.
func (p *persistentData) init() error {
	if err := ReadFromFile(p, messagefile); err != nil {
		return errors.Wrap(err, "reading messages from file")
	}
	return nil
}

// A nil message without an error means no ID was saved or the message is gone.
func lookupStoredMessage(s *discordgo.Session, channelID, messageID string) (*discordgo.Message, error) {
	if messageID == "" {
		return nil, nil
	}
	msg, err := s.ChannelMessage(channelID, messageID)
	if messageMissing(err) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.Wrapf(err, "while looking up message %s", messageID)
	}
	if msg == nil || msg.ID != messageID || (msg.ChannelID != "" && msg.ChannelID != channelID) {
		return nil, errors.Errorf("lookup did not return the expected message %s", messageID)
	}
	return msg, nil
}

func deleteStoredMessage(s *discordgo.Session, channelID, messageID string, expected *channelSnapshot) error {
	msg, err := lookupStoredMessage(s, channelID, messageID)
	if err != nil || msg == nil {
		return err
	}
	if expected != nil && *expected != configuredChannel() {
		return errors.New("bot channel changed during message lookup")
	}
	return deleteFoundMessage(s, channelID, msg.ID)
}

func deleteFoundMessage(s *discordgo.Session, channelID, messageID string) error {
	if err := s.ChannelMessageDelete(channelID, messageID); err != nil && !messageMissing(err) {
		return errors.Wrapf(err, "while deleting message %s", messageID)
	}
	return nil
}

func verifyChannel(s *discordgo.Session, channelID string) error {
	if channelID == "" {
		return errors.New("missing channel ID")
	}
	channel, err := s.Channel(channelID)
	if err != nil {
		return errors.Wrap(err, "while looking up channel")
	}
	if channel == nil || channel.ID != channelID {
		return errors.New("lookup did not return the expected channel")
	}
	return nil
}

func lookupHelpMessage(s *discordgo.Session, channelID string) (*discordgo.Message, error) {
	if err := verifyChannel(s, channelID); err != nil {
		return nil, err
	}
	msg, err := lookupStoredMessage(s, channelID, persistent.Help)
	if err != nil || msg == nil {
		return nil, err
	}
	// Older startup discovery could save an unrelated user's message.
	if msg.Author == nil || s.State == nil || s.State.User == nil || msg.Author.ID == "" || msg.Author.ID != s.State.User.ID {
		return nil, errors.New("cannot verify the bot as the author of the saved help message")
	}
	return msg, nil
}

func botchannelHelpMessage(s *discordgo.Session) error {
	channelID := configuredChannel().id
	if channelID == "" {
		return nil
	}
	message, err := lookupHelpMessage(s, channelID)
	if err != nil {
		return err
	}
	if message == nil {
		message, err = s.ChannelMessageSend(channelID, lang.Help.Response+lang.GetHelpStrings())
		if err != nil {
			return err
		}
		if message == nil || message.ID == "" || (message.ChannelID != "" && message.ChannelID != channelID) {
			return errors.New("invalid help message response")
		}
		// Save the post before pinning so a retry cannot post a second copy.
		languageMenuMu.Lock()
		persistent.Help = message.ID
		languageMenuMu.Unlock()
		persistent.PendingHelpPin = true
	}
	if persistent.PendingHelpPin && !message.Pinned {
		if err := s.ChannelMessagePin(channelID, message.ID); err != nil {
			return err
		}
	}
	persistent.PendingHelpPin = false
	return nil
}

func botchannelHelpMessageDelete(s *discordgo.Session) error {
	channelID := configuredChannel().id
	if channelID == "" || persistent.Help == "" {
		return nil
	}
	msg, err := lookupHelpMessage(s, channelID)
	if err != nil {
		return err
	}
	if msg != nil {
		if err := deleteFoundMessage(s, channelID, msg.ID); err != nil {
			return err
		}
	}

	languageMenuMu.Lock()
	persistent.Help = ""
	languageMenuMu.Unlock()
	persistent.PendingHelpPin = false

	return nil
}
