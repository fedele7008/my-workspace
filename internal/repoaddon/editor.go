package repoaddon

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"my-workspace/internal/yamlio"
)

// editorFile is the name of the file the editor is given.
const editorFile = "profile.yaml"

// editHead is the comment at the top of the edited file.
const editHead = "Edit this repository profile, then save and quit. Nothing is written if you\n" +
	"quit without changes. Fields: alias (optional short name), project, version\n" +
	"(optional), remote, ref (branch, tag or commit), ref_type (branch, tag or commit)."

// editDoc is the shape of the edited file.
type editDoc struct {
	Alias   string `yaml:"alias"`
	Project string `yaml:"project"`
	Version string `yaml:"version"`
	Remote  string `yaml:"remote"`
	Ref     string `yaml:"ref"`
	RefType string `yaml:"ref_type"`
}

// errNoEditor is returned when neither $VISUAL nor $EDITOR names an editor.
var errNoEditor = errors.New("no editor: set $VISUAL or $EDITOR")

// rejectedError is an edited entry that failed validation.
type rejectedError struct{ err error }

func (e *rejectedError) Error() string { return e.err.Error() }
func (e *rejectedError) Unwrap() error { return e.err }

// errEditorInterrupted reports a Ctrl-C or SIGTERM that arrived while the editor
// ran.
var errEditorInterrupted = errors.New("interrupted")

// editorArgv splits an editor setting into the program and its arguments on
// whitespace, no shell, no quoting. One case is tried first (IN-05): a setting
// that contains a slash and whitespace and names an executable file as a whole,
// such as VISUAL="/opt/My Editor/ed", is one program with no arguments. A setting
// with arguments in a directory with a space cannot be expressed: wrap it in a
// script.
func editorArgv(editor string) []string {
	whole := strings.TrimSpace(editor)
	if strings.ContainsAny(whole, " \t") && strings.Contains(whole, "/") {
		if p, err := exec.LookPath(whole); err == nil {
			return []string{p}
		}
	}
	return strings.Fields(editor)
}

// editProfile lets the user edit p as a YAML entry in $VISUAL (else $EDITOR)
// and returns the validated result and whether it differs from p. The editor
// value is split on whitespace (see editorArgv) and run directly, never through a shell, with the
// file as its last argument and tty (or this process's own streams when tty is
// nil) as its terminal. The file is 0600 in a private 0700 directory that is
// removed on every path (T-02-35, T-02-36, T-02-37). Nothing here writes
// repo.yaml: the caller does that only on (changed, nil).
func editProfile(p Profile, getenv func(string) string, tty *os.File) (Profile, bool, error) {
	editor := getenv("VISUAL")
	if strings.TrimSpace(editor) == "" {
		editor = getenv("EDITOR")
	}
	argv := editorArgv(editor)
	if len(argv) == 0 {
		return p, false, errNoEditor
	}

	dir, err := os.MkdirTemp("", "mw-repo-edit-*")
	if err != nil {
		return p, false, err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, editorFile)

	// A password in the remote is shown masked and restored if left alone.
	shown := p
	secret := p.Remote
	if HasPassword(secret) {
		shown.Remote = RedactURL(secret)
	}
	m := yamlio.NewMapping(
		fieldAlias, shown.Alias,
		fieldProject, shown.Project,
		fieldVersion, shown.Version,
		fieldRemote, shown.Remote,
		fieldRef, shown.Ref,
		fieldRefType, shown.RefType,
	)
	m.HeadComment = editHead
	data, err := yamlio.Encode(m)
	if err != nil {
		return p, false, err
	}
	if err := os.WriteFile(file, data, 0o600); err != nil {
		return p, false, err
	}

	// Ctrl-C reaches the editor's whole process group. Catch it so this process
	// outlives the editor and the temporary directory is removed.
	sigs := make(chan os.Signal, 2)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigs)

	cmd := exec.Command(argv[0], append(argv[1:], file)...)
	if tty != nil {
		cmd.Stdin, cmd.Stdout, cmd.Stderr = tty, tty, tty
	} else {
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	}
	runErr := cmd.Run()
	select {
	case <-sigs:
		return p, false, errEditorInterrupted
	default:
	}
	if runErr != nil {
		var ee *exec.ExitError
		if errors.As(runErr, &ee) {
			return p, false, fmt.Errorf("editor %s exited with status %d", argv[0], ee.ExitCode())
		}
		return p, false, fmt.Errorf("cannot run editor %s: %w", argv[0], runErr)
	}

	saved, err := os.ReadFile(file)
	if err != nil {
		return p, false, err
	}
	got, err := parseEdited(saved)
	if err != nil {
		return p, false, &rejectedError{err}
	}
	if HasPassword(secret) && got.Remote == shown.Remote {
		got.Remote = secret
	}
	out := p
	out.Alias, out.Project, out.Version = got.Alias, got.Project, got.Version
	out.Remote, out.Ref, out.RefType = got.Remote, got.Ref, got.RefType
	return out, out != p, nil
}

// parseEdited decodes and validates the saved entry: only the known keys, a
// valid alias and ref type, and the required fields.
func parseEdited(data []byte) (editDoc, error) {
	var doc editDoc
	n, err := yamlio.UnmarshalNode(data)
	if err != nil {
		return doc, fmt.Errorf("not valid yaml: %v", firstLine(err.Error()))
	}
	if n.Kind == yamlio.DocumentNode && len(n.Content) == 1 {
		n = n.Content[0]
	}
	if n.Kind != yamlio.MappingNode {
		return doc, errors.New("yaml: the entry must be a mapping of field names to values")
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if k := n.Content[i].Value; !slices.Contains(allFields, k) {
			return doc, fmt.Errorf("unknown key %q (fields: %s)", k, strings.Join(allFields, ", "))
		}
	}
	if err := yamlio.Unmarshal(data, &doc); err != nil {
		return doc, fmt.Errorf("yaml: %v", firstLine(err.Error()))
	}
	doc.Alias, doc.Project, doc.Version = strings.TrimSpace(doc.Alias), strings.TrimSpace(doc.Project), strings.TrimSpace(doc.Version)
	doc.Remote, doc.Ref, doc.RefType = strings.TrimSpace(doc.Remote), strings.TrimSpace(doc.Ref), strings.TrimSpace(doc.RefType)
	if err := ValidateAliasField(doc.Alias); err != nil {
		return doc, err
	}
	for _, f := range []struct{ name, value string }{
		{fieldProject, doc.Project}, {fieldRef, doc.Ref},
	} {
		if err := required(f.name)(f.value); err != nil {
			return doc, err
		}
	}
	// The remote is optional (D-02): a checkout that was never pushed has none.
	if err := noControl(doc.Remote); err != nil {
		return doc, fmt.Errorf("%s %v", fieldRemote, err)
	}
	if err := noControl(doc.Version); err != nil {
		return doc, fmt.Errorf("version %v", err)
	}
	if err := ValidateRefType(doc.RefType); err != nil {
		return doc, fmt.Errorf("%s: %v", fieldRefType, err)
	}
	return doc, nil
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// editFailure prints why an editor session produced nothing and returns the exit
// status: 2 when no editor is configured, 1 otherwise. verb is "add" or "edit".
func editFailure(w io.Writer, verb string, err error) int {
	var rej *rejectedError
	switch {
	case errors.Is(err, errNoEditor):
		fmt.Fprintf(w, "repo %s: --editor: %v\n", verb, err)
		return 2
	case errors.As(err, &rej):
		fmt.Fprintf(w, "repo: edited entry rejected: %v; nothing written\n", err)
	default:
		fmt.Fprintf(w, "repo: %v; nothing written\n", err)
	}
	return 1
}
