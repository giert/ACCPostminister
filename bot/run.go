package bot

import (
	"ACCPostminister/language"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"

	"github.com/bwmarrin/discordgo"
)

var lang = language.Language{}
var commandMu sync.RWMutex
var languageMenuMu sync.Mutex   // protects shared menu, channel, confirmation and request IDs
var savedRequestSequence uint64 // guarded by languageMenuMu alongside persistent.User
var roleSetupMu sync.Mutex      // serialize role commands from posting through activation
var selectingMenu string

func Run(s *discordgo.Session) error {
	log.Printf("Bot is now running. Hello!\nPress CTRL-C to exit . . .\n")

	sc := make(chan os.Signal, 1)
	signal.Notify(sc, syscall.SIGINT, syscall.SIGTERM, os.Interrupt, os.Kill)
	<-sc

	return nil
}

// DiscordGo populates the bot user when it processes READY.
func botUserID(s *discordgo.Session) string {
	if s == nil || s.State == nil {
		return ""
	}
	state := s.State
	state.RLock()
	defer state.RUnlock()
	if state.User == nil || strings.TrimSpace(state.User.ID) == "" {
		return ""
	}
	return state.User.ID
}

func ignoreSender(s *discordgo.Session, userID string) bool {
	self := botUserID(s)
	return self == "" || userID == self
}

// A saved message lookup can finish after the session loses its identity.
func authoredByBot(s *discordgo.Session, msg *discordgo.Message) bool {
	return msg != nil && msg.Author != nil && msg.Author.ID != "" && msg.Author.ID == botUserID(s)
}

func messageCreate(s *discordgo.Session, m *discordgo.MessageCreate) {
	// Ignore malformed events before they can affect command ordering.
	if m == nil || m.Message == nil || m.Author == nil ||
		strings.TrimSpace(m.ID) == "" || strings.TrimSpace(m.Author.ID) == "" || strings.TrimSpace(m.ChannelID) == "" {
		return
	}
	if ignoreSender(s, m.Author.ID) {
		return
	}
	request := captureRequest(m.ID)
	// Keep the arrival revision through cleanup. Set and unset advance
	// their own request's revision when they change the channel.
	channel := &request.channel
	if channel.id != "" && channel.id != m.ChannelID {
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

	var reply *discordgo.Message
	var effectErr error
	actions := commandActions{
		deny: func(text string) error {
			_, err := s.ChannelMessageSend(m.ChannelID, text)
			return err
		},
		reply: func() error {
			if err := s.MessageReactionAdd(m.ChannelID, m.ID, lang.Reaction); err != nil {
				log.Printf("while reacting to command %s on channel %s: %v", m.Content, m.ChannelID, err)
			}
			var err error
			if roleCommand && persistent.PendingRole != nil {
				// Only an authorized retry can reach this point.
				if configuredChannel() != *channel {
					return errors.New("bot channel changed before role menu lookup")
				}
				reply, err = pendingRoleMessage(s, m.ChannelID)
				return err
			}
			text, confirmation := cmd.response(s, m)
			if confirmation {
				reply, err = confirmWithChannelCheck(s, m.ChannelID, text, channel, request)
			} else {
				// The acknowledgement and the post can both outlive a channel change.
				if configuredChannel() != *channel {
					return errors.New("bot channel changed before menu post")
				}
				reply, err = postCheckedMessage(s, m.ChannelID, text)
				if err == nil && configuredChannel() != *channel {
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
			// A different request may have finished while this one was posting.
			// Only a newer request can supersede this one.
			if request.sequence < savedRequestSequence || !channel.currentLocked() ||
				(m.Content == lang.BotChannel.Command && persistent.Confirmation != reply.ID) {
				languageMenuMu.Unlock()
				return
			}
			previous := persistent.User
			persistent.User = request.id
			savedRequestSequence = request.sequence
			languageMenuMu.Unlock()
			if previous == request.id {
				return
			}
			if err := deleteStoredMessage(s, m.ChannelID, previous, channel); err != nil {
				log.Printf("while cleaning up previous request: %v", err)
			}
		},
	}
	if cmd.check != nil {
		actions.check = func() string { return cmd.check(s, m.ChannelID) }
	}
	if cmd.effect != nil {
		actions.effect = func() {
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
	if r == nil || r.MessageReaction == nil || ignoreSender(s, r.UserID) {
		return
	}

	if err := langchg(s, r); err != nil {
		log.Printf("while processing reaction on channel %s: %v", r.ChannelID, err)
	}

	if activeRoleMessage(r.MessageID) {
		err := rolechange(s, r.MessageReaction, true)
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
	_, err = commitLanguage(selection, next, nextCommands, nil, "")
	return err
}

// Keep the destination and configuration revision from the authorized reaction.
type languageMenu struct {
	id, channelID string
	channel       channelSnapshot
}

// Return the reply to clean up. Startup has no menu and keeps the saved confirmation.
func commitLanguage(selection string, next language.Language, nextCommands map[string]command, menu *languageMenu, replyID string) (string, error) {
	commandMu.Lock()
	defer commandMu.Unlock()
	// Match the lock order used when a command opens a language menu.
	languageMenuMu.Lock()
	defer languageMenuMu.Unlock()
	if menu != nil {
		if !menu.channel.currentLocked() {
			return "", errLanguageChannelChanged
		}
		if selectingMenu != menu.id {
			// A newer selection took over while the post was in flight.
			return replyID, nil
		}
	}
	previous := persistent.Confirmation
	lang, persistent.Language, commands = next, selection, nextCommands
	if replyID != "" {
		persistent.Confirmation = replyID
	}
	return previous, nil
}

var errLanguageMenuChannel = errors.New("language menu is outside the configured channel")
var errLanguageChannelChanged = errors.New("bot channel changed during language confirmation")

func langchg(s *discordgo.Session, r *discordgo.MessageReactionAdd) error {
	if strings.TrimSpace(r.ChannelID) == "" || strings.TrimSpace(r.UserID) == "" {
		return nil
	}
	// Cleanup skips language lookup, but still requires an emoji.
	if strings.TrimSpace(r.Emoji.Name) == "" && strings.TrimSpace(r.Emoji.ID) == "" {
		return nil
	}
	id := r.MessageID
	languageMenuMu.Lock()
	if id == "" || id != persistent.LangMSG || id == selectingMenu || !isAdmin(r.UserID, persistent.AdminUsers) {
		languageMenuMu.Unlock()
		return nil
	}
	// Reject an old destination before claiming a selection or posting a reply.
	if persistent.Botchannel != "" && persistent.Botchannel != r.ChannelID {
		languageMenuMu.Unlock()
		return errLanguageMenuChannel
	}
	confirmed := persistent.PendingMenuDelete == id
	// An unrelated emoji must not supersede a selection awaiting its reply.
	// Cleanup retries do not need to load the language again.
	if !confirmed && language.Languages[r.Emoji.Name] == "" {
		languageMenuMu.Unlock()
		return fmt.Errorf("unknown language %q", r.Emoji.Name)
	}
	selectingMenu = id
	menu := languageMenu{id: id, channelID: r.ChannelID, channel: channelSnapshot{persistent.Botchannel, channelRevision}}
	previous := persistent.PendingConfirmationDelete
	lookup := !confirmed || persistent.PendingConfirmationLookup
	languageMenuMu.Unlock()

	var err error
	if !confirmed {
		previous, err = applyLanguageSelection(s, menu, r.Emoji.Name)
		confirmed = err == nil
	}
	if confirmed {
		previous, lookup, err = cleanupLanguageMenu(s, menu, previous, lookup)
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
func applyLanguageSelection(s *discordgo.Session, menu languageMenu, selection string) (string, error) {
	next, err := language.Load(selection)
	if err != nil {
		return "", err
	}
	nextCommands, err := commandsFor(next)
	if err != nil {
		return "", err
	}

	if configuredChannel() != menu.channel {
		return "", errLanguageChannelChanged
	}
	msg, err := postCheckedMessage(s, menu.channelID, next.Language.ConfirmChange+selection)
	if err != nil {
		return "", err
	}
	return commitLanguage(selection, next, nextCommands, &menu, msg.ID)
}

// Resume at the failed step. A failed lookup must not turn into a blind deletion.
func cleanupLanguageMenu(s *discordgo.Session, menu languageMenu, previous string, lookup bool) (pending string, retryLookup bool, err error) {
	missing := false
	if previous != "" && lookup {
		if configuredChannel() != menu.channel {
			return previous, true, errLanguageChannelChanged
		}
		msg, err := lookupStoredMessage(s, menu.channelID, previous)
		if err != nil {
			return previous, true, err
		}
		missing = msg == nil
	}
	// Recheck even on a direct deletion retry or a confirmed absence.
	current, keep := messageCleanupStatus(&menu.channel, previous)
	if !current {
		return previous, lookup, errLanguageChannelChanged
	}
	if previous != "" && !missing && !keep {
		if err := deleteFoundMessage(s, menu.channelID, previous); err != nil {
			return previous, false, err
		}
		if configuredChannel() != menu.channel {
			// Only the menu remains for an authorized retry.
			return "", false, errors.New("bot channel changed during language confirmation deletion")
		}
	}
	if err := deleteFoundMessage(s, menu.channelID, menu.id); err != nil {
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
	if r == nil || r.MessageReaction == nil || !activeRoleMessage(r.MessageID) || ignoreSender(s, r.UserID) {
		return
	}

	err := rolechange(s, r.MessageReaction, false)
	if err != nil {
		log.Printf("while processing reaction on channel %s: %v", r.ChannelID, err)
	}
}
