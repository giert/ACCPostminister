package bot

import (
	"ACCPostminister/language"
	"strings"

	"github.com/bwmarrin/discordgo"
	"github.com/pkg/errors"
)

func setBotchannel(s *discordgo.Session, m *discordgo.Message, request *commandRequest) error {
	if err := request.channel.changeTo(m.ChannelID); err != nil {
		return err
	}
	return botchannelHelpMessage(s, request.channel)
}

func unsetBotchannel(s *discordgo.Session, m *discordgo.Message, request *commandRequest) error {
	err := botchannelHelpMessageDelete(s, request.channel)
	if errors.Is(err, errHelpChanged) {
		return err
	}
	// A failed deletion still permits an unset, but only for the same channel revision.
	if changeErr := request.channel.changeTo(""); changeErr != nil {
		return changeErr
	}
	return err
}

func cleansing(s *discordgo.Session, m *discordgo.Message, request *commandRequest) error {
	channel := request.channel
	if m == nil || m.ChannelID == "" || m.ChannelID != channel.id || configuredChannel() != channel {
		return errors.New("cleanse confirmation does not match the configured channel")
	}

	channelID := m.ChannelID
	messages, err := s.ChannelMessages(channelID, 0, "", "", "")
	if err != nil {
		return errors.Wrap(err, "while getting messages from bot channel")
	}

	for _, message := range messages {
		if message == nil || strings.TrimSpace(message.ID) == "" {
			return errors.New("bot channel history contains a message without an ID")
		}
		if message.ChannelID != "" && message.ChannelID != channelID {
			return errors.New("bot channel history contains a message from another channel")
		}
		// Cleanup saves this request as the latest one after the sweep.
		if message.ID == request.id {
			continue
		}
		// The channel may have changed during the read or a previous deletion.
		languageMenuMu.Lock()
		current := channel.currentLocked()
		keep := persistent.contains(message.ID)
		languageMenuMu.Unlock()
		if !current {
			return errors.New("bot channel changed during cleanse")
		}
		if !keep {
			if err := deleteFoundMessage(s, channelID, message.ID); err != nil {
				return errors.Wrap(err, "while deleting messages from bot channel")
			}
		}
	}

	return nil
}

// Highest request sequence to finish setup successfully, guarded by languageMenuMu.
var menuSetupReady uint64

func languageReactions(s *discordgo.Session, m *discordgo.Message, request *commandRequest) error {
	if m == nil || m.ID == "" {
		return errors.New("language menu returned no message ID")
	}

	// Keep the current menu usable until every replacement option is ready.
	for l := range language.Languages {
		languageMenuMu.Lock()
		obsolete := !request.channel.currentLocked() || request.sequence < menuSetupReady
		languageMenuMu.Unlock()
		if obsolete {
			break // Recheck below before removing a superseded post.
		}
		if err := s.MessageReactionAdd(m.ChannelID, m.ID, l); err != nil {
			setupErr := errors.Wrapf(err, "while adding %s to language message", l)
			if configuredChannel() != request.channel {
				return setupErr
			}
			if cleanupErr := s.ChannelMessageDelete(m.ChannelID, m.ID); cleanupErr != nil && !messageMissing(cleanupErr) {
				return errors.Wrapf(setupErr, "failed to remove incomplete language menu (%v)", cleanupErr)
			}
			return setupErr
		}
	}

	languageMenuMu.Lock()
	if !request.channel.currentLocked() {
		languageMenuMu.Unlock()
		return errors.New("bot channel changed during language menu setup")
	}
	if request.sequence < menuSetupReady {
		languageMenuMu.Unlock()
		if err := s.ChannelMessageDelete(m.ChannelID, m.ID); err != nil && !messageMissing(err) {
			return errors.Wrap(err, "while removing superseded language menu")
		}
		return nil
	}
	menuSetupReady = request.sequence
	persistent.LangMSG = m.ID
	persistent.PendingMenuDelete, persistent.PendingConfirmationDelete = "", ""
	persistent.PendingConfirmationLookup = false
	languageMenuMu.Unlock()
	return nil
}

func pendingRoleMessage(s *discordgo.Session, channelID string) (*discordgo.Message, error) {
	setup := persistent.PendingRole
	if channelID == "" || channelID != setup.ChannelID || setup.Count != len(roles) || setup.Next < 0 || setup.Next >= len(roles) {
		return nil, errors.New("invalid pending role setup or channel")
	}
	msg, err := lookupStoredMessage(s, channelID, setup.MessageID)
	if err != nil {
		return nil, err
	}
	if msg == nil || msg.ChannelID != channelID || msg.Author == nil || msg.Author.ID == "" || msg.Author.ID != s.State.User.ID {
		return nil, errors.New("cannot verify pending role message")
	}
	// A saved index is only meaningful for the same ordered choices.
	if !strings.HasSuffix(msg.Content, roleMenuChoices()) {
		return nil, errors.New("pending role choices changed")
	}
	return msg, nil
}

func roleReactions(s *discordgo.Session, m *discordgo.Message, request *commandRequest) error {
	if persistent.Role != "" {
		return nil
	}
	if m == nil || m.ID == "" || m.ChannelID == "" {
		return errors.New("invalid role message response")
	}
	setup := persistent.PendingRole
	fresh := setup == nil
	languageMenuMu.Lock()
	if !request.channel.currentLocked() {
		languageMenuMu.Unlock()
		return errors.New("bot channel changed before role menu setup")
	}
	if fresh {
		setup = &roleMenuSetup{MessageID: m.ID, ChannelID: m.ChannelID, Count: len(roles)}
		persistent.PendingRole = setup
	} else if m.ID != setup.MessageID || m.ChannelID != setup.ChannelID {
		languageMenuMu.Unlock()
		return errors.New("different role menu already pending")
	}
	for setup.Next < len(roles) {
		emoji := roles[setup.Next].Emoji
		languageMenuMu.Unlock()
		err := s.MessageReactionAdd(m.ChannelID, m.ID, emoji)
		languageMenuMu.Lock()
		if !request.channel.currentLocked() {
			// Discard only this command's candidate. An earlier partial menu
			// can still be verified and resumed by its next authorized retry.
			if fresh && persistent.PendingRole == setup {
				persistent.PendingRole = nil
			}
			languageMenuMu.Unlock()
			return errors.New("bot channel changed during role menu setup")
		}
		if err != nil {
			languageMenuMu.Unlock()
			return errors.Wrapf(err, "while adding %s to role message", emoji)
		}
		setup.Next++
	}
	persistent.Role = m.ID
	persistent.PendingRole = nil
	languageMenuMu.Unlock()
	return nil
}
