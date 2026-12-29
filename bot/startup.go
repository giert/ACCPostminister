package bot

import (
	"ACCPostminister/language"
	"io/ioutil"

	"github.com/bwmarrin/discordgo"
	"github.com/pkg/errors"
)

func configureSession(s *discordgo.Session) {
	// Text commands need Message Content enabled for the application as well.
	s.Identify.Intents = discordgo.IntentGuilds |
		discordgo.IntentGuildMessages | discordgo.IntentGuildMessageReactions |
		discordgo.IntentDirectMessages | discordgo.IntentDirectMessageReactions |
		discordgo.IntentMessageContent
	s.AddHandler(messageCreate)
	s.AddHandler(messageReactionAdd)
	s.AddHandler(messageReactionRemove)
}

func Startup() (*discordgo.Session, error) {
	token, err := ioutil.ReadFile("token.txt")
	if err != nil {
		return nil, errors.Wrap(err, "while reading token from file")
	}

	s, err := discordgo.New("Bot " + string(token))
	if err != nil {
		return nil, errors.Wrap(err, "while creating Discord session")
	}

	configureSession(s)

	err = s.Open()
	if err != nil {
		return nil, errors.Wrap(err, "while opening connection")
	}

	language.Init()

	err = initRoles(rolefile)
	if err != nil {
		return nil, errors.Wrap(err, "while initiating configured roles")
	}

	err = persistent.init(s)
	if err != nil {
		return nil, errors.Wrap(err, "while initiating global IDs")
	}

	initial, err := language.Load(persistent.Language)
	if err != nil {
		return nil, err
	}
	if err := activateLanguage(persistent.Language, initial); err != nil {
		return nil, err
	}

	return s, nil
}
