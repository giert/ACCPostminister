package bot

import (
	"fmt"
	"slices"
	"strings"

	"github.com/bwmarrin/discordgo"
	"github.com/pkg/errors"
)

type roleAction func(guildID, userID, roleID string, options ...discordgo.RequestOption) error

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

func rolechange(s *discordgo.Session, r *discordgo.MessageReaction, action roleAction, confirmation string) error {
	if r.ChannelID == "" {
		return nil
	}
	rl, err := doRolechange(s, r, action)
	if err != nil {
		return err
	}

	usr, err := s.GuildMember(r.GuildID, r.UserID)
	if err != nil {
		return err
	}

	_, err = confirm(s, r.ChannelID, fmt.Sprintf(confirmation, usr.User.Username, rl))
	if err != nil {
		return errors.Wrapf(err, "while changing roles for user %s", r.UserID)
	}

	return nil
}

func doRolechange(s *discordgo.Session, r *discordgo.MessageReaction, action roleAction) (string, error) {
	for _, role := range roles {
		if role.Emoji == r.Emoji.Name {
			// Older startup discovery could save any message. Verify this
			// choice independently of the language used for the menu header.
			msg, err := lookupStoredMessage(s, r.ChannelID, r.MessageID)
			if err != nil {
				return "", err
			}
			if msg == nil || msg.ChannelID != r.ChannelID || msg.Author == nil || msg.Author.ID == "" || msg.Author.ID != s.State.User.ID ||
				!slices.Contains(strings.Split(msg.Content, "\n"), roleMenuLine(role.Emoji, role.Name)) {
				return "", errors.New("cannot verify role menu choice")
			}
			rl, err := getRole(s, r.GuildID, role.Name)
			if err != nil {
				return "", errors.Wrapf(err, "while finding role ID for reaction %s", r.Emoji.Name)
			}

			return role.Name, action(r.GuildID, r.UserID, rl.ID)
		}
	}
	return "", errors.New("role not found for reaction " + r.Emoji.Name)
}

func getRole(s *discordgo.Session, guildID, name string) (*discordgo.Role, error) {
	rls, err := s.GuildRoles(guildID)
	if err != nil {
		return nil, errors.Wrapf(err, "while getting roles for guild %s", guildID)
	}

	for _, rl := range rls {
		if name == rl.Name {
			return rl, nil
		}
	}

	return nil, errors.New("role " + name + " not found for guild " + guildID)
}
