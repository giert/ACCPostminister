package bot

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"
)

func TestRoleSetupRetry(t *testing.T) {
	for _, fail := range []string{"one", "two"} {
		t.Run(fail, func(t *testing.T) {
			t.Chdir(t.TempDir())
			const menu = "Choose\none - reader\ntwo - writer"
			const post = `{"id":"menu","channel_id":"room","author":{"id":"self"},"content":"Choose\none - reader\ntwo - writer"}`
			var attempts, posts, changes []string
			var lookups int
			failed, accessible := false, false
			s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
				key := req.Method + " " + strings.TrimPrefix(req.URL.String(), discordgo.EndpointAPI)
				switch key {
				case "POST channels/room/messages":
					var msg discordgo.MessageSend
					if err := json.NewDecoder(req.Body).Decode(&msg); err != nil {
						t.Fatal(err)
					}
					posts = append(posts, msg.Content)
					if msg.Content == menu {
						return fakeResponse(200, post), nil
					}
					return fakeResponse(200, `{"id":"reply","channel_id":"room"}`), nil
				case "PUT channels/room/messages/menu/reactions/one/@me", "PUT channels/room/messages/menu/reactions/two/@me":
					emoji := strings.TrimSuffix(strings.TrimPrefix(key, "PUT channels/room/messages/menu/reactions/"), "/@me")
					attempts = append(attempts, emoji)
					if !failed && emoji == fail {
						failed = true
						return fakeResponse(403, `{"code":50013}`), nil
					}
					return fakeResponse(204, ""), nil
				case "GET channels/room/messages/menu":
					lookups++
					if !accessible {
						return fakeResponse(403, `{"code":50001}`), nil
					}
					return fakeResponse(200, post), nil
				case "GET guilds/group/roles":
					return fakeResponse(200, `[{"id":"reader-id","name":"reader"}]`), nil
				case "PUT guilds/group/members/member/roles/reader-id", "DELETE guilds/group/members/member/roles/reader-id":
					changes = append(changes, req.Method)
					return fakeResponse(204, ""), nil
				case "GET guilds/group/members/member":
					return fakeResponse(200, `{"user":{"username":"guest"}}`), nil
				case "GET channels/room/messages/first", "GET channels/room/messages/blocked", "GET channels/room/messages/prior":
					return fakeResponse(404, `{"code":10008}`), nil
				}
				if strings.HasPrefix(key, "PUT channels/room/messages/") && strings.HasSuffix(key, "/reactions/ack/@me") {
					return fakeResponse(204, ""), nil
				}
				t.Fatal("unexpected request", key)
				return nil, nil
			})
			persistent = persistentData{Botchannel: "room", AdminUsers: []string{"admin"}, Confirmation: "prior", Help: "help", LangMSG: "language"}
			roles = []struct{ Name, Emoji string }{{"reader", "one"}, {"writer", "two"}}
			l := testCommandLanguage()
			l.Role.Response, l.Role.Error, l.AdminError, l.Reaction = "Choose", "already set", "denied", "ack"
			l.Role.ConfirmAdd, l.Role.ConfirmRemove = "%s added %s", "%s removed %s"
			if err := activateLanguage("test", l); err != nil {
				t.Fatal(err)
			}
			command := func(id, user string) {
				messageCreate(s, &discordgo.MessageCreate{Message: &discordgo.Message{ChannelID: "room", ID: id, Author: &discordgo.User{ID: user}, Content: "role"}})
			}
			react := func() {
				event := &discordgo.MessageReaction{MessageID: "menu", ChannelID: "room", GuildID: "group", UserID: "member", Emoji: discordgo.Emoji{Name: "one"}}
				messageReactionAdd(s, &discordgo.MessageReactionAdd{MessageReaction: event})
				messageReactionRemove(s, &discordgo.MessageReactionRemove{MessageReaction: event})
			}
			command("first", "admin")
			accessible = true
			react()
			want := []string{"one"}
			if fail == "two" {
				want = append(want, "two")
			}
			if persistent.Role != "" || !persistent.contains("menu") || !slices.Equal(attempts, want) || len(changes) != 0 || lookups != 0 || !slices.Equal(posts, []string{menu}) {
				t.Errorf("partial role %q, attempts %v, changes %v, lookups %d, posts %q", persistent.Role, attempts, changes, lookups, posts)
			}
			if err := saveToFile(persistent, messagefile); err != nil {
				t.Fatal(err)
			}
			persistent = persistentData{}
			if err := persistent.init(); err != nil {
				t.Fatal(err)
			}
			if setup := persistent.PendingRole; setup == nil || setup.MessageID != "menu" || setup.ChannelID != "room" || setup.Next != len(want)-1 {
				t.Fatalf("lost setup progress after reload: %+v", setup)
			}
			command("denied", "member")
			if persistent.User != "first" || !slices.Equal(posts, []string{menu, "denied"}) || !slices.Equal(attempts, want) || lookups != 0 {
				t.Errorf("unauthorized retry: user %q, posts %q, attempts %v, lookups %d", persistent.User, posts, attempts, lookups)
			}
			accessible = false
			command("blocked", "admin")
			react()
			if persistent.Role != "" || !persistent.contains("menu") || lookups != 1 || !slices.Equal(attempts, want) || len(changes) != 0 {
				t.Errorf("blocked retry: role %q, lookups %d, attempts %v, changes %v", persistent.Role, lookups, attempts, changes)
			}
			accessible = true
			command("retry", "admin")
			if fail == "one" {
				want = append(want, "one")
			}
			want = append(want, "two")
			if persistent.PendingRole != nil || persistent.Role != "menu" || persistent.Confirmation != "prior" || persistent.Help != "help" || persistent.LangMSG != "language" || !slices.Equal(attempts, want) || !slices.Equal(posts, []string{menu, "denied"}) || lookups != 2 {
				t.Fatalf("retry: role %q, confirmation %q, attempts %v, posts %q, lookups %d", persistent.Role, persistent.Confirmation, attempts, posts, lookups)
			}
			react()
			if !slices.Equal(changes, []string{"PUT", "DELETE"}) || len(posts) != 4 {
				t.Fatalf("completed menu: changes %v, posts %q", changes, posts)
			}
		})
	}
}

func TestPendingRoleVerification(t *testing.T) {
	const menu = `{"id":"menu","channel_id":"room","author":{"id":"self"},"content":"Choose\none - reader\ntwo - writer"}`
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"deleted", 404, `{"code":10008}`},
		{"foreign", 200, strings.Replace(menu, "self", "other", 1)},
		{"changed choices", 200, strings.Replace(menu, "reader", "other", 1)},
		{"wrong post", 200, strings.Replace(menu, "menu", "other", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lookups := 0
			s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
				if req.Method != "GET" || req.URL.String() != discordgo.EndpointChannelMessage("room", "menu") {
					t.Fatal("unexpected action", req.Method, req.URL.Path)
				}
				lookups++
				return fakeResponse(tc.status, tc.body), nil
			})
			setup := roleMenuSetup{MessageID: "menu", ChannelID: "room", Count: 2, Next: 1}
			original := setup
			persistent = persistentData{PendingRole: &setup}
			roles = []struct{ Name, Emoji string }{{"reader", "one"}, {"writer", "two"}}
			for _, room := range []string{"other", "room"} {
				if _, err := pendingRoleMessage(s, room); err == nil {
					t.Fatal("accepted invalid pending menu")
				}
			}
			if lookups != 1 || persistent.PendingRole != &setup || setup != original || persistent.Role != "" {
				t.Fatalf("lookups %d, setup %+v", lookups, persistent.PendingRole)
			}
		})
	}
}
