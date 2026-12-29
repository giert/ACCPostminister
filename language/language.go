package language

import (
	"encoding/json"
	"fmt"
	"io/ioutil"
	"path/filepath"
	"strings"
)

var def = ""

var Languages = map[string]string{
	"🇬🇧": "english.json",
}

type Language struct {
	Reaction        string
	AdminError      string
	Help            Feature
	BotChannel      Feature
	UnsetBotChannel Feature
	Cleanse         Feature
	Language        LanguageFeature
	Role            RoleFeature
	Movies          Feature
}

type Feature struct {
	Command  string
	Help     string
	Response string
	Error    string
}

type LanguageFeature struct {
	Feature
	ConfirmChange string
}

type RoleFeature struct {
	Feature
	ConfirmAdd    string
	ConfirmRemove string
}

func Init() {
	for l := range Languages {
		def = l
		return
	}
}

func Load(language string) (Language, error) {
	return loadFrom("language", language)
}

func loadFrom(dir, language string) (Language, error) {
	if language == "" {
		language = def
	}
	name, ok := Languages[language]
	if !ok || name == "" {
		return Language{}, fmt.Errorf("unknown language %q", language)
	}

	// Accept both denial keys on input without changing what shutdown writes.
	var file *struct {
		Language
		AdminReaction string
	}
	path := filepath.Join(dir, name)
	if err := ReadFromFile(&file, path); err != nil {
		return Language{}, err
	}
	if file == nil {
		return Language{}, fmt.Errorf("decode language file %s: expected an object, got null", path)
	}
	if strings.TrimSpace(file.AdminError) == "" {
		file.AdminError = file.AdminReaction
	}
	return file.Language, nil
}

func (l Language) GetHelpStrings() (result string) {
	result += getHelpString(l.Help)
	result += getHelpString(l.BotChannel)
	result += getHelpString(l.UnsetBotChannel)
	result += getHelpString(l.Cleanse)
	result += getHelpString(l.Role.Feature)
	result += getHelpString(l.Movies)
	return
}

func getHelpString(feature Feature) string {
	if feature.Help == "" {
		return ""
	}
	return "\n" + feature.Command + feature.Help
}

func ReadFromFile(target interface{}, filename string) error {
	bytes, err := ioutil.ReadFile(filename)
	if err != nil {
		return fmt.Errorf("read language file: %w", err)
	}

	if err := json.Unmarshal(bytes, target); err != nil {
		return fmt.Errorf("decode language file %s: %w", filename, err)
	}

	return nil
}
