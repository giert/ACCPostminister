package bot

import (
	"net/http"
	"reflect"
	"strings"
	"testing"

	"ACCPostminister/language"

	"github.com/bwmarrin/discordgo"
)

func TestMenuPostChannel(t *testing.T) {
	original := language.Languages
	t.Cleanup(func() { language.Languages = original })
	language.Languages = map[string]string{"second": "../testdata/second.json"}
	testMenuPostChannel(t, "language", "second")
	testMenuPostChannel(t, "role", "one")
}

func testMenuPostChannel(t *testing.T, command, emoji string) {
	t.Helper()
	const ack, post = "PUT room/messages/request/reactions/ack/@me", "POST room/messages"
	for _, tc := range []struct{ scenario, changeDuring, destination string }{
		{"room", "", "room"},
		{"omitted", "", "room"},
		{"acknowledgement", ack, ""},
		{"switched", post, "other"},
		{"cleared", post, ""},
		{"restored", post, "room"},
	} {
		t.Run(command+"/"+tc.scenario, func(t *testing.T) {
			var calls []string
			candidateChannel := "elsewhere"
			if tc.changeDuring != "" {
				candidateChannel = "room"
			}
			retry := false
			s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
				action := req.Method + " " + strings.TrimPrefix(req.URL.String(), discordgo.EndpointAPI+"channels/")
				calls = append(calls, action)
				if !retry && action == tc.changeDuring {
					// A newer command finishes before the original response returns.
					if tc.destination == "room" {
						changeBotChannel("")
					}
					changeBotChannel(tc.destination)
					persistent.User, persistent.Confirmation = "newer", "notice"
					persistent.LangMSG = "newer-menu"
				}
				switch action {
				case post:
					if !retry {
						return fakeResponse(200, `{"id":"candidate","channel_id":"`+candidateChannel+`"}`), nil
					}
					if tc.scenario == "omitted" {
						return fakeResponse(200, `{"id":"fresh"}`), nil
					}
					return fakeResponse(200, `{"id":"fresh","channel_id":"room"}`), nil
				case "GET room/messages/newer", "GET room/messages/previous":
					id := strings.TrimPrefix(action, "GET room/messages/")
					return fakeResponse(200, `{"id":"`+id+`","channel_id":"room"}`), nil
				case ack, "PUT room/messages/fresh/reactions/" + emoji + "/@me",
					"DELETE room/messages/previous", "DELETE room/messages/newer":
					return fakeResponse(204, ""), nil
				}
				t.Fatal("unexpected request", action)
				return nil, nil
			})
			l := testCommandLanguage()
			l.Reaction, l.Language.Response, l.Role.Response = "ack", "Languages", "Roles"
			if err := activateLanguage("first", l); err != nil {
				t.Fatal(err)
			}
			roles = []struct{ Name, Emoji string }{{"reader", "one"}}
			persistent = persistentData{
				Botchannel: "room", AdminUsers: []string{"admin"}, LangMSG: "original",
				Language: "first", Confirmation: "prior", User: "previous",
			}
			if command == "language" {
				persistent.Role = "roles"
			}
			request := &discordgo.MessageCreate{Message: &discordgo.Message{
				ID: "request", ChannelID: "room", Content: command, Author: &discordgo.User{ID: "admin"},
			}}
			wantState := persistent
			if tc.changeDuring != "" {
				wantState.Botchannel = tc.destination
				wantState.User, wantState.Confirmation, wantState.LangMSG = "newer", "notice", "newer-menu"
			}
			messageCreate(s, request)
			want := []string{ack}
			if tc.changeDuring != ack {
				want = append(want, post)
				messageReactionAdd(s, &discordgo.MessageReactionAdd{MessageReaction: &discordgo.MessageReaction{
					UserID: "admin", ChannelID: candidateChannel, MessageID: "candidate", Emoji: discordgo.Emoji{Name: emoji},
				}})
			}
			if !reflect.DeepEqual(calls, want) || !reflect.DeepEqual(persistent, wantState) {
				t.Fatalf("rejected menu: calls %v, state %+v", calls, persistent)
			}

			changeBotChannel("room")
			wantState.Botchannel = "room"
			calls, retry = nil, true
			messageCreate(s, request)
			want = []string{ack, post, "PUT room/messages/fresh/reactions/" + emoji + "/@me",
				"GET room/messages/" + wantState.User, "DELETE room/messages/" + wantState.User}
			wantState.User = "request"
			if command == "language" {
				wantState.LangMSG = "fresh"
			} else {
				wantState.Role = "fresh"
			}
			if !reflect.DeepEqual(calls, want) || !reflect.DeepEqual(persistent, wantState) {
				t.Fatalf("retry: calls %v, state %+v", calls, persistent)
			}
		})
	}
}

func TestLanguageMenuSetupFailure(t *testing.T) {
	original := language.Languages
	t.Cleanup(func() { language.Languages = original })
	language.Languages = map[string]string{"second": "../testdata/second.json", "other": "../testdata/second.json"}
	for _, tc := range []struct {
		name                  string
		failAt                int
		pending, cleanupFails bool
	}{
		{"first reaction", 1, false, false},
		{"partial menu", 2, false, false},
		{"prior cleanup pending", 1, true, false},
		{"partial menu deletion fails", 2, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			var puts int
			s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
				action := req.Method + strings.TrimPrefix(req.URL.String(), discordgo.EndpointChannelMessages("room"))
				calls = append(calls, action)
				switch action {
				case "PUT/candidate/reactions/second/@me", "PUT/candidate/reactions/other/@me":
					puts++
					if puts == tc.failAt {
						return fakeResponse(403, `{"code":50013,"message":"cannot add reaction"}`), nil
					}
				case "DELETE/candidate":
					if tc.cleanupFails {
						return fakeResponse(403, `{"code":50013,"message":"cannot delete candidate"}`), nil
					}
				case "POST":
					return fakeResponse(200, `{"id":"confirmed"}`), nil
				case "GET/prior":
					return fakeResponse(200, `{"id":"prior"}`), nil
				case "DELETE/prior", "DELETE/original":
				default:
					t.Fatalf("unexpected request %s", action)
				}
				return fakeResponse(204, ""), nil
			})
			persistent = persistentData{LangMSG: "original", Confirmation: "prior", AdminUsers: []string{"admin"}}
			if tc.pending {
				persistent.Confirmation = "confirmed"
				persistent.PendingMenuDelete = "original"
				persistent.PendingConfirmationDelete = "prior"
				persistent.PendingConfirmationLookup = true
			}
			before := persistent
			err := languageReactions(s, &discordgo.Message{ID: "candidate", ChannelID: "room"})
			if err == nil || !strings.Contains(err.Error(), "cannot add reaction") || !reflect.DeepEqual(persistent, before) {
				t.Fatalf("failed setup left menu %q and pending cleanup %q, got %v", persistent.LangMSG, persistent.PendingMenuDelete, err)
			}
			if puts != tc.failAt || len(calls) != puts+1 || calls[puts] != "DELETE/candidate" ||
				strings.Contains(err.Error(), "cannot delete candidate") != tc.cleanupFails {
				t.Fatalf("unexpected cleanup %v, error %v", calls, err)
			}

			react := func(id string) {
				messageReactionAdd(s, &discordgo.MessageReactionAdd{MessageReaction: &discordgo.MessageReaction{
					UserID: "admin", MessageID: id, ChannelID: "room", Emoji: discordgo.Emoji{Name: "second"},
				}})
			}
			calls = nil
			react("candidate")
			if len(calls) != 0 || !reflect.DeepEqual(persistent, before) {
				t.Fatal("incomplete menu accepted a selection")
			}
			react("original")
			want := []string{"GET/prior", "DELETE/prior", "DELETE/original"}
			if !tc.pending {
				want = append([]string{"POST"}, want...)
			}
			if !reflect.DeepEqual(calls, want) || persistent.LangMSG != "" || persistent.Confirmation != "confirmed" {
				t.Fatalf("original menu did not finish normally, got %v", calls)
			}
		})
	}
}

func TestOverlappingLanguageMenus(t *testing.T) {
	original := language.Languages
	t.Cleanup(func() { language.Languages = original })
	language.Languages = map[string]string{"second": "../testdata/second.json"}
	for _, tc := range []struct {
		name                    string
		overlap, failNew        bool
		wantActive, wantDeleted string
	}{
		{"first completes first", false, false, "newer", ""},
		{"first completes last", true, false, "newer", "first"},
		{"newer setup fails", true, true, "first", "newer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var deleted []string
			var openNew func()
			transport := func(req *http.Request) (*http.Response, error) {
				path := strings.TrimPrefix(req.URL.String(), discordgo.EndpointChannelMessages("room")+"/")
				switch req.Method + " " + path {
				case "PUT first/reactions/second/@me":
					if tc.overlap {
						openNew()
					}
				case "PUT newer/reactions/second/@me":
					if tc.failNew {
						return fakeResponse(403, `{"code":50013}`), nil
					}
				case "DELETE first", "DELETE newer":
					deleted = append(deleted, path)
				default:
					t.Fatal("unexpected request", req.Method, path)
				}
				return fakeResponse(204, ""), nil
			}
			first, newer := offlineSession(t, transport), offlineSession(t, transport)
			persistent = persistentData{LangMSG: "original"}
			openNew = func() {
				err := languageReactions(newer, &discordgo.Message{ID: "newer", ChannelID: "room"})
				if (err != nil) != tc.failNew {
					t.Fatalf("newer setup error = %v", err)
				}
			}
			if err := languageReactions(first, &discordgo.Message{ID: "first", ChannelID: "room"}); err != nil {
				t.Fatal(err)
			}
			if !tc.overlap {
				openNew()
			}
			if persistent.LangMSG != tc.wantActive || strings.Join(deleted, ",") != tc.wantDeleted {
				t.Fatalf("active menu %q, deleted %v", persistent.LangMSG, deleted)
			}
		})
	}
}
