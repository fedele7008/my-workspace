package picker

import "os"

// pendingReader wraps the terminal the picker reads keys from. While the
// terminal is cooked (before the picker's own raw switch) an Enter the user
// typed ahead is queued as CR, or as LF when the line discipline has ICRNL off
// or the shell had already translated it (zsh keeps ICRNL on at the prompt and
// the queued byte can be LF). Once the terminal is raw an LF is Ctrl-J (D-14:
// the picker moves the cursor down). pendingReader tells the two apart by
// count: left is the number of bytes that were already queued when raw mode
// began, and only an LF among those is rewritten to CR, so it reaches the model
// as "enter". Every later byte passes through untouched.
//
// It keeps Fd, Name and Write so Bubble Tea still recognises a terminal (raw
// switch, epoll cancel reader). Close does nothing: internal/cli/pick.go opened
// the tty and owns the single close.
type pendingReader struct {
	f    *os.File
	left int
}

// Read implements io.Reader.
func (r *pendingReader) Read(p []byte) (int, error) {
	n, err := r.f.Read(p)
	for i := 0; i < n && r.left > 0; i++ {
		if p[i] == '\n' {
			p[i] = '\r'
		}
		r.left--
	}
	return n, err
}

// Write implements io.Writer.
func (r *pendingReader) Write(p []byte) (int, error) { return r.f.Write(p) }

// Close does nothing; the caller that opened the terminal closes it.
func (r *pendingReader) Close() error { return nil }

// Fd returns the wrapped terminal's descriptor.
func (r *pendingReader) Fd() uintptr { return r.f.Fd() }

// Name returns the wrapped terminal's name.
func (r *pendingReader) Name() string { return r.f.Name() }

// rawPending switches tty to raw mode and reports how many input bytes were
// already queued at that moment. restore puts the terminal back in the mode it
// had before, and may be called more than once. The default does nothing and
// reports 0 (every LF is then Ctrl-J); typeahead_linux.go replaces it.
var rawPending = func(tty *os.File) (restore func(), pending int, err error) {
	return func() {}, 0, nil
}
