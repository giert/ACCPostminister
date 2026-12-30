package bot

import "strings"

// A denial must bypass confirmations, which replace a stored message.
type commandActions struct {
	deny    func(string) error
	check   func() string
	reply   func() error
	effect  func()
	cleanup func()
}

func dispatchCommand(adminOnly bool, authorID string, admins []string, denial string, actions commandActions) error {
	if adminOnly && !isAdmin(authorID, admins) {
		if strings.TrimSpace(denial) == "" {
			denial = "This command requires an administrator."
		}
		return actions.deny(denial)
	}

	// Check the target before a confirmation can replace a saved message.
	if actions.check != nil {
		if reason := actions.check(); reason != "" {
			return actions.deny(reason)
		}
	}
	if err := actions.reply(); err != nil {
		return err
	}
	if actions.effect != nil {
		actions.effect()
	}
	actions.cleanup()
	return nil
}

func isAdmin(authorID string, admins []string) bool {
	// Preserve the existing bootstrap policy until it is decided separately.
	if len(admins) == 0 {
		return true
	}
	for _, id := range admins {
		if id == authorID {
			return true
		}
	}
	return false
}
