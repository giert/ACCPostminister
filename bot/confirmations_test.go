package bot

import (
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
			want = append(want, "GET room/messages/prior", "DELETE room/messages/prior", "GET room", "GET room/messages/help")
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
