package bot

import (
	"cmp"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"
)

func TestCommandConfirmationRequiresMessageID(t *testing.T) {
	for _, tc := range []struct{ name, command, body string }{
		{"null reply", "unset", `null`},
		{"missing ID", "unset", `{"channel_id":"room"}`},
		{"empty ID", "unset", `{"id":"","channel_id":"room"}`},
		{"blank ID", "unset", `{"id":"  ","channel_id":"room"}`},
		{"blank ID on ping", "ping", `{"id":" \t\n","channel_id":"room"}`},
		{"wrong channel", "unset", `{"id":"unrelated","channel_id":"elsewhere"}`},
		{"wrong channel on set", "set", `{"id":"unrelated","channel_id":"elsewhere"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			reply := tc.body
			s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
				action := req.Method + " " + strings.TrimPrefix(req.URL.String(), discordgo.EndpointAPI+"channels/")
				calls = append(calls, action)
				switch action {
				case "POST room/messages":
					return fakeResponse(200, reply), nil
				case "GET room":
					return fakeResponse(200, `{"id":"room"}`), nil
				case "GET room/messages/help":
					return fakeResponse(200, `{"id":"help","author":{"id":"self"}}`), nil
				case "GET room/messages/prior", "GET room/messages/previous":
					return fakeResponse(200, `{"id":"`+strings.TrimPrefix(action, "GET room/messages/")+`"}`), nil
				case "PUT room/messages/request/reactions/ack/@me",
					"DELETE room/messages/prior", "DELETE room/messages/help", "DELETE room/messages/previous":
					return fakeResponse(204, ""), nil
				}
				t.Fatal("unexpected request", action)
				return nil, nil
			})
			first := testCommandLanguage()
			first.Reaction, first.UnsetBotChannel.Response = "ack", "unset confirmed"
			first.BotChannel.Response = "set confirmed"
			persistent = persistentData{AdminUsers: []string{"admin"}, Botchannel: "room", Help: "help", Confirmation: "prior", User: "previous"}
			if err := activateLanguage("first", first); err != nil {
				t.Fatal(err)
			}
			request := &discordgo.MessageCreate{Message: &discordgo.Message{
				ID: "request", ChannelID: "room", Content: tc.command, Author: &discordgo.User{ID: "admin"},
			}}
			before := persistent
			messageCreate(s, request)
			want := []string{"PUT room/messages/request/reactions/ack/@me", "POST room/messages"}
			if !reflect.DeepEqual(calls, want) || !reflect.DeepEqual(persistent, before) {
				t.Fatalf("invalid reply left channel %q, confirmation %q and calls %v", persistent.Botchannel, persistent.Confirmation, calls)
			}

			calls, reply = nil, `{"id":"confirmed","channel_id":"room"}`
			if tc.command == "set" {
				reply = `{"id":"confirmed"}`
			}
			messageCreate(s, request)
			want = append(want, "GET room/messages/prior", "DELETE room/messages/prior")
			if tc.command == "set" || tc.command == "unset" {
				want = append(want, "GET room", "GET room/messages/help")
			}
			wantState := before
			wantState.Confirmation, wantState.User = "confirmed", "request"
			if tc.command == "unset" {
				want = append(want, "DELETE room/messages/help")
				wantState.Botchannel, wantState.Help = "", ""
			}
			want = append(want, "GET room/messages/previous", "DELETE room/messages/previous")
			if !reflect.DeepEqual(calls, want) || !reflect.DeepEqual(persistent, wantState) {
				t.Fatalf("valid retry: calls %v, state %+v", calls, persistent)
			}
		})
	}
}

func TestCommandConfirmationChannelChange(t *testing.T) {
	for _, command := range []string{"help", "ping"} {
		for _, tc := range []struct{ name, channel string }{
			{"switched", "other"},
			{"cleared", ""},
			{"cleared and restored", "room"},
		} {
			t.Run(command+"/"+tc.name, func(t *testing.T) {
				var calls []string
				channel, id := "room", "stale"
				s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
					action := req.Method + strings.TrimPrefix(req.URL.String(), discordgo.EndpointChannelMessages(channel))
					calls = append(calls, action)
					switch action {
					case "PUT/" + id + "/reactions/ack/@me", "DELETE/notice", "DELETE/newer":
						return fakeResponse(204, ""), nil
					case "POST":
						if id == "stale" {
							if tc.channel == "room" {
								changeBotChannel("")
							}
							changeBotChannel(tc.channel)
							persistent.User, persistent.Confirmation, persistent.LangMSG = "newer", "notice", "replacement"
							return fakeResponse(200, `{"id":"late","channel_id":"room"}`), nil
						}
						return fakeResponse(200, `{"id":"fresh","channel_id":"`+channel+`"}`), nil
					case "GET/notice", "GET/newer":
						return fakeResponse(200, `{"id":"`+strings.TrimPrefix(action, "GET/")+`","channel_id":"`+channel+`"}`), nil
					}
					t.Fatal("unexpected request", action)
					return nil, nil
				})
				l := testCommandLanguage()
				l.Reaction, l.Help.Response = "ack", "instructions"
				if err := activateLanguage("first", l); err != nil {
					t.Fatal(err)
				}
				persistent = persistentData{
					Botchannel: "room", AdminUsers: []string{"admin"}, User: "previous",
					Confirmation: "prior", LangMSG: "languages", Role: "roles",
				}
				run := func() {
					messageCreate(s, &discordgo.MessageCreate{Message: &discordgo.Message{
						ID: id, ChannelID: channel, Content: command, Author: &discordgo.User{ID: "member"},
					}})
				}
				want := persistent
				want.Botchannel, want.User, want.Confirmation, want.LangMSG = tc.channel, "newer", "notice", "replacement"
				run()
				expected := []string{"PUT/stale/reactions/ack/@me", "POST"}
				if !reflect.DeepEqual(calls, expected) || !reflect.DeepEqual(persistent, want) {
					t.Fatalf("late reply: request %q, confirmation %q, calls %v", persistent.User, persistent.Confirmation, calls)
				}

				channel, id, calls = cmp.Or(tc.channel, "room"), "retry", nil
				run()
				want.User, want.Confirmation = "retry", "fresh"
				expected = []string{"PUT/retry/reactions/ack/@me", "POST", "GET/notice", "DELETE/notice", "GET/newer", "DELETE/newer"}
				if !reflect.DeepEqual(calls, expected) || !reflect.DeepEqual(persistent, want) {
					t.Fatalf("retry: state %+v, calls %v", persistent, calls)
				}
			})
		}
	}
}

func TestOverlappingCommandConfirmations(t *testing.T) {
	const initial = "GET/prior DELETE/prior GET/previous DELETE/previous"
	const withLateReply = initial + " GET/guide DELETE/guide"
	for _, tc := range []struct{ name, lateID, failure, request, reply, cleanup string }{
		{"ping finishes first", "guide", "", "ping", "pong", withLateReply},
		{"ping send failed", "guide", "POST/ping", "help", "guide", initial},
		{"help send failed", "guide", "POST/help", "ping", "pong", initial},
		{"ping cleanup denied", "guide", "GET/prior", "previous", "pong", "GET/prior GET/guide DELETE/guide"},
		{"late cleanup denied", "guide", "GET/guide", "ping", "pong", initial + " GET/guide"},
		{"same confirmation ID", "pong", "", "ping", "pong", initial},
		{"protected menu ID", "languages", "", "ping", "pong", initial},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var finishPing func()
			var cleanup []string
			session := func(id, reply string) *discordgo.Session {
				return offlineSession(t, func(req *http.Request) (*http.Response, error) {
					action := req.Method + strings.TrimPrefix(req.URL.String(), discordgo.EndpointChannelMessages("room"))
					switch action {
					case "PUT/" + id + "/reactions/ack/@me":
						return fakeResponse(204, ""), nil
					case "POST":
						if id == "help" {
							finishPing()
						}
						if tc.failure == "POST/"+id {
							return fakeResponse(403, `{"code":50013}`), nil
						}
						return fakeResponse(200, `{"id":"`+reply+`","channel_id":"room"}`), nil
					}
					cleanup = append(cleanup, action)
					if action == tc.failure {
						return fakeResponse(403, `{"code":50013}`), nil
					}
					if target, ok := strings.CutPrefix(action, "GET/"); ok {
						return fakeResponse(200, `{"id":"`+target+`","channel_id":"room"}`), nil
					}
					return fakeResponse(204, ""), nil
				})
			}
			help, ping, next := session("help", tc.lateID), session("ping", "pong"), session("next", "fresh")
			l := testCommandLanguage()
			l.Reaction, l.Help.Response = "ack", "instructions"
			if err := activateLanguage("first", l); err != nil {
				t.Fatal(err)
			}
			persistent = persistentData{
				Botchannel: "room", AdminUsers: []string{"admin"}, User: "previous",
				Confirmation: "prior", LangMSG: "languages", Role: "roles",
			}
			want := persistent
			run := func(s *discordgo.Session, id, command string) {
				messageCreate(s, &discordgo.MessageCreate{Message: &discordgo.Message{
					ID: id, ChannelID: "room", Content: command, Author: &discordgo.User{ID: "admin"},
				}})
			}
			finishPing = func() { run(ping, "ping", "ping") }
			run(help, "help", "help")
			want.User, want.Confirmation = tc.request, tc.reply
			if !reflect.DeepEqual(persistent, want) || strings.Join(cleanup, " ") != tc.cleanup {
				t.Errorf("after overlap: request %q, reply %q, cleanup %v", persistent.User, persistent.Confirmation, cleanup)
			}

			cleanup = nil
			run(next, "next", "pong")
			want.User, want.Confirmation = "next", "fresh"
			calls := []string{"GET/" + tc.reply, "DELETE/" + tc.reply, "GET/" + tc.request, "DELETE/" + tc.request}
			if !reflect.DeepEqual(persistent, want) || !reflect.DeepEqual(cleanup, calls) {
				t.Fatalf("next command: state %+v, cleanup %v", persistent, cleanup)
			}
		})
	}
}

func TestRoleAndCommandConfirmations(t *testing.T) {
	for _, tc := range []struct{ method, command string }{{"PUT", "help"}, {"DELETE", "ping"}} {
		for _, outcome := range []string{"sent", "failed"} {
			t.Run(tc.command+"/"+outcome, func(t *testing.T) {
				var cleanup []string
				var changes, rolePosts, commandPosts int
				var finishCommand func()
				// Separate sessions let the newer command finish inside the role
				// post without waiting on the same DiscordGo rate limit bucket.
				session := func(reply string) *discordgo.Session {
					return offlineSession(t, func(req *http.Request) (*http.Response, error) {
						key := req.Method + " " + strings.TrimPrefix(req.URL.String(), discordgo.EndpointAPI)
						switch key {
						case "GET channels/room/messages/menu":
							return fakeResponse(200, `{"id":"menu","channel_id":"room","author":{"id":"self"},"content":"Choose\nchoice - reader"}`), nil
						case "GET guilds/group/roles":
							return fakeResponse(200, `[{"id":"role","name":"reader"}]`), nil
						case "GET guilds/group/members/member":
							return fakeRoleMember("role", tc.method == "DELETE"), nil
						case tc.method + " guilds/group/members/member/roles/role":
							changes++
							return fakeResponse(204, ""), nil
						case "PUT channels/room/messages/newer/reactions/ack/@me", "PUT channels/room/messages/next/reactions/ack/@me":
							return fakeResponse(204, ""), nil
						case "POST channels/room/messages":
							switch reply {
							case "notice":
								rolePosts++
								finishCommand()
							case "answer":
								commandPosts++
								if outcome == "failed" {
									return fakeResponse(403, `{"code":50013}`), nil
								}
							}
							return fakeResponse(200, `{"id":"`+reply+`","channel_id":"room"}`), nil
						}
						action := req.Method + strings.TrimPrefix(req.URL.String(), discordgo.EndpointChannelMessages("room"))
						cleanup = append(cleanup, action)
						if target, ok := strings.CutPrefix(action, "GET/"); ok {
							return fakeResponse(200, `{"id":"`+target+`","channel_id":"room"}`), nil
						}
						return fakeResponse(204, ""), nil
					})
				}
				role, newer, next := session("notice"), session("answer"), session("fresh")
				l := testCommandLanguage()
				l.Reaction, l.Help.Response = "ack", "instructions"
				l.Role.ConfirmAdd, l.Role.ConfirmRemove = "%s added %s", "%s removed %s"
				if err := activateLanguage("first", l); err != nil {
					t.Fatal(err)
				}
				roles = []struct{ Name, Emoji string }{{"reader", "choice"}}
				persistent = persistentData{Botchannel: "room", Role: "menu", LangMSG: "languages",
					Confirmation: "prior", User: "previous", AdminUsers: []string{"admin"}}
				want := persistent
				run := func(s *discordgo.Session, id, command string) {
					messageCreate(s, &discordgo.MessageCreate{Message: &discordgo.Message{
						ID: id, ChannelID: "room", Content: command, Author: &discordgo.User{ID: "member"},
					}})
				}
				finishCommand = func() { run(newer, "newer", tc.command) }
				event := &discordgo.MessageReaction{GuildID: "group", UserID: "member", ChannelID: "room",
					MessageID: "menu", Emoji: discordgo.Emoji{Name: "choice"}}
				if tc.method == "PUT" {
					messageReactionAdd(role, &discordgo.MessageReactionAdd{MessageReaction: event})
				} else {
					messageReactionRemove(role, &discordgo.MessageReactionRemove{MessageReaction: event})
				}
				want.Confirmation = "notice"
				expected := "GET/prior DELETE/prior"
				if outcome == "sent" {
					want.User, want.Confirmation = "newer", "answer"
					expected += " GET/previous DELETE/previous GET/notice DELETE/notice"
				}
				if changes != 1 || rolePosts != 1 || commandPosts != 1 || !reflect.DeepEqual(persistent, want) || strings.Join(cleanup, " ") != expected {
					t.Errorf("changes %d, posts %d/%d, state %+v, cleanup %v", changes, rolePosts, commandPosts, persistent, cleanup)
				}

				cleanup = nil
				run(next, "next", "pong")
				calls := []string{"GET/" + want.Confirmation, "DELETE/" + want.Confirmation, "GET/" + want.User, "DELETE/" + want.User}
				want.User, want.Confirmation = "next", "fresh"
				if changes != 1 || !reflect.DeepEqual(persistent, want) || !reflect.DeepEqual(cleanup, calls) {
					t.Fatalf("next command: changes %d, state %+v, cleanup %v", changes, persistent, cleanup)
				}
			})
		}
	}
}

func TestPreviousConfirmationCleanup(t *testing.T) {
	const missing = `{"code":10008,"message":"unknown message"}`
	const denied = `{"code":50013,"message":"missing permissions"}`
	for _, tc := range []struct {
		name, prior, failAt string
		status              int
		body                string
		wantDelete, wantErr bool
	}{
		{"no previous reply", "", "", 0, "", false, false},
		{"same reply", "new", "", 0, "", false, false},
		{"found", "prior", "", 0, "", true, false},
		{"omitted reply channel", "prior", "POST", 200, `{"id":"new"}`, true, false},
		{"already gone", "prior", "GET/prior", 404, missing, false, false},
		{"lookup forbidden", "prior", "GET/prior", 403, denied, false, true},
		{"unknown channel", "prior", "GET/prior", 404, `{"code":10003}`, false, true},
		{"inconsistent status", "prior", "GET/prior", 403, missing, false, true},
		{"null lookup", "prior", "GET/prior", 200, `null`, false, true},
		{"wrong message", "prior", "GET/prior", 200, `{"id":"other"}`, false, true},
		{"wrong channel", "prior", "GET/prior", 200, `{"id":"prior","channel_id":"other"}`, false, true},
		{"gone after lookup", "prior", "DELETE/prior", 404, missing, true, false},
		{"delete forbidden", "prior", "DELETE/prior", 403, denied, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
				action := req.Method + strings.TrimPrefix(req.URL.String(), discordgo.EndpointChannelMessages("room"))
				calls = append(calls, action)
				if action == tc.failAt {
					return fakeResponse(tc.status, tc.body), nil
				}
				switch action {
				case "POST":
					return fakeResponse(200, `{"id":"new","channel_id":"room"}`), nil
				case "GET/prior":
					return fakeResponse(200, `{"id":"prior","channel_id":"room"}`), nil
				case "DELETE/prior":
					return fakeResponse(204, ""), nil
				}
				t.Fatal("unexpected request", action)
				return nil, nil
			})
			persistent = persistentData{Confirmation: tc.prior, User: "previous", LangMSG: "menu"}
			wantState := persistent
			wantState.Confirmation = "new"
			msg, err := confirm(s, "room", "confirmed")
			want := []string{"POST"}
			if tc.prior == "prior" {
				want = append(want, "GET/prior")
			}
			if tc.wantDelete {
				want = append(want, "DELETE/prior")
			}
			if (err != nil) != tc.wantErr || !reflect.DeepEqual(calls, want) || !reflect.DeepEqual(persistent, wantState) {
				t.Fatalf("calls %v, retained confirmation %q, error %v", calls, persistent.Confirmation, err)
			}
			if err == nil && (msg == nil || msg.ID != "new") {
				t.Fatal("successful confirmation lost its reply")
			}
		})
	}
}

func TestCommandCleanupDeniedLookups(t *testing.T) {
	for _, denyPrior := range []bool{true, false} {
		name := "help and previous request"
		if denyPrior {
			name = "previous confirmation"
		}
		t.Run(name, func(t *testing.T) {
			var calls []string
			s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
				action := req.Method + " " + strings.TrimPrefix(req.URL.String(), discordgo.EndpointAPI+"channels/")
				calls = append(calls, action)
				switch action {
				case "POST room/messages":
					return fakeResponse(200, `{"id":"new","channel_id":"room"}`), nil
				case "GET room/messages/prior":
					if !denyPrior {
						return fakeResponse(404, `{"code":10008}`), nil
					}
					fallthrough
				case "GET room/messages/help", "GET room/messages/previous":
					return fakeResponse(403, `{"code":50013}`), nil
				case "GET room":
					return fakeResponse(200, `{"id":"room"}`), nil
				case "PUT room/messages/request/reactions/ack/@me", "DELETE room/messages/prior",
					"DELETE room/messages/help", "DELETE room/messages/previous":
					return fakeResponse(204, ""), nil
				}
				t.Fatal("unexpected request", action)
				return nil, nil
			})
			first := testCommandLanguage()
			first.Reaction, first.UnsetBotChannel.Response = "ack", "unset confirmed"
			persistent = persistentData{AdminUsers: []string{"admin"}, Botchannel: "room", Help: "help", Confirmation: "prior", User: "previous"}
			if err := activateLanguage("first", first); err != nil {
				t.Fatal(err)
			}
			wantState := persistent
			wantState.Confirmation = "new"
			want := []string{"PUT room/messages/request/reactions/ack/@me", "POST room/messages", "GET room/messages/prior"}
			if !denyPrior {
				want = append(want, "GET room", "GET room/messages/help", "GET room/messages/previous")
				wantState.Botchannel, wantState.User = "", "request"
			}
			messageCreate(s, &discordgo.MessageCreate{Message: &discordgo.Message{
				ID: "request", ChannelID: "room", Content: "unset", Author: &discordgo.User{ID: "admin"},
			}})
			if !reflect.DeepEqual(calls, want) || !reflect.DeepEqual(persistent, wantState) {
				t.Fatalf("calls %v, confirmation %q, help %q, channel %q, request %q", calls, persistent.Confirmation, persistent.Help, persistent.Botchannel, persistent.User)
			}
		})
	}
}
