package bot

import (
	"ACCPostminister/language"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/bwmarrin/discordgo"
)

var lang = language.Language{}
var commandMu sync.RWMutex
var languageMenuMu sync.Mutex // protects shared menu, channel, confirmation and request IDs
var roleSetupMu sync.Mutex    // serialize role commands from posting through activation
var selectingMenu string

func Run(s *discordgo.Session) error {
	log.Printf("Bot is now running. Hello!\nPress CTRL-C to exit . . .\n")

	sc := make(chan os.Signal, 1)
	signal.Notify(sc, syscall.SIGINT, syscall.SIGTERM, os.Interrupt, os.Kill)
	<-sc

	return nil
}

func messageCreate(s *discordgo.Session, m *discordgo.MessageCreate) {
	// Ignore all messages created by the bot itself, or outside the set botchannel
	request := captureRequest(m.ID)
	channel := request.channel
	if m.Author.ID == s.State.User.ID || (channel.id != "" && channel.id != m.ChannelID) {
		return
	}

	// A command must use the same language for lookup, authorization and replies.
	commandMu.RLock()
	defer commandMu.RUnlock()
	cmd, ok := commands[m.Content]
	if !ok {
		return
	}
	roleCommand := m.Content == lang.Role.Command
	if roleCommand {
		roleSetupMu.Lock()
		defer roleSetupMu.Unlock()
	}

	var expectedChannel *channelSnapshot
	switch m.Content {
	case lang.Cleanse.Command, lang.BotChannel.Command, lang.UnsetBotChannel.Command:
		// Channel commands advance their own revision for request cleanup.
		expectedChannel = &request.channel
	}
	var reply *discordgo.Message
	var effectErr error
	menuCommand := roleCommand || m.Content == lang.Language.Command
	guardSetup := menuCommand || m.Content == lang.BotChannel.Command
	var userBeforeSetup string
	rememberRequest := func() {
		languageMenuMu.Lock()
		userBeforeSetup = persistent.User
		languageMenuMu.Unlock()
	}
	actions := commandActions{
		deny: func(text string) error {
			_, err := s.ChannelMessageSend(m.ChannelID, text)
			return err
		},
		reply: func() error {
			// A newer command can finish during the acknowledgement or menu post.
			if menuCommand {
				rememberRequest()
			}
			if err := s.MessageReactionAdd(m.ChannelID, m.ID, lang.Reaction); err != nil {
				log.Printf("while reacting to command %s on channel %s: %v", m.Content, m.ChannelID, err)
			}
			var err error
			if roleCommand && persistent.PendingRole != nil {
				// Only an authorized retry can reach this point.
				expectedChannel = &channel
				if configuredChannel() != channel {
					return errors.New("bot channel changed before role menu lookup")
				}
				reply, err = pendingRoleMessage(s, m.ChannelID)
				return err
			}
			text, confirmation := cmd.response(s, m)
			if confirmation {
				reply, err = confirmWithChannelCheck(s, m.ChannelID, text, expectedChannel)
			} else {
				expectedChannel = &channel
				// The acknowledgement and the post can both outlive a channel change.
				if configuredChannel() != channel {
					return errors.New("bot channel changed before menu post")
				}
				reply, err = postCheckedMessage(s, m.ChannelID, text)
				if err == nil && configuredChannel() != channel {
					return errors.New("bot channel changed during menu post")
				}
			}
			// Menus and channel setup use the request destination when the
			// response omits it. Cleanse still requires an explicit channel.
			if err == nil && reply.ChannelID == "" && (!confirmation || m.Content == lang.BotChannel.Command) {
				reply.ChannelID = m.ChannelID
			}
			return err
		},
		cleanup: func() {
			// A stale command must leave the newer request alone.
			if errors.Is(effectErr, errHelpChanged) {
				return
			}
			languageMenuMu.Lock()
			previous := persistent.User
			// Channel setup must still own its confirmation as well as the request.
			if (guardSetup && previous != userBeforeSetup) || (m.Content == lang.BotChannel.Command && persistent.Confirmation != reply.ID) {
				languageMenuMu.Unlock()
				return
			}
			if previous == request.id || (expectedChannel != nil && !expectedChannel.currentLocked()) {
				languageMenuMu.Unlock()
				return
			}
			persistent.User = request.id
			languageMenuMu.Unlock()
			if err := deleteStoredMessage(s, m.ChannelID, previous, expectedChannel); err != nil {
				log.Printf("while cleaning up previous request: %v", err)
			}
		},
	}
	if cmd.check != nil {
		actions.check = func() string { return cmd.check(s, m.ChannelID) }
	}
	if cmd.effect != nil {
		actions.effect = func() {
			if m.Content == lang.BotChannel.Command {
				rememberRequest()
			}
			effectErr = cmd.effect(s, reply, request)
			if effectErr != nil {
				log.Printf("while processing effects of command %s on channel %s: %v", m.Content, m.ChannelID, effectErr)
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

	if err := langchg(s, r); err != nil {
		log.Printf("while processing reaction on channel %s: %v", r.ChannelID, err)
	}

	if activeRoleMessage(r.MessageID) {
		err := rolechange(s, r.MessageReaction, s.GuildMemberRoleAdd, lang.Role.ConfirmAdd)
		if err != nil {
			log.Printf("while processing reaction on channel %s: %v", r.ChannelID, err)
		}
	}
}

func activateLanguage(selection string, next language.Language) error {
	nextCommands, err := commandsFor(next)
	if err != nil {
		return err
	}
	commitLanguage(selection, next, nextCommands, "", "")
	return nil
}

// Return the reply to clean up. Startup has no menu and keeps the saved confirmation.
func commitLanguage(selection string, next language.Language, nextCommands map[string]command, menuID, replyID string) string {
	commandMu.Lock()
	defer commandMu.Unlock()
	// Match the lock order used when a command opens a language menu.
	languageMenuMu.Lock()
	defer languageMenuMu.Unlock()
	if menuID != "" && selectingMenu != menuID {
		// A newer selection took over while the post was in flight.
		return replyID
	}
	previous := persistent.Confirmation
	lang, persistent.Language, commands = next, selection, nextCommands
	if replyID != "" {
		persistent.Confirmation = replyID
	}
	return previous
}

func langchg(s *discordgo.Session, r *discordgo.MessageReactionAdd) error {
	id := r.MessageID
	languageMenuMu.Lock()
	if id == "" || id != persistent.LangMSG || id == selectingMenu || !isAdmin(r.UserID, persistent.AdminUsers) {
		languageMenuMu.Unlock()
		return nil
	}
	confirmed := persistent.PendingMenuDelete == id
	// An unrelated emoji must not supersede a selection awaiting its reply.
	// Cleanup retries do not need to load the language again.
	if !confirmed && language.Languages[r.Emoji.Name] == "" {
		languageMenuMu.Unlock()
		return fmt.Errorf("unknown language %q", r.Emoji.Name)
	}
	selectingMenu = id
	previous := persistent.PendingConfirmationDelete
	lookup := !confirmed || persistent.PendingConfirmationLookup
	languageMenuMu.Unlock()

	var err error
	if !confirmed {
		previous, err = applyLanguageSelection(s, r)
		confirmed = err == nil
	}
	if confirmed {
		previous, lookup, err = cleanupLanguageMenu(s, r.ChannelID, id, previous, lookup)
	}

	// A new menu can open while the original is being confirmed or deleted.
	languageMenuMu.Lock()
	defer languageMenuMu.Unlock()
	if selectingMenu == id {
		selectingMenu = ""
	}
	if confirmed && persistent.LangMSG == id {
		persistent.PendingConfirmationDelete = previous
		persistent.PendingConfirmationLookup = lookup
		if err != nil {
			persistent.PendingMenuDelete = id
		} else {
			persistent.LangMSG, persistent.PendingMenuDelete = "", ""
		}
	}
	return err
}

// Keep the active language and commands available until the new reply posts.
func applyLanguageSelection(s *discordgo.Session, r *discordgo.MessageReactionAdd) (string, error) {
	selection := r.Emoji.Name
	next, err := language.Load(selection)
	if err != nil {
		return "", err
	}
	nextCommands, err := commandsFor(next)
	if err != nil {
		return "", err
	}

	msg, err := postCheckedMessage(s, r.ChannelID, next.Language.ConfirmChange+selection)
	if err != nil {
		return "", err
	}
	return commitLanguage(selection, next, nextCommands, r.MessageID, msg.ID), nil
}

// Resume at the failed step. A failed lookup must not turn into a blind deletion.
func cleanupLanguageMenu(s *discordgo.Session, channelID, menu, previous string, lookup bool) (pending string, retryLookup bool, err error) {
	if previous != "" && lookup {
		_, err := s.ChannelMessage(channelID, previous)
		if messageMissing(err) {
			previous = ""
		} else if err != nil {
			return previous, true, err
		}
	}
	if previous != "" {
		if err := s.ChannelMessageDelete(channelID, previous); err != nil && !messageMissing(err) {
			return previous, false, err
		}
	}
	if err := s.ChannelMessageDelete(channelID, menu); err != nil && !messageMissing(err) {
		return "", false, err
	}
	return "", false, nil
}

func messageMissing(err error) bool {
	var rest *discordgo.RESTError
	return errors.As(err, &rest) && rest.Response != nil && rest.Response.StatusCode == http.StatusNotFound &&
		rest.Message != nil && rest.Message.Code == discordgo.ErrCodeUnknownMessage
}

func messageReactionRemove(s *discordgo.Session, r *discordgo.MessageReactionRemove) {
	if !activeRoleMessage(r.MessageID) || r.UserID == s.State.User.ID {
		return
	}

	err := rolechange(s, r.MessageReaction, s.GuildMemberRoleRemove, lang.Role.ConfirmRemove)
	if err != nil {
		log.Printf("while processing reaction on channel %s: %v", r.ChannelID, err)
	}
}
