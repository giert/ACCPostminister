package bot

import (
	"fmt"
	"slices"
	"strings"

	"github.com/bwmarrin/discordgo"
	"github.com/pkg/errors"
)

var roles = []struct {
	Name  string
	Emoji string
}{}

func initRoles(filename string) error {
	err := ReadFromFile(&roles, filename)
	return errors.Wrap(err, "while reading from file")
}

func activeRoleMessage(id string) bool {
	languageMenuMu.Lock()
	defer languageMenuMu.Unlock()
	return id != "" && id == persistent.Role
}

func rolechange(s *discordgo.Session, r *discordgo.MessageReaction, add bool) error {
	if strings.TrimSpace(r.ChannelID) == "" || strings.TrimSpace(r.GuildID) == "" || strings.TrimSpace(r.UserID) == "" {
		return nil
	}
	name, ok := roleNameForEmoji(r.Emoji.Name)
	if !ok {
		return nil
	}
	// Order the reply with commands before any lookup can block. A reaction
	// never replaces the saved user request with the role menu ID.
	request := captureRequest(r.MessageID)
	request.roleReaction = true
	role, err := reactionRole(s, r, name)
	if err != nil {
		return err
	}

	// A previous attempt may have changed membership but failed to confirm.
	// Read the current roles before deciding whether another write is needed.
	member, err := s.GuildMember(r.GuildID, r.UserID)
	if err != nil {
		return err
	}
	if member == nil || member.User == nil || member.User.ID != r.UserID || member.Roles == nil {
		return errors.New("cannot verify member roles")
	}
	commandMu.RLock()
	action, confirmation := s.GuildMemberRoleRemove, lang.Role.ConfirmRemove
	if add {
		action, confirmation = s.GuildMemberRoleAdd, lang.Role.ConfirmAdd
	}
	commandMu.RUnlock()
	// The menu may have been cleared or replaced during the lookups.
	// Even a retry that needs only a confirmation must still be current.
	if !activeRoleMessage(r.MessageID) {
		return nil
	}
	if slices.Contains(member.Roles, role.ID) != add {
		if err := action(r.GuildID, r.UserID, role.ID); err != nil {
			return err
		}
		// The write succeeded. If the menu changed while it was in flight,
		// keep the membership change and leave the newer confirmation alone.
		if !activeRoleMessage(r.MessageID) {
			return nil
		}
	}

	text := fmt.Sprintf(confirmation, member.User.Username, role.Name)
	_, err = confirmWithChannelCheck(s, r.ChannelID, text, &request.channel, request)
	return errors.Wrapf(err, "while confirming roles for user %s", r.UserID)
}

// A conflict on one emoji must not disable other choices on a saved menu.
func roleNameForEmoji(emoji string) (string, bool) {
	if strings.TrimSpace(emoji) == "" {
		return "", false
	}
	var name string
	found := false
	for _, choice := range roles {
		if choice.Emoji != emoji {
			continue
		}
		if found && choice.Name != name {
			return "", false
		}
		name, found = choice.Name, true
	}
	return name, found
}

func reactionRole(s *discordgo.Session, r *discordgo.MessageReaction, name string) (*discordgo.Role, error) {
	msg, err := lookupStoredMessage(s, r.ChannelID, r.MessageID)
	if err != nil {
		return nil, err
	}
	if !authoredByBot(s, msg) || msg.ChannelID != r.ChannelID || (msg.GuildID != "" && msg.GuildID != r.GuildID) ||
		!menuMatchesRole(msg.Content, r.Emoji.Name, name) {
		return nil, errors.New("cannot verify role menu choice")
	}
	role, err := getRole(s, r.GuildID, name)
	return role, errors.Wrapf(err, "while finding role ID for reaction %s", r.Emoji.Name)
}

// The displayed menu may still be ambiguous after the configuration is fixed.
func menuMatchesRole(content, emoji, name string) bool {
	prefix := roleMenuLine(emoji, "")
	found := false
	for line := range strings.SplitSeq(content, "\n") {
		if displayed, ok := strings.CutPrefix(line, prefix); ok {
			if displayed != name {
				return false
			}
			found = true
		}
	}
	return found
}

func getRole(s *discordgo.Session, guildID, name string) (*discordgo.Role, error) {
	rls, err := s.GuildRoles(guildID)
	if err != nil {
		return nil, errors.Wrapf(err, "while getting roles for guild %s", guildID)
	}

	for _, rl := range rls {
		if rl == nil {
			return nil, errors.New("guild role list contains a null entry")
		}
		if name == rl.Name {
			// Never substitute a later same-name role for an invalid match.
			if strings.TrimSpace(rl.ID) == "" {
				return nil, errors.New("matching guild role has no ID")
			}
			return rl, nil
		}
	}

	return nil, errors.New("role " + name + " not found for guild " + guildID)
}
