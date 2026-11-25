// Package shellarg writes a string as one word of a command the user is told to
// paste, valid in bash, zsh and fish 3.1 alike.
package shellarg

// unprintableArg is the placeholder for a value the terminal text is cleaned of.
const unprintableArg = "<name with unprintable characters>"

// Quote writes s as one shell word.
func Quote(s string) string { return "" }
