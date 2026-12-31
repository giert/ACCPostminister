package bot

import (
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"

	"ACCPostminister/language"

	"github.com/bwmarrin/discordgo"
)

// Pause one confirmation after the transport has received the POST. The caller
// releases one reply at a time and waits for all of its cleanup before returning.
func holdLanguagePost(t *testing.T, event *discordgo.MessageReactionAdd, serve fakeTransport) func() error {
	t.Helper()
	posted, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	s := offlineSession(t, func(req *http.Request) (*http.Response, error) {
		resp, err := serve(req)
		if req.Method == http.MethodPost {
			close(posted)
			<-release
		}
		return resp, err
	})
	go func() { done <- langchg(s, event) }()
	select {
	case err := <-done:
		t.Fatalf("selection ended before posting: %v", err)
	case <-posted:
	}
	var once sync.Once
	var err error
	finish := func() error {
		once.Do(func() {
			close(release)
			err = <-done
		})
		return err
	}
	t.Cleanup(func() { finish() })
	return finish
}

func TestFailedReplacementWhileConfirmationPending(t *testing.T) {
	original := language.Languages
	t.Cleanup(func() { language.Languages = original })
	language.Languages = map[string]string{"second": "../testdata/second.json", "third": "../testdata/third.json"}
	event := func(menu, user, choice string) *discordgo.MessageReactionAdd {
		return &discordgo.MessageReactionAdd{MessageReaction: &discordgo.MessageReaction{
			UserID: user, ChannelID: "room", MessageID: menu, Emoji: discordgo.Emoji{Name: choice},
		}}
	}
	for _, tc := range []struct {
		name       string
		olderFirst bool
	}{
		{"earlier success first", true},
		{"replacement failure first", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			attempts := 0
			serve := func(req *http.Request) (*http.Response, error) {
				action := req.Method + strings.TrimPrefix(req.URL.String(), discordgo.EndpointChannelMessages("room"))
				switch action {
				case "PUT/fresh/reactions/second/@me", "PUT/fresh/reactions/third/@me":
					return fakeResponse(204, ""), nil
				case "POST":
					var msg discordgo.MessageSend
					if err := json.NewDecoder(req.Body).Decode(&msg); err != nil {
						return nil, err
					}
					calls = append(calls, msg.Content)
					switch msg.Content {
					case "selected second":
						return fakeResponse(200, `{"id":"late"}`), nil
					case "selected third":
						attempts++
						if attempts == 1 {
							return fakeResponse(403, `{"code":50013}`), nil
						}
						return fakeResponse(200, `{"id":"retry"}`), nil
					}
				case "GET/prior", "GET/late":
					calls = append(calls, action)
					return fakeResponse(200, `{"id":"`+strings.TrimPrefix(action, "GET/")+`"}`), nil
				case "DELETE/prior", "DELETE/late", "DELETE/old", "DELETE/fresh":
					calls = append(calls, action)
					return fakeResponse(204, ""), nil
				}
				t.Errorf("unexpected request %s", action)
				return fakeResponse(400, `{}`), nil
			}
			s := offlineSession(t, serve)
			persistent = persistentData{AdminUsers: []string{"admin"}, LangMSG: "old", Confirmation: "prior"}
			first := testCommandLanguage()
			first.Help.Response = "first instructions"
			if err := activateLanguage("first", first); err != nil {
				t.Fatal(err)
			}
			checkActive := func(prefix string) {
				t.Helper()
				checkCommandAccess(t, commands, prefix)
				if text, _ := commands[prefix+"help"].response(s, nil); text != persistent.Language+" instructions" {
					t.Fatalf("help %q disagrees with language %q", text, persistent.Language)
				}
			}
			old := event("old", "admin", "second")
			fresh := event("fresh", "admin", "third")
			finishOld := holdLanguagePost(t, old, serve)
			if err := languageReactions(s, &discordgo.Message{ID: "fresh", ChannelID: "room"}, captureRequest("")); err != nil {
				t.Fatal(err)
			}
			finishNew := holdLanguagePost(t, fresh, serve)
			if persistent.Language != "first" || persistent.Confirmation != "prior" || persistent.LangMSG != "fresh" {
				t.Fatal("selection changed before either confirmation arrived")
			}
			checkActive("")
			if tc.olderFirst {
				if err := finishOld(); err != nil {
					t.Fatal(err)
				}
			}
			before, count := persistent, len(calls)
			var rejected *discordgo.RESTError
			if err := finishNew(); !errors.As(err, &rejected) || rejected.Response == nil || rejected.Response.StatusCode != http.StatusForbidden {
				t.Fatalf("expected a rejected replacement confirmation, got %v", err)
			}
			if !reflect.DeepEqual(persistent, before) || len(calls) != count {
				t.Fatalf("rejected confirmation changed state or issued cleanup: %v", calls)
			}
			if !tc.olderFirst {
				if err := finishOld(); err != nil {
					t.Fatal(err)
				}
			}

			// Either successful selection may survive. Its commands and reply must agree.
			kept, removed, prefix := "prior", "late", ""
			switch persistent.Language {
			case "first":
			case "second":
				kept, removed, prefix = "late", "prior", "second-"
			default:
				t.Fatalf("unexpected language %q", persistent.Language)
			}
			checkActive(prefix)
			want := []string{"selected second", "selected third", "GET/" + removed, "DELETE/" + removed, "DELETE/old"}
			if persistent.Confirmation != kept || persistent.LangMSG != "fresh" || !reflect.DeepEqual(calls, want) {
				t.Fatalf("confirmation %q, menu %q, calls %v", persistent.Confirmation, persistent.LangMSG, calls)
			}
			t.Logf("after both replies: language %q, confirmation %q, menu %q", persistent.Language, kept, persistent.LangMSG)
			before, calls = persistent, nil
			messageReactionAdd(s, old)
			messageReactionAdd(s, event("fresh", "guest", "third"))
			if len(calls) != 0 || !reflect.DeepEqual(persistent, before) {
				t.Fatal("stale or guest reaction affected retry")
			}
			messageReactionAdd(s, fresh)
			messageReactionAdd(s, fresh)
			want = []string{"selected third", "GET/" + kept, "DELETE/" + kept, "DELETE/fresh"}
			if persistent.Language != "third" || persistent.Confirmation != "retry" || persistent.LangMSG != "" || !reflect.DeepEqual(calls, want) {
				t.Fatalf("retry left language %q, confirmation %q, menu %q, calls %v", persistent.Language, persistent.Confirmation, persistent.LangMSG, calls)
			}
			checkActive("third-")
		})
	}
}
