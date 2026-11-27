package rbtaddon

import (
	"errors"
	"fmt"
	"os"
	"syscall"

	"charm.land/bubbles/v2/key"
	"charm.land/huh/v2"

	"my-workspace/internal/formrun"
	"my-workspace/internal/matcher"
)

// This file is the checklist a new post shows before rbt runs (D-24): the bug IDs
// detection found that are not sent automatically (the built-in default's hits and
// every commit hit), each with where it was found. Enter sends the ticked ones in
// the post's one --bugs-closed token; Esc posts without them; Ctrl-C, the
// universal abort key, stops the post so no review request is created (A-WR-05).
// It runs only on a terminal and never in a dry run.

// detectItem is one row of the checklist: the ID, the label shown (`<ID>   (<source>)`)
// and whether it starts ticked (a branch hit does, a commit hit does not).
type detectItem struct {
	ID, Label string
	Ticked    bool
}

// detectTitle heads the checklist.
const detectTitle = "Detected bug IDs — add to --bugs-closed?"

// maxDetectRows is how many rows the checklist shows at once; it scrolls past it.
const maxDetectRows = 10

// runDetectPrompt asks the checklist on tty and returns the ticked IDs (none for
// "post without"); a variable so host tests answer it without a terminal.
var runDetectPrompt = func(tty *os.File, title string, items []detectItem) ([]string, error) {
	return detectPrompt(tty, title, items)
}

// runDetectForm runs the checklist's form; a variable so host tests can play its
// outcome (saved, cancelled, interrupted).
var runDetectForm = func(tty *os.File, f *huh.Form) error {
	return formrun.RunFormWith(tty, f, formrun.FormFilter(nil))
}

// detectForm is the built checklist: the form, its one list field, the labels as
// shown and the ticked IDs (updated as the user ticks).
type detectForm struct {
	form   *huh.Form
	list   *formrun.HintedList
	labels []string
	picked *[]string
}

// detectKeys is the checklist's hint: the shared checklist keys with Enter "post"
// and the two cancel keys named for what they do here: Esc "post without", Ctrl-C
// "abort". short drops Ctrl-A and Ctrl-C (both still act) so a terminal of 80
// columns keeps enter and esc in view.
func detectKeys() (full, short []key.Binding) {
	full = formrun.ChecklistKeys("post")
	full[len(full)-1] = key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "post without"))
	full = append(full, key.NewBinding(key.WithKeys("ctrl+c"), key.WithHelp("ctrl+c", "abort")))
	for _, b := range full {
		if k := b.Help().Key; k != "ctrl+a" && k != "ctrl+c" {
			short = append(short, b)
		}
	}
	return full, short
}

// errDetectAborted is detectPrompt's answer to Ctrl-C: the post must not run.
var errDetectAborted = errors.New("aborted")

// buildDetectForm builds the checklist for items under title. Labels go through
// matcher.Sanitize: a source quotes a commit subject, which anyone can write.
func buildDetectForm(title string, items []detectItem) detectForm {
	picked := []string{}
	opts := make([]huh.Option[string], len(items))
	labels := make([]string, len(items))
	for i, it := range items {
		labels[i] = matcher.Sanitize(it.Label)
		opts[i] = huh.NewOption(labels[i], it.ID)
		if it.Ticked {
			picked = append(picked, it.ID)
		}
	}
	// The height is explicit, as in the other checklists: huh v2.0.3 subtracts the
	// title from an options-only height and would draw one row too few.
	ms := huh.NewMultiSelect[string]().Title(title).Value(&picked).Options(opts...).
		Height(min(len(opts), maxDetectRows) + 1)
	list := formrun.NewChecklist(ms, "post")
	list.Keys, list.Short = detectKeys()
	return detectForm{form: huh.NewForm(huh.NewGroup(list)), list: list, labels: labels, picked: &picked}
}

// detectPrompt shows the checklist on tty and returns the ticked IDs. It runs
// through formrun.RunFormWith, so keys typed ahead are discarded and Ctrl-Z is
// dropped. Esc is "post without": nil and no error, and rbt still runs. Ctrl-C
// (SIGINT in line mode) is errDetectAborted: the caller stops before rbt runs. A
// signal ends the add-on (exitForSignal, 128 plus the signal) before rbt has run;
// the error is returned too, so a caller never runs rbt after it.
func detectPrompt(tty *os.File, title string, items []detectItem) ([]string, error) {
	f := buildDetectForm(title, items)
	if formrun.IsAccessible() && tty != nil {
		// Accessible mode draws no field title; say what the list is for.
		fmt.Fprintln(tty, title)
	}
	err := runDetectForm(tty, f.form)
	var interrupted *formrun.InterruptedError
	switch {
	case errors.As(err, &interrupted):
		exitForSignal(interruptName, interrupted.Signal)
		return nil, err
	case errors.Is(err, formrun.ErrFormAborted):
		return nil, errDetectAborted
	case errors.Is(err, formrun.ErrFormCancelled):
		return nil, nil
	case err != nil:
		return nil, err
	}
	return *f.picked, nil
}

// signalStatus is the exit status for a process ended by sig: 128 plus the signal,
// as exitForSignal and the core report it (130 when sig is not a syscall.Signal).
func signalStatus(sig os.Signal) int {
	if s, ok := sig.(syscall.Signal); ok {
		return 128 + int(s)
	}
	return 130
}
