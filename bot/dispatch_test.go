package bot

import (
	"errors"
	"reflect"
	"testing"
)

func TestDispatchCommand(t *testing.T) {
	admins := []string{"first-admin", "second-admin"}
	sendErr := errors.New("fake send failure")
	for _, tc := range []struct {
		name      string
		author    string
		admins    []string
		adminOnly bool
		denial    string
		sendErr   error
		want      []string
	}{
		{"denied", "guest", admins, true, "Restricted", nil, []string{"deny: Restricted"}},
		{"denial failed", "guest", admins, true, "Restricted", sendErr, []string{"deny: Restricted"}},
		{"missing translation", "guest", admins, true, " ", nil, []string{"deny: This command requires an administrator."}},
		{"administrator", "second-admin", admins, true, "", nil, []string{"reply", "effect", "cleanup"}},
		{"reply failed", "first-admin", admins, true, "", sendErr, []string{"reply"}},
		{"public help", "guest", admins, false, "", nil, []string{"reply", "cleanup"}},
		{"empty list preserves bootstrap", "guest", nil, true, "", nil, []string{"reply", "effect", "cleanup"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			actions := commandActions{
				deny: func(text string) error {
					calls = append(calls, "deny: "+text)
					return tc.sendErr
				},
				reply: func() error {
					calls = append(calls, "reply")
					return tc.sendErr
				},
				cleanup: func() { calls = append(calls, "cleanup") },
			}
			if tc.adminOnly {
				actions.effect = func() { calls = append(calls, "effect") }
			}

			err := dispatchCommand(tc.adminOnly, tc.author, tc.admins, tc.denial, actions)
			if err != tc.sendErr || !reflect.DeepEqual(calls, tc.want) {
				t.Fatalf("got calls %q, error %v; want %q, %v", calls, err, tc.want, tc.sendErr)
			}
		})
	}
}
