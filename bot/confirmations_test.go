package bot

import (
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"
)

func TestCommandConfirmationRequiresMessageID(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"null reply", `null`},
		{"missing ID", `{"channel_id":"room"}`},
		{"empty ID", `{"id":"","channel_id":"room"}`},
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
				case "GET room/messages/prior", "GET room/messages/help", "GET room/messages/previous":
					return fakeResponse(200, `{"id":"found"}`), nil
				case "PUT room/messages/request/reactions/ack/@me",
					"DELETE room/messages/prior", "DELETE room/messages/help", "DELETE room/messages/previous":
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
			request := &discordgo.MessageCreate{Message: &discordgo.Message{
				ID: "request", ChannelID: "room", Content: "unset", Author: &discordgo.User{ID: "admin"},
			}}
			before := persistent
			messageCreate(s, request)
			want := []string{"PUT room/messages/request/reactions/ack/@me", "POST room/messages"}
			if !reflect.DeepEqual(calls, want) || !reflect.DeepEqual(persistent, before) {
				t.Fatalf("invalid reply left channel %q, confirmation %q and calls %v", persistent.Botchannel, persistent.Confirmation, calls)
			}

			calls, reply = nil, `{"id":"confirmed","channel_id":"room"}`
			messageCreate(s, request)
			want = append(want, "GET room/messages/prior", "DELETE room/messages/prior", "GET room", "GET room/messages/help",
				"DELETE room/messages/help", "GET room/messages/previous", "DELETE room/messages/previous")
			if !reflect.DeepEqual(calls, want) || persistent.Confirmation != "confirmed" || persistent.User != "request" ||
				persistent.Botchannel != "" || persistent.Help != "" {
				t.Fatalf("valid retry did not complete normally: %v", calls)
			}
		})
	}
}
