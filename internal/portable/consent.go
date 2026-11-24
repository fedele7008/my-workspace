package portable

import (
	"sort"
	"strings"

	"my-workspace/internal/addon"
	"my-workspace/internal/bundle"
)

// programConsent is how the question "may the programs of this bundle be
// installed and run?" was settled.
type programConsent int

const (
	// consentYes: --yes, a y on the terminal, or nothing to ask about.
	consentYes programConsent = iota
	// consentDeclined: a terminal was there and the answer was not y.
	consentDeclined
	// consentNoTerminal: no --yes and nobody to ask (no terminal, or Confirm
	// found none).
	consentNoTerminal
	// consentDryRun: a plan never asks and never installs; it says it would ask.
	consentDryRun
)

// programsOutcome is what installPrograms decided and did.
type programsOutcome struct {
	// installed counts the programs written (a dry run: that would be written).
	installed int
	// gated holds the add-on NAMES, enabled in the effective config, whose program
	// the bundle would install here: the ones the question is about.
	gated map[string]bool
	// held holds the add-on NAMES whose program was not written for lack of a yes.
	held map[string]bool
	// disabled holds the add-on NAMES whose program the bundle would install but
	// whose add-on is disabled in the effective config: never written, never asked
	// about.
	disabled map[string]bool
	consent  programConsent
	// failed is true after an I/O error while writing a program.
	failed bool
}

// installPrograms is the consent gate of D-24 as amended (G-03-2): a program the
// bundle carries for an add-on is written, and so run by the import and by every
// later shell start, only after --yes or a y on the terminal. It plans the install
// first (nothing is written), sorts the add-on programs into those of enabled
// add-ons (asked about) and those of disabled add-ons (never written), settles the
// consent, then writes what is allowed and prints one line per program.
//
// want == nil handles every program of c, the core included (Import). want != nil
// handles only the programs whose file name it accepts, and never the core (Resume).
func (s *addonStep) installPrograms(c *bundle.Contents, want func(file string) bool) programsOutcome {
	out := programsOutcome{
		gated:    map[string]bool{},
		held:     map[string]bool{},
		disabled: map[string]bool{},
	}
	accept := func(file string) bool { return want == nil || want(file) }

	plan, _ := installBinaries(c, s.dirs, s.home, true, nil)
	gatedFiles := map[string]bool{}
	disabledFiles := map[string]bool{}
	var asked []string
	for _, r := range plan {
		if r.Action != "install" || !strings.HasPrefix(r.Name, addon.Prefix) || !accept(r.Name) {
			continue
		}
		name := strings.TrimPrefix(r.Name, addon.Prefix)
		if a, ok := s.cfg.Addons[name]; ok && a.Enabled {
			gatedFiles[r.Name] = true
			out.gated[name] = true
			asked = append(asked, r.Name)
		} else {
			disabledFiles[r.Name] = true
			out.disabled[name] = true
		}
	}
	sort.Strings(asked)

	switch {
	case len(gatedFiles) == 0 || s.o.Yes:
		out.consent = consentYes
	case s.o.DryRun:
		out.consent = consentDryRun
	default:
		out.consent = consentNoTerminal
		if s.o.Interactive && s.o.Confirm != nil {
			shown := make([]string, len(asked))
			for i, f := range asked {
				shown[i] = clean(f)
			}
			s.say("the bundle carries add-on programs that are not installed here: %s", strings.Join(shown, ", "))
			s.say("on yes they go into %s and run: now, to take their data, and at every new shell while enabled",
				collapseHome(s.dirs.Addon, s.home))
			yes, haveTTY := s.o.Confirm("Install and run these programs from the bundle? [y/N] ")
			switch {
			case !haveTTY:
				out.consent = consentNoTerminal
			case !yes:
				out.consent = consentDeclined
			default:
				out.consent = consentYes
			}
		}
	}

	allow := func(file string) bool {
		switch {
		case !accept(file):
			return false
		case disabledFiles[file]:
			return false
		case gatedFiles[file]:
			return out.consent == consentYes
		}
		return true
	}
	results, err := installBinaries(c, s.dirs, s.home, s.o.DryRun, allow)

	if out.consent != consentYes {
		for name := range out.gated {
			out.held[name] = true
		}
	}
	for _, r := range results {
		if r.Name != "" && !accept(r.Name) {
			continue
		}
		note := r.Note
		if r.Action == "hold" {
			switch {
			case disabledFiles[r.Name]:
				note = "not installed (its add-on is disabled in config.yaml; import --resume offers it once enabled)"
			case out.consent == consentDeclined:
				note = "not installed and not run (you answered no)"
			case out.consent == consentDryRun:
				note = "a real import asks before installing and running it (--yes answers yes)"
			default:
				note = "not installed and not run (no terminal to ask; use --yes)"
			}
		}
		switch {
		case r.Name == "":
			s.say("%s", clean(r.Note))
		case note != "":
			s.say("program %s: %s: %s", clean(r.Name), r.Action, clean(note))
		default:
			s.say("program %s: %s", clean(r.Name), r.Action)
		}
		if r.Action == "install" {
			out.installed++
		}
	}
	if err != nil {
		s.say("programs: %s", clean(err.Error()))
		out.failed = true
	}
	return out
}
