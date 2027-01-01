package bot

import (
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"

	"ACCPostminister/language"

	"github.com/bwmarrin/discordgo"
)

func TestMenuPostChannel(t *testing.T) {
	original := language.Languages
	t.Cleanup(func() { language.Languages = original })
	language.Languages = map[string]string{"second": "../testdata/second.json"}
	testMenuPostChannel(t, "language", "second")
	testMenuPostChannel(t, "role", "one")
}

func testMenuPostChannel(t *testing.T, command, emoji string) {
	t.Helper()
	const ack, post = "PUT room/messages/request/reactions/ack/@me", "POST room/messages"
	for _, tc := range []struct{ scenario, changeDuring, destination string }{
		{"room", "", "room"},
		{"omitted", "", "room"},
		{"acknowledgement", ack, ""},
		{"switched", post, "other"},
		{"cleared", post, ""},
		{"restored", post, "room"},
	} {
		t.Run(command+"/"+tc.scenario, func(t *testing.T) {
			var calls []string
			candidateChannel := "elsewhere"
			if tc.changeDuring != "" {
				candidateChannel = "room"
			}
			retry := false
			s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
				action := req.Method + " " + strings.TrimPrefix(req.URL.String(), discordgo.EndpointAPI+"channels/")
				calls = append(calls, action)
				if !retry && action == tc.changeDuring {
					// A newer command finishes before the original response returns.
					if tc.destination == "room" {
						changeBotChannel("")
					}
					changeBotChannel(tc.destination)
					persistent.User, persistent.Confirmation = "newer", "notice"
					persistent.LangMSG = "newer-menu"
				}
				switch action {
				case post:
					if !retry {
						return fakeResponse(200, `{"id":"candidate","channel_id":"`+candidateChannel+`"}`), nil
					}
					if tc.scenario == "omitted" {
						return fakeResponse(200, `{"id":"fresh"}`), nil
					}
					return fakeResponse(200, `{"id":"fresh","channel_id":"room"}`), nil
				case "GET room/messages/newer", "GET room/messages/previous":
					id := strings.TrimPrefix(action, "GET room/messages/")
					return fakeResponse(200, `{"id":"`+id+`","channel_id":"room"}`), nil
				case ack, "PUT room/messages/fresh/reactions/" + emoji + "/@me",
					"DELETE room/messages/previous", "DELETE room/messages/newer":
					return fakeResponse(204, ""), nil
				}
				t.Fatal("unexpected request", action)
				return nil, nil
			})
			l := testCommandLanguage()
			l.Reaction, l.Language.Response, l.Role.Response = "ack", "Languages", "Roles"
			if err := activateLanguage("first", l); err != nil {
				t.Fatal(err)
			}
			roles = []struct{ Name, Emoji string }{{"reader", "one"}}
			persistent = persistentData{
				Botchannel: "room", AdminUsers: []string{"admin"}, LangMSG: "original",
				Language: "first", Confirmation: "prior", User: "previous",
			}
			if command == "language" {
				persistent.Role = "roles"
			}
			request := &discordgo.MessageCreate{Message: &discordgo.Message{
				ID: "request", ChannelID: "room", Content: command, Author: &discordgo.User{ID: "admin"},
			}}
			wantState := persistent
			if tc.changeDuring != "" {
				wantState.Botchannel = tc.destination
				wantState.User, wantState.Confirmation, wantState.LangMSG = "newer", "notice", "newer-menu"
			}
			messageCreate(s, request)
			want := []string{ack}
			if tc.changeDuring != ack {
				want = append(want, post)
				messageReactionAdd(s, &discordgo.MessageReactionAdd{MessageReaction: &discordgo.MessageReaction{
					UserID: "admin", ChannelID: candidateChannel, MessageID: "candidate", Emoji: discordgo.Emoji{Name: emoji},
				}})
			}
			if !reflect.DeepEqual(calls, want) || !reflect.DeepEqual(persistent, wantState) {
				t.Fatalf("rejected menu: calls %v, state %+v", calls, persistent)
			}

			changeBotChannel("room")
			wantState.Botchannel = "room"
			calls, retry = nil, true
			messageCreate(s, request)
			want = []string{ack, post, "PUT room/messages/fresh/reactions/" + emoji + "/@me",
				"GET room/messages/" + wantState.User, "DELETE room/messages/" + wantState.User}
			wantState.User = "request"
			if command == "language" {
				wantState.LangMSG = "fresh"
			} else {
				wantState.Role = "fresh"
			}
			if !reflect.DeepEqual(calls, want) || !reflect.DeepEqual(persistent, wantState) {
				t.Fatalf("retry: calls %v, state %+v", calls, persistent)
			}
		})
	}
}

func TestMenuReactionChannel(t *testing.T) {
	original := language.Languages
	t.Cleanup(func() { language.Languages = original })
	language.Languages = map[string]string{"one": "../testdata/second.json", "two": "../testdata/second.json"}
	for _, command := range []string{"language", "role"} {
		for _, tc := range []struct {
			name, destination string
			at                int
			fail              bool
		}{
			{"switch-first", "other", 1, false},
			{"clear-first", "", 1, false},
			{"restore-first", "room", 1, false},
			{"clear-final", "", 2, false},
			{"restore-final", "room", 2, false},
			{"switch-final", "other", 2, false},
			{"restore-failed", "room", 1, true},
		} {
			t.Run(command+"/"+tc.name, func(t *testing.T) {
				room, menu := "room", "candidate"
				var calls []string
				var reactions int
				s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
					action := req.Method + strings.TrimPrefix(req.URL.String(), discordgo.EndpointChannelMessages(room))
					switch action {
					case "PUT/request/reactions/ack/@me", "PUT/retry/reactions/ack/@me", "DELETE/newer":
						calls = append(calls, action)
					case "POST":
						calls = append(calls, action)
						return fakeResponse(200, `{"id":"`+menu+`","channel_id":"`+room+`"}`), nil
					case "GET/newer":
						calls = append(calls, action)
						return fakeResponse(200, `{"id":"newer"}`), nil
					case "PUT/" + menu + "/reactions/one/@me", "PUT/" + menu + "/reactions/two/@me":
						// Language choices can arrive in either order.
						calls = append(calls, "react")
						reactions++
						if menu == "candidate" && reactions == tc.at {
							if tc.destination == "room" {
								changeBotChannel("")
							}
							changeBotChannel(tc.destination)
							persistent.User, persistent.Confirmation = "newer", "notice"
							if tc.fail {
								return fakeResponse(403, `{"code":50013}`), nil
							}
						}
					default:
						t.Fatal("unexpected request", action)
					}
					return fakeResponse(204, ""), nil
				})
				l := testCommandLanguage()
				l.Reaction, l.Language.Response, l.Role.Response = "ack", "Languages", "Roles"
				if err := activateLanguage("first", l); err != nil {
					t.Fatal(err)
				}
				roles = []struct{ Name, Emoji string }{{"reader", "one"}, {"writer", "two"}}
				persistent = persistentData{Botchannel: room, AdminUsers: []string{"admin"}, LangMSG: "original", Language: "first", Help: "help"}
				if command == "language" {
					persistent.Role = "roles"
				}
				request := &discordgo.MessageCreate{Message: &discordgo.Message{
					ID: "request", ChannelID: room, Content: command, Author: &discordgo.User{ID: "admin"},
				}}
				want := persistent
				want.Botchannel, want.User, want.Confirmation = tc.destination, "newer", "notice"
				messageCreate(s, request)
				first := []string{"PUT/request/reactions/ack/@me", "POST", "react", "react"}
				if !reflect.DeepEqual(calls, first[:2+tc.at]) || !reflect.DeepEqual(persistent, want) {
					t.Fatalf("interrupted setup: calls %v, state %+v", calls, persistent)
				}
				calls = nil
				event := &discordgo.MessageReaction{UserID: "admin", ChannelID: room, MessageID: menu, Emoji: discordgo.Emoji{Name: "one"}}
				messageReactionAdd(s, &discordgo.MessageReactionAdd{MessageReaction: event})
				messageReactionRemove(s, &discordgo.MessageReactionRemove{MessageReaction: event})
				if len(calls) != 0 || !reflect.DeepEqual(persistent, want) {
					t.Fatalf("inactive menu accepted a reaction: %v, state %+v", calls, persistent)
				}

				if tc.destination != "" {
					room = tc.destination
				}
				changeBotChannel(room)
				request.ID, request.ChannelID, menu = "retry", room, "fresh"
				messageCreate(s, request)
				want.Botchannel, want.User = room, "retry"
				if command == "language" {
					want.LangMSG = menu
				} else {
					want.Role = menu
				}
				wantCalls := []string{"PUT/retry/reactions/ack/@me", "POST", "react", "react", "GET/newer", "DELETE/newer"}
				if !reflect.DeepEqual(calls, wantCalls) || !reflect.DeepEqual(persistent, want) {
					t.Fatalf("retry: calls %v, state %+v", calls, persistent)
				}
			})
		}
	}
}

func TestMenuCompletionPreservesNewerRequest(t *testing.T) {
	original := language.Languages
	t.Cleanup(func() { language.Languages = original })
	language.Languages = map[string]string{"second": "../testdata/second.json"}
	t.Run("language/replacement", testDelayedLanguageMenuPost)
	for _, tc := range []struct{ command, timing string }{
		{"language", "ack"}, {"role", "ack"},
		{"language", "post"}, {"role", "post"},
		{"language", "reaction"}, {"role", "reaction"},
		{"language", "sequential"}, {"role", "sequential"},
	} {
		t.Run(tc.command+"/"+tc.timing, func(t *testing.T) {
			var finishHelp func()
			var cleanup []string
			var assignments int
			session := func(reply string) *discordgo.Session {
				return offlineSession(t, func(req *http.Request) (*http.Response, error) {
					action := req.Method + " " + strings.TrimPrefix(req.URL.String(), discordgo.EndpointAPI)
					switch action {
					case "PUT channels/room/messages/open/reactions/ack/@me":
						if tc.timing == "ack" {
							finishHelp()
						}
					case "PUT channels/room/messages/newer/reactions/ack/@me",
						"PUT channels/room/messages/next/reactions/ack/@me":
					case "PUT channels/room/messages/menu/reactions/second/@me":
						if tc.timing == "reaction" {
							finishHelp()
						}
					case "POST channels/room/messages":
						if reply == "menu" && tc.timing == "post" {
							finishHelp()
						}
						return fakeResponse(200, `{"id":"`+reply+`","channel_id":"room"}`), nil
					case "GET channels/room/messages/guide", "GET channels/room/messages/newer",
						"GET channels/room/messages/prior", "GET channels/room/messages/open",
						"GET channels/room/messages/pong":
						id := strings.TrimPrefix(action, "GET channels/room/messages/")
						cleanup = append(cleanup, "get "+id)
						return fakeResponse(200, `{"id":"`+id+`"}`), nil
					case "DELETE channels/room/messages/guide", "DELETE channels/room/messages/newer",
						"DELETE channels/room/messages/prior", "DELETE channels/room/messages/open",
						"DELETE channels/room/messages/pong", "DELETE channels/room/messages/menu":
						cleanup = append(cleanup, "delete "+strings.TrimPrefix(action, "DELETE channels/room/messages/"))
					case "GET channels/room/messages/menu":
						return fakeResponse(200, `{"id":"menu","channel_id":"room","author":{"id":"self"},"content":"Choose\nsecond - reader"}`), nil
					case "GET guilds/group/roles":
						return fakeResponse(200, `[{"id":"role","name":"reader"}]`), nil
					case "PUT guilds/group/members/admin/roles/role":
						assignments++
					case "GET guilds/group/members/admin":
						return fakeResponse(200, `{"user":{"id":"admin","username":"admin"},"roles":[]}`), nil
					default:
						t.Fatal("unexpected request", action)
					}
					return fakeResponse(204, ""), nil
				})
			}
			menu, help, next, selection := session("menu"), session("guide"), session("pong"), session("selected")
			l := testCommandLanguage()
			l.Reaction, l.Help.Response = "ack", "instructions"
			l.Language.Response, l.Role.Response, l.Role.ConfirmAdd = "choose", "Choose", "%s added %s"
			if err := activateLanguage("first", l); err != nil {
				t.Fatal(err)
			}
			roles = []struct{ Name, Emoji string }{{"reader", "second"}}
			persistent = persistentData{Botchannel: "room", Language: "first", AdminUsers: []string{"admin"}}
			run := func(s *discordgo.Session, id, content string) {
				messageCreate(s, &discordgo.MessageCreate{Message: &discordgo.Message{
					ID: id, ChannelID: "room", Content: content, Author: &discordgo.User{ID: "admin"},
				}})
			}
			finishHelp = func() { run(help, "newer", "help") }
			var want []string
			if tc.timing == "sequential" {
				persistent.User = "prior"
			}
			run(menu, "open", tc.command)
			if tc.timing == "sequential" {
				finishHelp()
				want = []string{"get prior", "delete prior", "get open", "delete open"}
			}
			if persistent.User != "newer" || persistent.Confirmation != "guide" || !reflect.DeepEqual(cleanup, want) {
				t.Fatalf("menu completion: cleanup %v, state %+v", cleanup, persistent)
			}
			run(next, "next", "ping")
			want = append(want, "get guide", "delete guide", "get newer", "delete newer")
			if persistent.User != "next" || persistent.Confirmation != "pong" || !reflect.DeepEqual(cleanup, want) {
				t.Fatalf("next command: cleanup %v, state %+v", cleanup, persistent)
			}
			messageReactionAdd(selection, &discordgo.MessageReactionAdd{MessageReaction: &discordgo.MessageReaction{
				UserID: "admin", ChannelID: "room", MessageID: "menu", GuildID: "group", Emoji: discordgo.Emoji{Name: "second"},
			}})
			if persistent.User != "next" || persistent.Confirmation != "selected" {
				t.Fatalf("menu selection: %+v", persistent)
			}
			if tc.command == "language" {
				if persistent.Language != "second" || persistent.LangMSG != "" || assignments != 0 {
					t.Fatalf("language selection: %+v, assignments %d", persistent, assignments)
				}
			} else if !activeRoleMessage("menu") || persistent.PendingRole != nil || assignments != 1 {
				t.Fatalf("role selection: %+v, assignments %d", persistent, assignments)
			}
		})
	}
}

func testDelayedLanguageMenuPost(t *testing.T) {
	for _, tc := range []struct {
		name, failure, wantMenu, wantRequest, wantEffects string
	}{
		{"newer ready", "", "newer", "second", "react newer,delete older"},
		{"newer post fails", "post newer", "older", "first", "react older"},
		{"newer reaction fails", "react newer", "older", "second", "react newer,delete newer,react older"},
		{"older post fails", "post older", "newer", "second", "react newer"},
		{"cleanup fails", "delete older", "newer", "second", "react newer,delete older"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var openNew func()
			var effects []string
			session := func(menu string) *discordgo.Session {
				return offlineSession(t, func(req *http.Request) (*http.Response, error) {
					action := req.Method + strings.TrimPrefix(req.URL.String(), discordgo.EndpointChannelMessages("room"))
					var effect string
					switch action {
					case "PUT/first/reactions/ack/@me", "PUT/second/reactions/ack/@me":
						return fakeResponse(204, ""), nil
					case "POST":
						if menu == "older" {
							openNew()
						}
						if tc.failure == "post "+menu {
							return fakeResponse(403, `{"code":50013}`), nil
						}
						return fakeResponse(200, `{"id":"`+menu+`","channel_id":"room"}`), nil
					case "PUT/" + menu + "/reactions/second/@me":
						effect = "react " + menu
					case "DELETE/" + menu:
						effect = "delete " + menu
					default:
						t.Fatal("unexpected request", action)
					}
					effects = append(effects, effect)
					if tc.failure == effect {
						return fakeResponse(403, `{"code":50013}`), nil
					}
					return fakeResponse(204, ""), nil
				})
			}
			older, newer := session("older"), session("newer")
			l := testCommandLanguage()
			l.Reaction, l.Language.Response = "ack", "choose"
			if err := activateLanguage("first", l); err != nil {
				t.Fatal(err)
			}
			persistent = persistentData{
				Botchannel: "room", Language: "first", AdminUsers: []string{"admin"},
				LangMSG: "original", Confirmation: "notice", Role: "roles",
			}
			want := persistent
			want.LangMSG, want.User = tc.wantMenu, tc.wantRequest
			open := func(s *discordgo.Session, id string) {
				messageCreate(s, &discordgo.MessageCreate{Message: &discordgo.Message{
					ID: id, ChannelID: "room", Content: "language", Author: &discordgo.User{ID: "admin"},
				}})
			}
			openNew = func() { open(newer, "second") }
			open(older, "first")
			if tc.failure == "delete older" {
				// A superseded post may remain visible, but must not accept a selection.
				ignored := offlineSession(t, func(*http.Request) (*http.Response, error) {
					t.Fatal("superseded menu accepted a selection")
					return nil, nil
				})
				messageReactionAdd(ignored, &discordgo.MessageReactionAdd{MessageReaction: &discordgo.MessageReaction{
					UserID: "admin", ChannelID: "room", MessageID: "older", Emoji: discordgo.Emoji{Name: "second"},
				}})
			}
			if !reflect.DeepEqual(persistent, want) || strings.Join(effects, ",") != tc.wantEffects {
				t.Fatalf("active %q, request %q, effects %v", persistent.LangMSG, persistent.User, effects)
			}
		})
	}
}

func TestLanguageMenuRequestCleanup(t *testing.T) {
	original := language.Languages
	t.Cleanup(func() { language.Languages = original })
	language.Languages = map[string]string{"second": "../testdata/second.json"}
	for _, tc := range []struct {
		name            string
		failSecond      bool
		latest, cleanup string
	}{
		{"both posted", false, "second", "second GET/first,second DELETE/first,next GET/second,next DELETE/second"},
		{"second post failed", true, "first", "next GET/first,next DELETE/first"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			posted, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
			finishFirst := sync.OnceFunc(func() {
				close(release)
				<-done
			})
			var cleanup []string
			session := func(id string) *discordgo.Session {
				return offlineSession(t, func(req *http.Request) (*http.Response, error) {
					action := req.Method + strings.TrimPrefix(req.URL.String(), discordgo.EndpointChannelMessages("room"))
					switch action {
					case "PUT/" + id + "/reactions/ack/@me", "PUT/menu-" + id + "/reactions/second/@me":
					case "POST":
						switch id {
						case "first":
							close(posted)
							<-release
						case "second":
							// Both posts are in flight. Finish the first command before replying.
							finishFirst()
							if tc.failSecond {
								return fakeResponse(403, `{"code":50013}`), nil
							}
						case "next":
							return fakeResponse(200, `{"id":"pong"}`), nil
						}
						return fakeResponse(200, `{"id":"menu-`+id+`"}`), nil
					case "GET/first", "GET/second":
						cleanup = append(cleanup, id+" "+action)
						return fakeResponse(200, `{"id":"`+strings.TrimPrefix(action, "GET/")+`"}`), nil
					case "DELETE/first", "DELETE/second":
						cleanup = append(cleanup, id+" "+action)
					default:
						t.Error("unexpected request", action)
					}
					return fakeResponse(204, ""), nil
				})
			}
			first, second, next := session("first"), session("second"), session("next")
			l := testCommandLanguage()
			l.Reaction, l.Language.Response = "ack", "choose"
			if err := activateLanguage("first", l); err != nil {
				t.Fatal(err)
			}
			persistent = persistentData{Botchannel: "room", AdminUsers: []string{"admin"}, Role: "roles"}
			run := func(s *discordgo.Session, id, command string) {
				messageCreate(s, &discordgo.MessageCreate{Message: &discordgo.Message{
					ID: id, ChannelID: "room", Content: command, Author: &discordgo.User{ID: "admin"},
				}})
			}
			go func() {
				defer close(done)
				run(first, "first", "language")
			}()
			defer finishFirst()
			select {
			case <-posted:
			case <-done:
				t.Fatal("first menu never posted")
			}
			run(second, "second", "language")
			if persistent.User != tc.latest || persistent.LangMSG != "menu-"+tc.latest {
				t.Errorf("saved request %q, active menu %q", persistent.User, persistent.LangMSG)
			}
			run(next, "next", "ping")
			if strings.Join(cleanup, ",") != tc.cleanup || persistent.User != "next" || persistent.Confirmation != "pong" ||
				persistent.LangMSG != "menu-"+tc.latest || persistent.Role != "roles" {
				t.Fatalf("cleanup %v, state %+v", cleanup, persistent)
			}
		})
	}
}

func TestPendingRoleChannel(t *testing.T) {
	const lookup, last = "GET/menu", "PUT/menu/reactions/two/@me"
	for _, interrupt := range []string{lookup, last} {
		t.Run(interrupt, func(t *testing.T) {
			var calls []string
			retry := false
			s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
				action := req.Method + strings.TrimPrefix(req.URL.String(), discordgo.EndpointChannelMessages("room"))
				calls = append(calls, action)
				if !retry && action == interrupt {
					changeBotChannel("")
					changeBotChannel("room")
				}
				switch action {
				case lookup:
					return fakeResponse(200, `{"id":"menu","channel_id":"room","author":{"id":"self"},"content":"Choose\none - reader\ntwo - writer"}`), nil
				case "PUT/request/reactions/ack/@me", last:
					return fakeResponse(204, ""), nil
				default:
					t.Fatal("unexpected action", action)
					return nil, nil
				}
			})
			l := testCommandLanguage()
			l.Reaction = "ack"
			if err := activateLanguage("first", l); err != nil {
				t.Fatal(err)
			}
			roles = []struct{ Name, Emoji string }{{"reader", "one"}, {"writer", "two"}}
			setup := roleMenuSetup{MessageID: "menu", ChannelID: "room", Count: 2, Next: 1}
			before := setup
			persistent = persistentData{Botchannel: "room", AdminUsers: []string{"admin"}, PendingRole: &setup}
			request := &discordgo.MessageCreate{Message: &discordgo.Message{
				ID: "request", ChannelID: "room", Content: "role", Author: &discordgo.User{ID: "admin"},
			}}
			messageCreate(s, request)
			want := []string{"PUT/request/reactions/ack/@me", lookup, last}
			interrupted := want
			if interrupt == lookup {
				interrupted = want[:2]
			}
			if !reflect.DeepEqual(calls, interrupted) || persistent.PendingRole != &setup || setup != before || persistent.Role != "" || persistent.User != "" {
				t.Fatalf("interrupted retry: %v, state %+v, setup %+v", calls, persistent, setup)
			}
			calls, retry = nil, true
			messageCreate(s, request)
			if !reflect.DeepEqual(calls, want) || persistent.PendingRole != nil || persistent.Role != "menu" || persistent.User != "request" {
				t.Fatalf("resumed setup: %v, state %+v", calls, persistent)
			}
		})
	}
}

func TestLanguageMenuSetupFailure(t *testing.T) {
	original := language.Languages
	t.Cleanup(func() { language.Languages = original })
	language.Languages = map[string]string{"second": "../testdata/second.json", "other": "../testdata/second.json"}
	for _, tc := range []struct {
		name                  string
		failAt                int
		pending, cleanupFails bool
	}{
		{"first reaction", 1, false, false},
		{"partial menu", 2, false, false},
		{"prior cleanup pending", 1, true, false},
		{"partial menu deletion fails", 2, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			var puts int
			s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
				action := req.Method + strings.TrimPrefix(req.URL.String(), discordgo.EndpointChannelMessages("room"))
				calls = append(calls, action)
				switch action {
				case "PUT/candidate/reactions/second/@me", "PUT/candidate/reactions/other/@me":
					puts++
					if puts == tc.failAt {
						return fakeResponse(403, `{"code":50013,"message":"cannot add reaction"}`), nil
					}
				case "DELETE/candidate":
					if tc.cleanupFails {
						return fakeResponse(403, `{"code":50013,"message":"cannot delete candidate"}`), nil
					}
				case "POST":
					return fakeResponse(200, `{"id":"confirmed"}`), nil
				case "GET/prior":
					return fakeResponse(200, `{"id":"prior"}`), nil
				case "DELETE/prior", "DELETE/original":
				default:
					t.Fatalf("unexpected request %s", action)
				}
				return fakeResponse(204, ""), nil
			})
			persistent = persistentData{LangMSG: "original", Confirmation: "prior", AdminUsers: []string{"admin"}}
			if tc.pending {
				persistent.Confirmation = "confirmed"
				persistent.PendingMenuDelete = "original"
				persistent.PendingConfirmationDelete = "prior"
				persistent.PendingConfirmationLookup = true
			}
			before := persistent
			err := languageReactions(s, &discordgo.Message{ID: "candidate", ChannelID: "room"}, captureRequest(""))
			if err == nil || !strings.Contains(err.Error(), "cannot add reaction") || !reflect.DeepEqual(persistent, before) {
				t.Fatalf("failed setup left menu %q and pending cleanup %q, got %v", persistent.LangMSG, persistent.PendingMenuDelete, err)
			}
			if puts != tc.failAt || len(calls) != puts+1 || calls[puts] != "DELETE/candidate" ||
				strings.Contains(err.Error(), "cannot delete candidate") != tc.cleanupFails {
				t.Fatalf("unexpected cleanup %v, error %v", calls, err)
			}

			react := func(id string) {
				messageReactionAdd(s, &discordgo.MessageReactionAdd{MessageReaction: &discordgo.MessageReaction{
					UserID: "admin", MessageID: id, ChannelID: "room", Emoji: discordgo.Emoji{Name: "second"},
				}})
			}
			calls = nil
			react("candidate")
			if len(calls) != 0 || !reflect.DeepEqual(persistent, before) {
				t.Fatal("incomplete menu accepted a selection")
			}
			react("original")
			want := []string{"GET/prior", "DELETE/prior", "DELETE/original"}
			if !tc.pending {
				want = append([]string{"POST"}, want...)
			}
			if !reflect.DeepEqual(calls, want) || persistent.LangMSG != "" || persistent.Confirmation != "confirmed" {
				t.Fatalf("original menu did not finish normally, got %v", calls)
			}
		})
	}
}

func TestOverlappingLanguageMenus(t *testing.T) {
	original := language.Languages
	t.Cleanup(func() { language.Languages = original })
	language.Languages = map[string]string{"second": "../testdata/second.json"}
	for _, tc := range []struct {
		name                    string
		overlap, failNew        bool
		wantActive, wantDeleted string
	}{
		{"first completes first", false, false, "newer", ""},
		{"first completes last", true, false, "newer", "first"},
		{"newer setup fails", true, true, "first", "newer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var deleted []string
			var openNew func()
			transport := func(req *http.Request) (*http.Response, error) {
				path := strings.TrimPrefix(req.URL.String(), discordgo.EndpointChannelMessages("room")+"/")
				switch req.Method + " " + path {
				case "PUT first/reactions/second/@me":
					if tc.overlap {
						openNew()
					}
				case "PUT newer/reactions/second/@me":
					if tc.failNew {
						return fakeResponse(403, `{"code":50013}`), nil
					}
				case "DELETE first", "DELETE newer":
					deleted = append(deleted, path)
				default:
					t.Fatal("unexpected request", req.Method, path)
				}
				return fakeResponse(204, ""), nil
			}
			first, newer := offlineSession(t, transport), offlineSession(t, transport)
			persistent = persistentData{LangMSG: "original"}
			openNew = func() {
				err := languageReactions(newer, &discordgo.Message{ID: "newer", ChannelID: "room"}, captureRequest(""))
				if (err != nil) != tc.failNew {
					t.Fatalf("newer setup error = %v", err)
				}
			}
			if err := languageReactions(first, &discordgo.Message{ID: "first", ChannelID: "room"}, captureRequest("")); err != nil {
				t.Fatal(err)
			}
			if !tc.overlap {
				openNew()
			}
			if persistent.LangMSG != tc.wantActive || strings.Join(deleted, ",") != tc.wantDeleted {
				t.Fatalf("active menu %q, deleted %v", persistent.LangMSG, deleted)
			}
		})
	}
}
