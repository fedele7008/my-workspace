// Package dialect renders shell code for the supported shells. It is the only
// place in the module that quotes values for a shell and the only place that
// splices a user-chosen name into generated code.
package dialect

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"text/template"
)

//go:embed templates/*.tmpl
var templateFS embed.FS

// Shell names a supported shell dialect.
type Shell string

// The supported shell dialects.
const (
	Bash Shell = "bash"
	Zsh  Shell = "zsh"
	Fish Shell = "fish"
)

// namePattern is the anchored ASCII charset every spliced name must match
// (threat T-01-01): a letter first, then letters, digits, underscore or hyphen.
var namePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,31}$`)

// Parse maps a command-line shell name to a Shell. Unknown or not yet
// supported shells return an error.
func Parse(name string) (Shell, error) {
	switch Shell(name) {
	case Bash, Zsh, Fish:
		return Shell(name), nil
	}
	return "", fmt.Errorf("unsupported shell %q (supported: bash, zsh, fish)", name)
}

// QuotePOSIX quotes s for bash and zsh: wrap in single quotes and replace each
// single quote with the four characters quote, backslash, quote, quote.
// NUL cannot be represented in a shell word and is rejected.
func QuotePOSIX(s string) (string, error) {
	if strings.IndexByte(s, 0) >= 0 {
		return "", errors.New("value contains a NUL byte")
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'", nil
}

// QuoteFish quotes s for fish. Inside fish single quotes only the backslash and
// the single quote are special, each escaped by a backslash, so the POSIX
// quote-backslash-quote-quote trick is wrong here (Pitfall 3). Backslashes are
// doubled first so the escapes added for quotes are not doubled again. NUL is
// rejected.
func QuoteFish(s string) (string, error) {
	if strings.IndexByte(s, 0) >= 0 {
		return "", errors.New("value contains a NUL byte")
	}
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `'`, `\'`)
	return "'" + s + "'", nil
}

// Quote quotes v with the rules of the shell s: POSIX for bash and zsh, the
// fish rules for fish.
func (s Shell) Quote(v string) (string, error) {
	switch s {
	case Bash, Zsh:
		return QuotePOSIX(v)
	case Fish:
		return QuoteFish(v)
	}
	return "", fmt.Errorf("unsupported shell %q", string(s))
}

func validName(name string) error {
	if !namePattern.MatchString(name) {
		return fmt.Errorf("invalid function name %q: must match %s", name, namePattern)
	}
	return nil
}

func (s Shell) render(tmplName string, data any) (string, error) {
	file := "templates/" + string(s) + ".tmpl"
	t, err := template.New(string(s)+".tmpl").ParseFS(templateFS, file)
	if err != nil {
		return "", fmt.Errorf("parse %s: %w", file, err)
	}
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, tmplName, data); err != nil {
		return "", fmt.Errorf("render %s/%s: %w", s, tmplName, err)
	}
	return buf.String(), nil
}

// RenderEntry renders the entry function: a direct passthrough from name to the
// core binary at corePath. The name is checked against the anchored charset
// before it is spliced bare; the core path always goes through the quoter.
func (s Shell) RenderEntry(corePath, name string) (string, error) {
	if err := validName(name); err != nil {
		return "", err
	}
	q, err := s.Quote(corePath)
	if err != nil {
		return "", fmt.Errorf("core path: %w", err)
	}
	return s.render("entry", struct{ Name, CorePath string }{name, q})
}

// FuncKind says which function a FunctionSpec describes.
type FuncKind int

// The kinds of generated add-on function.
const (
	// KindFunction is the plain add-on function (RenderFunction).
	KindFunction FuncKind = iota
	// KindWrap is the wrapper of a command the add-on wraps (RenderWrap): it falls
	// back to the real command when the core or the add-on cannot run, unless its
	// FunctionSpec says FailClosed, in which case it refuses instead (WRAP-04).
	KindWrap
	// KindOriginal is the escape hatch that reaches the real wrapped command
	// without the core (RenderWrapOriginal).
	KindOriginal
	// KindRefuse is the refusing stub that stands in for the fail-closed wrapper
	// of an add-on that failed to load at shell start (RenderWrapRefuse, D-25): it
	// never calls the core and never runs the wrapped command.
	KindRefuse
)

// FunctionSpec names one generated add-on function: the shell function Name
// that runs command CommandID of add-on Addon through the core. Wrap is the
// command the function wraps ("" for a plain function) and Kind says which
// template renders it; the zero Kind is a plain function.
//
// FailClosed (a wrapper only) is the manifest wrap's fail_closed: the wrapper
// refuses instead of running the real command when the core or the add-on
// cannot run. Original is the name of the wrap's escape hatch, shown in that
// refusal; it is "" when there is none (side-by-side mode, or a hatch whose name
// was dropped), and the refusal then names no hatch.
type FunctionSpec struct {
	Name, Addon, CommandID string
	Wrap                   string
	Kind                   FuncKind
	FailClosed             bool
	Original               string
}

// RenderFunction renders the add-on function Name: it creates a private
// directive temp file, runs `corePath run <addon> <cmd-id> -- args` with
// MW_DIRECTIVE_FILE and MW_SHELL set, captures the core's status first, sources
// the file when it is non-empty, removes it and returns the core's status. The
// name is checked against the anchored charset before it is spliced bare; the
// core path, add-on name and command id always go through the shell's quoter.
func (s Shell) RenderFunction(corePath string, f FunctionSpec) (string, error) {
	if err := validName(f.Name); err != nil {
		return "", err
	}
	core, err := s.Quote(corePath)
	if err != nil {
		return "", fmt.Errorf("core path: %w", err)
	}
	addon, err := s.Quote(f.Addon)
	if err != nil {
		return "", fmt.Errorf("add-on name: %w", err)
	}
	cmdID, err := s.Quote(f.CommandID)
	if err != nil {
		return "", fmt.Errorf("command id: %w", err)
	}
	desc, err := s.Quote("my-workspace: " + f.Addon + " " + f.CommandID)
	if err != nil {
		return "", fmt.Errorf("description: %w", err)
	}
	return s.render("function", struct{ Name, CorePath, Addon, CommandID, Description string }{
		f.Name, core, addon, cmdID, desc,
	})
}

// wrapCommandPattern is the charset of a wrapped command name, the same one the
// manifest check applies; a wrapped command is quoted when spliced, so this tier
// is about refusing what could never name a program (T-04-01).
var wrapCommandPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// validWrapCommand refuses a wrapped command name that is not a plain program
// name. A leading dash is refused too: `command -x` would read it as an option.
func validWrapCommand(cmd string) error {
	if !wrapCommandPattern.MatchString(cmd) || strings.HasPrefix(cmd, "-") {
		return fmt.Errorf("invalid wrapped command %q: must match %s and not start with a dash", cmd, wrapCommandPattern)
	}
	return nil
}

// hasWrap reports whether the shell has the wrap templates: all three do.
func (s Shell) hasWrap() bool { return s == Bash || s == Zsh || s == Fish }

// RenderWrap renders the wrapper function f.Name of the command f.Wrap: the
// add-on function of RenderFunction plus two fallbacks (D-29). When the core
// binary is not executable, or no directive temp file can be made, it prints one
// line to stderr and runs the real command with the arguments unchanged; the
// call is `corePath run --wrap <cmd> <addon> <cmd-id> -- args`. The name is
// checked against the anchored charset before it is spliced bare; the core path,
// add-on name, command id and the wrapped command always go through the quoter.
//
// With f.FailClosed the define "wrap-failclosed" renders instead (WRAP-04): the
// same function, except that both branches refuse with a non-zero status and
// never run the real command (127 when the core is gone, 1 when mktemp failed),
// each adding a line naming the escape hatch f.Original when there is one, and
// the core call passes --fail-closed right after --wrap <cmd>, so the core
// refuses too instead of falling back.
func (s Shell) RenderWrap(corePath string, f FunctionSpec) (string, error) {
	if err := validName(f.Name); err != nil {
		return "", err
	}
	if err := validWrapCommand(f.Wrap); err != nil {
		return "", err
	}
	if !s.hasWrap() {
		return "", fmt.Errorf("no wrap template for %q", string(s))
	}
	core, err := s.Quote(corePath)
	if err != nil {
		return "", fmt.Errorf("core path: %w", err)
	}
	addon, err := s.Quote(f.Addon)
	if err != nil {
		return "", fmt.Errorf("add-on name: %w", err)
	}
	cmdID, err := s.Quote(f.CommandID)
	if err != nil {
		return "", fmt.Errorf("command id: %w", err)
	}
	cmd, err := s.Quote(f.Wrap)
	if err != nil {
		return "", fmt.Errorf("wrapped command: %w", err)
	}
	desc, err := s.Quote("my-workspace: " + f.Addon + " " + f.CommandID)
	if err != nil {
		return "", fmt.Errorf("description: %w", err)
	}
	if !f.FailClosed {
		return s.render("wrap", struct{ Name, CorePath, Addon, CommandID, Command, Description string }{
			f.Name, core, addon, cmdID, cmd, desc,
		})
	}
	var orig string
	if f.Original != "" {
		if err := validName(f.Original); err != nil {
			return "", fmt.Errorf("escape hatch: %w", err)
		}
		if orig, err = s.Quote(f.Original); err != nil {
			return "", fmt.Errorf("escape hatch: %w", err)
		}
	}
	return s.render("wrap-failclosed", struct{ Name, CorePath, Addon, CommandID, Command, Description, Original string }{
		f.Name, core, addon, cmdID, cmd, desc, orig,
	})
}

// RenderWrapOriginal renders the escape-hatch function f.Name: it runs the real
// command f.Wrap, resolved when it is called, and never involves the core, so it
// works when the core binary is broken (WRAP-03). Both names are validated before
// they are spliced; the wrapped command goes through the quoter.
func (s Shell) RenderWrapOriginal(f FunctionSpec) (string, error) {
	if err := validName(f.Name); err != nil {
		return "", err
	}
	if err := validWrapCommand(f.Wrap); err != nil {
		return "", err
	}
	if !s.hasWrap() {
		return "", fmt.Errorf("no wrap template for %q", string(s))
	}
	cmd, err := s.Quote(f.Wrap)
	if err != nil {
		return "", fmt.Errorf("wrapped command: %w", err)
	}
	desc, err := s.Quote("my-workspace: original " + f.Wrap)
	if err != nil {
		return "", fmt.Errorf("description: %w", err)
	}
	return s.render("wrap-original", struct{ Name, Command, Description string }{f.Name, cmd, desc})
}

// RenderWrapRefuse renders the refusing stub f.Name (define "wrap-refuse",
// D-25): the function init defines in place of the fail-closed wrapper of
// command f.Wrap when add-on f.Addon did not load at shell start. It prints
// that the add-on did not load and that it refuses to run the command, points to
// `my-workspace doctor`, names the escape hatch f.Original when there is one and
// returns 1. It never references the core and never runs the wrapped command,
// so a missing or broken add-on cannot leave the command unguarded. Name and
// Original are validated before they are spliced; the add-on name, the wrapped
// command and the escape hatch go through the quoter.
func (s Shell) RenderWrapRefuse(f FunctionSpec) (string, error) {
	if err := validName(f.Name); err != nil {
		return "", err
	}
	if err := validWrapCommand(f.Wrap); err != nil {
		return "", err
	}
	if !s.hasWrap() {
		return "", fmt.Errorf("no wrap template for %q", string(s))
	}
	addon, err := s.Quote(f.Addon)
	if err != nil {
		return "", fmt.Errorf("add-on name: %w", err)
	}
	cmd, err := s.Quote(f.Wrap)
	if err != nil {
		return "", fmt.Errorf("wrapped command: %w", err)
	}
	desc, err := s.Quote("my-workspace: " + f.Addon + " did not load; " + f.Wrap + " refuses")
	if err != nil {
		return "", fmt.Errorf("description: %w", err)
	}
	var orig string
	if f.Original != "" {
		if err := validName(f.Original); err != nil {
			return "", fmt.Errorf("escape hatch: %w", err)
		}
		if orig, err = s.Quote(f.Original); err != nil {
			return "", fmt.Errorf("escape hatch: %w", err)
		}
	}
	return s.render("wrap-refuse", struct{ Name, Addon, Command, Description, Original string }{
		f.Name, addon, cmd, desc, orig,
	})
}

// RenderPrompt renders the kubeconfig prompt function name (define
// "prompt-kubeconfig", KUBE-09, D-27): on every call it reads the index file
// indexPath (see protocol.PromptSpec for the layout) and prints the active
// cluster as [k8s:dev-us], [k8s:PROD prod-eu] in red, [k8s:dev-us*] for the
// cluster ~/.kube/config points at when KUBECONFIG is empty, a red [k8s:?] for
// anything it cannot match, and nothing when there is no KUBECONFIG and no
// ~/.kube/config. A non-production cluster prints in its color; NO_COLOR
// removes every escape; --ps1 wraps the escapes for prompt width (bash \001
// \002, zsh %{ %}; fish needs none). The body uses shell builtins only and
// makes no cluster call; the one exception is fish without the path builtin
// (older than 3.5), which runs one readlink in the global case. The name is
// checked against the anchored charset before it is spliced bare; indexPath
// must be absolute and always goes through the shell's quoter.
func (s Shell) RenderPrompt(name, indexPath string) (string, error) {
	if err := validName(name); err != nil {
		return "", err
	}
	if !strings.HasPrefix(indexPath, "/") {
		return "", fmt.Errorf("prompt index %q is not an absolute path", indexPath)
	}
	idx, err := s.Quote(indexPath)
	if err != nil {
		return "", fmt.Errorf("prompt index: %w", err)
	}
	desc, err := s.Quote("my-workspace: kubeconfig prompt")
	if err != nil {
		return "", fmt.Errorf("description: %w", err)
	}
	return s.render("prompt-kubeconfig", struct{ Name, Index, Description string }{name, idx, desc})
}

// RenderPromptRefuse renders the prompt function name of the add-on addon when
// it failed to load at shell start but its last good load declared a
// kubeconfig prompt (define "prompt-refuse", D-25 with KUBE-09): a PS1 that
// calls the function keeps working and shows a red [k8s:?] (plain under
// NO_COLOR, width-marked under --ps1) whenever there is a KUBECONFIG or a
// ~/.kube/config, since no cluster can be named without the add-on. It reads
// no index and uses shell builtins only. The name is checked against the
// anchored charset before it is spliced bare; the add-on name only reaches a
// comment after the same check.
func (s Shell) RenderPromptRefuse(name, addon string) (string, error) {
	if err := validName(name); err != nil {
		return "", err
	}
	if err := validName(addon); err != nil {
		return "", fmt.Errorf("add-on name: %w", err)
	}
	desc, err := s.Quote("my-workspace: " + addon + " did not load; cluster unknown")
	if err != nil {
		return "", fmt.Errorf("description: %w", err)
	}
	return s.render("prompt-refuse", struct{ Name, Addon, Description string }{name, addon, desc})
}

// HasCompletion reports whether the shell has completer templates. bash does
// (Plan 03.2-09), zsh and fish do (Plan 03.2-14), so every shell completes.
func (s Shell) HasCompletion() bool { return s == Bash || s == Zsh || s == Fish }

// RenderCompletePrelude renders the completer shared by every function: the shell
// function `__mw_complete <core> <args...>` that asks the core for candidates and
// fills the line editor's reply. It is written once per init script, before the
// first RenderComplete. Only meaningful for a shell with HasCompletion.
func (s Shell) RenderCompletePrelude() (string, error) {
	if !s.HasCompletion() {
		return "", fmt.Errorf("no completion templates for %q", string(s))
	}
	return s.render("complete-prelude", nil)
}

// RenderComplete renders the completer of the function f: a stub that calls the
// shared completer with the core path, the hidden `__complete-fn` command and f's
// add-on and command id baked in, and registers it for f.Name. The name is checked
// against the anchored charset before it is spliced bare; the core path, add-on
// name and command id always go through the shell's quoter. Because the add-on and
// command id are baked in, the core resolves everything on each Tab and a disabled
// add-on stops completing in a shell that is already open (D-07).
func (s Shell) RenderComplete(corePath string, f FunctionSpec) (string, error) {
	if !s.HasCompletion() {
		return "", fmt.Errorf("no completion templates for %q", string(s))
	}
	if err := validName(f.Name); err != nil {
		return "", err
	}
	core, err := s.Quote(corePath)
	if err != nil {
		return "", fmt.Errorf("core path: %w", err)
	}
	addon, err := s.Quote(f.Addon)
	if err != nil {
		return "", fmt.Errorf("add-on name: %w", err)
	}
	cmdID, err := s.Quote(f.CommandID)
	if err != nil {
		return "", fmt.Errorf("command id: %w", err)
	}
	return s.render("complete", struct{ Name, CorePath, Addon, CommandID string }{f.Name, core, addon, cmdID})
}

// RenderEntryComplete renders the completer of the entry function name: a stub
// that calls the shared completer with the core path and cobra's own hidden
// `__complete` command, and registers it for name. Unlike RenderComplete it names
// no add-on: the core's command tree is what completes. The shared completer
// (RenderCompletePrelude) tells the two apart by the command it is given, and only
// for the entry function falls back to the shell's file completion where cobra
// allows files. The name is checked against the anchored charset before it is
// spliced bare; the core path always goes through the shell's quoter.
func (s Shell) RenderEntryComplete(corePath, name string) (string, error) {
	if !s.HasCompletion() {
		return "", fmt.Errorf("no completion templates for %q", string(s))
	}
	if err := validName(name); err != nil {
		return "", err
	}
	core, err := s.Quote(corePath)
	if err != nil {
		return "", fmt.Errorf("core path: %w", err)
	}
	return s.render("complete-entry", struct{ Name, CorePath string }{name, core})
}

// RenderCd renders a directive line that changes the live shell's directory.
// The path is quoted for the shell and cd is the builtin with -- so neither an
// alias nor a leading dash can interfere. Callers pass absolute paths (CDPATH
// is ignored for those, Pitfall 6); the line ends with a newline.
func (s Shell) RenderCd(path string) (string, error) {
	q, err := s.Quote(path)
	if err != nil {
		return "", fmt.Errorf("cd path: %w", err)
	}
	switch s {
	case Bash, Zsh:
		return `\builtin cd -- ` + q + "\n", nil
	case Fish:
		return "builtin cd -- " + q + "\n", nil
	}
	return "", fmt.Errorf("unsupported shell %q", string(s))
}

// RenderUnset renders a directive line that removes NAME from the live shell's
// environment. NAME is spliced bare: validating it is the directive package's
// job. The line ends with a newline.
func (s Shell) RenderUnset(name string) (string, error) {
	switch s {
	case Bash, Zsh:
		return `\builtin unset ` + name + "\n", nil
	case Fish:
		return "set -e " + name + "\n", nil
	}
	return "", fmt.Errorf("unsupported shell %q", string(s))
}

// RenderExport renders a directive line that exports NAME=value in the live
// shell. Only the value is quoted: validating NAME is the directive package's
// job (Plan 01-04). The line ends with a newline.
func (s Shell) RenderExport(name, value string) (string, error) {
	q, err := s.Quote(value)
	if err != nil {
		return "", fmt.Errorf("export value: %w", err)
	}
	switch s {
	case Bash, Zsh:
		return "export " + name + "=" + q + "\n", nil
	case Fish:
		return "set -gx " + name + " " + q + "\n", nil
	}
	return "", fmt.Errorf("unsupported shell %q", string(s))
}

// RenderPathPrepend renders the init-context PATH directive: a shell-side
// idempotent line, so replaying init text (a re-sourced rc, the last-good
// cache) never grows PATH and never depends on a PATH snapshot taken earlier.
// It ensures presence only: an entry already anywhere on PATH is left where it
// is, not moved to the front. Callers pass absolute paths without a colon.
func (s Shell) RenderPathPrepend(path string) (string, error) {
	q, err := s.Quote(path)
	if err != nil {
		return "", fmt.Errorf("path_prepend path: %w", err)
	}
	switch s {
	case Bash, Zsh:
		return `case ":${PATH-}:" in *":"` + q + `":"*) ;; *) PATH=` + q + `"${PATH:+:$PATH}"; export PATH;; esac` + "\n", nil
	case Fish:
		return "contains -- " + q + " $PATH; or set -gx PATH " + q + " $PATH\n", nil
	}
	return "", fmt.Errorf("unsupported shell %q", string(s))
}

// RenderPathSet renders the run-context PATH directive: one assignment of the
// whole, already folded PATH (see the directive package). bash and zsh get one
// colon-joined quoted string, fish one quoted list element per entry; an empty
// entries slice empties PATH.
func (s Shell) RenderPathSet(entries []string) (string, error) {
	switch s {
	case Bash, Zsh:
		q, err := QuotePOSIX(strings.Join(entries, ":"))
		if err != nil {
			return "", fmt.Errorf("PATH: %w", err)
		}
		return "PATH=" + q + "; export PATH\n", nil
	case Fish:
		var b strings.Builder
		b.WriteString("set -gx PATH")
		for _, e := range entries {
			q, err := QuoteFish(e)
			if err != nil {
				return "", fmt.Errorf("PATH: %w", err)
			}
			b.WriteString(" " + q)
		}
		b.WriteString("\n")
		return b.String(), nil
	}
	return "", fmt.Errorf("unsupported shell %q", string(s))
}
