package repoaddon

import "my-workspace/internal/shellarg"

// ShellArg writes s as one word of a command the user is told to paste (doctor
// fixes, the repair lines of mv and relocate), valid in bash, zsh and fish alike.
// The quoter is shared with the rbt add-on: see internal/shellarg.
func ShellArg(s string) string { return shellarg.Quote(s) }
