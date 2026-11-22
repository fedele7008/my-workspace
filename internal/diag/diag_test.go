package diag

import (
	"strings"
	"testing"
)

// IN-01: a warning is one line and carries no control byte, whatever a config key
// or an add-on message contained.
func TestWarningStringHasNoControlBytes(t *testing.T) {
	w := Warning{
		Source: "config.yaml\x1b[31m",
		Path:   "addons.x\x1b]0;PWNED\x07\nsecond line",
		Line:   3,
		Msg:    "bad\r\nvalue\x1b[2J\there",
	}
	got := w.String()
	if strings.ContainsAny(got, "\x1b\x07\r\n") || strings.ContainsRune(got, '\t') {
		t.Errorf("warning carries a control byte or a line break: %q", got)
	}
	for _, want := range []string{"config.yaml", "line 3", "addons.x", "second line", "bad", "value", "here"} {
		if !strings.Contains(got, want) {
			t.Errorf("warning %q lost %q", got, want)
		}
	}
}
