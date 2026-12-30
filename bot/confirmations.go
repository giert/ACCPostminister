package bot

import (
	"github.com/bwmarrin/discordgo"
	"github.com/pkg/errors"
)

func postConfirmation(s *discordgo.Session, channelID string, message string) (*discordgo.Message, error) {
	msg, err := s.ChannelMessageSend(channelID, message)
	if err != nil {
		return nil, errors.Wrap(err, "while sending confirmation message")
	}
	if msg == nil || msg.ID == "" {
		return nil, errors.New("confirmation returned no message ID")
	}
	return msg, nil
}

func confirm(s *discordgo.Session, channelID string, message string) (*discordgo.Message, error) {
	msg, err := postConfirmation(s, channelID, message)
	if err != nil {
		return nil, err
	}

	// Keep the posted reply even if cleanup fails. Only clean up its predecessor.
	languageMenuMu.Lock()
	previous := persistent.Confirmation
	persistent.Confirmation = msg.ID
	languageMenuMu.Unlock()
	if previous != msg.ID {
		if err := deleteStoredMessage(s, channelID, previous); err != nil {
			return nil, errors.Wrap(err, "while cleaning up previous confirmation")
		}
	}
	return msg, nil
}
