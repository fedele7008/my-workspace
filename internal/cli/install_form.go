package cli

import (
	"fmt"
	"os"
	"os/exec"

	"charm.land/huh/v2"

	"my-workspace/internal/embedded"
	"my-workspace/internal/formrun"
	"my-workspace/internal/matcher"
)

// chooseAddonsTitle is the multi-select's title on a first install.
const chooseAddonsTitle = "Install which add-ons?"

// chooseAddons asks on tty which of the embedded add-ons a first install
// takes: a checklist, one row per add-on (`name — summary (version)`), with
// the rows in preselect ticked. It returns the ticked names in the order of
// entries; Esc or Ctrl-C is formrun.ErrFormCancelled. Tests replace it.
var chooseAddons = func(tty *os.File, entries []embedded.Entry, preselect map[string]bool) ([]string, error) {
	opts := make([]huh.Option[string], len(entries))
	var chosen []string
	for i, e := range entries {
		label := fmt.Sprintf("%s — %s (%s)", matcher.Sanitize(e.Name), matcher.Sanitize(e.Summary), matcher.Sanitize(e.Version))
		if e.Summary == "" {
			label = fmt.Sprintf("%s (%s)", matcher.Sanitize(e.Name), matcher.Sanitize(e.Version))
		}
		opts[i] = huh.NewOption(label, e.Name).Selected(preselect[e.Name])
		if preselect[e.Name] {
			chosen = append(chosen, e.Name)
		}
	}
	field := huh.NewMultiSelect[string]().
		Title(chooseAddonsTitle).
		Options(opts...).
		Value(&chosen)
	// An explicit height: huh v2.0.3 draws one row too few without it (the
	// export trees checklist has the same line).
	field.Height(len(opts) + 2)
	form := huh.NewForm(huh.NewGroup(formrun.NewChecklist(field, "install")))
	if err := formrun.RunFormWith(tty, form, formrun.FormFilter(nil)); err != nil {
		return nil, err
	}
	want := make(map[string]bool, len(chosen))
	for _, n := range chosen {
		want[n] = true
	}
	var out []string
	for _, e := range entries {
		if want[e.Name] {
			out = append(out, e.Name)
		}
	}
	return out, nil
}

// preselectAddons is the rows the first-install checklist ticks: every add-on
// whose wrapped commands are all on PATH (one that wraps nothing included). An
// add-on whose wrapped command is missing could not be enabled anyway (D-30).
func preselectAddons(entries []embedded.Entry) map[string]bool {
	pre := make(map[string]bool, len(entries))
	for _, e := range entries {
		ok := true
		for _, w := range e.Wraps {
			if _, err := exec.LookPath(w); err != nil {
				ok = false
				break
			}
		}
		pre[e.Name] = ok
	}
	return pre
}
