package bot

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"
)

func TestCleanseKeepsLatestRequest(t *testing.T) {
	var current, reply string
	var deleted []string
	reads := 0
	history := []string{"help", "language", "roles", "pending"}
	s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
		endpoint, _, _ := strings.Cut(req.URL.String(), "?")
		key := req.Method + " " + strings.TrimPrefix(endpoint, discordgo.EndpointAPI+"channels/")
		switch key {
		case "GET room":
			return fakeResponse(200, `{"id":"room"}`), nil
		case "PUT room/messages/" + current + "/reactions/ack/@me":
			return fakeResponse(204, ""), nil
		case "POST room/messages":
			history = append(history, reply)
			return fakeResponse(200, `{"id":"`+reply+`","channel_id":"room"}`), nil
		case "GET room/messages":
			reads++
			if reads == 1 {
				return fakeResponse(200, `[
					{"id":"ordinary-first","channel_id":"elsewhere"},
					{"id":"later"}
				]`), nil
			}
			messages := make([]discordgo.Message, 0, len(history))
			for _, id := range history {
				messages = append(messages, discordgo.Message{ID: id, ChannelID: "room"})
			}
			data, err := json.Marshal(messages)
			if err != nil {
				t.Fatal(err)
			}
			return fakeResponse(200, string(data)), nil
		}
		id, ok := strings.CutPrefix(endpoint, discordgo.EndpointChannelMessages("room")+"/")
		if !ok {
			t.Fatal("unexpected request", key)
		}
		if req.Method == http.MethodDelete {
			deleted = append(deleted, id)
		}
		index := slices.Index(history, id)
		if index < 0 {
			return fakeResponse(404, `{"code":10008}`), nil
		}
		switch req.Method {
		case "GET":
			return fakeResponse(200, `{"id":"`+id+`","channel_id":"room"}`), nil
		case "DELETE":
			history = slices.Delete(history, index, index+1)
			return fakeResponse(204, ""), nil
		}
		t.Fatal("unexpected request", key)
		return nil, nil
	})
	l := testCommandLanguage()
	l.Reaction, l.Cleanse.Response = "ack", "cleaning"
	if err := activateLanguage("test", l); err != nil {
		t.Fatal(err)
	}
	persistent = persistentData{
		Botchannel: "room", AdminUsers: []string{"admin"}, Help: "help", LangMSG: "language", Role: "roles",
		PendingRole: &roleMenuSetup{MessageID: "pending", ChannelID: "room", Count: 2, Next: 1},
	}
	run := func() {
		messageCreate(s, &discordgo.MessageCreate{Message: &discordgo.Message{
			ID: current, ChannelID: "room", Content: "clean", Author: &discordgo.User{ID: "admin"},
		}})
	}
	current, reply = "first", "mismatch-reply"
	history = append(history, "ordinary-first", "later", current)
	run()
	if reads != 1 || len(deleted) != 0 || persistent.User != current || persistent.Confirmation != reply {
		t.Fatalf("after mismatch: reads %d, deleted %v, request %q, confirmation %q", reads, deleted, persistent.User, persistent.Confirmation)
	}

	// Retry the same command with matching history, then replace and replay it.
	for _, id := range []string{"first", "second", "replay"} {
		if id == "second" {
			current = id
			history = append(history, "ordinary-"+id, current)
		}
		reply = id + "-reply"
		run()
		want := []string{"help", "language", "roles", "pending", current, reply}
		if !slices.Equal(history, want) || persistent.User != current || persistent.Confirmation != reply {
			t.Errorf("after %s: saved request %q and confirmation %q, remaining %v, deleted %v", id, persistent.User, persistent.Confirmation, history, deleted)
		}
	}
	if !slices.Equal(deleted, []string{"mismatch-reply", "ordinary-first", "later", "first-reply", "ordinary-second", "first", "second-reply"}) {
		t.Errorf("unexpected deletion order %v", deleted)
	}
}
