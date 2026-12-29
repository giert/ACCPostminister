package bot

import (
	"ACCPostminister/language"

	"github.com/bwmarrin/discordgo"
	"github.com/pkg/errors"
)

func setBotchannel(s *discordgo.Session, m *discordgo.Message) error {
	persistent.Botchannel = m.ChannelID
	err := botchannelHelpMessage(s)
	return err
}

func unsetBotchannel(s *discordgo.Session, m *discordgo.Message) error {
	err := botchannelHelpMessageDelete(s)
	persistent.Botchannel = ""
	return err
}

func cleansing(s *discordgo.Session, m *discordgo.Message) error {
	if !validChannelID(s, persistent.Botchannel) {
		return nil
	}

	messages, err := s.ChannelMessages(persistent.Botchannel, 0, "", "", "")
	if err != nil {
		return errors.Wrap(err, "while getting messages from bot channel")
	}

	for _, message := range messages {
		// contains also reads the active language menu ID.
		languageMenuMu.Lock()
		keep := persistent.contains(message.ID)
		languageMenuMu.Unlock()
		if !keep {
			err = s.ChannelMessageDelete(persistent.Botchannel, message.ID)
			if err != nil {
				return errors.Wrap(err, "while deleting messages from bot channel")
			}
		}
	}

	return nil
}

func languageReactions(s *discordgo.Session, m *discordgo.Message) error {
	languageMenuMu.Lock()
	persistent.LangMSG = m.ID
	persistent.PendingMenuDelete, persistent.PendingConfirmationDelete = "", ""
	persistent.PendingConfirmationLookup = false
	languageMenuMu.Unlock()

	for l := range language.Languages {
		err := s.MessageReactionAdd(m.ChannelID, m.ID, l)
		if err != nil {
			return errors.Wrapf(err, "while adding %s to language message", l)
		}
	}
	return nil
}

func roleReactions(s *discordgo.Session, m *discordgo.Message) error {
	if !validMessageID(s, m.ChannelID, persistent.Role) {
		persistent.Role = m.ID

		for _, role := range roles {
			err := s.MessageReactionAdd(m.ChannelID, persistent.Role, role.Emoji)
			if err != nil {
				return errors.Wrapf(err, "while adding %s to role message", role.Emoji)
			}
		}
	}
	return nil
}
