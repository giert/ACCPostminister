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
	if msg.ChannelID != "" && msg.ChannelID != channelID {
		return nil, errors.New("confirmation returned a different channel")
	}
	return msg, nil
}

func confirm(s *discordgo.Session, channelID string, message string) (*discordgo.Message, error) {
	return confirmWithChannelCheck(s, channelID, message, nil)
}

func confirmWithChannelCheck(s *discordgo.Session, channelID, message string, expected *channelSnapshot) (*discordgo.Message, error) {
	if expected != nil && (expected.id != channelID || *expected != configuredChannel()) {
		return nil, errors.New("bot channel changed before confirmation")
	}
	msg, err := postConfirmation(s, channelID, message)
	if err != nil {
		return nil, err
	}

	// Check and save under the same lock so a channel change during the
	// send cannot cause a newer confirmation to be replaced or deleted.
	languageMenuMu.Lock()
	if expected != nil && !expected.currentLocked() {
		languageMenuMu.Unlock()
		return nil, errors.New("bot channel changed during confirmation")
	}
	previous := persistent.Confirmation
	persistent.Confirmation = msg.ID
	languageMenuMu.Unlock()
	if previous != msg.ID {
		if err := deleteStoredMessage(s, channelID, previous, expected); err != nil {
			return nil, errors.Wrap(err, "while cleaning up previous confirmation")
		}
		// A missing message or a completed deletion can also return late.
		if expected != nil && *expected != configuredChannel() {
			return nil, errors.New("bot channel changed during confirmation cleanup")
		}
	}
	return msg, nil
}
