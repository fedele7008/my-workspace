// Package directive turns an add-on's JSON directives into shell text. Add-ons
// emit data only (JSON lines); the core validates the whole batch, all or
// nothing (D-14), and renders it through the dialect so there is exactly one
// quoting implementation.
package directive

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"syscall"

	"my-workspace/internal/dialect"
	"my-workspace/pkg/protocol"
)

// Context says where a batch is applied. ContextInit rejects cd: shell start
// must not move the user's directory.
type Context int

const (
	ContextRun Context = iota
	ContextInit
)

// ErrRejected is wrapped by every validation failure. A rejected batch is never
// partially applied.
var ErrRejected = errors.New("directives rejected")

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func rejectf(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrRejected, fmt.Sprintf(format, a...))
}

// Parse reads JSON lines. Blank lines are ignored and unknown fields are an
// error.
func Parse(r io.Reader) ([]protocol.Directive, error) {
	var out []protocol.Directive
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for n := 1; sc.Scan(); n++ {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.DisallowUnknownFields()
		var d protocol.Directive
		if err := dec.Decode(&d); err != nil {
			return nil, rejectf("line %d: %v", n, err)
		}
		if dec.More() {
			return nil, rejectf("line %d: trailing data after the directive", n)
		}
		out = append(out, d)
	}
	if err := sc.Err(); err != nil {
		return nil, rejectf("read directives: %v", err)
	}
	return out, nil
}

func hasNUL(s string) bool { return strings.ContainsRune(s, 0) }

// Validate checks the whole batch. In this plan cd and export are the known
// ops; anything else is an unknown op. The first problem rejects everything.
func Validate(ds []protocol.Directive, ctx Context, addon string) error {
	for i, d := range ds {
		at := fmt.Sprintf("directive %d from add-on %q", i+1, addon)
		if hasNUL(d.Op) || hasNUL(d.Path) || hasNUL(d.Name) || (d.Value != nil && hasNUL(*d.Value)) {
			return rejectf("%s: NUL byte in a field", at)
		}
		switch d.Op {
		case protocol.OpCd:
			if ctx == ContextInit {
				return rejectf("%s: cd is not allowed at shell start", at)
			}
			if d.Path == "" || d.Path[0] != '/' {
				return rejectf("%s: cd path %q is not absolute", at, d.Path)
			}
			info, err := os.Stat(d.Path)
			if err != nil || !info.IsDir() {
				return rejectf("%s: cd target %q is not an existing directory", at, d.Path)
			}
		case protocol.OpExport:
			if !envName.MatchString(d.Name) {
				return rejectf("%s: invalid environment variable name %q", at, d.Name)
			}
			if d.Value == nil {
				return rejectf("%s: export %s has no value", at, d.Name)
			}
		case protocol.OpUnset:
			if !envName.MatchString(d.Name) {
				return rejectf("%s: invalid environment variable name %q", at, d.Name)
			}
			if d.Path != "" || d.Value != nil {
				return rejectf("%s: unset %s takes no path or value", at, d.Name)
			}
		default:
			return rejectf("%s: unknown op %q", at, d.Op)
		}
	}
	return nil
}

// RenderAll renders the directives in input order through the dialect. It
// validates first, so a batch that fails validation renders nothing. getenv is
// reserved for the ops that need the live environment (path_remove).
func RenderAll(sh dialect.Shell, ds []protocol.Directive, ctx Context, getenv func(string) string) (string, error) {
	return RenderAllFor(sh, "", ds, ctx, getenv)
}

// RenderAllFor is RenderAll for the directives of the named add-on: validation
// applies that add-on's MW_<ADDON>_ namespace.
func RenderAllFor(sh dialect.Shell, addon string, ds []protocol.Directive, ctx Context, getenv func(string) string) (string, error) {
	if err := Validate(ds, ctx, addon); err != nil {
		return "", err
	}
	var b strings.Builder
	for _, d := range ds {
		var (
			s   string
			err error
		)
		switch d.Op {
		case protocol.OpCd:
			s, err = sh.RenderCd(d.Path)
		case protocol.OpExport:
			s, err = sh.RenderExport(d.Name, *d.Value)
		case protocol.OpUnset:
			s, err = sh.RenderUnset(d.Name)
		}
		if err != nil {
			return "", rejectf("render %s: %v", d.Op, err)
		}
		b.WriteString(s)
	}
	return b.String(), nil
}

// euid is the effective uid the shell directive file must belong to; a variable
// so tests can simulate a file owned by someone else.
var euid = os.Geteuid

// foldPath is a RED-phase stub.
func foldPath(entries []string, ops []protocol.Directive) []string { return entries }

// Finalize reads the add-on's directive file, parses, validates and renders it,
// then writes the text into shellFile (the function's mktemp file). It returns
// the number of directives parsed. shellFile is opened with O_NOFOLLOW (Plan
// 01-06 replaces this open with the hardened checks) and is untouched unless
// every directive validated. Every validation failure wraps ErrRejected.
func Finalize(addonFile, shellFile string, sh dialect.Shell, addon string) (int, error) {
	f, err := os.Open(addonFile)
	if err != nil {
		return 0, fmt.Errorf("open directives: %w", err)
	}
	ds, perr := Parse(f)
	_ = f.Close()
	if perr != nil {
		return 0, perr
	}
	if len(ds) == 0 {
		return 0, nil
	}
	if err := Validate(ds, ContextRun, addon); err != nil {
		return len(ds), err
	}
	text, err := RenderAll(sh, ds, ContextRun, os.Getenv)
	if err != nil {
		return len(ds), err
	}
	out, err := os.OpenFile(shellFile, os.O_WRONLY|os.O_TRUNC|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return len(ds), fmt.Errorf("open shell directive file: %w", err)
	}
	_, werr := io.WriteString(out, text)
	cerr := out.Close()
	if werr != nil {
		return len(ds), fmt.Errorf("write shell directive file: %w", werr)
	}
	if cerr != nil {
		return len(ds), fmt.Errorf("write shell directive file: %w", cerr)
	}
	return len(ds), nil
}
