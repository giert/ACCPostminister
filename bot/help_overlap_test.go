package bot

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"ACCPostminister/language"

	"github.com/bwmarrin/discordgo"
)

func TestOverlappingHelpSetup(t *testing.T) {
	original := language.Languages
	t.Cleanup(func() { language.Languages = original })
	language.Languages = map[string]string{"one": "../testdata/second.json"}
	for _, scenario := range []string{"post", "pin", "retry", "restore", "menu"} {
		t.Run(scenario, func(t *testing.T) {
			var posts, pins, lookups, cleanup []string
			var overlap func()
			// Independent fake sessions let the second command finish while the
			// first response is outstanding, without sharing a rate limit bucket.
			session := func(id string) *discordgo.Session {
				return offlineSession(t, func(req *http.Request) (*http.Response, error) {
					key := req.Method + strings.TrimPrefix(req.URL.String(), discordgo.EndpointAPI+"channels/room")
					switch key {
					case "PUT/messages/" + id + "/reactions/ack/@me", "PUT/messages/new-menu/reactions/one/@me":
						return fakeResponse(204, ""), nil
					case "GET":
						return fakeResponse(200, `{"id":"room"}`), nil
					case "POST/messages":
						var msg discordgo.MessageSend
						if err := json.NewDecoder(req.Body).Decode(&msg); err != nil {
							t.Fatal(err)
						}
						if msg.Content == "set" || msg.Content == "unset" {
							return fakeResponse(200, `{"id":"reply-`+id+`"}`), nil
						}
						if msg.Content == "choose" {
							return fakeResponse(200, `{"id":"new-menu"}`), nil
						}
						if !strings.HasPrefix(msg.Content, "usage") {
							t.Fatal("unexpected post", msg.Content)
						}
						posts = append(posts, id)
						if id == "first" && scenario != "pin" {
							overlap()
						}
						return fakeResponse(200, `{"id":"help-`+id+`"}`), nil
					case "PUT/pins/help-first", "PUT/pins/help-second":
						pins = append(pins, id+" "+key)
						if id == "first" && scenario == "pin" {
							overlap()
						}
						if id == "first" && scenario == "retry" {
							return fakeResponse(403, `{"code":50013}`), nil
						}
						return fakeResponse(204, ""), nil
					case "GET/messages/help-first":
						lookups = append(lookups, id)
						return fakeResponse(200, `{"id":"help-first","author":{"id":"self"}}`), nil
					case "GET/messages/reply-first", "GET/messages/reply-second", "GET/messages/reply-clear":
						return fakeResponse(404, `{"code":10008}`), nil
					case "GET/messages/second", "GET/messages/clear":
						cleanup = append(cleanup, id+" "+key)
						return fakeResponse(404, `{"code":10008}`), nil
					}
					t.Fatal("unexpected request", id, key)
					return nil, nil
				})
			}
			sessions := map[string]*discordgo.Session{
				"first": session("first"), "second": session("second"),
				"clear": session("clear"), "retry": session("retry"),
			}
			l := testCommandLanguage()
			l.Reaction, l.BotChannel.Response, l.UnsetBotChannel.Response = "ack", "set", "unset"
			l.Help.Response, l.Language.Response = "usage", "choose"
			if err := activateLanguage("test", l); err != nil {
				t.Fatal(err)
			}
			persistent = persistentData{Botchannel: "room", AdminUsers: []string{"alice", "bob"}, Role: "roles", LangMSG: "language"}
			run := func(id, user, command string) {
				messageCreate(sessions[id], &discordgo.MessageCreate{Message: &discordgo.Message{
					ID: id, ChannelID: "room", Author: &discordgo.User{ID: user}, Content: command,
				}})
			}
			overlap = func() {
				if scenario == "menu" {
					// A menu replaces the request without changing the confirmation.
					run("second", "bob", "language")
					return
				}
				if scenario == "restore" {
					run("clear", "bob", "unset")
				}
				run("second", "bob", "set")
			}
			run("first", "alice", "set")

			wantPosts, wantPins := []string{"first"}, []string{"first PUT/pins/help-first"}
			var wantCleanup []string
			help, confirmation, menu := "help-first", "reply-second", "language"
			if scenario == "menu" {
				confirmation, menu = "reply-first", "new-menu"
			}
			if scenario == "restore" {
				wantPosts = append(wantPosts, "second")
				wantPins = []string{"second PUT/pins/help-second"}
				wantCleanup = []string{"second GET/messages/clear"}
				help = "help-second"
			}
			if !slices.Equal(posts, wantPosts) || !slices.Equal(pins, wantPins) || len(lookups) != 0 || !slices.Equal(cleanup, wantCleanup) ||
				persistent.Botchannel != "room" || persistent.User != "second" || persistent.Confirmation != confirmation ||
				persistent.Help != help || persistent.PendingHelpPin != (scenario == "retry") || persistent.Role != "roles" || persistent.LangMSG != menu {
				t.Fatalf("posts %v, pins %v, lookups %v, cleanup %v, state %+v", posts, pins, lookups, cleanup, persistent)
			}
			if scenario == "retry" {
				run("retry", "bob", "set")
				wantPins = append(wantPins, "retry PUT/pins/help-first")
				if !slices.Equal(posts, wantPosts) || !slices.Equal(pins, wantPins) || !slices.Equal(lookups, []string{"retry"}) ||
					!slices.Equal(cleanup, []string{"retry GET/messages/second"}) || persistent.User != "retry" ||
					persistent.Help != "help-first" || persistent.PendingHelpPin {
					t.Fatalf("retry posted %v, pinned %v, looked up %v, cleanup %v, state %+v", posts, pins, lookups, cleanup, persistent)
				}
			}
		})
	}
}
