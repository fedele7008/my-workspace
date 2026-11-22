// Package diag formats init-time warnings. Every warning is exactly one line
// and goes to stderr, never stdout (D-10).
package diag

import (
	"fmt"
	"io"
	"strings"

	"my-workspace/internal/matcher"
)

// Warning is one init problem: where it came from, which entry it concerns and
// what was skipped. Line is 0 when unknown.
type Warning struct {
	Source, Path string
	Line         int
	Msg          string
}

// String renders "my-workspace: <source>[ line N]: <path>: <msg>". An empty
// Path drops the path segment. Line breaks inside the parts are flattened so a
// warning can never span lines.
func (w Warning) String() string {
	var b strings.Builder
	b.WriteString("my-workspace: ")
	b.WriteString(oneLine(w.Source))
	if w.Line > 0 {
		fmt.Fprintf(&b, " line %d", w.Line)
	}
	if w.Path != "" {
		b.WriteString(": ")
		b.WriteString(oneLine(w.Path))
	}
	b.WriteString(": ")
	b.WriteString(oneLine(w.Msg))
	return b.String()
}

// oneLine flattens line breaks and tabs to spaces, then drops every remaining
// control character, so a config key or an add-on message cannot send an escape
// sequence to the terminal at shell start (IN-01, T-02-13).
func oneLine(s string) string {
	s = strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(s)
	return matcher.Sanitize(s)
}

// Write prints each warning as one newline-terminated line, in a single Write
// call per warning.
func Write(w io.Writer, ws []Warning) {
	for _, x := range ws {
		_, _ = io.WriteString(w, x.String()+"\n")
	}
}
