package bot

import (
	"ACCPostminister/language"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/bwmarrin/discordgo"
)

var lang = language.Language{}

func Run(s *discordgo.Session) error {
	log.Printf("Bot is now running. Hello!\nPress CTRL-C to exit . . .\n")

	sc := make(chan os.Signal, 1)
	signal.Notify(sc, syscall.SIGINT, syscall.SIGTERM, os.Interrupt, os.Kill)
	<-sc

	return nil
}

func messageCreate(s *discordgo.Session, m *discordgo.MessageCreate) {
	// Ignore all messages created by the bot itself, or outside the set botchannel
	if m.Author.ID == s.State.User.ID || (persistent.Botchannel != "" && persistent.Botchannel != m.ChannelID) {
		return
	}

	cmd, ok := commands[m.Content]
	if !ok {
		return
	}

	var reply *discordgo.Message
	actions := commandActions{
		deny: func(text string) error {
			_, err := s.ChannelMessageSend(m.ChannelID, text)
			return err
		},
		reply: func() error {
			if err := s.MessageReactionAdd(m.ChannelID, m.ID, lang.Reaction); err != nil {
				log.Printf("while reacting to command %s on channel %s: %v", m.Content, m.ChannelID, err)
			}
			text, confirmation := cmd.response(s, m)
			var err error
			if confirmation {
				reply, err = confirm(s, m.ChannelID, text)
			} else {
				reply, err = s.ChannelMessageSend(m.ChannelID, text)
			}
			return err
		},
		cleanup: func() {
			if validMessageID(s, m.ChannelID, persistent.User) {
				if err := s.ChannelMessageDelete(m.ChannelID, persistent.User); err != nil {
					log.Printf("while deleting message %s: %v", persistent.User, err)
				}
			}
			persistent.User = m.ID
		},
	}
	if cmd.effect != nil {
		actions.effect = func() {
			if err := cmd.effect(s, reply); err != nil {
				log.Printf("while processing effects of command %s on channel %s: %v", m.Content, m.ChannelID, err)
			}
		}
	}
	if err := dispatchCommand(cmd.adminOnly, m.Author.ID, persistent.AdminUsers, lang.AdminError, actions); err != nil {
		log.Printf("while sending response to command %s on channel %s: %v", m.Content, m.ChannelID, err)
	}
}

func messageReactionAdd(s *discordgo.Session, r *discordgo.MessageReactionAdd) {
	if r.UserID == s.State.User.ID {
		return
	}

	if r.MessageID == persistent.LangMSG {
		err := langchg(s, r)
		if err != nil {
			log.Printf("while processing reaction on channel %s: %v", r.ChannelID, err)
		}
	}

	if r.MessageID == persistent.Role {
		err := rolechange(s, r.MessageReaction, s.GuildMemberRoleAdd, lang.Role.ConfirmAdd)
		if err != nil {
			log.Printf("while processing reaction on channel %s: %v", r.ChannelID, err)
		}
	}
}

func langchg(s *discordgo.Session, r *discordgo.MessageReactionAdd) (err error) {
	persistent.Language = r.MessageReaction.Emoji.Name

	lang, err = language.Load(persistent.Language)
	if err != nil {
		return err
	}

	_, err = confirm(s, r.ChannelID, lang.Language.ConfirmChange+persistent.Language)
	if err != nil {
		return err
	}

	err = s.ChannelMessageDelete(r.ChannelID, persistent.LangMSG)
	if err != nil {
		return err
	}

	return nil
}

func messageReactionRemove(s *discordgo.Session, r *discordgo.MessageReactionRemove) {
	if r.MessageID != persistent.Role || r.UserID == s.State.User.ID {
		return
	}

	err := rolechange(s, r.MessageReaction, s.GuildMemberRoleRemove, lang.Role.ConfirmRemove)
	if err != nil {
		log.Printf("while processing reaction on channel %s: %v", r.ChannelID, err)
	}
}
