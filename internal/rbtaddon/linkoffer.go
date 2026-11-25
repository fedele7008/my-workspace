package rbtaddon

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"my-workspace/internal/formrun"
	"my-workspace/internal/matcher"
)

// This file is the link offer (D-16): after a successful wrapped rbt call in a repo
// that has no link, with a profile the user chose by hand (--profile, MW_RBT_PROFILE
// or this terminal's switch), the wrapper asks once on the terminal whether to link
// the repo to that profile. A yes writes the link; anything else is remembered in
// state.json so the repo is never asked again. The offer runs after rbt has
// finished and never changes rbt's output or status.

func init() {
	registerRunHook(runHook{Name: "link-offer", Wants: linkOfferWants, After: linkOfferAfter})
}

// askLink asks on tty whether to link the repo called key to the profile; a
// variable so host tests answer it without a terminal. yes is true only for an
// explicit y or yes. answered is false when no answer was given (the terminal
// closed, an interrupt, input that could not be discarded first), which is not
// remembered: the question comes again next time.
//
// The input typed before the question appeared is thrown away first, so a key
// typed while rbt was running can never answer a question the user has not seen
// (T-04-33). Ctrl-C is not an answer and not an exit: the call has already
// finished, so it only ends the question.
var askLink = func(tty *os.File, key, profile string) (yes, answered bool) {
	if err := formrun.DiscardTypeAhead(tty); err != nil {
		return false, false // fail closed: no question we cannot be sure was seen
	}
	type result struct{ yes, answered bool }
	done := make(chan result, 1)
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigs)
	go func() {
		y, a := readLinkAnswer(tty, tty, key, profile)
		done <- result{y, a}
	}()
	select {
	case r := <-done:
		return r.yes, r.answered
	case <-sigs:
		fmt.Fprintln(tty)
		return false, false
	}
}

// readLinkAnswer prints the question to out and reads one line from in. The default
// is No: only y or yes, in any case, is a yes (T-04-33). End of input with nothing
// typed is no answer at all.
func readLinkAnswer(in io.Reader, out io.Writer, key, profile string) (yes, answered bool) {
	fmt.Fprintf(out, "link repo %s to rbt profile %s? [y/N] ", key, profile)
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && line == "" {
		return false, false
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true, true
	}
	return false, true
}

// handChosen are the reasons that mean the user picked the profile themselves; a
// link, the default and --no-profile never trigger the offer.
func handChosen(why string) bool {
	return why == whyFlag || why == whyEnv || why == whyTerminal
}

// linkOfferWants says whether this call gets the offer: an rbt verb run with a
// profile the user chose by hand, in a registered repo that no link (exact or
// pattern) names, not declined before, with a terminal to ask on. Cheap checks come
// first, and the terminal is only probed (opened and closed) at the end.
func linkOfferWants(a *App, p Plan) bool {
	if !isRbtVerb(p.Verb) || p.Sel.Profile == nil || !handChosen(p.Sel.Why) || a.StateDir == "" {
		return false
	}
	repo, _ := a.currentRepo()
	key := repoKey(repo)
	if key == "" {
		return false
	}
	file, _, err := a.profileStore().Load()
	if err != nil {
		return false
	}
	if exact, globs := matchLinks(file.Links, key); exact != nil || len(globs) > 0 {
		return false
	}
	state, err := LoadState(a.StateDir)
	if err != nil {
		fmt.Fprintf(a.Stderr, "%s: %s\n", a.name("rbt"), matcher.Sanitize(err.Error()))
		if errors.Is(err, errStateNewer) {
			return false // it cannot be written, so the answer could not be remembered
		}
	}
	if _, declined := state.DeclinedLinks[key]; declined {
		return false
	}
	tty, err := openTTY()
	if err != nil {
		return false
	}
	tty.Close()
	return true
}

// linkOfferAfter asks the question and acts on the answer. It never fails the call:
// whatever happens here, rbt's status stays the wrapper's.
func linkOfferAfter(a *App, p Plan) {
	repo, _ := a.currentRepo()
	key := repoKey(repo)
	if key == "" || p.Sel.Profile == nil {
		return
	}
	name := p.Sel.Profile.Name
	tty, err := openTTY()
	if err != nil {
		return
	}
	defer tty.Close()
	yes, answered := askLink(tty, key, name)
	switch {
	case !answered:
		return
	case yes:
		if _, err := a.profileStore().AddLink(key, name); err != nil {
			fmt.Fprintf(a.Stderr, "%s: cannot link %s: %s\n", a.name("rbt"), matcher.Sanitize(key), matcher.Sanitize(err.Error()))
			return
		}
		fmt.Fprintf(a.Stderr, "linked %s -> %s\n", matcher.Sanitize(key), name)
	default:
		if err := DeclineLink(a.StateDir, key, time.Now()); err != nil {
			fmt.Fprintf(a.Stderr, "%s: cannot remember the answer: %s\n", a.name("rbt"), matcher.Sanitize(err.Error()))
			return
		}
		fmt.Fprintf(a.Stderr, "not asking again for %s; %s link %s %s links it later\n",
			matcher.Sanitize(key), a.name("review"), matcher.Sanitize(key), name)
	}
}
