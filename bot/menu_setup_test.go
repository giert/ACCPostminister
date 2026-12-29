package bot

import (
	"net/http"
	"reflect"
	"strings"
	"testing"

	"ACCPostminister/language"

	"github.com/bwmarrin/discordgo"
)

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
