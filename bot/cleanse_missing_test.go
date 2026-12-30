package bot

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"
)

func TestCleanseMalformedHistoryItem(t *testing.T) {
	for _, entry := range []string{`{}`, `{"id":""}`, `{"id":" "}`, `null`} {
		t.Run(entry, func(t *testing.T) {
			reads := 0
			s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
				endpoint, _, _ := strings.Cut(req.URL.String(), "?")
				if req.Method != http.MethodGet || endpoint != discordgo.EndpointChannelMessages("room") {
					t.Fatalf("unexpected request %s %s", req.Method, endpoint)
				}
				reads++
				return fakeResponse(200, `[{"id":"request"},{"id":"roles"},`+entry+`,{"id":"next"}]`), nil
			})
			// An unset saved ID could accidentally protect an empty history ID.
			persistent = persistentData{
				Botchannel: "room", User: "previous", Confirmation: "confirmation",
				Help: "help", LangMSG: "language", Role: "roles",
			}
			reply := &discordgo.Message{ID: "confirmation", ChannelID: "room"}
			if err := cleansing(s, reply, captureRequest("request")); err == nil || messageMissing(err) {
				t.Errorf("expected invalid history error, got %v", err)
			}
			if reads != 1 {
				t.Errorf("got %d history reads, want 1", reads)
			}
		})
	}
}

func TestCleanseMissingHistoryItem(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		proceed bool
	}{
		{"already gone", 404, `{"code":10008}`, true},
		{"missing permissions", 403, `{"code":50013}`, false},
		{"lost channel", 404, `{"code":10003}`, false},
		{"unspecified absence", 404, `{}`, false},
		{"inconsistent status", 403, `{"code":10008}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
				endpoint, _, _ := strings.Cut(req.URL.String(), "?")
				action := req.Method + " " + strings.TrimPrefix(endpoint, discordgo.EndpointAPI+"channels/room/")
				calls = append(calls, action)
				switch action {
				case "GET messages":
					return fakeResponse(200, `[
      {"id":"vanished"},{"id":"request"},{"id":"confirmation"},{"id":"previous"},
      {"id":"help"},{"id":"language"},{"id":"roles"},{"id":"pending"},{"id":"next"}
     ]`), nil
				case "DELETE messages/vanished":
					return fakeResponse(tc.status, tc.body), nil
				case "DELETE messages/next":
					return fakeResponse(204, ""), nil
				}
				t.Fatalf("unexpected request %s", action)
				return nil, nil
			})
			persistent = persistentData{
				Botchannel: "room", User: "previous", Confirmation: "confirmation",
				Help: "help", LangMSG: "language", Role: "roles",
				PendingRole: &roleMenuSetup{MessageID: "pending", ChannelID: "room", Count: 2, Next: 1},
			}
			reply := &discordgo.Message{ID: "confirmation", ChannelID: "room"}
			err := cleansing(s, reply, captureRequest("request"))
			want := []string{"GET messages", "DELETE messages/vanished"}
			if tc.proceed {
				want = append(want, "DELETE messages/next")
				if err != nil {
					t.Errorf("confirmed absence stopped cleanup: %v", err)
				}
			} else {
				var rest *discordgo.RESTError
				if !errors.As(err, &rest) || rest.Response == nil || rest.Response.StatusCode != tc.status {
					t.Errorf("expected original deletion error, got %v", err)
				}
			}
			if !slices.Equal(calls, want) {
				t.Errorf("got %v, want %v", calls, want)
			}
		})
	}
}
