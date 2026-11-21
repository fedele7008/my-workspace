// Package diag formats init-time warnings. Every warning is exactly one line
// and goes to stderr, never stdout (D-10).
package diag

import (
	"fmt"
	"io"
	"strings"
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

func oneLine(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	return strings.ReplaceAll(s, "\n", " ")
}

// Write prints each warning as one newline-terminated line, in a single Write
// call per warning.
func Write(w io.Writer, ws []Warning) {
	for _, x := range ws {
		_, _ = io.WriteString(w, x.String()+"\n")
	}
}
