package rbtaddon

import (
	"io"
	"os"
)

func init() {
	registerRunHook(runHook{Name: "link-offer", Wants: linkOfferWants, After: linkOfferAfter})
}

// askLink asks on tty whether to link the repo called key to the profile.
// answered is false when no answer was given (the terminal closed, an interrupt).
var askLink = func(tty *os.File, key, profile string) (yes, answered bool) { return false, false }

// readLinkAnswer prints the question to out and reads the answer from in.
func readLinkAnswer(in io.Reader, out io.Writer, key, profile string) (yes, answered bool) {
	return false, false
}

func linkOfferWants(a *App, p Plan) bool { return false }

func linkOfferAfter(a *App, p Plan) {}
