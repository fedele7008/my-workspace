// Command release is the local release tool. Each subcommand lives in its own
// file and registers itself from init(), so adding one never edits this file:
//
//	go run ./tools/release <subcommand> [flags]
package main

import (
	"fmt"
	"os"
	"sort"
)

// subcommands maps a subcommand name to its entry point; run returns the exit
// status.
var subcommands = map[string]func(args []string) int{}

// register adds a subcommand. Call it from init().
func register(name string, run func(args []string) int) {
	if _, dup := subcommands[name]; dup {
		panic("release: subcommand registered twice: " + name)
	}
	subcommands[name] = run
}

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	run, ok := subcommands[os.Args[1]]
	if !ok {
		fmt.Fprintf(os.Stderr, "release: unknown subcommand %q\n", os.Args[1])
		usage()
		os.Exit(2)
	}
	os.Exit(run(os.Args[2:]))
}

func usage() {
	names := make([]string, 0, len(subcommands))
	for n := range subcommands {
		names = append(names, n)
	}
	sort.Strings(names)
	fmt.Fprintln(os.Stderr, "usage: go run ./tools/release <subcommand> [flags]")
	fmt.Fprintln(os.Stderr, "subcommands:")
	for _, n := range names {
		fmt.Fprintf(os.Stderr, "  %s\n", n)
	}
}
