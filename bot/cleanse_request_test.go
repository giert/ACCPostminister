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
		index := slices.Index(history, id)
		if index < 0 {
			return fakeResponse(404, `{"code":10008}`), nil
		}
		switch req.Method {
		case "GET":
			return fakeResponse(200, `{"id":"`+id+`","channel_id":"room"}`), nil
		case "DELETE":
			deleted = append(deleted, id)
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
	for _, id := range []string{"first", "second", "replay"} {
		if id != "replay" {
			current = id
			history = append(history, "ordinary-"+id, current)
		}
		reply = id + "-reply"
		messageCreate(s, &discordgo.MessageCreate{Message: &discordgo.Message{
			ID: current, ChannelID: "room", Content: "clean", Author: &discordgo.User{ID: "admin"},
		}})
		want := []string{"help", "language", "roles", "pending", current, reply}
		if !slices.Equal(history, want) || persistent.User != current || persistent.Confirmation != reply {
			t.Errorf("after %s: saved request %q and confirmation %q, remaining %v, deleted %v", id, persistent.User, persistent.Confirmation, history, deleted)
		}
	}
	if !slices.Equal(deleted, []string{"ordinary-first", "first-reply", "ordinary-second", "first", "second-reply"}) {
		t.Errorf("unexpected deletion order %v", deleted)
	}
}
