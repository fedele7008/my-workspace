// Package doctor measures whether the setup is healthy: the rc hook of each
// shell, init freshness, config.yaml, the enabled add-ons and the names the
// functions use. It only measures: nothing on disk changes here (DOC-01, D-18).
// Fixing is a separate, explicit step.
//
// A section is a function that returns checks; Run resolves the directories
// and the shells once, runs the sections in order and sanitises what they
// report. Later plans register further sections with Register.
package doctor

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"my-workspace/internal/config"
	"my-workspace/internal/diag"
	"my-workspace/internal/dialect"
	"my-workspace/internal/initgen"
	"my-workspace/internal/matcher"
	"my-workspace/internal/paths"
)

// Status is the outcome of one check.
type Status string

// The three outcomes: ok (a check mark), warn (a bang) and error (a cross).
const (
	OK    Status = "ok"
	Warn  Status = "warn"
	Error Status = "error"
)

// Check is one line of the report.
type Check struct {
	ID      string `json:"id"`
	Section string `json:"section"`
	Addon   string `json:"addon,omitempty"`
	Status  Status `json:"status"`
	Message string `json:"message"`
	Fix     string `json:"fix,omitempty"`
}

// defaultStatTimeout bounds the look at one PATH directory: a dead network
// mount must cost a warning, never a hang.
const defaultStatTimeout = 2 * time.Second

// Env is what doctor reads from the process, injected so tests never touch it.
type Env struct {
	Getenv      func(string) string
	CorePath    string
	CoreVersion string
	// StatTimeout bounds the look at one PATH directory (default 2 s).
	StatTimeout time.Duration
	// Online is `doctor --online`: every add-on's __doctor call gets
	// MW_DOCTOR_ONLINE=1 (it may check against the network) and the longer online
	// timeout. It is only ever set by that flag.
	Online bool

	// statDir is the test seam of the PATH scan: the path of an executable
	// regular file dir/name, or false.
	statDir func(dir, name string) (string, bool)
}

func (e Env) withDefaults() Env {
	if e.Getenv == nil {
		e.Getenv = os.Getenv
	}
	if e.StatTimeout <= 0 {
		e.StatTimeout = defaultStatTimeout
	}
	if e.statDir == nil {
		e.statDir = defaultStatDir
	}
	return e
}

// Section is a group of checks printed under one heading. Sections run in Order
// (ties by Name).
type Section struct {
	Name  string
	Order int
	Run   func(env Env, st *State) []Check
}

// State is what the sections share, filled once per Run.
type State struct {
	Dirs paths.Dirs
	// DirsErr is set when the directories cannot be resolved (HOME unset or not
	// absolute); Dirs is then empty and sections report that instead.
	DirsErr error
	// Config is the loaded config.yaml (the defaults when missing or broken).
	// ConfigErr is the Load error (a *config.BrokenError for a file that does not
	// parse), ConfigWarns its warnings, ConfigPath the file's path and
	// ConfigMissing is true when there is no such file.
	Config        config.Config
	ConfigErr     error
	ConfigWarns   []diag.Warning
	ConfigPath    string
	ConfigMissing bool
	// Shells are the shells found on PATH, in the order bash, zsh, fish.
	Shells []dialect.Shell
	// Reports are the read-only init generations, filled lazily by Report.
	Reports map[dialect.Shell]initgen.Report

	scan pathScanner
}

// Report is the read-only init generation for sh, computed once. It needs a
// usable HOME (check DirsErr first).
func (st *State) Report(env Env, sh dialect.Shell) initgen.Report {
	if r, ok := st.Reports[sh]; ok {
		return r
	}
	r := initgen.Check(initgen.Options{
		Shell:       sh,
		CorePath:    env.CorePath,
		CoreVersion: env.CoreVersion,
		Getenv:      env.Getenv,
	})
	if st.Reports == nil {
		st.Reports = map[dialect.Shell]initgen.Report{}
	}
	st.Reports[sh] = r
	return r
}

// HasShell reports whether sh was found on PATH.
func (st *State) HasShell(sh dialect.Shell) bool {
	for _, s := range st.Shells {
		if s == sh {
			return true
		}
	}
	return false
}

// firstShell is the shell whose generation represents the add-ons and the names
// (they do not depend on the shell): the first one found on PATH, else bash.
func (st *State) firstShell() dialect.Shell {
	if len(st.Shells) > 0 {
		return st.Shells[0]
	}
	return dialect.Bash
}

var (
	regMu    sync.Mutex
	registry []Section
)

// Register adds a section at init time.
func Register(s Section) {
	regMu.Lock()
	defer regMu.Unlock()
	registry = append(registry, s)
}

func sections() []Section {
	regMu.Lock()
	out := append([]Section(nil), registry...)
	regMu.Unlock()
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Order != out[j].Order {
			return out[i].Order < out[j].Order
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// Core-fallback fix texts. Every core check names its own fix; the fallback is
// the backstop that keeps a Warn or Error from ever being printed without one,
// and the test that every problem has a fix fails when it shows.
const (
	fallbackCoreFix  = "my-workspace doctor --json (this check has no fix hint yet; please report it)"
	fallbackAddonFix = "run my-workspace addons to check add-on "
)

// Run resolves the directories, loads config.yaml once, finds the shells on
// PATH and runs every registered section in order. It changes nothing on disk,
// never starts a shell and never sources an rc file.
func Run(env Env) []Check {
	env = env.withDefaults()
	st := &State{}
	st.Dirs, _, st.DirsErr = paths.Resolve(env.Getenv)
	if st.DirsErr == nil {
		st.ConfigPath = filepath.Join(st.Dirs.Config, config.FileName)
		if _, err := os.Stat(st.ConfigPath); errors.Is(err, os.ErrNotExist) {
			st.ConfigMissing = true
		}
		st.Config, st.ConfigWarns, st.ConfigErr = config.Load(st.Dirs.Config)
	}
	st.Shells = st.findShells(env)

	var out []Check
	for _, s := range sections() {
		for _, c := range s.Run(env, st) {
			if c.Section == "" {
				c.Section = s.Name
			}
			out = append(out, finish(c))
		}
	}
	return out
}

// finish sanitises every string a check carries (so no section can forget) and
// gives a Warn or Error without a fix the backstop fix.
func finish(c Check) Check {
	c.ID = matcher.Sanitize(c.ID)
	c.Section = matcher.Sanitize(c.Section)
	c.Addon = matcher.Sanitize(c.Addon)
	c.Message = matcher.Sanitize(c.Message)
	c.Fix = matcher.Sanitize(c.Fix)
	if c.Status != OK && strings.TrimSpace(c.Fix) == "" {
		if c.Addon != "" {
			c.Fix = fallbackAddonFix + c.Addon
		} else {
			c.Fix = fallbackCoreFix
		}
	}
	return c
}

// ExitCode is 3 when any check is an error, else 1 when any is a warning, else
// 0. Exit status 2 is the usage errors' alone.
func ExitCode(cs []Check) int {
	code := 0
	for _, c := range cs {
		switch c.Status {
		case Error:
			return 3
		case Warn:
			code = 1
		}
	}
	return code
}

// shellOrder is the fixed order shells are checked and reported in.
var shellOrder = []dialect.Shell{dialect.Bash, dialect.Zsh, dialect.Fish}

func (st *State) findShells(env Env) []dialect.Shell {
	names := make([]string, len(shellOrder))
	for i, sh := range shellOrder {
		names[i] = string(sh)
	}
	hits := st.scan.find(env, names)
	var out []dialect.Shell
	for _, sh := range shellOrder {
		if len(hits[string(sh)]) > 0 {
			out = append(out, sh)
		}
	}
	return out
}
