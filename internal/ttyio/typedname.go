package ttyio

import (
	"bufio"
	"io"
	"strings"
)

// TypedName writes banner on the controlling terminal and reads one line from
// it. ok is true only when the line, minus its trailing CR and LF, is exactly
// want: a different name, a trailing space, another case, an empty line (Enter),
// end of input and a read error are all not ok, and so is an empty want. haveTTY
// is false when there is no terminal to ask on (or the banner cannot be written
// to it), so the caller can tell "the user cancelled" from "nobody was asked";
// the kube guard blocks in both cases (D-13, KUBE-07).
//
// banner ends with the question. It goes to /dev/tty, not stderr, so a
// 2>/dev/null redirect cannot hide what the user is confirming (D-26), and the
// answer is read from /dev/tty alone: stdin may be kubectl's input (apply -f -)
// and a pipe there can never answer. The line is read in the terminal's normal
// line mode, as Confirm does. Plan 18 adds the foreground and Ctrl-C hardening.
func TypedName(banner, want string) (ok, haveTTY bool) {
	tty, err := confirmTTY()
	if err != nil {
		return false, false
	}
	defer tty.Close()
	if _, err := io.WriteString(tty, banner); err != nil {
		return false, false
	}
	line, err := bufio.NewReaderSize(tty, confirmMaxLine).ReadSlice('\n')
	if err != nil {
		return false, true
	}
	got := strings.TrimRight(string(line), "\r\n")
	return want != "" && got == want, true
}
