package addonsdk

// OriginalName returns what the user types to run the real command cmd that the
// add-on wraps, bypassing the wrapper: the escape-hatch function the user's init
// defines (MW_COMMAND_NAMES key "<cmd>.original", for example rbt-ordinary), else
// "command <cmd>", which reaches the real command from any shell. The key is
// absent in side-by-side mode, when the hatch function was dropped, with an older
// core and when the add-on is started by hand, so the fallback keeps the message
// true in each case. Messages that tell the user how to run the original must use
// it, never a literal default.
func (c Context) OriginalName(cmd string) string {
	if n := c.names[cmd+".original"]; n != "" {
		return n
	}
	return "command " + cmd
}
