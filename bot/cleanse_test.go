package bot

import (
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"
)

func TestCleanseChannelVerification(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"forbidden", 403, `{"code":50001}`},
		{"unknown channel", 404, `{"code":10003}`},
		{"wrong channel", 200, `{"id":"elsewhere"}`},
		{"unset during lookup", 200, `{"id":"room"}`},
		{"null channel", 200, `null`},
		{"no channel ID", 200, `{}`},
		{"unconfigured", 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			verified := false
			s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
				endpoint, _, _ := strings.Cut(req.URL.String(), "?")
				key := req.Method + " " + strings.TrimPrefix(endpoint, discordgo.EndpointAPI+"channels/")
				if req.Method == "POST" {
					var message discordgo.MessageSend
					if err := json.NewDecoder(req.Body).Decode(&message); err != nil {
						t.Fatal(err)
					}
					key += " " + message.Content
				}
				calls = append(calls, key)
				switch key {
				case "GET room":
					if verified {
						return fakeResponse(200, `{"id":"room"}`), nil
					}
					if tc.name == "unset during lookup" {
						persistent.Botchannel = ""
					}
					return fakeResponse(tc.status, tc.body), nil
				case "POST room/messages denied", "POST room/messages unavailable", "POST room/messages Bot channel not set or invalid":
					return fakeResponse(200, `{"id":"notice","channel_id":"room"}`), nil
				case "POST room/messages cleaning":
					return fakeResponse(200, `{"id":"fresh","channel_id":"room"}`), nil
				case "GET room/messages/prior", "GET room/messages/previous":
					return fakeResponse(200, `{"id":"`+strings.TrimPrefix(key, "GET room/messages/")+`","channel_id":"room"}`), nil
				case "GET room/messages":
					return fakeResponse(200, `[{"id":"fresh"},{"id":"previous"},{"id":"help"},{"id":"language"},{"id":"roles"},{"id":"pending"},{"id":"ordinary"}]`), nil
				case "PUT room/messages/request/reactions/ack/@me",
					"DELETE room/messages/prior", "DELETE room/messages/previous", "DELETE room/messages/ordinary":
					return fakeResponse(204, ""), nil
				}
				t.Fatalf("unexpected request %s", key)
				return nil, nil
			})
			l := testCommandLanguage()
			l.Reaction, l.AdminError = "ack", "denied"
			l.Cleanse.Response, l.Cleanse.Error = "cleaning", "unavailable"
			if tc.status == 0 {
				l.Cleanse.Error = "  "
			}
			if err := activateLanguage("test", l); err != nil {
				t.Fatal(err)
			}
			persistent = persistentData{
				Botchannel: "room", AdminUsers: []string{"admin"}, Confirmation: "prior", User: "previous",
				Help: "help", LangMSG: "language", Role: "roles",
				PendingRole: &roleMenuSetup{MessageID: "pending", ChannelID: "room", Count: 2, Next: 1},
			}
			if tc.status == 0 {
				persistent.Botchannel = ""
			}
			before := persistent
			pending := *persistent.PendingRole
			before.PendingRole = &pending
			run := func(user string) {
				messageCreate(s, &discordgo.MessageCreate{Message: &discordgo.Message{ID: "request", ChannelID: "room", Content: "clean", Author: &discordgo.User{ID: user}}})
			}
			run("guest")
			if !slices.Equal(calls, []string{"POST room/messages denied"}) || !reflect.DeepEqual(persistent, before) {
				t.Fatalf("member attempted %v or modified state", calls)
			}
			calls = nil
			run("admin")
			if tc.name == "unset during lookup" {
				before.Botchannel = ""
			}
			want := []string{"GET room", "POST room/messages unavailable"}
			if tc.status == 0 {
				want = []string{"POST room/messages Bot channel not set or invalid"}
			}
			if !slices.Equal(calls, want) || !reflect.DeepEqual(persistent, before) {
				t.Fatalf("failed lookup: calls %v, state changed %t", calls, !reflect.DeepEqual(persistent, before))
			}
			calls = nil
			verified = true
			persistent.Botchannel = "room"
			run("admin")
			want = []string{"GET room", "PUT room/messages/request/reactions/ack/@me", "POST room/messages cleaning",
				"GET room/messages/prior", "DELETE room/messages/prior",
				"GET room/messages", "DELETE room/messages/ordinary",
				"GET room/messages/previous", "DELETE room/messages/previous"}
			before.Botchannel, before.Confirmation, before.User = "room", "fresh", "request"
			if !slices.Equal(calls, want) || !reflect.DeepEqual(persistent, before) {
				t.Fatalf("retry: calls %v, state %+v", calls, persistent)
			}
		})
	}
}
