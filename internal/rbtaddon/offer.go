package rbtaddon

import (
	"os"
)

// The seams of the save offer: the terminal, the form, and the branch name.
var (
	openTTY = func() (*os.File, error) { return os.OpenFile("/dev/tty", os.O_RDWR, 0) }
	// runOfferForm asks the questions on tty and fills in the answers.
	runOfferForm = func(tty *os.File, title string, bugs []Bug, a *offerAnswer) error {
		return offerForm(tty, title, bugs, a)
	}
	gitBranch = func() string { return "" }
)

// offerAnswer is what the save form collects. Taken, when set, says whether an
// alias is already used.
type offerAnswer struct {
	Bugs                []string
	NewBug, Alias, Note string
	Taken               func(string) bool
}

// offerForm asks for the answers on tty.
func offerForm(tty *os.File, title string, bugs []Bug, a *offerAnswer) error { return errTodo }

// afterPost offers to save the review request a successful post created.
func (a *App) afterPost(p Plan, tail []byte) {}

// suggestAlias proposes an alias for a new review request.
func suggestAlias(repo, branch string, id int, taken func(string) bool) string { return "" }
