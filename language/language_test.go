package language

import (
	"encoding/json"
	"errors"
	"io/ioutil"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadLanguage(t *testing.T) {
	dir, err := ioutil.TempDir("", "language-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	oldLanguages, oldDefault := Languages, def
	t.Cleanup(func() { Languages, def = oldLanguages, oldDefault })
	Languages = map[string]string{"choice": "fixture.json"}
	Init()
	path := filepath.Join(dir, "fixture.json")

	t.Run("missing", func(t *testing.T) {
		got, err := loadFrom(dir, "choice")
		if !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), path) || got != (Language{}) {
			t.Fatalf("expected missing file %q and an empty result, got %v", path, err)
		}
	})

	t.Run("nested translation without denial", func(t *testing.T) {
		data := `{"Help":{"Command":"assist"},"Language":{"ConfirmChange":"changed "}}`
		if err := ioutil.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		got, err := loadFrom(dir, "choice")
		if err != nil || got.Help.Command != "assist" || got.Language.ConfirmChange != "changed " {
			t.Fatalf("nested translations failed to load: %v", err)
		}
	})

	for _, tc := range []struct {
		name, data, denial string
	}{
		{"configured", `{"AdminError":"denied","AdminReaction":"alternate"}`, "denied"},
		{"alternate spelling", `{"AdminReaction":"alternate"}`, "alternate"},
		{"blank primary", `{"AdminError":"  ","AdminReaction":"alternate"}`, "alternate"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := ioutil.WriteFile(path, []byte(tc.data), 0600); err != nil {
				t.Fatal(err)
			}
			got, err := loadFrom(dir, "")
			if err != nil || got.AdminError != tc.denial {
				t.Fatalf("want %q, got %q, %v", tc.denial, got.AdminError, err)
			}
		})
	}

	for _, tc := range []struct {
		name, data string
	}{
		{"malformed", `{"AdminError":`},
		{"wrong type", `{"AdminError":"partial","Reaction":42}`},
		{"null", `null`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := ioutil.WriteFile(path, []byte(tc.data), 0600); err != nil {
				t.Fatal(err)
			}
			got, err := loadFrom(dir, "choice")
			if err == nil || !strings.Contains(err.Error(), path) || got != (Language{}) {
				t.Fatalf("expected decode failure for %q and an empty result, got %v", path, err)
			}
			var syntax *json.SyntaxError
			if tc.name == "malformed" && !errors.As(err, &syntax) {
				t.Fatalf("lost JSON syntax error: %v", err)
			}
		})
	}
}

func TestLoadUnknownLanguage(t *testing.T) {
	if _, err := Load("unlisted"); err == nil || !strings.Contains(err.Error(), "unlisted") {
		t.Fatalf("expected an unknown language error, got %v", err)
	}
}
