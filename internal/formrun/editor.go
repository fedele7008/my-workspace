// Package formrun holds terminal UI helpers shared by the core and the add-ons.
// It never imports internal/repoaddon: the dependency runs the other way.
package formrun

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// ErrNoEditor is returned when neither $VISUAL nor $EDITOR names an editor and
// the caller has no fallback.
var ErrNoEditor = errors.New("no editor: set $VISUAL or $EDITOR")

// ErrInterrupted reports a Ctrl-C or SIGTERM that arrived while the editor ran.
var ErrInterrupted = errors.New("interrupted")

// EditorArgv splits an editor setting into the program and its arguments on
// whitespace, no shell, no quoting. One case is tried first (IN-05): a setting
// that contains a slash and whitespace and names an executable file as a whole,
// such as VISUAL="/opt/My Editor/ed", is one program with no arguments. A setting
// with arguments in a directory with a space cannot be expressed: wrap it in a
// script.
func EditorArgv(editor string) []string {
	whole := strings.TrimSpace(editor)
	if strings.ContainsAny(whole, " \t") && strings.Contains(whole, "/") {
		if p, err := exec.LookPath(whole); err == nil {
			return []string{p}
		}
	}
	return strings.Fields(editor)
}

// ChooseEditor picks the editor from the environment: $VISUAL when it is not
// blank, else $EDITOR, else fallback. The result is split by EditorArgv; it is
// nil when all three are blank.
func ChooseEditor(getenv func(string) string, fallback string) []string {
	editor := getenv("VISUAL")
	if strings.TrimSpace(editor) == "" {
		editor = getenv("EDITOR")
	}
	if strings.TrimSpace(editor) == "" {
		editor = fallback
	}
	return EditorArgv(editor)
}

// lineEditors are the editors known to open a file at line N with "+N".
var lineEditors = map[string]bool{
	"vi": true, "vim": true, "nvim": true, "view": true, "nano": true,
	"emacs": true, "emacsclient": true, "micro": true, "kak": true, "mg": true,
	"joe": true,
}

// lineArg returns the argument that makes editor open at line, or nil when line
// is not positive or the editor is not one known to take "+N". An unknown editor
// just gets the file (harmless).
func lineArg(editor string, line int) []string {
	if line <= 0 || !lineEditors[filepath.Base(editor)] {
		return nil
	}
	return []string{"+" + strconv.Itoa(line)}
}

// RunEditor runs argv directly (never through a shell) with the file as its last
// argument, preceded by "+line" for a known editor when line is positive. tty (or
// this process's own streams when tty is nil) is the editor's terminal. SIGINT
// and SIGTERM are caught while it runs so this process outlives the editor
// (Ctrl-C reaches the editor's whole process group); when one arrived the result
// is ErrInterrupted.
func RunEditor(argv []string, file string, line int, tty *os.File) error {
	if len(argv) == 0 {
		return ErrNoEditor
	}
	sigs := make(chan os.Signal, 2)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigs)

	args := append([]string{}, argv[1:]...)
	args = append(args, lineArg(argv[0], line)...)
	args = append(args, file)
	cmd := exec.Command(argv[0], args...)
	if tty != nil {
		cmd.Stdin, cmd.Stdout, cmd.Stderr = tty, tty, tty
	} else {
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	}
	runErr := cmd.Run()
	select {
	case <-sigs:
		return ErrInterrupted
	default:
	}
	if runErr != nil {
		var ee *exec.ExitError
		if errors.As(runErr, &ee) {
			return fmt.Errorf("editor %s exited with status %d", argv[0], ee.ExitCode())
		}
		return fmt.Errorf("cannot run editor %s: %w", argv[0], runErr)
	}
	return nil
}
