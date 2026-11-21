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

// FunctionSpec names one generated add-on function: the shell function Name
// that runs command CommandID of add-on Addon through the core.
type FunctionSpec struct{ Name, Addon, CommandID string }

// RenderFunction is not implemented yet (TDD RED stub).
func (s Shell) RenderFunction(corePath string, f FunctionSpec) (string, error) {
	return "", errors.New("not implemented")
}

// RenderCd is not implemented yet (TDD RED stub).
func (s Shell) RenderCd(path string) (string, error) { return "", errors.New("not implemented") }

// RenderExport is not implemented yet (TDD RED stub).
func (s Shell) RenderExport(name, value string) (string, error) {
	return "", errors.New("not implemented")
}
