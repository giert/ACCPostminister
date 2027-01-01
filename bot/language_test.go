package bot

import (
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"ACCPostminister/language"

	"github.com/bwmarrin/discordgo"
)

func TestLanguageMenuReactions(t *testing.T) {
	original := language.Languages
	t.Cleanup(func() { language.Languages = original })
	language.Languages = map[string]string{"second": "../testdata/second.json"}

	for _, tc := range []struct {
		name    string
		channel string
		admins  []string
		allowed string
	}{
		{"configured", "room", []string{"opener", "admin"}, "admin"},
		{"unset channel", "", []string{"opener", "admin"}, "admin"},
		{"empty list", "", nil, "guest"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests []string
			s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
				key := req.Method + " " + strings.TrimPrefix(req.URL.String(), discordgo.EndpointAPI)
				requests = append(requests, key)
				switch key {
				case "PUT channels/room/messages/request/reactions/ack/@me",
					"PUT channels/room/messages/menu/reactions/second/@me",
					"DELETE channels/room/messages/previous", "DELETE channels/room/messages/prior",
					"DELETE channels/room/messages/menu":
					return fakeResponse(204, ""), nil
				case "GET channels/room/messages/previous":
					return fakeResponse(200, `{"id":"previous"}`), nil
				case "GET channels/room/messages/prior":
					return fakeResponse(200, `{"id":"prior"}`), nil
				case "POST channels/room/messages":
					var msg discordgo.MessageSend
					if err := json.NewDecoder(req.Body).Decode(&msg); err != nil {
						t.Fatal(err)
					}
					switch msg.Content {
					case "choose":
						return fakeResponse(200, `{"id":"menu","channel_id":"room"}`), nil
					case "selected second":
						return fakeResponse(200, `{"id":"confirmed","channel_id":"room"}`), nil
					}
					t.Fatalf("unexpected reply %q", msg.Content)
				}
				t.Fatalf("unexpected request %s", key)
				return nil, nil
			})
			persistent = persistentData{Botchannel: tc.channel, AdminUsers: tc.admins, User: "previous", Confirmation: "prior"}
			first := testCommandLanguage()
			first.Reaction, first.Language.Response = "ack", "choose"
			if err := activateLanguage("first", first); err != nil {
				t.Fatal(err)
			}
			sendAfterReady(t, s, &requests, "opener", func(user string) {
				messageCreate(s, &discordgo.MessageCreate{Message: &discordgo.Message{
					ID: "request", ChannelID: "room", Content: "language", Author: &discordgo.User{ID: user},
				}})
			})
			if persistent.LangMSG != "menu" {
				t.Fatal("language command did not open the menu")
			}
			requests = nil
			react := func(user, channel string) {
				messageReactionAdd(s, &discordgo.MessageReactionAdd{MessageReaction: &discordgo.MessageReaction{
					UserID: user, ChannelID: channel, MessageID: "menu", Emoji: discordgo.Emoji{Name: "second"},
				}})
			}
			checkIgnored := func(user, channel string) {
				t.Helper()
				before := persistent
				react(user, channel)
				if lang != first || !reflect.DeepEqual(persistent, before) || len(requests) != 0 {
					t.Fatalf("%q in %q left selection %q and made requests %v", user, channel, persistent.Language, requests)
				}
				checkCommandAccess(t, commands, "")
			}
			checkIgnored("", "room")
			checkIgnored(" \t", "room")
			if len(tc.admins) != 0 {
				checkIgnored("guest", "room")
			}
			if tc.channel != "" {
				// The menu is still visible in the original channel.
				changeBotChannel("other")
				checkIgnored(tc.allowed, "room")
				changeBotChannel(tc.channel)
			} else {
				checkIgnored(tc.allowed, "")
				checkIgnored(tc.allowed, "   ")
			}
			sendAfterReady(t, s, &requests, tc.allowed, func(user string) {
				react(user, "room")
			})
			want := []string{"POST channels/room/messages", "GET channels/room/messages/prior",
				"DELETE channels/room/messages/prior", "DELETE channels/room/messages/menu"}
			if persistent.Language != "second" || persistent.Confirmation != "confirmed" || !reflect.DeepEqual(requests, want) {
				t.Fatalf("allowed selection %q, confirmation %q, requests %v", persistent.Language, persistent.Confirmation, requests)
			}
			checkCommandAccess(t, commands, "second-")
		})
	}
}

func TestLanguageConfirmationFailure(t *testing.T) {
	original := language.Languages
	t.Cleanup(func() { language.Languages = original })
	language.Languages = map[string]string{"second": "../testdata/second.json"}

	for _, tc := range []struct {
		name            string
		status          int
		body, retryMenu string
	}{
		{"send rejected", http.StatusForbidden, `{"code":50013}`, "menu"},
		{"transport failure", 0, "", "menu"},
		{"missing reply ID", http.StatusOK, `{}`, "menu"},
		{"blank reply ID", http.StatusOK, `{"id":" \t\n","channel_id":"room"}`, "menu"},
		{"wrong reply channel", http.StatusOK, `{"id":"unrelated","channel_id":"elsewhere"}`, "menu"},
		{"null reply", http.StatusOK, `null`, "menu"},
		{"replacement", http.StatusForbidden, `{"code":50013}`, "fresh"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first := testCommandLanguage()
			first.Help.Response, first.AdminError = "first instructions", "first denial"
			var calls []string
			var attempts int
			s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
				action := req.Method + strings.TrimPrefix(req.URL.String(), discordgo.EndpointChannelMessages("room"))
				switch action {
				case "POST":
					var msg discordgo.MessageSend
					if err := json.NewDecoder(req.Body).Decode(&msg); err != nil {
						t.Fatal(err)
					}
					calls = append(calls, msg.Content)
					switch msg.Content {
					case "first denial":
						return fakeResponse(200, `{"id":"denied"}`), nil
					case "selected second":
						attempts++
						if lang != first || persistent.Language != "first" {
							t.Error("new language visible before confirmation succeeded")
						}
						if attempts == 1 {
							if tc.status == 0 {
								return nil, io.ErrUnexpectedEOF
							}
							return fakeResponse(tc.status, tc.body), nil
						}
						return fakeResponse(200, `{"id":"confirmed","channel_id":"room"}`), nil
					}
					t.Fatalf("unexpected reply %q", msg.Content)
				case "GET/prior":
					calls = append(calls, action)
					return fakeResponse(200, `{"id":"prior"}`), nil
				case "DELETE/prior", "DELETE/menu", "DELETE/fresh", "PUT/fresh/reactions/second/@me":
					calls = append(calls, action)
					return fakeResponse(204, ""), nil
				}
				t.Fatalf("unexpected request %s", action)
				return nil, nil
			})
			persistent = persistentData{AdminUsers: []string{"admin"}, LangMSG: "menu", Confirmation: "prior"}
			if err := activateLanguage("first", first); err != nil {
				t.Fatal(err)
			}
			reaction := func(user, menu string) *discordgo.MessageReactionAdd {
				return &discordgo.MessageReactionAdd{MessageReaction: &discordgo.MessageReaction{
					UserID: user, ChannelID: "room", MessageID: menu, Emoji: discordgo.Emoji{Name: "second"},
				}}
			}
			before := persistent
			err := langchg(s, reaction("admin", "menu"))
			if err == nil || lang != first || !reflect.DeepEqual(persistent, before) || !reflect.DeepEqual(calls, []string{"selected second"}) {
				t.Fatalf("failed send left language %q, confirmation %q, menu %q, requests %v, error %v",
					persistent.Language, persistent.Confirmation, persistent.LangMSG, calls, err)
			}
			checkCommandAccess(t, commands, "")
			if text, _ := commands["help"].response(s, nil); text != "first instructions" {
				t.Fatalf("previous help returned %q", text)
			}
			calls = nil
			messageReactionAdd(s, reaction("guest", "menu"))
			messageCreate(s, &discordgo.MessageCreate{Message: &discordgo.Message{
				ID: "request", ChannelID: "room", Content: "clean", Author: &discordgo.User{ID: "guest"},
			}})
			if !reflect.DeepEqual(calls, []string{"first denial"}) || !reflect.DeepEqual(persistent, before) {
				t.Fatalf("guest changed the pending selection or access checks: %v", calls)
			}
			if tc.retryMenu == "fresh" {
				if err := languageReactions(s, &discordgo.Message{ID: "fresh", ChannelID: "room"}, captureRequest("")); err != nil {
					t.Fatal(err)
				}
				calls = nil
				messageReactionAdd(s, reaction("admin", "menu"))
				if len(calls) != 0 || persistent.LangMSG != "fresh" {
					t.Fatal("stale retry touched replacement menu")
				}
			}
			calls = nil
			retry := reaction("admin", tc.retryMenu)
			messageReactionAdd(s, retry)
			messageReactionAdd(s, retry)
			want := []string{"selected second", "GET/prior", "DELETE/prior", "DELETE/" + tc.retryMenu}
			if !reflect.DeepEqual(calls, want) || persistent.Language != "second" || persistent.Confirmation != "confirmed" || persistent.LangMSG != "" {
				t.Fatalf("authorized retry did not finish exactly once: %v", calls)
			}
			checkCommandAccess(t, commands, "second-")
		})
	}
}

func TestLanguageConfirmationChannelChange(t *testing.T) {
	original := language.Languages
	t.Cleanup(func() { language.Languages = original })
	language.Languages = map[string]string{"second": "../testdata/second.json"}
	for _, tc := range []struct{ name, destination, menu string }{
		{"switched", "other", "menu"},
		{"cleared", "", "menu"},
		{"restored", "room", "menu"},
		{"replacement", "room", "fresh"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			retry := false
			s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
				action := req.Method + strings.TrimPrefix(req.URL.String(), discordgo.EndpointChannelMessages("room"))
				calls = append(calls, action)
				switch action {
				case "POST":
					if retry {
						return fakeResponse(200, `{"id":"confirmed","channel_id":"room"}`), nil
					}
					if tc.destination == "room" {
						changeBotChannel("")
					}
					changeBotChannel(tc.destination)
					persistent.Confirmation, persistent.LangMSG = "newer", tc.menu
					return fakeResponse(200, `{"id":"late","channel_id":"room"}`), nil
				case "GET/newer":
					if tc.destination == "other" {
						// A reply in the other channel cannot be found in this one.
						return fakeResponse(404, `{"code":10008}`), nil
					}
					return fakeResponse(200, `{"id":"newer","channel_id":"room"}`), nil
				case "DELETE/newer", "DELETE/menu", "DELETE/fresh":
					return fakeResponse(204, ""), nil
				}
				t.Fatal("unexpected request", action)
				return nil, nil
			})
			persistent = persistentData{Botchannel: "room", AdminUsers: []string{"admin"}, LangMSG: "menu", Confirmation: "prior"}
			first := testCommandLanguage()
			if err := activateLanguage("first", first); err != nil {
				t.Fatal(err)
			}
			event := &discordgo.MessageReactionAdd{MessageReaction: &discordgo.MessageReaction{
				UserID: "admin", ChannelID: "room", MessageID: "menu", Emoji: discordgo.Emoji{Name: "second"},
			}}
			want := persistent
			want.Botchannel, want.Confirmation, want.LangMSG = tc.destination, "newer", tc.menu
			if err := langchg(s, event); err == nil || lang != first || !reflect.DeepEqual(persistent, want) || !reflect.DeepEqual(calls, []string{"POST"}) {
				t.Fatalf("late confirmation: %v, calls %v, state %+v", err, calls, persistent)
			}
			checkCommandAccess(t, commands, "")

			changeBotChannel("room")
			retry, calls = true, nil
			if tc.menu != "menu" {
				messageReactionAdd(s, event) // The old menu cannot claim the replacement.
			}
			event.MessageID = tc.menu
			messageReactionAdd(s, event)
			messageReactionAdd(s, event)
			want.Botchannel, want.Language, want.Confirmation, want.LangMSG = "room", "second", "confirmed", ""
			expected := []string{"POST", "GET/newer"}
			if tc.destination != "other" {
				expected = append(expected, "DELETE/newer")
			}
			expected = append(expected, "DELETE/"+tc.menu)
			if !reflect.DeepEqual(persistent, want) || !reflect.DeepEqual(calls, expected) {
				t.Fatalf("retry: calls %v, state %+v", calls, persistent)
			}
			checkCommandAccess(t, commands, "second-")
		})
	}
}

func TestDelayedConfirmationBeforeReplacementSelection(t *testing.T) {
	original := language.Languages
	t.Cleanup(func() { language.Languages = original })
	language.Languages = map[string]string{"second": "../testdata/second.json", "third": "../testdata/third.json"}
	event := func(menu, user, choice string) *discordgo.MessageReactionAdd {
		return &discordgo.MessageReactionAdd{MessageReaction: &discordgo.MessageReaction{
			UserID: user, ChannelID: "room", MessageID: menu, Emoji: discordgo.Emoji{Name: choice},
		}}
	}
	for _, tc := range []struct{ name, user, choice, channel string }{
		{"replacement only", "", "", ""},
		{"guest reaction", "guest", "third", "room"},
		{"unrelated reaction", "admin", "unrelated", "room"},
		{"wrong channel", "admin", "third", "other"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			var fresh *discordgo.Session
			transport := func(req *http.Request) (*http.Response, error) {
				action := req.Method + strings.TrimPrefix(req.URL.String(), discordgo.EndpointChannelMessages("room"))
				switch action {
				case "PUT/fresh/reactions/second/@me", "PUT/fresh/reactions/third/@me":
					return fakeResponse(204, ""), nil
				case "POST":
					var msg discordgo.MessageSend
					if err := json.NewDecoder(req.Body).Decode(&msg); err != nil {
						t.Fatal(err)
					}
					calls = append(calls, msg.Content)
					switch msg.Content {
					case "selected second":
						// Finish opening the replacement while the old post is in flight.
						if err := languageReactions(fresh, &discordgo.Message{ID: "fresh", ChannelID: "room"}, captureRequest("")); err != nil {
							t.Fatal(err)
						}
						if tc.user != "" {
							reaction := event("fresh", tc.user, tc.choice)
							reaction.ChannelID = tc.channel
							messageReactionAdd(fresh, reaction)
						}
						if persistent.Language != "first" || persistent.Confirmation != "prior" || persistent.LangMSG != "fresh" {
							t.Fatal("replacement changed the selection before the reply arrived")
						}
						checkCommandAccess(t, commands, "")
						return fakeResponse(200, `{"id":"late"}`), nil
					case "selected third":
						return fakeResponse(200, `{"id":"latest"}`), nil
					}
				case "GET/prior", "GET/late":
					calls = append(calls, action)
					return fakeResponse(200, `{"id":"`+strings.TrimPrefix(action, "GET/")+`"}`), nil
				case "DELETE/prior", "DELETE/old", "DELETE/late", "DELETE/fresh":
					calls = append(calls, action)
					return fakeResponse(204, ""), nil
				}
				t.Fatal("unexpected request", action)
				return nil, nil
			}
			old := offlineSession(t, transport)
			fresh = offlineSession(t, transport)
			persistent = persistentData{Botchannel: "room", AdminUsers: []string{"admin"}, LangMSG: "old", Confirmation: "prior"}
			if err := activateLanguage("first", testCommandLanguage()); err != nil {
				t.Fatal(err)
			}
			messageReactionAdd(old, event("old", "admin", "second"))
			want := []string{"selected second", "GET/prior", "DELETE/prior", "DELETE/old"}
			if persistent.Language != "second" || persistent.Confirmation != "late" || persistent.LangMSG != "fresh" || !reflect.DeepEqual(calls, want) {
				t.Fatalf("language %q, confirmation %q, menu %q, calls %v", persistent.Language, persistent.Confirmation, persistent.LangMSG, calls)
			}
			checkCommandAccess(t, commands, "second-")
			if text, _ := commands["second-help"].response(old, nil); text != "second instructions" {
				t.Fatalf("delayed reply left help %q", text)
			}
			calls = nil
			messageReactionAdd(old, event("old", "admin", "second"))
			messageReactionAdd(fresh, event("fresh", "admin", "third"))
			messageReactionAdd(fresh, event("fresh", "admin", "third"))
			want = []string{"selected third", "GET/late", "DELETE/late", "DELETE/fresh"}
			if persistent.Language != "third" || persistent.Confirmation != "latest" || persistent.LangMSG != "" || !reflect.DeepEqual(calls, want) {
				t.Fatalf("replacement left language %q, confirmation %q, menu %q, calls %v", persistent.Language, persistent.Confirmation, persistent.LangMSG, calls)
			}
			checkCommandAccess(t, commands, "third-")
		})
	}
}

func TestDelayedLanguageRetryKeepsNewerSelection(t *testing.T) {
	original := language.Languages
	t.Cleanup(func() { language.Languages = original })
	// Distinct selections share the valid translations. Their confirmation IDs must stay separate.
	language.Languages = map[string]string{"second": "../testdata/second.json", "newer": "../testdata/second.json"}
	event := func(menu, selection string) *discordgo.MessageReactionAdd {
		return &discordgo.MessageReactionAdd{MessageReaction: &discordgo.MessageReaction{
			UserID: "admin", ChannelID: "room", MessageID: menu, Emoji: discordgo.Emoji{Name: selection},
		}}
	}
	var deleted []string
	cleanup := func(req *http.Request) (*http.Response, error) {
		path := strings.TrimPrefix(req.URL.String(), discordgo.EndpointChannelMessages("room")+"/")
		switch req.Method {
		case "PUT":
			return fakeResponse(204, ""), nil
		case "GET":
			return fakeResponse(200, `{"id":"`+path+`"}`), nil
		case "DELETE":
			deleted = append(deleted, path)
			return fakeResponse(204, ""), nil
		}
		t.Fatal("unexpected request", req.Method, path)
		return nil, nil
	}
	fresh := offlineSession(t, func(req *http.Request) (*http.Response, error) {
		if req.Method == "POST" {
			return fakeResponse(200, `{"id":"new-reply"}`), nil
		}
		return cleanup(req)
	})
	attempts := 0
	s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
		if req.Method != "POST" {
			return cleanup(req)
		}
		attempts++
		if attempts == 1 {
			return fakeResponse(403, `{"code":50013}`), nil
		}
		if err := languageReactions(fresh, &discordgo.Message{ID: "fresh", ChannelID: "room"}, captureRequest("")); err != nil {
			t.Fatal(err)
		}
		messageReactionAdd(fresh, event("fresh", "newer"))
		return fakeResponse(200, `{"id":"late-reply"}`), nil
	})
	persistent = persistentData{AdminUsers: []string{"admin"}, LangMSG: "menu", Confirmation: "prior"}
	if err := activateLanguage("first", testCommandLanguage()); err != nil {
		t.Fatal(err)
	}
	retry := event("menu", "second")
	if err := langchg(s, retry); err == nil {
		t.Fatal("expected a rejected send")
	}
	messageReactionAdd(s, retry)
	want := []string{"prior", "fresh", "late-reply", "menu"}
	if persistent.Language != "newer" || persistent.Confirmation != "new-reply" || !reflect.DeepEqual(deleted, want) {
		t.Fatalf("language %q, confirmation %q, deleted %v", persistent.Language, persistent.Confirmation, deleted)
	}
}

func TestLanguageMenuReplay(t *testing.T) {
	original := language.Languages
	t.Cleanup(func() { language.Languages = original })
	language.Languages = map[string]string{"second": "../testdata/second.json"}

	for _, when := range []string{"after deletion", "during confirmation", "during missing menu cleanup"} {
		t.Run(when, func(t *testing.T) {
			reaction := func(id string) *discordgo.MessageReactionAdd {
				return &discordgo.MessageReactionAdd{MessageReaction: &discordgo.MessageReaction{
					UserID: "admin", MessageID: id, ChannelID: "room", Emoji: discordgo.Emoji{Name: "second"},
				}}
			}
			old := reaction("menu")
			duplicate := offlineSession(t, func(*http.Request) (*http.Response, error) {
				t.Fatal("in-flight duplicate attempted a request")
				return nil, nil
			})
			var calls, confirmations int
			var deleted []string
			var openMenu func()
			s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
				calls++
				key := req.Method + " " + strings.TrimPrefix(req.URL.String(), discordgo.EndpointAPI)
				switch key {
				case "POST channels/room/messages":
					confirmations++
					if confirmations == 1 {
						messageReactionAdd(duplicate, old)
						if when == "during confirmation" {
							openMenu()
						}
						return fakeResponse(200, `{"id":"first-reply","channel_id":"room"}`), nil
					}
					return fakeResponse(200, `{"id":"next-reply","channel_id":"room"}`), nil
				case "PUT channels/room/messages/fresh/reactions/second/@me":
					return fakeResponse(204, ""), nil
				case "GET channels/room/messages/prior", "GET channels/room/messages/first-reply":
					return fakeResponse(200, `{"id":"`+strings.TrimPrefix(key, "GET channels/room/messages/")+`"}`), nil
				case "DELETE channels/room/messages/prior", "DELETE channels/room/messages/first-reply":
					return fakeResponse(204, ""), nil
				case "DELETE channels/room/messages/menu", "DELETE channels/room/messages/fresh":
					deleted = append(deleted, strings.TrimPrefix(key, "DELETE channels/room/messages/"))
					if when == "during missing menu cleanup" && len(deleted) == 1 {
						openMenu()
						return fakeResponse(http.StatusNotFound, `{"code":10008}`), nil
					}
					return fakeResponse(204, ""), nil
				default:
					t.Fatalf("unexpected request %s", key)
					return nil, nil
				}
			})
			persistent = persistentData{AdminUsers: []string{"admin"}, LangMSG: "menu", Confirmation: "prior"}
			openMenu = func() {
				if err := languageReactions(s, &discordgo.Message{ID: "fresh", ChannelID: "room"}, captureRequest("")); err != nil {
					t.Fatal(err)
				}
			}
			messageReactionAdd(s, old)
			if confirmations != 1 || !reflect.DeepEqual(deleted, []string{"menu"}) {
				t.Fatalf("first selection had %d confirmation posts and deleted menus %v", confirmations, deleted)
			}
			before, count := persistent, calls
			messageReactionAdd(s, old)
			if calls != count || !reflect.DeepEqual(before, persistent) {
				t.Fatalf("replay made %d requests, total confirmations %d, deleted menus %v", calls-count, confirmations, deleted)
			}
			if when == "after deletion" {
				if persistent.LangMSG != "" {
					t.Fatal("deleted menu ID is still active")
				}
				openMenu()
			}
			messageReactionAdd(s, reaction("fresh"))
			if confirmations != 2 || persistent.Confirmation != "next-reply" || persistent.LangMSG != "" || !reflect.DeepEqual(deleted, []string{"menu", "fresh"}) {
				t.Fatalf("fresh selection left %d confirmations and deleted menus %v", confirmations, deleted)
			}
		})
	}
}

func TestLanguageMenuDeleteRetry(t *testing.T) {
	original := language.Languages
	t.Cleanup(func() { language.Languages = original })
	for _, tc := range []struct {
		name, failedDelete string
		replace            bool
	}{
		{"menu retry", "DELETE/menu", false},
		{"menu replacement", "DELETE/menu", true},
		{"prior confirmation retry", "DELETE/prior", false},
		{"prior confirmation replacement", "DELETE/prior", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			language.Languages = map[string]string{"second": "../testdata/second.json"}
			var requests []string
			var posts, attempts int
			s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
				path := strings.TrimPrefix(req.URL.String(), discordgo.EndpointChannelMessages("room"))
				action := req.Method + path
				requests = append(requests, action)
				if action == tc.failedDelete {
					attempts++
					if attempts <= 2 {
						return fakeResponse(http.StatusForbidden, `{"message":"deletion failed"}`), nil
					}
				}
				switch action {
				case "POST":
					posts++
					if posts == 1 {
						return fakeResponse(200, `{"id":"confirmed","channel_id":"room"}`), nil
					}
					return fakeResponse(200, `{"id":"next","channel_id":"room"}`), nil
				case "GET/prior", "GET/confirmed":
					return fakeResponse(200, `{"id":"`+strings.TrimPrefix(action, "GET/")+`"}`), nil
				case "DELETE/menu", "DELETE/prior", "DELETE/confirmed", "DELETE/fresh", "PUT/fresh/reactions/third/@me":
				default:
					t.Fatalf("unexpected request %s %s", req.Method, path)
				}
				return fakeResponse(204, ""), nil
			})
			persistent = persistentData{LangMSG: "menu", AdminUsers: []string{"admin"}, Confirmation: "prior"}
			reaction := func(user, menu string, emoji discordgo.Emoji) *discordgo.MessageReactionAdd {
				return &discordgo.MessageReactionAdd{MessageReaction: &discordgo.MessageReaction{
					UserID: user, ChannelID: "room", MessageID: menu, Emoji: emoji,
				}}
			}
			second := discordgo.Emoji{Name: "second"}
			err := langchg(s, reaction("admin", "menu", second))
			wantInitial := []string{"POST", "GET/prior", "DELETE/prior"}
			if tc.failedDelete == "DELETE/menu" {
				wantInitial = append(wantInitial, "DELETE/menu")
			}
			if err == nil || !reflect.DeepEqual(requests, wantInitial) || persistent.Language != "second" || persistent.LangMSG != "menu" {
				t.Fatalf("expected failed deletion after confirmation, got %v and %v", err, requests)
			}
			if persistent.Confirmation != "confirmed" {
				t.Errorf("retained confirmation %q after posting the new reply", persistent.Confirmation)
			}
			// Round-trip only the synthetic state in memory, including the failed deletion.
			saved, err := json.Marshal(persistent)
			if err != nil {
				t.Fatal(err)
			}
			persistent = persistentData{}
			if err := json.Unmarshal(saved, &persistent); err != nil {
				t.Fatal(err)
			}
			before := persistent
			requests = nil
			// A confirmed selection still needs a real reaction to resume cleanup.
			current, sequence := lang, requestSequence
			for _, emoji := range []discordgo.Emoji{{}, {Name: " ", ID: "\t"}} {
				messageReactionAdd(s, reaction("admin", "menu", emoji))
				if len(requests) != 0 || !reflect.DeepEqual(persistent, before) || lang != current || requestSequence != sequence {
					t.Fatalf("empty emoji changed the selection or retried cleanup: %v, %+v", requests, persistent)
				}
				checkCommandAccess(t, commands, "second-")
			}
			if err := langchg(s, reaction("guest", "menu", second)); err != nil || len(requests) != 0 || !reflect.DeepEqual(persistent, before) {
				t.Fatalf("guest retried cleanup or changed state: %v, %v", err, requests)
			}
			if tc.replace {
				language.Languages = map[string]string{"third": "../testdata/third.json"}
				if err := languageReactions(s, &discordgo.Message{ID: "fresh", ChannelID: "room"}, captureRequest("")); err != nil {
					t.Fatal(err)
				}
				if persistent.PendingMenuDelete != "" || persistent.PendingConfirmationDelete != "" {
					t.Fatal("replacement retained old cleanup state")
				}
				requests = nil
				if err := langchg(s, reaction("admin", "menu", second)); err != nil || len(requests) != 0 || persistent.LangMSG != "fresh" {
					t.Fatalf("stale retry touched replacement: %v, %v", err, requests)
				}
				want := []string{"POST", "GET/confirmed", "DELETE/confirmed", "DELETE/fresh"}
				err := langchg(s, reaction("admin", "fresh", discordgo.Emoji{Name: "third"}))
				if err != nil || persistent.Language != "third" || !reflect.DeepEqual(requests, want) {
					t.Fatalf("replacement left language %q after requests %v: %v", persistent.Language, requests, err)
				}
				checkCommandAccess(t, commands, "third-")
				if posts != 2 || persistent.Confirmation != "next" || persistent.LangMSG != "" {
					t.Fatal("replacement failed to retain the new reply and close its menu")
				}
				return
			}
			// A custom emoji ID alone still identifies a reaction for cleanup.
			err = langchg(s, reaction("admin", "menu", discordgo.Emoji{ID: "custom"}))
			if err == nil || !reflect.DeepEqual(requests, []string{tc.failedDelete}) || !reflect.DeepEqual(persistent, before) {
				t.Fatalf("failed retry sent %v, total confirmations %d, error %v", requests, posts, err)
			}
			// Cleanup must work even if the language file is no longer available.
			language.Languages["second"] = "../testdata/missing.json"
			requests = nil
			err = langchg(s, reaction("admin", "menu", second))
			want := []string{tc.failedDelete}
			if tc.failedDelete == "DELETE/prior" {
				want = append(want, "DELETE/menu")
			}
			if err != nil || !reflect.DeepEqual(requests, want) || persistent.Confirmation != "confirmed" {
				t.Fatalf("expected %v, got %v, %v", want, requests, err)
			}
			if persistent.LangMSG != "" || persistent.PendingMenuDelete != "" || persistent.PendingConfirmationDelete != "" || posts != 1 || attempts != 3 {
				t.Fatalf("cleanup incomplete after %d confirmations and %d attempts", posts, attempts)
			}
			checkCommandAccess(t, commands, "second-")
		})
	}
}

func TestLanguageCleanupProtectedConfirmation(t *testing.T) {
	original := language.Languages
	t.Cleanup(func() { language.Languages = original })
	language.Languages = map[string]string{"second": "../testdata/second.json"}

	for _, scenario := range []string{"ordinary", "during lookup", "before retry"} {
		t.Run(scenario, func(t *testing.T) {
			var calls []string
			s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
				action := req.Method + strings.TrimPrefix(req.URL.String(), discordgo.EndpointChannelMessages("room"))
				calls = append(calls, action)
				switch action {
				case "POST":
					return fakeResponse(200, `{"id":"confirmed","channel_id":"room"}`), nil
				case "GET/prior":
					if scenario == "during lookup" {
						languageMenuMu.Lock()
						persistent.Help, persistent.Confirmation = "prior", "newer"
						languageMenuMu.Unlock()
					}
					return fakeResponse(200, `{"id":"prior","channel_id":"room"}`), nil
				case "DELETE/prior":
					if scenario == "before retry" {
						return fakeResponse(403, `{"code":50013}`), nil
					}
					return fakeResponse(204, ""), nil
				case "DELETE/menu":
					return fakeResponse(204, ""), nil
				}
				t.Fatal("unexpected request", action)
				return nil, nil
			})
			persistent = persistentData{Botchannel: "room", AdminUsers: []string{"admin"}, LangMSG: "menu", Confirmation: "prior"}
			react := func(user string) error {
				return langchg(s, &discordgo.MessageReactionAdd{MessageReaction: &discordgo.MessageReaction{
					UserID: user, ChannelID: "room", MessageID: "menu", Emoji: discordgo.Emoji{Name: "second"},
				}})
			}
			want := persistent
			want.Language, want.Confirmation = "second", "confirmed"
			err := react("admin")
			expected := []string{"POST", "GET/prior"}
			switch scenario {
			case "ordinary":
				expected = append(expected, "DELETE/prior")
			case "during lookup":
				want.Help, want.Confirmation = "prior", "newer"
			case "before retry":
				want.PendingMenuDelete, want.PendingConfirmationDelete = "menu", "prior"
				expected = append(expected, "DELETE/prior")
				if err == nil || !reflect.DeepEqual(calls, expected) || !reflect.DeepEqual(persistent, want) {
					t.Fatalf("failed deletion: %v, calls %v, state %+v", err, calls, persistent)
				}
				persistent.Role, want.Role = "prior", "prior"
				if err := react("guest"); err != nil || !reflect.DeepEqual(calls, expected) || !reflect.DeepEqual(persistent, want) {
					t.Fatalf("guest retry: %v, calls %v, state %+v", err, calls, persistent)
				}
				err = react("admin")
				want.PendingMenuDelete, want.PendingConfirmationDelete = "", ""
			}
			want.LangMSG = ""
			expected = append(expected, "DELETE/menu")
			if err != nil || !reflect.DeepEqual(calls, expected) || !reflect.DeepEqual(persistent, want) {
				t.Fatalf("cleanup: %v, calls %v, state %+v", err, calls, persistent)
			}
			if err := react("admin"); err != nil || !reflect.DeepEqual(calls, expected) || !reflect.DeepEqual(persistent, want) {
				t.Fatalf("replay: %v, calls %v, state %+v", err, calls, persistent)
			}
			checkCommandAccess(t, commands, "second-")
		})
	}
}

func TestLanguageCleanupChannelChange(t *testing.T) {
	for _, tc := range []struct {
		name, destination, interrupt string
		missing, replace             bool
	}{
		{"switched", "other", "GET/prior", false, false},
		{"cleared", "", "GET/prior", false, false},
		{"restored", "room", "GET/prior", false, false},
		{"missing after restore", "room", "GET/prior", true, false},
		{"replacement", "other", "GET/prior", false, true},
		{"replacement after missing", "other", "GET/prior", true, true},
		{"restored during deletion", "room", "DELETE/prior", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			var want persistentData
			retry := false
			s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
				action := req.Method + strings.TrimPrefix(req.URL.String(), discordgo.EndpointChannelMessages("room"))
				calls = append(calls, action)
				if !retry && action == tc.interrupt {
					if tc.destination == "room" {
						changeBotChannel("")
					}
					changeBotChannel(tc.destination)
					persistent.Confirmation = "newer"
					if tc.replace {
						persistent.LangMSG = "replacement"
						persistent.PendingMenuDelete, persistent.PendingConfirmationDelete = "", ""
						persistent.PendingConfirmationLookup = false
					}
					want = persistent // State when the outdated response returns.
					if tc.missing {
						return fakeResponse(404, `{"code":10008}`), nil
					}
				}
				switch action {
				case "GET/prior":
					return fakeResponse(200, `{"id":"prior","channel_id":"room"}`), nil
				case "DELETE/prior", "DELETE/menu":
					return fakeResponse(204, ""), nil
				}
				t.Fatal("unexpected request", action)
				return nil, nil
			})
			persistent = persistentData{
				Botchannel: "room", AdminUsers: []string{"admin"}, Language: "second",
				Confirmation: "confirmed", LangMSG: "menu", PendingMenuDelete: "menu",
				PendingConfirmationDelete: "prior", PendingConfirmationLookup: true,
			}
			event := &discordgo.MessageReactionAdd{MessageReaction: &discordgo.MessageReaction{
				UserID: "admin", ChannelID: "room", MessageID: "menu", Emoji: discordgo.Emoji{Name: "second"},
			}}
			err := langchg(s, event)
			initial := []string{"GET/prior"}
			if tc.interrupt == "DELETE/prior" {
				initial = append(initial, "DELETE/prior")
				want.PendingConfirmationDelete, want.PendingConfirmationLookup = "", false
			}
			if err == nil || !reflect.DeepEqual(calls, initial) || !reflect.DeepEqual(persistent, want) {
				t.Fatalf("stale cleanup: %v, calls %v, state %+v", err, calls, persistent)
			}
			if tc.destination == "other" && !tc.replace {
				calls = nil
				if err := langchg(s, event); err == nil || len(calls) != 0 || !reflect.DeepEqual(persistent, want) {
					t.Fatalf("retry in inactive channel: %v, calls %v, state %+v", err, calls, persistent)
				}
			}
			changeBotChannel("room")
			want.Botchannel = "room"
			retry, calls = true, nil
			var expected []string
			if !tc.replace {
				expected = []string{"DELETE/menu"}
				if tc.interrupt == "GET/prior" {
					expected = []string{"GET/prior", "DELETE/prior", "DELETE/menu"}
				}
				want.LangMSG, want.PendingMenuDelete, want.PendingConfirmationDelete = "", "", ""
				want.PendingConfirmationLookup = false
			}
			if err := langchg(s, event); err != nil || !reflect.DeepEqual(calls, expected) || !reflect.DeepEqual(persistent, want) {
				t.Fatalf("retry: %v, calls %v, state %+v", err, calls, persistent)
			}
		})
	}
}

func TestLanguageMenuMissingMessages(t *testing.T) {
	original := language.Languages
	t.Cleanup(func() { language.Languages = original })
	language.Languages = map[string]string{"second": "../testdata/second.json"}

	const missing = `{"code":10008,"message":"Unknown Message"}`
	const denied = `{"code":50013,"message":"Missing Permissions"}`
	for _, tc := range []struct {
		name, action string
		status       int
		body         string
		pending      bool
	}{
		{"prior already absent", "GET/prior", 404, missing, false},
		{"prior disappeared before deletion", "DELETE/prior", 404, missing, false},
		{"menu already absent", "DELETE/menu", 404, missing, false},
		{"prior lookup denied", "GET/prior", 403, denied, true},
		{"null prior", "GET/prior", 200, `null`, true},
		{"missing prior ID", "GET/prior", 200, `{"channel_id":"room"}`, true},
		{"wrong prior ID", "GET/prior", 200, `{"id":"other","channel_id":"room"}`, true},
		{"wrong prior channel", "GET/prior", 200, `{"id":"prior","channel_id":"elsewhere"}`, true},
		{"prior deletion denied", "DELETE/prior", 403, denied, true},
		{"menu deletion denied", "DELETE/menu", 403, denied, true},
		{"unknown channel", "DELETE/menu", 404, `{"code":10003}`, true},
		{"unrecognized response", "DELETE/prior", 404, "not JSON", true},
		{"inconsistent status", "DELETE/menu", 403, missing, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests []string
			retry := false
			// A malformed success is followed by a valid match on recovery.
			foundOnRetry := tc.action == "GET/prior" && tc.status == http.StatusOK
			s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
				action := req.Method + strings.TrimPrefix(req.URL.String(), discordgo.EndpointChannelMessages("room"))
				requests = append(requests, action)
				if !retry && action == tc.action {
					return fakeResponse(tc.status, tc.body), nil
				}
				switch action {
				case "POST":
					return fakeResponse(200, `{"id":"confirmed","channel_id":"room"}`), nil
				case "GET/prior":
					if retry && !foundOnRetry {
						return fakeResponse(http.StatusNotFound, missing), nil
					}
					return fakeResponse(200, `{"id":"prior"}`), nil
				case "DELETE/prior", "DELETE/menu":
					if retry && !foundOnRetry {
						return fakeResponse(http.StatusNotFound, missing), nil
					}
					return fakeResponse(204, ""), nil
				default:
					t.Fatalf("unexpected request %s", action)
					return nil, nil
				}
			})
			persistent = persistentData{AdminUsers: []string{"admin"}, LangMSG: "menu", Confirmation: "prior"}
			event := &discordgo.MessageReactionAdd{MessageReaction: &discordgo.MessageReaction{
				UserID: "admin", ChannelID: "room", MessageID: "menu", Emoji: discordgo.Emoji{Name: "second"},
			}}
			err := langchg(s, event)
			want := []string{"POST", "GET/prior"}
			if tc.action != "GET/prior" {
				want = append(want, "DELETE/prior")
			}
			if !tc.pending || tc.action == "DELETE/menu" {
				want = append(want, "DELETE/menu")
			}
			if !reflect.DeepEqual(requests, want) || (err != nil) != tc.pending {
				t.Fatalf("got %v and %v, want %v with pending cleanup %t", requests, err, want, tc.pending)
			}
			if tc.pending {
				if persistent.PendingMenuDelete != "menu" || persistent.LangMSG != "menu" {
					t.Fatal("failed cleanup lost the pending menu")
				}
				if tc.action == "GET/prior" {
					if persistent.Confirmation != "confirmed" || persistent.PendingConfirmationDelete != "prior" || !persistent.PendingConfirmationLookup {
						t.Fatal("failed lookup lost the confirmation or its pending lookup")
					}
					before := persistent
					requests = nil
					event.UserID = "guest"
					if err := langchg(s, event); err != nil || len(requests) != 0 || !reflect.DeepEqual(persistent, before) {
						t.Fatalf("guest retried cleanup: %v and %v", requests, err)
					}
					event.UserID = "admin"
					if err := langchg(s, event); err == nil || !reflect.DeepEqual(requests, []string{"GET/prior"}) || !reflect.DeepEqual(persistent, before) {
						t.Fatalf("failed lookup retry got %v and %v", requests, err)
					}
				}
				retry, requests = true, nil
				want = []string{"DELETE/menu"}
				if foundOnRetry {
					want = []string{"GET/prior", "DELETE/prior", "DELETE/menu"}
				} else if tc.action != "DELETE/menu" {
					want = []string{tc.action, "DELETE/menu"}
				}
				if err := langchg(s, event); err != nil || !reflect.DeepEqual(requests, want) {
					t.Fatalf("recovery got %v and %v, want %v", requests, err, want)
				}
			}
			if persistent.Confirmation != "confirmed" || persistent.LangMSG != "" || persistent.PendingMenuDelete != "" || persistent.PendingConfirmationDelete != "" || persistent.PendingConfirmationLookup {
				t.Fatal("cleanup did not retain the new confirmation and clear pending IDs")
			}
			requests = nil
			messageReactionAdd(s, event)
			if len(requests) != 0 {
				t.Fatalf("stale replay sent %v", requests)
			}
		})
	}
}

func TestLanguageSwitchRefreshesCommands(t *testing.T) {
	original := language.Languages
	t.Cleanup(func() { language.Languages = original })
	language.Languages = map[string]string{"second": "../testdata/second.json"}

	var replies []string
	var requests int
	s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
		requests++
		switch req.Method + " " + strings.TrimPrefix(req.URL.String(), discordgo.EndpointAPI) {
		case "POST channels/room/messages":
			var msg discordgo.MessageSend
			if err := json.NewDecoder(req.Body).Decode(&msg); err != nil {
				t.Fatal(err)
			}
			replies = append(replies, msg.Content)
			return fakeResponse(200, `{"id":"reply","channel_id":"room"}`), nil
		case "GET channels/room/messages/prior":
			return fakeResponse(200, `{"id":"prior"}`), nil
		case "DELETE channels/room/messages/prior", "DELETE channels/room/messages/menu":
			return fakeResponse(204, ""), nil
		default:
			t.Fatalf("unexpected request %s %s", req.Method, req.URL.Path)
			return nil, nil
		}
	})
	persistent = persistentData{LangMSG: "menu", Confirmation: "prior", AdminUsers: []string{"admin"}}
	first := testCommandLanguage()
	first.AdminError = "first denial"
	first.Help.Command, first.Cleanse.Command = "first-help", "first-clean"
	if err := activateLanguage("first", first); err != nil {
		t.Fatal(err)
	}
	if commands["first-help"].response == nil || !commands["first-clean"].adminOnly {
		t.Fatal("initial command registration failed")
	}
	event := &discordgo.MessageReactionAdd{MessageReaction: &discordgo.MessageReaction{
		UserID: "admin", ChannelID: "room", MessageID: "menu", Emoji: discordgo.Emoji{Name: "second"},
	}}
	if err := langchg(s, event); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(replies, []string{"selected second"}) {
		t.Fatalf("unexpected confirmation %q", replies)
	}

	checkCommands := func() {
		t.Helper()
		if persistent.Language != "second" {
			t.Fatalf("active language %q, want second", persistent.Language)
		}
		checkCommandAccess(t, commands, "second-")
		if text, _ := commands["second-help"].response(s, nil); text != "second instructions" {
			t.Fatalf("unexpected help response %q", text)
		}
		calls, count := requests, len(replies)
		messageCreate(s, &discordgo.MessageCreate{Message: &discordgo.Message{
			ID: "request", ChannelID: "room", Content: "second-clean", Author: &discordgo.User{ID: "guest"},
		}})
		if requests != calls+1 || len(replies) != count+1 || replies[count] != "second denial" {
			t.Fatalf("expected one denial, got %d requests and replies %q", requests-calls, replies[count:])
		}
	}
	checkCommands()
	// The successful selection closed the first menu. Failed reloads can retry on a new one.
	persistent.LangMSG = "retry"
	event.MessageID = persistent.LangMSG
	for _, tc := range []struct{ name, want string }{
		{"missing", "read language file"},
		{"conflict", "duplicate command name"},
		{"blank", "blank command name"},
	} {
		language.Languages["second"] = "../testdata/" + tc.name + ".json"
		before, selection, calls := lang, persistent, requests
		err := langchg(s, event)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s reload returned %v, want %q", tc.name, err, tc.want)
		}
		if lang != before || !reflect.DeepEqual(persistent, selection) || requests != calls {
			t.Fatalf("%s reload changed state or attempted a request", tc.name)
		}
		checkCommands()
	}
}

func TestFailedLanguageChangeKeepsSelection(t *testing.T) {
	s := offlineSession(t, func(*http.Request) (*http.Response, error) {
		t.Fatal("a failed language load must not confirm or delete messages")
		return nil, nil
	})
	persistent = persistentData{Language: "previous", LangMSG: "menu", Confirmation: "prior"}
	lang = language.Language{AdminError: "previous denial"}
	before, selection := lang, persistent
	event := &discordgo.MessageReactionAdd{MessageReaction: &discordgo.MessageReaction{
		UserID: "guest", ChannelID: "room", MessageID: "menu", Emoji: discordgo.Emoji{Name: "unknown"},
	}}
	if err := langchg(s, event); err == nil {
		t.Fatal("expected a language load error")
	}
	if lang != before || !reflect.DeepEqual(persistent, selection) {
		t.Fatal("failed selection changed the active language or saved IDs")
	}
}
