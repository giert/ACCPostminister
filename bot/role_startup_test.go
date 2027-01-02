package bot

import (
	"net/http"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"
)

func TestRoleStartup(t *testing.T) {
	const menu = `{"id":"menu","channel_id":"room","author":{"id":"self"},"content":"Choose\nchoice - reader"}`
	for _, tc := range []struct {
		name, saved, target string
		status              int
		body                string
	}{
		{"no saved ID", "", "unrelated", 0, ""},
		{"empty event ID", "", "", 0, ""},
		{"different message", "menu", "other", 0, ""},
		{"missing", "menu", "menu", 404, `{"code":10008}`},
		{"forbidden", "menu", "menu", 403, `{"code":50001}`},
		{"foreign author", "menu", "menu", 200, `{"id":"menu","channel_id":"room","author":{"id":"other"},"content":"Choose\nchoice - reader"}`},
		{"other bot post", "menu", "menu", 200, `{"id":"menu","channel_id":"room","author":{"id":"self"},"content":"Choose\nchoice - reader extra"}`},
		{"ambiguous saved choice", "menu", "menu", 200, `{"id":"menu","channel_id":"room","author":{"id":"self"},"content":"Choose\nchoice - reader\nchoice - writer"}`},
		{"wrong message", "menu", "menu", 200, `{"id":"other","channel_id":"room","author":{"id":"self"},"content":"Choose\nchoice - reader"}`},
		{"wrong channel", "menu", "menu", 200, `{"id":"menu","channel_id":"other","author":{"id":"self"},"content":"Choose\nchoice - reader"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := saveToFile(persistentData{Botchannel: "room", Role: tc.saved, AdminUsers: []string{"admin"}}, messagefile); err != nil {
				t.Fatal(err)
			}
			var lookups, adds, removes, replies int
			recovered := false
			s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
				action := req.Method + " " + strings.TrimPrefix(req.URL.String(), discordgo.EndpointAPI)
				switch action {
				case "GET channels/room/messages/menu":
					lookups++
					if recovered || tc.status == 0 {
						return fakeResponse(200, menu), nil
					}
					return fakeResponse(tc.status, tc.body), nil
				case "GET guilds/group/roles":
					if !recovered {
						t.Fatal("role lookup before verifying the menu")
					}
					return fakeResponse(200, `[{"id":"role","name":"reader"}]`), nil
				case "PUT guilds/group/members/member/roles/role":
					adds++
					return fakeResponse(204, ""), nil
				case "DELETE guilds/group/members/member/roles/role":
					removes++
					return fakeResponse(204, ""), nil
				case "GET guilds/group/members/member":
					return fakeRoleMember("role", adds > removes), nil
				case "POST channels/room/messages":
					replies++
					return fakeResponse(200, `{"id":"reply","channel_id":"room"}`), nil
				}
				t.Fatal("unexpected request", action)
				return nil, nil
			})
			persistent = persistentData{}
			roles = []struct{ Name, Emoji string }{{"reader", "choice"}}
			lang.Role.Response = ""
			lang.Role.ConfirmAdd, lang.Role.ConfirmRemove = "%s %s", "%s %s"
			if err := persistent.init(); err != nil {
				t.Fatal(err)
			}
			event := &discordgo.MessageReaction{
				GuildID: "group", UserID: "member", ChannelID: "room", MessageID: tc.target,
				Emoji: discordgo.Emoji{Name: "choice"},
			}
			react := func() {
				messageReactionAdd(s, &discordgo.MessageReactionAdd{MessageReaction: event})
				messageReactionRemove(s, &discordgo.MessageReactionRemove{MessageReaction: event})
			}
			react()
			wantLookups := 0
			if tc.status != 0 {
				wantLookups = 2
			}
			if persistent.Role != tc.saved || lookups != wantLookups || adds+removes+replies != 0 || persistent.Confirmation != "" {
				t.Fatalf("role %q, lookups %d, adds %d, removes %d, replies %d", persistent.Role, lookups, adds, removes, replies)
			}
			// Restored access or corrected content should make the same saved ID usable.
			if tc.status == 403 || tc.status == 200 {
				recovered = true
				react()
				if adds != 1 || removes != 1 || replies != 2 || lookups != 4 || persistent.Role != tc.saved {
					t.Fatalf("after recovery: adds %d, removes %d, replies %d, lookups %d", adds, removes, replies, lookups)
				}
			}
		})
	}
}

func TestRoleMenuRegistration(t *testing.T) {
	reactions := 0
	s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
		if req.Method != "PUT" || req.URL.String() != discordgo.EndpointAPI+"channels/room/messages/menu/reactions/choice/@me" {
			t.Fatal("unexpected request", req.Method, req.URL.Path)
		}
		reactions++
		return fakeResponse(204, ""), nil
	})
	persistent = persistentData{}
	roles = []struct{ Name, Emoji string }{{"reader", "choice"}}
	lang.Role.Response, lang.Role.Error = "Choose", "already set"
	if text, confirmation := role(s, nil); confirmation || text != "Choose\nchoice - reader" {
		t.Fatalf("unexpected menu %q, confirmation %v", text, confirmation)
	}
	if err := roleReactions(s, &discordgo.Message{ChannelID: "room"}, captureRequest("")); err == nil || persistent.Role != "" {
		t.Fatal("accepted a role post without an ID")
	}
	for _, id := range []string{"menu", "duplicate"} {
		if err := roleReactions(s, &discordgo.Message{ChannelID: "room", ID: id}, captureRequest("")); err != nil {
			t.Fatal(err)
		}
	}
	if text, confirmation := role(s, nil); !confirmation || text != "already set" || persistent.Role != "menu" || reactions != 1 {
		t.Fatalf("duplicate menu result %q, ID %q, reactions %d", text, persistent.Role, reactions)
	}
}
