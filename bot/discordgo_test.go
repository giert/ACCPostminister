package bot

import (
	"encoding/json"
	"io/ioutil"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"
)

// Exercise the real DiscordGo request builder without opening a gateway or socket.
type fakeTransport func(*http.Request) (*http.Response, error)

func (f fakeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func offlineSession(t *testing.T, transport fakeTransport) *discordgo.Session {
	t.Helper()
	s, err := discordgo.New("")
	if err != nil {
		t.Fatal(err)
	}
	s.Client = &http.Client{Transport: transport}
	s.State.User = &discordgo.User{ID: "self"}
	configureSession(s)

	oldLang, oldPersistent, oldRoles, oldCommands := lang, persistent, roles, commands
	t.Cleanup(func() {
		lang, persistent, roles, commands = oldLang, oldPersistent, oldRoles, oldCommands
	})
	return s
}

func fakeResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     make(http.Header),
		Body:       ioutil.NopCloser(strings.NewReader(body)),
	}
}

// Simulate a competing channel command inside a fake response.
func changeBotChannel(id string) {
	channel := configuredChannel()
	if err := channel.changeTo(id); err != nil {
		panic(err)
	}
}

func TestDiscordGoIntents(t *testing.T) {
	s := offlineSession(t, func(*http.Request) (*http.Response, error) {
		t.Fatal("session configuration attempted a request")
		return nil, nil
	})
	want := discordgo.IntentGuilds | discordgo.IntentGuildMessages | discordgo.IntentGuildMessageReactions |
		discordgo.IntentDirectMessages | discordgo.IntentDirectMessageReactions | discordgo.IntentMessageContent
	if s.Identify.Intents != want {
		t.Fatalf("gateway intents = %v, want %v", s.Identify.Intents, want)
	}
}

func TestDiscordGoPermissionDenied(t *testing.T) {
	t.Run("translated", func(t *testing.T) { checkDenial(t, "restricted", "restricted") })
	t.Run("blank translation", func(t *testing.T) { checkDenial(t, "  ", "This command requires an administrator.") })
}

func checkDenial(t *testing.T, translation, want string) {
	t.Helper()
	var calls int
	s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
		calls++
		if req.Method != "POST" || req.URL.String() != discordgo.EndpointChannelMessages("room") {
			t.Fatalf("unexpected action %s %s", req.Method, req.URL.Path)
		}
		var msg discordgo.MessageSend
		if err := json.NewDecoder(req.Body).Decode(&msg); err != nil || msg.Content != want {
			t.Fatalf("unexpected denial %q, error %v", msg.Content, err)
		}
		return fakeResponse(200, `{"id":"reply","channel_id":"room"}`), nil
	})
	next := testCommandLanguage()
	next.AdminError = translation
	if err := activateLanguage("test", next); err != nil {
		t.Fatal(err)
	}
	persistent = persistentData{AdminUsers: []string{"admin"}, Botchannel: "room", Confirmation: "prior", User: "previous"}
	before := persistent
	messageCreate(s, &discordgo.MessageCreate{Message: &discordgo.Message{
		ID: "request", ChannelID: "room", Content: "clean", Author: &discordgo.User{ID: "guest"},
	}})
	if calls != 1 || !reflect.DeepEqual(persistent, before) {
		t.Fatalf("denial attempted %d requests, state changed %t", calls, !reflect.DeepEqual(persistent, before))
	}
}

func TestDiscordGoRoleReactions(t *testing.T) {
	for _, method := range []string{"PUT", "DELETE"} {
		t.Run(method, func(t *testing.T) {
			changes := 0
			s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
				key := req.Method + " " + strings.TrimPrefix(req.URL.String(), discordgo.EndpointAPI)
				switch key {
				case "GET channels/room/messages/menu":
					return fakeResponse(200, `{"id":"menu","channel_id":"room","author":{"id":"self"},"content":"Choose\nchoice - reader"}`), nil
				case "GET guilds/group/roles":
					return fakeResponse(200, `[{"id":"role","name":"reader"}]`), nil
				case method + " guilds/group/members/member/roles/role":
					changes++
					return fakeResponse(204, ""), nil
				case "GET guilds/group/members/member":
					return fakeResponse(200, `{"user":{"username":"guest"}}`), nil
				case "POST channels/room/messages":
					return fakeResponse(200, `{"id":"confirmation","channel_id":"room"}`), nil
				case "GET channels/room/messages/prior":
					return fakeResponse(200, `{"id":"prior"}`), nil
				case "DELETE channels/room/messages/prior":
					return fakeResponse(204, ""), nil
				default:
					t.Fatalf("unexpected request %s", key)
					return nil, nil
				}
			})
			persistent = persistentData{Role: "menu", Confirmation: "prior", AdminUsers: []string{"admin"}}
			roles = []struct{ Name, Emoji string }{{"reader", "choice"}}
			// The event determines the operation even if the translations match.
			lang.Role.ConfirmAdd, lang.Role.ConfirmRemove = "%s %s", "%s %s"
			event := &discordgo.MessageReaction{
				GuildID: "group", UserID: "member", ChannelID: "room", MessageID: "menu",
				Emoji: discordgo.Emoji{Name: "choice"},
			}
			if method == "PUT" {
				messageReactionAdd(s, &discordgo.MessageReactionAdd{MessageReaction: event})
			} else {
				messageReactionRemove(s, &discordgo.MessageReactionRemove{MessageReaction: event})
			}
			if changes != 1 || persistent.Confirmation != "confirmation" {
				t.Fatalf("got %d role changes and confirmation %q", changes, persistent.Confirmation)
			}
		})
	}
}
