package rbtaddon

import (
	"io"

	"github.com/spf13/pflag"

	"my-workspace/pkg/addonsdk"
)

// wrapperHelp is `rbt -h`: real rbt's own help, then what the wrapper adds.
func (a *App) wrapperHelp(arg string) int { return 1 }

// reviewOverview is `review -h`: the verbs under the user's name.
func (a *App) reviewOverview(w io.Writer) {}

// groupSpec is the CommandSpec of a verb group (profile, alias, bug).
func groupSpec(group string) addonsdk.CommandSpec {
	return addonsdk.CommandSpec{Flags: pflag.NewFlagSet(group, pflag.ContinueOnError)}
}
