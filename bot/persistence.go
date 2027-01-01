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

// Keep this command's own channel change distinct from a concurrent one.
func (c *channelSnapshot) changeTo(id string) error {
	languageMenuMu.Lock()
	defer languageMenuMu.Unlock()
	if !c.currentLocked() {
		return errors.New("bot channel changed during channel setup")
	}
	if persistent.Botchannel != id {
		persistent.Botchannel = id
		channelRevision++
		*c = channelSnapshot{id, channelRevision}
	}
	return nil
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

// A menu, request or confirmation can claim the ID during a lookup or before a retry.
func messageCleanupStatus(expected *channelSnapshot, messageID string) (current, protected bool) {
	languageMenuMu.Lock()
	defer languageMenuMu.Unlock()
	return expected == nil || expected.currentLocked(), persistent.contains(messageID)
}

func deleteStoredMessage(s *discordgo.Session, channelID, messageID string, expected *channelSnapshot) error {
	msg, err := lookupStoredMessage(s, channelID, messageID)
	if err != nil || msg == nil {
		return err
	}
	current, keep := messageCleanupStatus(expected, msg.ID)
	if !current {
		return errors.New("bot channel changed during message lookup")
	}
	if keep {
		return nil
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

// The saved post and its pending pin belong to the same channel revision.
type helpSnapshot struct {
	channel channelSnapshot
	id      string
	pending bool
}

func savedHelp() helpSnapshot {
	languageMenuMu.Lock()
	defer languageMenuMu.Unlock()
	return savedHelpLocked()
}

func savedHelpLocked() helpSnapshot {
	return helpSnapshot{channelSnapshot{persistent.Botchannel, channelRevision}, persistent.Help, persistent.PendingHelpPin}
}

var errHelpChanged = errors.New("bot channel or help message changed during setup")

// A late failure must not authorize cleanup of another command's state.
func (h helpSnapshot) check(err error) error {
	if savedHelp() != h {
		return errHelpChanged
	}
	return err
}

func (h *helpSnapshot) save(id string, pending bool) error {
	languageMenuMu.Lock()
	defer languageMenuMu.Unlock()
	if savedHelpLocked() != *h {
		return errHelpChanged
	}
	persistent.Help, persistent.PendingHelpPin = id, pending
	h.id, h.pending = id, pending
	return nil
}

func (h helpSnapshot) lookup(s *discordgo.Session) (*discordgo.Message, error) {
	if err := h.check(verifyChannel(s, h.channel.id)); err != nil {
		return nil, err
	}
	msg, err := lookupStoredMessage(s, h.channel.id, h.id)
	if err := h.check(err); err != nil || msg == nil {
		return nil, err
	}
	// Older startup discovery could save an unrelated user's message.
	if msg.Author == nil || s.State == nil || s.State.User == nil || msg.Author.ID == "" || msg.Author.ID != s.State.User.ID {
		return nil, errors.New("cannot verify the bot as the author of the saved help message")
	}
	return msg, nil
}

// Only one set command posts or pins help for a given channel revision.
// Unset and a subsequent set must not wait for an old response.
var activeHelpSetup channelSnapshot // guarded by languageMenuMu

func botchannelHelpMessage(s *discordgo.Session, channel channelSnapshot) error {
	languageMenuMu.Lock()
	help := savedHelpLocked()
	if help.channel != channel {
		languageMenuMu.Unlock()
		return errHelpChanged
	}
	if channel.id == "" || activeHelpSetup == channel {
		languageMenuMu.Unlock()
		return nil
	}
	activeHelpSetup = channel
	languageMenuMu.Unlock()
	defer func() {
		languageMenuMu.Lock()
		if activeHelpSetup == channel {
			activeHelpSetup = channelSnapshot{}
		}
		languageMenuMu.Unlock()
	}()

	message, err := help.lookup(s)
	if err != nil {
		return err
	}
	if message == nil {
		message, err = postCheckedMessage(s, channel.id, lang.Help.Response+lang.GetHelpStrings())
		if err != nil {
			return help.check(err)
		}
		// Save the post before pinning so a retry cannot post a second copy.
		if err := help.save(message.ID, true); err != nil {
			return err
		}
	}
	if !help.pending {
		return nil
	}
	if !message.Pinned {
		if err := s.ChannelMessagePin(channel.id, message.ID); err != nil {
			return help.check(err)
		}
	}
	return help.save(message.ID, false)
}

func botchannelHelpMessageDelete(s *discordgo.Session, channel channelSnapshot) error {
	help := savedHelp()
	if help.channel != channel {
		return errHelpChanged
	}
	if channel.id == "" || help.id == "" {
		return nil
	}
	msg, err := help.lookup(s)
	if err != nil {
		return err
	}
	if msg != nil {
		if err := deleteFoundMessage(s, channel.id, msg.ID); err != nil {
			return help.check(err)
		}
	}
	return help.save("", false)
}
