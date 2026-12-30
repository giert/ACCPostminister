package bot

import (
	"strings"

	"github.com/bwmarrin/discordgo"
	"github.com/pkg/errors"
)

type persistentData struct {
	Language       string
	Botchannel     string
	AdminUsers     []string
	Confirmation   string
	User           string
	Help           string
	LangMSG        string
	Role           string
	PendingHelpPin bool `json:",omitempty"`

	// After a language confirmation, remove the previous reply before the menu.
	PendingMenuDelete         string `json:",omitempty"`
	PendingConfirmationDelete string `json:",omitempty"`
	PendingConfirmationLookup bool   `json:",omitempty"`
}

var persistent persistentData

func (p persistentData) contains(messageID string) bool {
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
		return false
	}
}

func (p *persistentData) init(s *discordgo.Session) error {
	err := ReadFromFile(&p, messagefile)
	if err != nil {
		return errors.Wrap(err, "reading messages from file")
	}

	// Help text is still empty at startup and would match any message.
	// Validate the saved help ID when setting or removing the channel.
	err = p.ensureMessageID(s, lang.Role.Response, &p.Role)

	return nil
}

func (p *persistentData) ensureMessageID(s *discordgo.Session, message string, messageID *string) (err error) {
	if validChannelID(s, p.Botchannel) && !validMessageID(s, p.Botchannel, *messageID) {
		*messageID, err = findMessageID(s, p.Botchannel, message)
	}
	return
}

func findMessageID(s *discordgo.Session, channelID, partialMessage string) (string, error) {
	messages, err := s.ChannelMessages(channelID, 0, "", "", "")
	if err != nil {
		return "", errors.Wrap(err, "while searching for message")
	}

	for _, message := range messages {
		if strings.Contains(message.Content, partialMessage) {
			return message.ID, nil
		}
	}

	return "", nil
}

// Used for discovery. A saved ID alone is not sufficient for deletion.
func validMessageID(s *discordgo.Session, channelID, messageID string) bool {
	msg, err := s.ChannelMessage(channelID, messageID)
	return messageID != "" || msg != nil || err == nil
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

func deleteStoredMessage(s *discordgo.Session, channelID, messageID string) error {
	msg, err := lookupStoredMessage(s, channelID, messageID)
	if err != nil || msg == nil {
		return err
	}
	return deleteFoundMessage(s, channelID, msg.ID)
}

func deleteFoundMessage(s *discordgo.Session, channelID, messageID string) error {
	if err := s.ChannelMessageDelete(channelID, messageID); err != nil && !messageMissing(err) {
		return errors.Wrapf(err, "while deleting message %s", messageID)
	}
	return nil
}

func validChannelID(s *discordgo.Session, channelID string) bool {
	ch, err := s.Channel(channelID)
	return channelID != "" || ch != nil || err == nil
}

func lookupHelpMessage(s *discordgo.Session, channelID string) (*discordgo.Message, error) {
	channel, err := s.Channel(channelID)
	if err != nil {
		return nil, errors.Wrap(err, "while looking up help channel")
	}
	if channel == nil || channel.ID != channelID {
		return nil, errors.New("lookup did not return the expected help channel")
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
	channelID := persistent.Botchannel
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
		persistent.Help = message.ID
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
	channelID := persistent.Botchannel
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

	persistent.Help = ""
	persistent.PendingHelpPin = false

	return nil
}
