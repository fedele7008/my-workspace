package ttyio

import (
	"bufio"
	"io"
	"os"
	"strings"
)

// confirmTTY opens the controlling terminal for reading and writing. A failure of
// any kind means there is no terminal to ask on. Tests replace it.
var confirmTTY = func() (io.ReadWriteCloser, error) {
	return os.OpenFile("/dev/tty", os.O_RDWR, 0)
}

// confirmMaxLine caps how much of one answer is read.
const confirmMaxLine = 4 << 10

// Confirm writes prompt on the controlling terminal and reads one line from it.
// yes is true for y or yes in any case, and false for anything else, for end of
// input and for a read error: the answer to a question that changes the user's
// files is no unless the user said yes. haveTTY is false when there is no
// terminal to ask on, so the caller can tell "the user said no" from "nobody was
// asked".
//
// The line is read in the terminal's normal line mode: no raw mode and no event
// loop, so Ctrl-C ends the process as it always does and the terminal is never
// left in a changed state. The question goes to /dev/tty, never to stdout or
// stdin: a pipeline may own both.
func Confirm(prompt string) (yes, haveTTY bool) {
	tty, err := confirmTTY()
	if err != nil {
		return false, false
	}
	defer tty.Close()
	if _, err := io.WriteString(tty, prompt); err != nil {
		return false, false
	}
	line, err := bufio.NewReaderSize(tty, confirmMaxLine).ReadSlice('\n')
	if err != nil {
		return false, true
	}
	switch strings.ToLower(strings.TrimSpace(string(line))) {
	case "y", "yes":
		return true, true
	}
	return false, true
}
