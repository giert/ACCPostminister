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

func TestCleanseChannelChangedDuringHistory(t *testing.T) {
	testCleanseChannelChange(t, "GET room/messages")
}

func TestCleanseChannelChangedDuringConfirmation(t *testing.T) {
	testCleanseChannelChange(t, "POST room/messages")
}

func TestCleanseChannelChangedDuringReaction(t *testing.T) {
	testCleanseChannelChange(t, "PUT room/messages/stale/reactions/ack/@me")
}

func TestCleanseChannelChangedDuringCleanup(t *testing.T) {
	for _, tc := range []struct{ name, step string }{
		{"confirmation lookup", "GET room/messages/prior"},
		{"missing confirmation", "GET room/messages/missing"},
		{"confirmation deletion", "DELETE room/messages/prior"},
		{"request lookup", "GET room/messages/previous"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testCleanseChannelChange(t, tc.step)
		})
	}
}

func testCleanseChannelChange(t *testing.T, changeDuring string) {
	t.Helper()
	for _, tc := range []struct{ name, channel string }{
		{"cleared", ""},
		{"switched", "elsewhere"},
		{"cleared and restored", "room"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			request, reply := "stale", "first"
			s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
				endpoint, _, _ := strings.Cut(req.URL.String(), "?")
				key := req.Method + " " + strings.TrimPrefix(endpoint, discordgo.EndpointAPI+"channels/")
				calls = append(calls, key)
				if request == "stale" && key == changeDuring {
					// Complete a newer command before returning the delayed response.
					if tc.channel == "room" {
						changeBotChannel("")
					}
					changeBotChannel(tc.channel)
					persistent.User, persistent.Confirmation = "newer", "notice"
					persistent.LangMSG = "language"
				}
				switch key {
				case "GET room":
					return fakeResponse(200, `{"id":"room"}`), nil
				case "POST room/messages":
					return fakeResponse(200, `{"id":"`+reply+`","channel_id":"room"}`), nil
				case "GET room/messages":
					if request == "stale" {
						return fakeResponse(200, `[{"id":"ordinary"},{"id":"previous"}]`), nil
					}
					return fakeResponse(200, `[
						{"id":"ordinary"},{"id":"help"},{"id":"language"},{"id":"roles"},
						{"id":"pending"},{"id":"newer"},{"id":"retry"},{"id":"fresh"}
					]`), nil
				case "GET room/messages/missing":
					return fakeResponse(404, `{"code":10008}`), nil
				case "GET room/messages/newer", "GET room/messages/notice", "GET room/messages/prior", "GET room/messages/previous":
					return fakeResponse(200, `{"id":"`+strings.TrimPrefix(key, "GET room/messages/")+`","channel_id":"room"}`), nil
				case "PUT room/messages/" + request + "/reactions/ack/@me",
					"DELETE room/messages/prior", "DELETE room/messages/previous",
					"DELETE room/messages/notice", "DELETE room/messages/ordinary", "DELETE room/messages/newer":
					return fakeResponse(204, ""), nil
				}
				t.Fatalf("unexpected request %s", key)
				return nil, nil
			})
			l := testCommandLanguage()
			l.Reaction, l.Cleanse.Response = "ack", "cleaning"
			if err := activateLanguage("test", l); err != nil {
				t.Fatal(err)
			}
			persistent = persistentData{
				Botchannel: "room", AdminUsers: []string{"admin"}, Help: "help", LangMSG: "older-menu", Role: "roles",
				Confirmation: "prior", User: "previous",
				PendingRole: &roleMenuSetup{MessageID: "pending", ChannelID: "room", Count: 2, Next: 1},
			}
			if changeDuring == "GET room/messages/missing" {
				persistent.Confirmation = "missing"
			}
			steps := []string{"GET room", "PUT room/messages/stale/reactions/ack/@me", "POST room/messages",
				"GET room/messages/" + persistent.Confirmation, "DELETE room/messages/prior",
				"GET room/messages", "DELETE room/messages/ordinary", "GET room/messages/previous"}
			run := func() {
				messageCreate(s, &discordgo.MessageCreate{Message: &discordgo.Message{
					ID: request, ChannelID: "room", Content: "clean", Author: &discordgo.User{ID: "admin"},
				}})
			}
			want := persistent
			pending := *persistent.PendingRole
			want.PendingRole = &pending
			want.Botchannel, want.User, want.Confirmation = tc.channel, "newer", "notice"
			want.LangMSG = "language"
			run()
			expected := steps[:slices.Index(steps, changeDuring)+1]
			if !slices.Equal(calls, expected) || !reflect.DeepEqual(persistent, want) {
				t.Errorf("stale command: calls %v, state %+v", calls, persistent)
			}

			changeBotChannel("room")
			request, reply, calls = "retry", "fresh", nil
			run()
			expected = []string{"GET room", "PUT room/messages/retry/reactions/ack/@me", "POST room/messages",
				"GET room/messages/notice", "DELETE room/messages/notice", "GET room/messages", "DELETE room/messages/ordinary",
				"GET room/messages/newer", "DELETE room/messages/newer"}
			want.Botchannel, want.User, want.Confirmation = "room", request, reply
			if !slices.Equal(calls, expected) || !reflect.DeepEqual(persistent, want) {
				t.Errorf("retry: calls %v, state %+v", calls, persistent)
			}
		})
	}
}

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
