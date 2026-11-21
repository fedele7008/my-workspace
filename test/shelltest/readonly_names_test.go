package shelltest

import (
	"errors"
	"os/exec"
	"strings"
	"testing"

	"my-workspace/internal/directive"
	"my-workspace/pkg/protocol"
)

// shellControlCandidates are variable names that are read-only, tied or
// otherwise special in at least one shell. Every one that a real shell of this
// lane refuses (or complains about) when exported must be denied by the
// directive validator, or a sourced directive file would print an error and
// apply only part of its batch (WR-03, D-14).
var shellControlCandidates = []string{
	"UID", "EUID", "PPID", "BASHPID", "ARGC", "HISTCMD", "LINENO", "RANDOM", "SECONDS",
	"GROUPS", "BASH_VERSION", "FUNCNAME", "FPATH", "CDPATH", "MANPATH", "MODULE_PATH",
	"MAILPATH", "PSVAR", "SHLVL", "_", "OPTIND",
	"version", "hostname", "history", "umask", "last_pid", "fish_pid", "status",
	"pipestatus", "status_generation", "FISH_VERSION", "PWD", "OLDPWD",
}

// TestReadOnlyNamesAreDenied probes the real shells of the lane.
func TestReadOnlyNamesAreDenied(t *testing.T) {
	RequireContainer(t)
	for _, sh := range []Shell{Bash, Zsh, Fish} {
		t.Run(string(sh), func(t *testing.T) {
			if _, err := exec.LookPath(string(sh)); err != nil {
				t.Skipf("%s is not installed in this lane", sh)
			}
			for _, name := range shellControlCandidates {
				script := "export " + name + "=zz"
				if sh == Fish {
					script = "set -gx " + name + " zz"
				}
				cmd := exec.Command(string(sh), "-c", script)
				var stderr strings.Builder
				cmd.Stderr = &stderr
				_ = cmd.Run()
				if stderr.Len() == 0 {
					continue // the shell accepts it silently
				}
				err := directive.Validate([]protocol.Directive{{Op: protocol.OpExport, Name: name, Value: ptr("zz")}}, directive.ContextRun, "example")
				if !errors.Is(err, directive.ErrRejected) {
					t.Errorf("%s rejects `%s` (%q) but the validator allows the export: %v", sh, script, strings.TrimSpace(stderr.String()), err)
				}
			}
		})
	}
}
