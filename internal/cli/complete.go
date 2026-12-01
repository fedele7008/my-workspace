package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"my-workspace/internal/addon"
	"my-workspace/internal/config"
	"my-workspace/internal/dialect"
	"my-workspace/internal/initgen"
	"my-workspace/internal/paths"
	"my-workspace/pkg/protocol"
)

func init() { addCommand(newCompleteFnCmd) }

// Directive bits of the last line `__complete-fn` prints, cobra's own numbers:
// the shell stub reads them (RESEARCH Pattern 2).
const (
	directiveError  = 1
	directiveNoFile = 4
	directiveNoSp   = 2
)

// newCompleteFnCmd is the hidden `__complete-fn <addon> <cmd-id> -- [words...]`
// the per-function completer stubs call on every Tab (D-07). It is not cobra's
// own `__complete`: a generated function calls `run <addon> <cmd-id>`, so each
// function has a stub that names its add-on and command id. It never fails and
// never writes to stderr: whatever goes wrong, the answer is the single line `:1`
// and the shell offers nothing (D-09).
func newCompleteFnCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:                "__complete-fn <addon> <cmd-id> -- [words...]",
		Short:              "Print the completions of an add-on command (called by the generated shell completers)",
		Hidden:             true,
		DisableFlagParsing: true,
		SilenceUsage:       true,
		SilenceErrors:      true,
		Args:               cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			completeFn(args, os.Getenv, cmd.OutOrStdout())
			return nil
		},
	}
	cmd.SetErr(io.Discard)
	return cmd
}

// completeFn answers one Tab: args are `<addon> <cmd-id> -- words...`. It prints
// `value` or `value<TAB>description` per candidate and a last line
// `:<directive>`, or only `:1` on any failure. It never runs a shell: the typed
// words are only parsed (dequote), never evaluated, and the candidates are data
// that the add-on's answer was cleaned of before they get here.
func completeFn(args []string, getenv func(string) string, out io.Writer) {
	lines, directive, ok := completeLines(args, getenv)
	if !ok {
		fmt.Fprintf(out, ":%d\n", directiveError)
		return
	}
	var b strings.Builder
	for _, l := range lines {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	b.WriteString(":" + strconv.Itoa(directive) + "\n")
	_, _ = io.WriteString(out, b.String())
}

// completeExtraEnv is what a completion call gets beyond the handshake set:
// the terminal's kubeconfig and kuberc, so the kube add-on's relay to kubectl's
// own completion asks the cluster this terminal uses (05-17), not the one
// ~/.kube/config points at, and the terminal's cluster name, so the relay adds
// the context that cluster is pinned to (B-WR-06). The manifest call never
// gets them.
var completeExtraEnv = []string{"KUBECONFIG", "KUBERC", "MW_KUBE_CLUSTER"}

func completeLines(args []string, getenv func(string) string) (lines []string, directive int, ok bool) {
	defer func() {
		if recover() != nil {
			lines, directive, ok = nil, 0, false
		}
	}()
	if len(args) < 3 || args[2] != "--" {
		return nil, 0, false
	}
	name, cmdID, rawWords := args[0], args[1], args[3:]

	sh, err := dialect.Parse(getenv(protocol.EnvShell))
	if err != nil {
		sh = dialect.Bash
	}
	dirs, _, err := paths.Resolve(getenv)
	if err != nil {
		return nil, 0, false
	}
	cfg, err := completeConfig(dirs, sh)
	if err != nil || !cfg.Addons[name].Enabled {
		return nil, 0, false
	}
	exe, err := addon.Resolve(name, dirs, getenv("PATH"))
	if err != nil {
		return nil, 0, false
	}
	core, err := os.Executable()
	if err != nil {
		return nil, 0, false
	}
	timeout := min(addon.CompleteTimeout, cfg.Core.Timeout())
	o := initgen.Options{Shell: sh, CorePath: core, CoreVersion: Version, Getenv: getenv}
	env := initgen.HandshakeEnv(name, dirs, o, cfg.Addons[name].Settings)
	m, err := addon.LoadManifest(name, exe, dirs, env, timeout)
	if err != nil || !slices.Contains(m.Features, protocol.FeatureComplete) {
		return nil, 0, false
	}

	words := make([]string, len(rawWords))
	for i, w := range rawWords {
		words[i] = dequote(sh, w)
	}
	cur := ""
	if len(words) > 0 {
		cur = words[len(words)-1]
	}
	env = append(env,
		protocol.EnvCommandID+"="+cmdID,
		protocol.EnvCommandNames+"="+addon.NamesEnv(initgen.ResolvedNames(cfg, name, m, sh)))
	for _, k := range completeExtraEnv {
		if v := getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	ans, err := addon.RunComplete(exe, env, cmdID, words, timeout)
	if err != nil {
		return nil, 0, false
	}
	for _, c := range ans.Candidates {
		if !strings.HasPrefix(c.Value, cur) {
			continue
		}
		if c.Description != "" {
			lines = append(lines, c.Value+"\t"+c.Description)
		} else {
			lines = append(lines, c.Value)
		}
	}
	directive = directiveNoFile
	if ans.NoSpace {
		directive |= directiveNoSp
	}
	return lines, directive, true
}

// completeConfig loads config.yaml for a completion, silently. A config that does
// not parse is replaced by the last-good snapshot of the shell, the way `run`
// does, so completion keeps working while the user fixes a typo; with no snapshot
// the error is returned and Tab offers nothing.
func completeConfig(dirs paths.Dirs, sh dialect.Shell) (config.Config, error) {
	cfg, _, err := config.Load(dirs.Config)
	var broken *config.BrokenError
	if err == nil || !errors.As(err, &broken) {
		return cfg, err
	}
	lg, _, rerr := initgen.ReadLastGood(dirs.Cache, sh)
	if rerr != nil {
		return cfg, err
	}
	return lg.Config, nil
}

// dequote undoes the shell's quoting of one typed word, without ever evaluating
// anything: no variable, no command substitution, no glob, no tilde. bash and zsh
// follow the POSIX rules: a backslash makes the next character literal, '...' is
// literal, "..." is literal except that a backslash escapes only $ ` " \ and a
// newline. fish: a backslash makes the next character literal, '...' honours only
// \\ and \', "..." only \\ \" \$ and a newline. An unterminated quote runs to the
// end of the word, and a trailing backslash is dropped.
func dequote(sh dialect.Shell, word string) string {
	var b strings.Builder
	r := []rune(word)
	for i := 0; i < len(r); i++ {
		switch c := r[i]; c {
		case '\\':
			if i+1 < len(r) {
				i++
				b.WriteRune(r[i])
			}
		case '\'':
			for i++; i < len(r) && r[i] != '\''; i++ {
				if sh == dialect.Fish && r[i] == '\\' && i+1 < len(r) && (r[i+1] == '\\' || r[i+1] == '\'') {
					i++
				}
				b.WriteRune(r[i])
			}
		case '"':
			escapable := "$`\"\\\n"
			if sh == dialect.Fish {
				escapable = "$\"\\\n"
			}
			for i++; i < len(r) && r[i] != '"'; i++ {
				if r[i] == '\\' && i+1 < len(r) && strings.ContainsRune(escapable, r[i+1]) {
					i++
				}
				b.WriteRune(r[i])
			}
		default:
			b.WriteRune(c)
		}
	}
	return b.String()
}
