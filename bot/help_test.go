package bot

import (
	"net/http"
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
				err := run(s)
				if (err != nil) != step.wantErr || persistent.Help != step.wantID || len(pending) != 0 {
					t.Fatalf("attempt %d: error %v, saved %q, remaining %v", i+1, err, persistent.Help, pending)
				}
			}
		})
	}
}

func TestHelpStartup(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := saveToFile(persistentData{Botchannel: "room", Role: "roles"}, messagefile); err != nil {
		t.Fatal(err)
	}
	s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
		action := req.Method + " " + strings.TrimPrefix(req.URL.String(), discordgo.EndpointAPI+"channels/")
		switch action {
		case "GET room":
			return fakeResponse(200, `{"id":"room"}`), nil
		case "GET room/messages/roles":
			return fakeResponse(200, `{"id":"roles"}`), nil
		case "GET room/messages/":
			return fakeResponse(404, `{"code":10008}`), nil
		case "GET room/messages":
			return fakeResponse(200, `[{"id":"unrelated","content":"other text"}]`), nil
		}
		t.Fatal("unexpected action", action)
		return nil, nil
	})
	lang.Help.Response = ""
	var p persistentData
	if err := p.init(s); err != nil || p.Help != "" || p.Role != "roles" {
		t.Fatalf("startup saved help %q, role %q, error %v", p.Help, p.Role, err)
	}
}
