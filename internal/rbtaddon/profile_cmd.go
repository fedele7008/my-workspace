package rbtaddon

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/pflag"

	"my-workspace/internal/matcher"
	"my-workspace/pkg/addonsdk"
)

func init() {
	register(subcommand{
		names:   []string{"profile"},
		summary: "rbt profiles: add, ls, use",
		run:     runProfile,
	})
}

// cmdID is the command id this call runs under: review, or rbt when the verb is
// mirrored under the wrapper. A call without one (a unit test) speaks as review.
func (a *App) cmdID() string {
	if a.Ctx.CommandID != "" {
		return a.Ctx.CommandID
	}
	return "review"
}

// profileFailure reports a failed profile store call under the user's command
// name and returns the exit code: 2 for what the user asked (a refused value, a
// name that exists or does not), 1 for a file that cannot be read or written.
func (a *App) profileFailure(sub string, err error) int {
	fmt.Fprintf(a.Stderr, "%s profile %s: %s\n", a.name(a.cmdID()), sub, matcher.Sanitize(err.Error()))
	var r *refusal
	if errors.As(err, &r) || errors.Is(err, errNoSuchProfile) {
		return 2
	}
	return 1
}

// runProfile is `review profile <add|ls|use> ...` (and `rbt profile ...`).
func runProfile(a *App, args []string) int {
	name := a.name(a.cmdID())
	if len(args) == 0 {
		printProfileOverview(a.Stderr, name)
		return 2
	}
	switch args[0] {
	case "-h", "--help", "help":
		printProfileOverview(a.Stdout, name)
		return 0
	case "add":
		return runProfileAdd(a, args[1:])
	case "ls":
		return runProfileLs(a, args[1:])
	case "use":
		return runProfileUse(a, args[1:])
	}
	fmt.Fprintf(a.Stderr, "%s profile %s: unknown sub-verb; run '%s profile -h' for the list\n", name, matcher.Sanitize(args[0]), name)
	return 2
}

func printProfileOverview(w io.Writer, name string) {
	fmt.Fprintf(w, "usage: %s profile <add|ls|use> [args]\n\n", name)
	fmt.Fprintln(w, "sub-verbs:")
	fmt.Fprintf(w, "  %s profile add <name> [--server URL ...]   create a profile of rbt options\n", name)
	fmt.Fprintf(w, "  %s profile ls                              list the profiles\n", name)
	fmt.Fprintf(w, "  %s profile use <name> --global             make a profile the default\n", name)
}

// addOptions holds the values of `profile add`'s flags.
type addOptions struct {
	server, repository, repositoryType, repositoryURL string
	targetGroups, targetPeople, submitAs, branch      string
	trackingBranch, parent                            string
	markdown, publish, open, disableProxy             bool
	extra                                             []string
}

// profile is the Profile the flags describe, named name.
func (o *addOptions) profile(name string) Profile {
	return Profile{
		Name: name, Server: o.server, Repository: o.repository, RepositoryType: o.repositoryType,
		RepositoryURL: o.repositoryURL, TargetGroups: o.targetGroups, TargetPeople: o.targetPeople,
		SubmitAs: o.submitAs, Branch: o.branch, TrackingBranch: o.trackingBranch, Parent: o.parent,
		Markdown: o.markdown, Publish: o.publish, Open: o.open, DisableProxy: o.disableProxy,
		Extra: o.extra,
	}
}

// addSpec is the one definition of `profile add`: its flag set bound to o and the
// text of its help and usage errors.
func addSpec(o *addOptions) addonsdk.CommandSpec {
	fs := pflag.NewFlagSet("profile add", pflag.ContinueOnError)
	fs.SetInterspersed(true)
	fs.StringVar(&o.server, "server", "", "Review Board server URL")
	fs.StringVar(&o.repository, "repository", "", "repository name on the server")
	fs.StringVar(&o.repositoryType, "repository-type", "", "repository type")
	fs.StringVar(&o.repositoryURL, "repository-url", "", "repository URL")
	fs.StringVar(&o.targetGroups, "target-groups", "", "default review groups (post only)")
	fs.StringVar(&o.targetPeople, "target-people", "", "default reviewers (post only)")
	fs.StringVar(&o.submitAs, "submit-as", "", "user to submit as (post only)")
	fs.StringVar(&o.branch, "branch", "", "branch name shown on the review (post only)")
	fs.StringVar(&o.trackingBranch, "tracking-branch", "", "tracking branch (post and diff)")
	fs.StringVar(&o.parent, "parent", "", "parent branch or revision (post and diff)")
	fs.BoolVar(&o.markdown, "markdown", false, "post text as Markdown (post only)")
	fs.BoolVar(&o.publish, "publish", false, "publish on every post")
	fs.BoolVar(&o.open, "open", false, "open the review in a browser on every post")
	fs.BoolVar(&o.disableProxy, "disable-proxy", false, "do not use a proxy")
	fs.StringArrayVar(&o.extra, "extra", nil, "another rbt option as --option=value; repeat for more")
	return addonsdk.CommandSpec{
		Sub:     "profile add",
		Summary: "create a profile: rbt options added to every rbt call that accepts them",
		Usage:   "profile add <name> [--server URL] [--repository NAME] [--target-groups G] [--target-people P] [--publish] [--extra --option=value ...]",
		Examples: []string{
			"profile add work --server https://rb.example.com --repository core --target-groups core",
			"profile add draft --server https://rb.example.com --extra --depends-on=12",
		},
		Flags:   fs,
		MinArgs: 1,
		MaxArgs: 1,
	}
}

// runProfileAdd is `profile add <name> [flags]`: a profile with the flags' options
// (none is allowed: it injects nothing until it is edited).
func runProfileAdd(a *App, args []string) int {
	var o addOptions
	spec := addSpec(&o)
	rest, code, done := spec.Parse(a.Ctx, a.cmdID(), args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	p := o.profile(rest[0])
	if err := a.profileStore().Add(p); err != nil {
		return a.profileFailure("add", err)
	}
	fmt.Fprintf(a.Stderr, "added rbt profile %s\n", p.Name)
	if !p.hasOptions() {
		fmt.Fprintf(a.Stderr, "rbt profile %s injects nothing yet\n", p.Name)
	}
	for _, x := range p.Extra {
		if secretLooking(x) {
			name, _, _ := strings.Cut(x, "=")
			fmt.Fprintf(a.Stderr, "warning: extra option %s looks like a secret; it is stored in rbt.yaml in plain text and printed by --dry-run\n", matcher.Sanitize(name))
		}
	}
	return 0
}

// runProfileLs is `profile ls`: one line per profile in file order.
func runProfileLs(a *App, args []string) int {
	spec := addonsdk.CommandSpec{
		Sub:     "profile ls",
		Summary: "list the profiles, in the order of rbt.yaml",
		Usage:   "profile ls",
		Flags:   pflag.NewFlagSet("profile ls", pflag.ContinueOnError),
		MaxArgs: 0,
	}
	if _, code, done := spec.Parse(a.Ctx, a.cmdID(), args, a.Stdout, a.Stderr); done {
		return code
	}
	file, warns, err := a.profileStore().Load()
	for _, w := range warns {
		fmt.Fprintf(a.Stderr, "%s profile ls: %s\n", a.name(a.cmdID()), matcher.Sanitize(w))
	}
	if err != nil {
		return a.profileFailure("ls", err)
	}
	if len(file.Profiles) == 0 {
		fmt.Fprintln(a.Stdout, "no rbt profiles")
		return 0
	}
	width := 0
	for _, p := range file.Profiles {
		width = max(width, len(p.Name))
	}
	for _, p := range file.Profiles {
		server := p.Server
		if server == "" {
			server = "-"
		}
		line := fmt.Sprintf("%-*s  %s", width, p.Name, matcher.Sanitize(server))
		if p.Name == file.Default {
			line += "  (default)"
		}
		fmt.Fprintln(a.Stdout, line)
	}
	return 0
}

// runProfileUse is `profile use <name> --global`: it makes the profile the default
// for every terminal. The per-terminal switch is a later plan's.
func runProfileUse(a *App, args []string) int {
	var global bool
	fs := pflag.NewFlagSet("profile use", pflag.ContinueOnError)
	fs.BoolVar(&global, "global", false, "make the profile the default for every terminal")
	spec := addonsdk.CommandSpec{
		Sub:      "profile use",
		Summary:  "make a profile the default",
		Usage:    "profile use <name> --global",
		Examples: []string{"profile use work --global"},
		Flags:    fs,
		MinArgs:  1,
		MaxArgs:  1,
	}
	rest, code, done := spec.Parse(a.Ctx, a.cmdID(), args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	if !global {
		return spec.UsageError(a.Stderr, a.Ctx, a.cmdID(), errors.New("--global is required for now"))
	}
	if err := a.profileStore().SetDefault(rest[0]); err != nil {
		var m *missingProfile
		if errors.As(err, &m) {
			err = &missingProfile{fmt.Sprintf("%s; see %s profile ls", m.msg, a.name(a.cmdID()))}
		}
		return a.profileFailure("use", err)
	}
	fmt.Fprintf(a.Stderr, "rbt profile %s is now the default\n", rest[0])
	return 0
}
