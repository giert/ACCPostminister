package bot

import (
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"
)

func TestSavedHelpRecovery(t *testing.T) {
	type exchange struct {
		action string
		status int
		body   string
	}
	channel := exchange{"GET room", 200, `{"id":"room"}`}
	saved := exchange{"GET room/messages/old", 200, `{"id":"old","channel_id":"room","author":{"id":"self"},"pinned":true}`}
	missing := exchange{saved.action, 404, `{"code":10008}`}
	post := exchange{"POST room/messages", 200, `{"id":"new","channel_id":"room"}`}
	pin := exchange{"PUT room/pins/new", 204, ""}
	pinned := exchange{"GET room/messages/new", 200, `{"id":"new","channel_id":"room","author":{"id":"self"},"pinned":true}`}
	type step struct {
		remove   bool
		wantErr  bool
		wantID   string
		requests []exchange
	}
	recheck := step{false, false, "old", []exchange{channel, saved}}
	replaced := step{false, false, "new", []exchange{channel, pinned}}
	for _, tc := range []struct {
		name  string
		steps []step
	}{
		{"missing", []step{
			{false, false, "new", []exchange{channel, missing, post, pin}}, replaced,
		}},
		{"forbidden", []step{
			{false, true, "old", []exchange{channel, {saved.action, 403, `{"code":50013}`}}}, recheck,
		}},
		{"unknown channel", []step{
			{false, true, "old", []exchange{channel, {saved.action, 404, `{"code":10003}`}}}, recheck,
		}},
		{"forbidden channel", []step{
			{false, true, "old", []exchange{{channel.action, 403, `{"code":50001}`}}}, recheck,
		}},
		{"wrong channel", []step{
			{false, true, "old", []exchange{{channel.action, 200, `{"id":"other"}`}}}, recheck,
		}},
		{"invalid post", []step{
			{false, true, "old", []exchange{channel, missing, {post.action, 200, `null`}}},
		}},
		{"already unpinned", []step{
			{false, false, "old", []exchange{channel, {saved.action, 200, `{"id":"old","author":{"id":"self"},"pinned":false}`}}},
		}},
		{"pin failed", []step{
			{false, true, "new", []exchange{channel, missing, post, {pin.action, 403, `{"code":50013}`}}},
			{false, false, "new", []exchange{channel, {pinned.action, 200, `{"id":"new","author":{"id":"self"},"pinned":false}`}, pin}}, replaced,
		}},
		{"pin already applied", []step{
			{false, true, "new", []exchange{channel, missing, post, {pin.action, 403, `{"code":50013}`}}}, replaced,
		}},
		{"remove missing", []step{
			{true, false, "", []exchange{channel, missing}},
			{true, false, "", nil},
		}},
		{"remove unrelated", []step{
			{true, true, "old", []exchange{channel, {saved.action, 200, `{"id":"old","author":{"id":"other"}}`}}},
			{true, true, "old", []exchange{channel, {saved.action, 200, `{"id":"old"}`}}},
		}},
		{"remove inaccessible", []step{
			{true, true, "old", []exchange{{channel.action, 403, `{"code":50001}`}}},
			{true, true, "old", []exchange{channel, {saved.action, 403, `{"code":50013}`}}},
			{true, false, "", []exchange{channel, saved, {"DELETE room/messages/old", 204, ""}}},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var pending []exchange
			s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
				action := req.Method + " " + strings.TrimPrefix(req.URL.String(), discordgo.EndpointAPI+"channels/")
				if len(pending) == 0 || action != pending[0].action {
					t.Fatalf("unexpected %s, remaining %v", action, pending)
				}
				next := pending[0]
				pending = pending[1:]
				return fakeResponse(next.status, next.body), nil
			})
			persistent = persistentData{Botchannel: "room", Help: "old"}
			lang.Help.Response = "help text"
			for i, step := range tc.steps {
				pending = step.requests
				run := botchannelHelpMessage
				if step.remove {
					run = botchannelHelpMessageDelete
				}
				err := run(s, configuredChannel())
				if (err != nil) != step.wantErr || persistent.Help != step.wantID || len(pending) != 0 {
					t.Fatalf("attempt %d: error %v, saved %q, remaining %v", i+1, err, persistent.Help, pending)
				}
			}
		})
	}
}

func TestHelpChannelChange(t *testing.T) {
	const lookup, post, pin = "GET/messages/old", "POST/messages", "PUT/pins/replacement"
	for _, tc := range []struct {
		name, command, interrupt, destination string
		restore, pending, fail                bool
	}{
		{"set-confirmation", "set", "confirm", "other", false, false, false},
		{"unset-confirmation", "unset", "confirm", "room", true, false, false},
		{"verify", "set", "GET", "other", false, false, false},
		{"missing", "set", lookup, "", false, false, false},
		{"pending", "set", lookup, "room", true, true, false},
		{"post-switch", "set", post, "other", false, false, false},
		{"post-restore", "set", post, "room", true, false, false},
		{"post-same-channel", "set", post, "room", false, false, false},
		{"pin", "set", pin, "", false, false, false},
		{"failed-pin-same-channel", "set", pin, "room", false, false, true},
		{"remove-lookup", "unset", lookup, "other", false, false, false},
		{"remove-same-channel", "unset", lookup, "room", false, false, false},
		{"remove", "unset", "DELETE/messages/old", "room", true, false, false},
		{"request", "set", "GET/messages/previous", "room", true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			room, request, command := "room", "stale", tc.command
			var calls []string
			s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
				action := req.Method + strings.TrimPrefix(req.URL.String(), discordgo.EndpointAPI+"channels/"+room)
				if action == post && len(calls) == 1 {
					action = "confirm"
				}
				calls = append(calls, action)
				if request == "stale" && action == tc.interrupt {
					// A newer command has saved a post but still needs to pin it.
					if tc.restore {
						changeBotChannel("")
					}
					changeBotChannel(tc.destination)
					persistent.Help, persistent.PendingHelpPin = "current", true
					persistent.User, persistent.Confirmation = "newer", "notice"
					if tc.fail {
						return fakeResponse(403, `{"code":50013}`), nil
					}
				}
				switch action {
				case "confirm":
					return fakeResponse(200, `{"id":"`+request+`-reply"}`), nil
				case "GET":
					return fakeResponse(200, `{"id":"`+room+`"}`), nil
				case lookup:
					if tc.command == "unset" || tc.pending {
						return fakeResponse(200, `{"id":"old","author":{"id":"self"}}`), nil
					}
					return fakeResponse(404, `{"code":10008}`), nil
				case post:
					return fakeResponse(200, `{"id":"replacement","channel_id":"room"}`), nil
				case "GET/messages/current":
					return fakeResponse(200, `{"id":"current","author":{"id":"self"}}`), nil
				case "GET/messages/newer", "GET/messages/notice", "GET/messages/previous":
					return fakeResponse(200, `{"id":"`+strings.TrimPrefix(action, "GET/messages/")+`"}`), nil
				case "PUT/messages/" + request + "/reactions/ack/@me", pin, "PUT/pins/current",
					"DELETE/messages/notice", "DELETE/messages/newer", "DELETE/messages/old":
					return fakeResponse(204, ""), nil
				}
				t.Fatal("unexpected request", action)
				return nil, nil
			})
			l := testCommandLanguage()
			l.Reaction, l.Help.Response = "ack", "help text"
			l.BotChannel.Response, l.UnsetBotChannel.Response = "set", "unset"
			if err := activateLanguage("test", l); err != nil {
				t.Fatal(err)
			}
			persistent = persistentData{
				Botchannel: room, AdminUsers: []string{"admin"}, User: "previous",
				Help: "old", PendingHelpPin: tc.pending, LangMSG: "menu", Role: "roles",
			}
			run := func() {
				messageCreate(s, &discordgo.MessageCreate{Message: &discordgo.Message{
					ID: request, ChannelID: room, Content: command, Author: &discordgo.User{ID: "admin"},
				}})
			}
			want := persistent
			want.Botchannel, want.Help, want.PendingHelpPin = tc.destination, "current", true
			want.User, want.Confirmation = "newer", "notice"
			steps := []string{"PUT/messages/stale/reactions/ack/@me", "confirm", "GET", lookup}
			if command == "unset" {
				steps = append(steps, "DELETE/messages/old")
			} else {
				steps = append(steps, post, pin, "GET/messages/previous")
			}
			run()
			if !slices.Equal(calls, steps[:slices.Index(steps, tc.interrupt)+1]) || !reflect.DeepEqual(persistent, want) {
				t.Fatalf("stale command: calls %v, state %+v", calls, persistent)
			}

			if tc.destination != "" {
				room = tc.destination
			}
			request, command, calls = "retry", "set", nil
			run()
			want.Botchannel, want.User, want.Confirmation, want.PendingHelpPin = room, request, "retry-reply", false
			expected := []string{"PUT/messages/retry/reactions/ack/@me", "confirm", "GET/messages/notice", "DELETE/messages/notice",
				"GET", "GET/messages/current", "PUT/pins/current", "GET/messages/newer", "DELETE/messages/newer"}
			if !slices.Equal(calls, expected) || !reflect.DeepEqual(persistent, want) {
				t.Fatalf("retry: calls %v, state %+v", calls, persistent)
			}
		})
	}
}

func TestHelpStartup(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := saveToFile(persistentData{Botchannel: "room", Role: "roles"}, messagefile); err != nil {
		t.Fatal(err)
	}
	var p persistentData
	if err := p.init(); err != nil || p.Help != "" || p.Role != "roles" {
		t.Fatalf("startup saved help %q, role %q, error %v", p.Help, p.Role, err)
	}
}
