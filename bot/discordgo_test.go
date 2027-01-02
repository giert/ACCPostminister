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

// Only the final participant event should reach the caller's normal assertions.
func sendAfterReady(t *testing.T, s *discordgo.Session, requests *[]string, user string, send func(string)) {
	t.Helper()
	state := s.State
	before, sequence, count := persistent, requestSequence, len(*requests)
	checkIgnored := func(sender string) {
		t.Helper()
		send(sender)
		if len(*requests) != count || !reflect.DeepEqual(persistent, before) || requestSequence != sequence {
			t.Fatalf("unexpected event processing: requests %v, state %+v, sequence %d to %d", *requests, persistent, sequence, requestSequence)
		}
	}
	s.State = discordgo.NewState()
	checkIgnored(user)
	s.State.User = &discordgo.User{ID: "  "}
	checkIgnored(user)
	s.State = nil
	checkIgnored(user)
	s.State = state
	checkIgnored(state.User.ID)
	send(user)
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

func TestCommandRequiresMessageFields(t *testing.T) {
	for _, tc := range []struct {
		name, command, id, channel string
		author                     *discordgo.User
	}{
		{"empty author ID", "unset", "request", "room", &discordgo.User{}},
		{"blank author ID", "ping", "request", "room", &discordgo.User{ID: " \t\n"}},
		{"missing author", "unset", "request", "room", nil},
		{"missing message ID", "unset", "", "room", &discordgo.User{ID: "admin"}},
		{"blank message ID", "ping", "   ", "room", &discordgo.User{ID: "guest"}},
		{"missing channel", "ping", "request", "", &discordgo.User{ID: "guest"}},
		{"blank channel", "set", "request", "   ", &discordgo.User{ID: "admin"}},
		{"guest without channel", "set", "request", "", &discordgo.User{ID: "guest"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			var calls []string
			s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
				if req.URL.String() == discordgo.EndpointChannel("room") && req.Method == "GET" {
					calls = append(calls, "GET room")
					return fakeResponse(200, `{"id":"room"}`), nil
				}
				action := req.Method + strings.TrimPrefix(req.URL.String(), discordgo.EndpointChannelMessages("room"))
				switch action {
				case "POST":
					var reply discordgo.MessageSend
					if err := json.NewDecoder(req.Body).Decode(&reply); err != nil {
						t.Fatal(err)
					}
					calls = append(calls, reply.Content)
					return fakeResponse(200, `{"id":"confirmed","channel_id":"room"}`), nil
				case "PUT/request/reactions/ack/@me", "DELETE/prior", "DELETE/previous":
					calls = append(calls, action)
					return fakeResponse(204, ""), nil
				case "GET/help":
					calls = append(calls, action)
					return fakeResponse(200, `{"id":"help","author":{"id":"self"}}`), nil
				case "GET/prior", "GET/previous":
					calls = append(calls, action)
					return fakeResponse(200, `{"id":"`+strings.TrimPrefix(action, "GET/")+`"}`), nil
				}
				t.Fatal("unexpected request", action)
				return nil, nil
			})
			l := testCommandLanguage()
			l.Reaction, l.AdminError, l.UnsetBotChannel.Response = "ack", "restricted", "unset confirmed"
			l.BotChannel.Response = "set confirmed"
			persistent = persistentData{AdminUsers: []string{"admin"}, Confirmation: "prior", User: "previous"}
			if tc.channel == "room" {
				persistent.Botchannel = "room"
			} else {
				// A channel filter would mask a malformed destination.
				persistent.Help = "help"
			}
			if err := activateLanguage("test", l); err != nil {
				t.Fatal(err)
			}
			event := &discordgo.MessageCreate{Message: &discordgo.Message{
				ID: tc.id, ChannelID: tc.channel, Content: tc.command, Author: tc.author,
			}}
			before, sequence := persistent, requestSequence
			messageCreate(s, event)
			if len(calls) != 0 || !reflect.DeepEqual(persistent, before) || requestSequence != sequence {
				t.Fatalf("malformed command: calls %v, state %+v, sequence %d to %d", calls, persistent, sequence, requestSequence)
			}

			event.ID, event.ChannelID, event.Author = "request", "room", &discordgo.User{ID: "guest"}
			wantState := before
			reply := "Pong!"
			if tc.command == "unset" || tc.command == "set" {
				messageCreate(s, event)
				if !reflect.DeepEqual(calls, []string{"restricted"}) || !reflect.DeepEqual(persistent, before) {
					t.Fatalf("guest denial: calls %v, state %+v", calls, persistent)
				}
				calls = nil
				event.Author = &discordgo.User{ID: "admin"}
				if tc.command == "set" {
					reply, wantState.Botchannel = "set confirmed", "room"
				} else {
					reply, wantState.Botchannel = "unset confirmed", ""
				}
			}
			messageCreate(s, event)
			wantState.User, wantState.Confirmation = "request", "confirmed"
			want := []string{"PUT/request/reactions/ack/@me", reply, "GET/prior", "DELETE/prior"}
			if tc.command == "set" {
				want = append(want, "GET room", "GET/help")
			}
			want = append(want, "GET/previous", "DELETE/previous")
			if !reflect.DeepEqual(calls, want) || !reflect.DeepEqual(persistent, wantState) {
				t.Fatalf("valid retry: calls %v, state %+v", calls, persistent)
			}
		})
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

func fakeRoleMember(roleID string, assigned bool) *http.Response {
	if assigned {
		return fakeResponse(200, `{"user":{"id":"member","username":"guest"},"roles":["`+roleID+`"]}`)
	}
	return fakeResponse(200, `{"user":{"id":"member","username":"guest"},"roles":[]}`)
}

func TestRoleConfirmationRetry(t *testing.T) {
	for _, method := range []string{"PUT", "DELETE"} {
		for _, tc := range []struct{ name, badRoles, changeAt, newMenu string }{
			{name: "switch"}, {name: "clear"}, {name: "restore"}, {name: "send denied"},
			{name: "menu replaced", changeAt: "lookup", newMenu: "replacement"},
			{name: "menu cleared", changeAt: "lookup"},
			{name: "menu replaced during write", changeAt: "write", newMenu: "replacement"},
			{name: "menu cleared during write", changeAt: "write"},
			{name: "menu replaced during post", changeAt: "post", newMenu: "replacement"},
			{name: "menu cleared during post", changeAt: "post"},
			{name: "member denied"}, {name: "missing roles"}, {name: "wrong member"},
			{name: "missing role ID", badRoles: `[{"name":"reader"},{"id":"other","name":"reader"}]`},
			{name: "blank role ID", badRoles: `[{"id":"  ","name":"reader"}]`},
			{name: "null role", badRoles: `[null,{"id":"role","name":"reader"}]`},
		} {
			scenario := tc.name
			t.Run(method+"/"+scenario, func(t *testing.T) {
				menuID := "menu"
				menuChanged := tc.changeAt != ""
				changeMenu := func() {
					languageMenuMu.Lock()
					persistent.Role, persistent.Confirmation, persistent.User = tc.newMenu, "notice", "newer"
					languageMenuMu.Unlock()
				}
				assigned := method == "DELETE"
				retry := false
				var changes, posts int
				var cleanup []string
				s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
					key := req.Method + " " + strings.TrimPrefix(req.URL.String(), discordgo.EndpointAPI)
					switch key {
					case "GET channels/room/messages/" + menuID:
						return fakeResponse(200, `{"id":"`+menuID+`","channel_id":"room","author":{"id":"self"},"content":"Choose\nchoice - reader"}`), nil
					case "GET guilds/group/roles":
						if !retry && tc.badRoles != "" {
							return fakeResponse(200, tc.badRoles), nil
						}
						return fakeResponse(200, `[{"id":"role","name":"reader"}]`), nil
					case "GET guilds/group/members/member":
						if !retry && tc.changeAt == "lookup" {
							changeMenu()
						}
						if !retry && tc.badRoles != "" {
							t.Error("member lookup after malformed role data")
						}
						if !retry && scenario == "member denied" {
							return fakeResponse(403, `{"code":50013}`), nil
						}
						if !retry && scenario == "missing roles" {
							return fakeResponse(200, `{"user":{"id":"member","username":"guest"}}`), nil
						}
						if !retry && scenario == "wrong member" {
							return fakeResponse(200, `{"user":{"id":"other","username":"other"},"roles":[]}`), nil
						}
						return fakeRoleMember("role", assigned), nil
					case method + " guilds/group/members/member/roles/role":
						changes++
						if !retry && tc.changeAt == "write" {
							changeMenu()
						}
						assigned = method == "PUT"
						return fakeResponse(204, ""), nil
					case "POST channels/room/messages":
						posts++
						if retry {
							return fakeResponse(200, `{"id":"fresh","channel_id":"room"}`), nil
						}
						if tc.changeAt == "post" {
							changeMenu()
							return fakeResponse(200, `{"id":"late","channel_id":"room"}`), nil
						}
						switch scenario {
						case "send denied":
							return fakeResponse(403, `{"code":50013}`), nil
						case "switch":
							changeBotChannel("other")
						case "clear":
							changeBotChannel("")
						case "restore":
							changeBotChannel("")
							changeBotChannel("room")
						}
						persistent.Confirmation, persistent.User = "notice", "newer"
						return fakeResponse(200, `{"id":"late","channel_id":"room"}`), nil
					case "GET channels/room/messages/notice", "GET channels/room/messages/prior":
						cleanup = append(cleanup, key)
						return fakeResponse(200, `{"id":"`+strings.TrimPrefix(key, "GET channels/room/messages/")+`","channel_id":"room"}`), nil
					case "DELETE channels/room/messages/notice", "DELETE channels/room/messages/prior":
						cleanup = append(cleanup, key)
						return fakeResponse(204, ""), nil
					}
					t.Fatal("unexpected request", key)
					return nil, nil
				})
				persistent = persistentData{Role: "menu", Botchannel: "room", Confirmation: "prior", AdminUsers: []string{"admin"}}
				roles = []struct{ Name, Emoji string }{{"reader", "choice"}}
				lang.Role.ConfirmAdd, lang.Role.ConfirmRemove = "%s added %s", "%s removed %s"
				react := func() {
					event := &discordgo.MessageReaction{
						GuildID: "group", UserID: "member", ChannelID: "room", MessageID: menuID,
						Emoji: discordgo.Emoji{Name: "choice"},
					}
					if method == "PUT" {
						messageReactionAdd(s, &discordgo.MessageReactionAdd{MessageReaction: event})
					} else {
						messageReactionRemove(s, &discordgo.MessageReactionRemove{MessageReaction: event})
					}
				}
				want := persistent
				wantChanges, wantPosts := 1, 1
				switch {
				case menuChanged:
					if tc.changeAt != "post" {
						wantPosts = 0
					}
					if tc.changeAt == "lookup" {
						wantChanges = 0
					}
					want.Role, want.Confirmation, want.User = tc.newMenu, "notice", "newer"
				case tc.badRoles != "", scenario == "member denied", scenario == "missing roles", scenario == "wrong member":
					wantChanges, wantPosts = 0, 0
				case scenario == "switch", scenario == "clear", scenario == "restore":
					want.Botchannel = map[string]string{"switch": "other", "clear": "", "restore": "room"}[scenario]
					want.Confirmation, want.User = "notice", "newer"
				}
				before := savedConfirmationSequence
				react()
				if changes != wantChanges || posts != wantPosts || len(cleanup) != 0 || !reflect.DeepEqual(persistent, want) {
					t.Fatalf("first reaction: changes %d, posts %d, cleanup %v, state %+v", changes, posts, cleanup, persistent)
				}
				if menuChanged && savedConfirmationSequence != before {
					t.Fatal("stale reaction advanced confirmation order")
				}

				changeBotChannel("room")
				if menuChanged {
					menuID = "replacement"
					if tc.newMenu == "" {
						persistent.Role = menuID
					}
					want.Role = menuID
				}
				retry = true
				react()
				target := " channels/room/messages/" + want.Confirmation
				want.Botchannel, want.Confirmation = "room", "fresh"
				if changes != 1 || assigned != (method == "PUT") || posts != wantPosts+1 ||
					!reflect.DeepEqual(cleanup, []string{"GET" + target, "DELETE" + target}) || !reflect.DeepEqual(persistent, want) {
					t.Fatalf("retry: changes %d, posts %d, cleanup %v, state %+v", changes, posts, cleanup, persistent)
				}
			})
		}
	}
}

func TestRoleConfirmationCleanup(t *testing.T) {
	for _, method := range []string{"PUT", "DELETE"} {
		for _, scenario := range []string{"ordinary", "now help", "now language menu"} {
			t.Run(method+"/"+scenario, func(t *testing.T) {
				assigned := method == "DELETE"
				var changes, posts int
				var cleanup []string
				s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
					key := req.Method + " " + strings.TrimPrefix(req.URL.String(), discordgo.EndpointAPI)
					switch key {
					case "GET channels/room/messages/menu":
						return fakeResponse(200, `{"id":"menu","channel_id":"room","author":{"id":"self"},"content":"Choose\nchoice - reader"}`), nil
					case "GET guilds/group/roles":
						return fakeResponse(200, `[{"id":"role","name":"reader"}]`), nil
					case "GET guilds/group/members/member":
						return fakeRoleMember("role", assigned), nil
					case method + " guilds/group/members/member/roles/role":
						changes++
						assigned = method == "PUT"
						return fakeResponse(204, ""), nil
					case "POST channels/room/messages":
						posts++
						if posts == 1 {
							return fakeResponse(200, `{"id":"first","channel_id":"room"}`), nil
						}
						return fakeResponse(200, `{"id":"fresh","channel_id":"room"}`), nil
					case "GET channels/room/messages/prior":
						cleanup = append(cleanup, key)
						// A different operation claims this message while the lookup is pending.
						languageMenuMu.Lock()
						switch scenario {
						case "now help":
							persistent.Help = "prior"
						case "now language menu":
							persistent.LangMSG, persistent.Confirmation, persistent.User = "prior", "notice", "newer"
						}
						languageMenuMu.Unlock()
						return fakeResponse(200, `{"id":"prior"}`), nil
					case "GET channels/room/messages/first", "GET channels/room/messages/notice":
						cleanup = append(cleanup, key)
						return fakeResponse(200, `{"id":"`+strings.TrimPrefix(key, "GET channels/room/messages/")+`"}`), nil
					case "DELETE channels/room/messages/prior", "DELETE channels/room/messages/first", "DELETE channels/room/messages/notice":
						cleanup = append(cleanup, key)
						return fakeResponse(204, ""), nil
					}
					t.Fatal("unexpected request", key)
					return nil, nil
				})
				persistent = persistentData{Botchannel: "room", Role: "menu", Confirmation: "prior", AdminUsers: []string{"admin"}}
				roles = []struct{ Name, Emoji string }{{"reader", "choice"}}
				lang.Role.ConfirmAdd, lang.Role.ConfirmRemove = "%s added %s", "%s removed %s"
				react := func() {
					event := &discordgo.MessageReaction{GuildID: "group", UserID: "member", ChannelID: "room",
						MessageID: "menu", Emoji: discordgo.Emoji{Name: "choice"}}
					if method == "PUT" {
						messageReactionAdd(s, &discordgo.MessageReactionAdd{MessageReaction: event})
					} else {
						messageReactionRemove(s, &discordgo.MessageReactionRemove{MessageReaction: event})
					}
				}
				want := persistent
				want.Confirmation = "first"
				expected := []string{"GET channels/room/messages/prior"}
				switch scenario {
				case "ordinary":
					expected = append(expected, "DELETE channels/room/messages/prior")
				case "now help":
					want.Help = "prior"
				case "now language menu":
					want.LangMSG, want.Confirmation, want.User = "prior", "notice", "newer"
				}
				react()
				if changes != 1 || posts != 1 || assigned != (method == "PUT") || !reflect.DeepEqual(cleanup, expected) || !reflect.DeepEqual(persistent, want) {
					t.Fatalf("changes %d, posts %d, cleanup %v, state %+v", changes, posts, cleanup, persistent)
				}
				cleanup = nil
				react()
				target := " channels/room/messages/" + want.Confirmation
				want.Confirmation = "fresh"
				if changes != 1 || posts != 2 || !reflect.DeepEqual(cleanup, []string{"GET" + target, "DELETE" + target}) || !reflect.DeepEqual(persistent, want) {
					t.Fatalf("fresh reaction: changes %d, posts %d, cleanup %v, state %+v", changes, posts, cleanup, persistent)
				}
			})
		}
	}
}

func TestIncompleteReactionEvents(t *testing.T) {
	var calls []string
	s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
		action := req.Method + strings.TrimPrefix(req.URL.String(), discordgo.EndpointChannelMessages("room"))
		calls = append(calls, action)
		return fakeResponse(204, ""), nil
	})
	persistent = persistentData{
		Botchannel: "room", AdminUsers: []string{"admin"}, Role: "roles", LangMSG: "languages",
		Confirmation: "confirmed", PendingMenuDelete: "languages", PendingConfirmationDelete: "prior",
	}
	before, sequence := persistent, requestSequence
	t.Run("add", func(t *testing.T) {
		messageReactionAdd(s, &discordgo.MessageReactionAdd{})
		messageReactionAdd(s, nil)
	})
	t.Run("remove", func(t *testing.T) {
		messageReactionRemove(s, &discordgo.MessageReactionRemove{})
		messageReactionRemove(s, nil)
	})
	if len(calls) != 0 || !reflect.DeepEqual(persistent, before) || requestSequence != sequence {
		t.Fatalf("incomplete event: calls %v, state %+v, sequence %d to %d", calls, persistent, sequence, requestSequence)
	}

	// Resuming cleanup requires an identified participant even with no admin list.
	for _, tc := range []struct {
		name    string
		admins  []string
		denied  []string
		allowed string
	}{
		{"configured", before.AdminUsers, []string{"guest"}, "admin"},
		{"empty list", nil, []string{" \t", ""}, "guest"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls = nil
			persistent = before
			persistent.AdminUsers = tc.admins
			want := persistent
			react := func(user string) {
				messageReactionAdd(s, &discordgo.MessageReactionAdd{MessageReaction: &discordgo.MessageReaction{
					ChannelID: "room", MessageID: "languages", UserID: user, Emoji: discordgo.Emoji{Name: "second"},
				}})
			}
			for _, user := range tc.denied {
				react(user)
				if len(calls) != 0 || !reflect.DeepEqual(persistent, want) {
					t.Fatalf("%q resumed cleanup: calls %v, state %+v", user, calls, persistent)
				}
			}
			react(tc.allowed)
			want.LangMSG, want.PendingMenuDelete, want.PendingConfirmationDelete = "", "", ""
			if !reflect.DeepEqual(calls, []string{"DELETE/prior", "DELETE/languages"}) || !reflect.DeepEqual(persistent, want) {
				t.Fatalf("%q retry: calls %v, state %+v", tc.allowed, calls, persistent)
			}
		})
	}
}

func TestRoleMenuLosesBotIdentity(t *testing.T) {
	var s *discordgo.Session
	lookups := 0
	s = offlineSession(t, func(req *http.Request) (*http.Response, error) {
		if req.Method != "GET" || req.URL.String() != discordgo.EndpointChannelMessage("room", "menu") {
			t.Fatal("unexpected action", req.Method, req.URL.Path)
		}
		lookups++
		s.State.User = nil
		return fakeResponse(200, `{"id":"menu","channel_id":"room","author":{"id":"self"},"content":"Choose\nchoice - reader"}`), nil
	})
	roles = []struct{ Name, Emoji string }{{"reader", "choice"}}
	before := persistentData{Role: "menu", Confirmation: "prior"}
	persistent = before
	messageReactionAdd(s, &discordgo.MessageReactionAdd{MessageReaction: &discordgo.MessageReaction{
		GuildID: "group", UserID: "member", ChannelID: "room", MessageID: "menu",
		Emoji: discordgo.Emoji{Name: "choice"},
	}})
	if lookups != 1 || !reflect.DeepEqual(persistent, before) {
		t.Fatalf("lookups %d, state %+v", lookups, persistent)
	}
}

func TestInvalidRoleEmoji(t *testing.T) {
	for _, method := range []string{"PUT", "DELETE"} {
		for _, tc := range []struct {
			name    string
			emoji   discordgo.Emoji
			reverse bool
		}{
			{"missing", discordgo.Emoji{}, false},
			{"blank", discordgo.Emoji{Name: "  "}, false},
			{"ID only", discordgo.Emoji{ID: "custom"}, false},
			{"shared writer first", discordgo.Emoji{Name: "shared"}, false},
			{"shared reader first", discordgo.Emoji{Name: "shared"}, true},
		} {
			t.Run(method+"/"+tc.name, func(t *testing.T) {
				var requests []string
				s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
					key := req.Method + " " + strings.TrimPrefix(req.URL.String(), discordgo.EndpointAPI)
					requests = append(requests, key)
					switch key {
					case "GET channels/room/messages/menu":
						return fakeResponse(200, `{"id":"menu","channel_id":"room","author":{"id":"self"},"content":"Choose\n`+tc.emoji.Name+` - writer\nshared - reader\nchoice - reader"}`), nil
					case "GET guilds/group/roles":
						return fakeResponse(200, `[{"id":"write","name":"writer"},{"id":"read","name":"reader"}]`), nil
					case "GET guilds/group/members/member":
						if method == "DELETE" {
							return fakeResponse(200, `{"user":{"id":"member","username":"guest"},"roles":["write","read"]}`), nil
						}
						return fakeRoleMember("read", false), nil
					case method + " guilds/group/members/member/roles/read":
						return fakeResponse(204, ""), nil
					case "POST channels/room/messages":
						return fakeResponse(200, `{"id":"confirmed","channel_id":"room"}`), nil
					case "GET channels/room/messages/notice":
						return fakeResponse(200, `{"id":"notice"}`), nil
					case "DELETE channels/room/messages/notice":
						return fakeResponse(204, ""), nil
					default:
						t.Fatal("unexpected request", key)
						return nil, nil
					}
				})
				// The configuration order must not decide which role a shared emoji grants.
				roles = []struct{ Name, Emoji string }{{"writer", tc.emoji.Name}, {"reader", "shared"}, {"reader", "choice"}}
				if tc.reverse {
					roles[0], roles[1] = roles[1], roles[0]
				}
				lang.Role.ConfirmAdd, lang.Role.ConfirmRemove = "%s added %s", "%s removed %s"
				persistent = persistentData{
					Role: "menu", User: "previous", Confirmation: "notice", AdminUsers: []string{"admin"},
					LangMSG: "languages", PendingMenuDelete: "languages", PendingConfirmationDelete: "prior",
				}
				react := func(emoji discordgo.Emoji) {
					event := &discordgo.MessageReaction{
						GuildID: "group", UserID: "member", ChannelID: "room", MessageID: "menu", Emoji: emoji,
					}
					if method == "PUT" {
						messageReactionAdd(s, &discordgo.MessageReactionAdd{MessageReaction: event})
					} else {
						messageReactionRemove(s, &discordgo.MessageReactionRemove{MessageReaction: event})
					}
				}
				want, sequence := persistent, requestSequence
				for range 2 {
					react(tc.emoji)
					if len(requests) != 0 || requestSequence != sequence || !reflect.DeepEqual(persistent, want) {
						t.Fatalf("invalid reaction: requests %v, state %+v", requests, persistent)
					}
				}
				react(discordgo.Emoji{Name: "choice"})
				want.Confirmation = "confirmed"
				expected := []string{
					"GET channels/room/messages/menu", "GET guilds/group/roles", "GET guilds/group/members/member",
					method + " guilds/group/members/member/roles/read", "POST channels/room/messages",
					"GET channels/room/messages/notice", "DELETE channels/room/messages/notice",
				}
				if !reflect.DeepEqual(requests, expected) || !reflect.DeepEqual(persistent, want) {
					t.Fatalf("valid reaction: requests %v, state %+v", requests, persistent)
				}
			})
		}
	}
}

func TestDiscordGoRoleReactions(t *testing.T) {
	for _, tc := range []struct{ name, channel, guild, member, menuGuild string }{
		{"missing channel", "", "group", "member", ""},
		{"blank channel", "   ", "group", "member", ""},
		{"missing guild", "room", "", "member", ""}, {"blank guild", "room", "  ", "member", ""},
		{"missing member", "room", "group", "", ""}, {"blank member", "room", "group", "  ", ""},
		{"conflicting guild", "room", "other", "member", "group"},
	} {
		for _, method := range []string{"PUT", "DELETE"} {
			t.Run(method+"/"+tc.name, func(t *testing.T) {
				var changes, posts int
				var requests []string
				s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
					key := req.Method + " " + strings.TrimPrefix(req.URL.String(), discordgo.EndpointAPI)
					requests = append(requests, key)
					switch key {
					case "GET channels/room/messages/menu":
						if tc.menuGuild != "" {
							return fakeResponse(200, `{"id":"menu","channel_id":"room","guild_id":"`+tc.menuGuild+`","author":{"id":"self"},"content":"Choose\nchoice - reader"}`), nil
						}
						return fakeResponse(200, `{"id":"menu","channel_id":"room","author":{"id":"self"},"content":"Choose\nchoice - reader"}`), nil
					case "GET guilds/group/roles":
						return fakeResponse(200, `[{"id":"role","name":"reader"}]`), nil
					case method + " guilds/group/members/member/roles/role":
						changes++
						return fakeResponse(204, ""), nil
					case "GET guilds/group/members/member":
						return fakeRoleMember("role", method == "DELETE"), nil
					case "POST channels/room/messages":
						posts++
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
				persistent = persistentData{Role: "menu", Confirmation: "prior", User: "previous", LangMSG: "languages", AdminUsers: []string{"admin"}}
				roles = []struct{ Name, Emoji string }{{"reader", "choice"}}
				// The event determines the operation even if the translations match.
				lang.Role.ConfirmAdd, lang.Role.ConfirmRemove = "%s %s", "%s %s"
				react := func(channel, guild, member string) {
					event := &discordgo.MessageReaction{
						GuildID: guild, UserID: member, ChannelID: channel, MessageID: "menu",
						Emoji: discordgo.Emoji{Name: "choice"},
					}
					if method == "PUT" {
						messageReactionAdd(s, &discordgo.MessageReactionAdd{MessageReaction: event})
					} else {
						messageReactionRemove(s, &discordgo.MessageReactionRemove{MessageReaction: event})
					}
				}
				want := persistent
				react(tc.channel, tc.guild, tc.member)
				var expected []string
				if tc.menuGuild != "" {
					expected = []string{"GET channels/room/messages/menu"}
				}
				if !reflect.DeepEqual(requests, expected) || !reflect.DeepEqual(persistent, want) {
					t.Fatalf("rejected event: requests %v, state %+v", requests, persistent)
				}
				sendAfterReady(t, s, &requests, "member", func(user string) {
					react("room", "group", user)
				})
				want.Confirmation = "confirmation"
				if changes != 1 || posts != 1 || !reflect.DeepEqual(persistent, want) {
					t.Fatalf("corrected event: requests %v, state %+v", requests, persistent)
				}
			})
		}
	}
}
