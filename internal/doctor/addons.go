package doctor

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"my-workspace/internal/addon"
	"my-workspace/internal/config"
	"my-workspace/internal/initgen"
	"my-workspace/pkg/protocol"
)

func init() {
	Register(Section{Name: "add-ons' own checks", Order: 100, Run: addonChecksSection})
}

// onlineTimeout is the time one __doctor call may take under `doctor --online`
// when core.addon_timeout is shorter (a package variable so a test can shorten it).
var onlineTimeout = 60 * time.Second

// addonFix is the fix of a problem an add-on reported without one, and of a
// failed __doctor call: the `addons` command is where a user sees what the core
// could not get out of the add-on (D-18: every problem line has a fix).
func addonFix(name string) string { return "run my-workspace addons to check add-on " + name }

// addonAnswer is what one __doctor call returned.
type addonAnswer struct {
	checks []protocol.DoctorCheck
	err    error
}

// addonChecksSection asks each enabled, loaded add-on that lists `doctor` in its
// manifest lifecycle for its own checks and reports them under a heading of the
// add-on's name, in add-on name order. The calls run concurrently, each under the
// hardened runner with core.addon_timeout, so a hanging add-on costs about one
// timeout in all and one line in the report. Only add-ons in the init Report are
// asked: that is, only those enabled in config.yaml whose manifest loaded. An
// add-on that did not load is already reported by the Add-ons section.
// With env.Online (`doctor --online`) each call also gets MW_DOCTOR_ONLINE=1 and
// the larger of core.addon_timeout and onlineTimeout. The variable is appended
// here, after LifecycleEnv built the explicit environment, and is never read from
// the user's shell: only the flag sets it. MW_COMMAND_NAMES is appended the same
// way, from the config and the manifest only (T-03.2-44), so an add-on's fix hints
// read in the names the user chose (D-04).
// It only asks; nothing an add-on answers makes doctor change anything (D-22).
func addonChecksSection(env Env, st *State) []Check {
	if st.DirsErr != nil {
		return nil
	}
	var broken *config.BrokenError
	if errors.As(st.ConfigErr, &broken) {
		return nil
	}
	shell := st.firstShell()
	rep := st.Report(env, shell)
	if rep.Panic != "" || len(rep.Addons) == 0 {
		return nil
	}
	addons := append([]initgen.LoadedAddon(nil), rep.Addons...)
	sort.Slice(addons, func(i, j int) bool { return addons[i].Name < addons[j].Name })

	timeout := rep.Config.Core.Timeout()
	if env.Online && onlineTimeout > timeout {
		timeout = onlineTimeout
	}
	answers := make([]addonAnswer, len(addons))
	var wg sync.WaitGroup
	for i, a := range addons {
		if !addon.HasLifecycle(a.Manifest, protocol.LifecycleDoctor) {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			cenv := addon.LifecycleEnv(a.Name, st.Dirs, env.CorePath, env.CoreVersion, rep.Config.Addons[a.Name].Settings, env.Getenv)
			if env.Online {
				cenv = append(cenv, protocol.EnvDoctorOnline+"=1")
			}
			cenv = append(cenv, protocol.EnvCommandNames+"="+addon.NamesEnv(initgen.ResolvedNames(rep.Config, a.Name, a.Manifest, shell)))
			answers[i].checks, answers[i].err = addon.RunDoctor(a.Exe, cenv, timeout)
		}()
	}
	wg.Wait()

	var out []Check
	for i, a := range addons {
		out = append(out, addonCheckLines(a, answers[i])...)
	}
	return out
}

// addonCheckLines turns one add-on's answer into checks of its own section.
func addonCheckLines(a initgen.LoadedAddon, ans addonAnswer) []Check {
	mk := func(idx int, s Status, msg, fix string) Check {
		return Check{ID: fmt.Sprintf("%s.%d", a.Name, idx), Section: a.Name, Addon: a.Name, Status: s, Message: msg, Fix: fix}
	}
	switch {
	case !addon.HasLifecycle(a.Manifest, protocol.LifecycleDoctor):
		return []Check{mk(0, OK, "no doctor checks (this add-on has no __doctor)", "")}
	case ans.err != nil:
		return []Check{mk(0, Error, "__doctor failed: "+ans.err.Error(), addonFix(a.Name))}
	case len(ans.checks) == 0:
		return []Check{mk(0, OK, "no problems reported", "")}
	}
	out := make([]Check, 0, len(ans.checks))
	for i, c := range ans.checks {
		s := Status(c.Status)
		fix := c.Fix
		if s != OK && strings.TrimSpace(fix) == "" {
			fix = addonFix(a.Name)
		}
		out = append(out, mk(i, s, c.Message, fix))
	}
	return out
}
