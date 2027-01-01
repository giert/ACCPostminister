package bot

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

func TestOverlappingRoleCommands(t *testing.T) {
	for _, outcome := range []string{"success", "retry"} {
		t.Run(outcome, func(t *testing.T) {
			const menu = "Choose\none - reader\ntwo - writer"
			const post = `{"id":"menu","channel_id":"room","author":{"id":"self"},"content":"Choose\none - reader\ntwo - writer"}`
			paused, release := make(chan struct{}), make(chan struct{})
			resume := sync.OnceFunc(func() { close(release) })
			var hold sync.Once
			var mu sync.Mutex
			var calls []string
			var assigned bool
			record := func(call string) {
				mu.Lock()
				defer mu.Unlock()
				calls = append(calls, call)
			}
			check := func(want []string) {
				t.Helper()
				mu.Lock()
				defer mu.Unlock()
				if !slices.Equal(calls, want) {
					t.Errorf("calls %q, want %q", calls, want)
				}
			}
			s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
				key := req.Method + " " + strings.TrimPrefix(req.URL.String(), discordgo.EndpointAPI)
				switch key {
				case "POST channels/room/messages":
					var msg discordgo.MessageSend
					if err := json.NewDecoder(req.Body).Decode(&msg); err != nil {
						t.Error(err)
					}
					record(msg.Content)
					if msg.Content == menu {
						return fakeResponse(200, post), nil
					}
					return fakeResponse(200, `{"id":"reply","channel_id":"room"}`), nil
				case "PUT channels/room/messages/first/reactions/ack/@me", "PUT channels/room/messages/second/reactions/ack/@me":
					record(strings.Split(key, "/")[3])
					return fakeResponse(204, ""), nil
				case "PUT channels/room/messages/menu/reactions/one/@me":
					record("one")
					return fakeResponse(204, ""), nil
				case "PUT channels/room/messages/menu/reactions/two/@me":
					record("two")
					fail := false
					hold.Do(func() {
						close(paused)
						select {
						case <-release:
							fail = outcome == "retry"
						case <-time.After(5 * time.Second):
							t.Error("timed out waiting to release final reaction")
						}
					})
					if fail {
						return fakeResponse(403, `{"code":50013}`), nil
					}
					return fakeResponse(204, ""), nil
				case "GET channels/room/messages/menu":
					record("verify")
					return fakeResponse(200, post), nil
				case "GET channels/room/messages/first":
					record("cleanup")
					return fakeResponse(404, `{"code":10008}`), nil
				case "GET guilds/group/roles":
					record("roles")
					return fakeResponse(200, `[{"id":"reader-id","name":"reader"}]`), nil
				case "PUT guilds/group/members/member/roles/reader-id", "DELETE guilds/group/members/member/roles/reader-id":
					record(req.Method)
					assigned = req.Method == "PUT"
					return fakeResponse(204, ""), nil
				case "GET guilds/group/members/member":
					record("member")
					return fakeRoleMember("reader-id", assigned), nil
				}
				t.Errorf("unexpected request %s", key)
				return fakeResponse(403, `{"code":50013}`), nil
			})
			persistent = persistentData{Botchannel: "room", AdminUsers: []string{"first", "second"}}
			roles = []struct{ Name, Emoji string }{{"reader", "one"}, {"writer", "two"}}
			l := testCommandLanguage()
			l.Role.Response, l.Role.Error, l.Reaction = "Choose", "already set", "ack"
			l.Role.ConfirmAdd, l.Role.ConfirmRemove = "%s added %s", "%s removed %s"
			if err := activateLanguage("test", l); err != nil {
				t.Fatal(err)
			}

			wait := func(ch <-chan struct{}, what string) {
				t.Helper()
				select {
				case <-ch:
				case <-time.After(5 * time.Second):
					t.Fatalf("timed out waiting for %s", what)
				}
			}
			start := func(id string) <-chan struct{} {
				started, done := make(chan struct{}), make(chan struct{})
				t.Cleanup(func() { wait(done, id+" command exit") })
				go func() {
					defer close(done)
					// The second caller must encounter setup still in progress.
					// Probe before signalling so this check needs no timing delay.
					if id == "second" && roleSetupMu.TryLock() {
						roleSetupMu.Unlock()
						t.Error("role command lock released before the final reaction")
					}
					close(started)
					messageCreate(s, &discordgo.MessageCreate{Message: &discordgo.Message{ChannelID: "room", ID: id, Author: &discordgo.User{ID: id}, Content: "role"}})
				}()
				wait(started, id)
				return done
			}
			react := func() {
				event := &discordgo.MessageReaction{MessageID: "menu", ChannelID: "room", GuildID: "group", UserID: "member", Emoji: discordgo.Emoji{Name: "one"}}
				messageReactionAdd(s, &discordgo.MessageReactionAdd{MessageReaction: event})
				messageReactionRemove(s, &discordgo.MessageReactionRemove{MessageReaction: event})
			}

			defer resume()
			first := start("first")
			wait(paused, "final reaction")
			second := start("second")
			react()
			want := []string{"first", menu, "one", "two"}
			check(want)
			if activeRoleMessage("menu") {
				t.Error("partial menu became active")
			}
			resume()
			wait(first, "first command")
			wait(second, "second command")

			if outcome == "retry" {
				want = append(want, "second", "verify", "two", "cleanup")
			} else {
				want = append(want, "second", "already set", "cleanup")
			}
			check(want)
			if persistent.PendingRole != nil || persistent.Role != "menu" || persistent.User != "second" {
				t.Fatalf("pending %+v, role %q, request %q", persistent.PendingRole, persistent.Role, persistent.User)
			}
			react()
			check(append(want, "verify", "roles", "member", "PUT", "guest added reader", "verify", "roles", "member", "DELETE", "guest removed reader"))
		})
	}
}
