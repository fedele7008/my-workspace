package rbtaddon

import (
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/spf13/pflag"

	"my-workspace/internal/backup"
	"my-workspace/internal/matcher"
	"my-workspace/pkg/addonsdk"
)

func init() {
	register(subcommand{
		names:   []string{"profile"},
		summary: "rbt profiles: add, ls, use, edit, rm; alone it shows the one in use",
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

// runProfile is `review profile <add|ls|use|edit|rm> ...` (and `rbt profile ...`);
// without a sub-verb it shows which profile applies and why.
func runProfile(a *App, args []string) int {
	name := a.name(a.cmdID())
	if len(args) == 0 {
		return a.showProfile()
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
	case "edit":
		return runProfileEdit(a, args[1:])
	case "rm":
		return runProfileRm(a, args[1:])
	}
	fmt.Fprintf(a.Stderr, "%s profile %s: unknown sub-verb; run '%s profile -h' for the list\n", name, matcher.Sanitize(args[0]), name)
	return 2
}

func printProfileOverview(w io.Writer, name string) {
	fmt.Fprintf(w, "usage: %s profile [add|ls|use|edit|rm] [args]\n\n", name)
	fmt.Fprintln(w, "sub-verbs:")
	fmt.Fprintf(w, "  %s profile                                  show the profile in use and why\n", name)
	fmt.Fprintf(w, "  %s profile add <name> [--server URL ...]    create a profile of rbt options\n", name)
	fmt.Fprintf(w, "  %s profile ls                               list the profiles\n", name)
	fmt.Fprintf(w, "  %s profile use <name>                       switch this terminal to a profile\n", name)
	fmt.Fprintf(w, "  %s profile use --auto                       this terminal follows links and the default again\n", name)
	fmt.Fprintf(w, "  %s profile use <name> --global              make a profile the default\n", name)
	fmt.Fprintf(w, "  %s profile use --auto --global              remove the default\n", name)
	fmt.Fprintf(w, "  %s profile edit <name> [--server URL ...]   change the options given\n", name)
	fmt.Fprintf(w, "  %s profile rm <name>                        remove a profile\n", name)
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

// bindProfileFlags binds the option flags `profile add` and `profile edit` share to o.
func bindProfileFlags(fs *pflag.FlagSet, o *addOptions) {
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
}

// addSpec is the one definition of `profile add`: its flag set bound to o and the
// text of its help and usage errors.
func addSpec(o *addOptions) addonsdk.CommandSpec {
	fs := pflag.NewFlagSet("profile add", pflag.ContinueOnError)
	fs.SetInterspersed(true)
	bindProfileFlags(fs, o)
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
	a.warnSecretExtras(p.Extra)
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

// missingHint adds the way to list the profiles to a "no such profile" error.
func (a *App) missingHint(err error) error {
	var m *missingProfile
	if errors.As(err, &m) {
		return &missingProfile{fmt.Sprintf("%s; see %s profile ls", m.msg, a.name(a.cmdID()))}
	}
	return err
}

// warnSecretExtras warns about every extra that looks like a secret, without
// echoing its value.
func (a *App) warnSecretExtras(extras []string) {
	for _, x := range extras {
		if secretLooking(x) {
			name, _, _ := strings.Cut(x, "=")
			fmt.Fprintf(a.Stderr, "warning: extra option %s looks like a secret; it is stored in rbt.yaml in plain text and printed by --dry-run\n", matcher.Sanitize(name))
		}
	}
}

// showProfile is `profile` with no sub-verb: which profile applies to a call made
// here, and why (D-11). A stale switch is exit 2 with the fix, as it is for rbt.
func (a *App) showProfile() int {
	sel, err := a.selectProfile(ownFlags{})
	if err != nil {
		fmt.Fprintf(a.Stderr, "%s profile: %v\n", a.name(a.cmdID()), err)
		return selectExit(err)
	}
	if sel.Profile == nil {
		fmt.Fprintln(a.Stdout, "none")
		return 0
	}
	fmt.Fprintf(a.Stdout, "%s (%s)\n", sel.Profile.Name, sel.Why)
	return 0
}

// runProfileUse is `profile use`: NAME switches this terminal (an export directive
// the core renders for the user's shell; nothing is written), --auto unsets that
// switch, NAME --global makes the profile the default for every terminal, and
// --auto --global removes the default.
func runProfileUse(a *App, args []string) int {
	var global, auto bool
	fs := pflag.NewFlagSet("profile use", pflag.ContinueOnError)
	fs.BoolVar(&global, "global", false, "change the default for every terminal, not just this one")
	fs.BoolVar(&auto, "auto", false, "follow links and the default again (with --global: remove the default)")
	spec := addonsdk.CommandSpec{
		Sub:     "profile use",
		Summary: "switch this terminal to a profile, or make one the default with --global",
		Usage:   "profile use <name> [--global] | profile use --auto [--global]",
		Examples: []string{
			"profile use work",
			"profile use --auto",
			"profile use work --global",
		},
		Flags:   fs,
		MinArgs: 0,
		MaxArgs: 1,
	}
	rest, code, done := spec.Parse(a.Ctx, a.cmdID(), args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	review := a.name("review")
	switch {
	case auto && len(rest) > 0:
		return spec.UsageError(a.Stderr, a.Ctx, a.cmdID(), errors.New("--auto takes no profile name"))
	case auto && global:
		if err := a.profileStore().ClearDefault(); err != nil {
			return a.profileFailure("use", err)
		}
		fmt.Fprintln(a.Stderr, "no default rbt profile")
		return 0
	case auto:
		if err := a.Ctx.Unset(envTerminal); err != nil {
			fmt.Fprintf(a.Stderr, "%s profile use: %v\n", a.name(a.cmdID()), err)
			return 1
		}
		if a.Ctx.Directives == "" {
			return 1
		}
		fmt.Fprintln(a.Stderr, "this terminal follows links and the default again")
		return 0
	case len(rest) == 0:
		return spec.UsageError(a.Stderr, a.Ctx, a.cmdID(), errors.New("give a profile name or --auto"))
	case global:
		if err := a.profileStore().SetDefault(rest[0]); err != nil {
			return a.profileFailure("use", a.missingHint(err))
		}
		fmt.Fprintf(a.Stderr, "rbt profile %s is now the default\n", rest[0])
		if cur := a.Getenv(envTerminal); cur != "" && cur != rest[0] {
			fmt.Fprintf(a.Stderr, "this terminal still uses rbt profile %s (%s profile use --auto)\n", matcher.Sanitize(cur), review)
		}
		return 0
	}
	file, warns, err := a.profileStore().Load()
	for _, w := range warns {
		fmt.Fprintf(a.Stderr, "%s profile use: %s\n", a.name(a.cmdID()), matcher.Sanitize(w))
	}
	if err != nil {
		return a.profileFailure("use", err)
	}
	if _, ok := file.find(rest[0]); !ok {
		return a.profileFailure("use", a.missingHint(&missingProfile{fmt.Sprintf("rbt profile %s does not exist", matcher.Sanitize(rest[0]))}))
	}
	if err := a.Ctx.Export(envTerminal, rest[0]); err != nil {
		fmt.Fprintf(a.Stderr, "%s profile use: %v\n", a.name(a.cmdID()), err)
		return 1
	}
	if a.Ctx.Directives == "" {
		return 1
	}
	fmt.Fprintf(a.Stderr, "this terminal now uses rbt profile %s\n", rest[0])
	return 0
}

// editSpec is the one definition of `profile edit`: the add flags plus --no-extra.
func editSpec(o *addOptions, noExtra *bool) addonsdk.CommandSpec {
	fs := pflag.NewFlagSet("profile edit", pflag.ContinueOnError)
	fs.SetInterspersed(true)
	bindProfileFlags(fs, o)
	fs.StringArrayVar(&o.extra, "extra", nil, "replace the other rbt options with these, as --option=value; repeat for more")
	fs.BoolVar(noExtra, "no-extra", false, "remove every other rbt option")
	return addonsdk.CommandSpec{
		Sub:     "profile edit",
		Summary: "change the options given and leave the others (an empty value clears an option)",
		Usage:   "profile edit <name> [--server URL] [--repository NAME] [--target-groups G] [--publish=false] [--extra --option=value ... | --no-extra]",
		Examples: []string{
			"profile edit work --server https://rb2.example.com",
			"profile edit work --publish=false --no-extra",
			`profile edit work --target-groups ""`,
		},
		Flags:   fs,
		MinArgs: 1,
		MaxArgs: 1,
	}
}

// runProfileEdit is `profile edit <name> [flags]`: only the flags given change
// (pflag's Changed, so an untouched field is never rewritten), through the same
// validation as add. Without a flag on a terminal the form opens (a later plan);
// without a terminal it is a usage error.
func runProfileEdit(a *App, args []string) int {
	var o addOptions
	var noExtra bool
	spec := editSpec(&o, &noExtra)
	rest, code, done := spec.Parse(a.Ctx, a.cmdID(), args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	fs := spec.Flags
	if fs.NFlag() == 0 {
		return spec.UsageError(a.Stderr, a.Ctx, a.cmdID(), errors.New("edit needs at least one field flag; on a terminal it opens the form"))
	}
	if fs.Changed("extra") && noExtra {
		return spec.UsageError(a.Stderr, a.Ctx, a.cmdID(), errors.New("--extra and --no-extra cannot be combined"))
	}
	given := o.profile("")
	changed := false
	p, err := a.profileStore().Update(rest[0], func(p *Profile) error {
		before := *p
		for _, f := range profileFields {
			if !fs.Changed(strings.TrimPrefix(f.flag, "--")) {
				continue
			}
			if f.boolean {
				*p.boolField(f.key) = *given.boolField(f.key)
			} else {
				*p.strField(f.key) = *given.strField(f.key)
			}
		}
		switch {
		case noExtra:
			p.Extra = nil
		case fs.Changed("extra"):
			p.Extra = o.extra
		}
		changed = !sameProfile(before, *p)
		return nil
	})
	if err != nil {
		return a.profileFailure("edit", a.missingHint(err))
	}
	if !changed {
		fmt.Fprintf(a.Stderr, "rbt profile %s is already as given\n", p.Name)
		return 0
	}
	fmt.Fprintf(a.Stderr, "updated rbt profile %s\n", p.Name)
	if fs.Changed("extra") {
		a.warnSecretExtras(p.Extra)
	}
	return 0
}

// sameProfile reports whether two profiles hold the same options (an empty extras
// list and none are the same).
func sameProfile(x, y Profile) bool {
	xe, ye := x.Extra, y.Extra
	x.Extra, y.Extra = nil, nil
	return slices.Equal(xe, ye) && reflect.DeepEqual(x, y)
}

// runProfileRm is `profile rm <name>`: it removes the profile, and clears the
// default when it was the default (it says so). While links name the profile it
// refuses and lists them (D-18); --force first copies rbt.yaml into the backups
// folder and says where, then removes the profile, its links and the default in
// one edit. A profile no link names is removed the same way with or without
// --force, and needs no backup.
func runProfileRm(a *App, args []string) int {
	var force bool
	fs := pflag.NewFlagSet("profile rm", pflag.ContinueOnError)
	fs.BoolVar(&force, "force", false, "also remove the links that name the profile (rbt.yaml is backed up first)")
	spec := addonsdk.CommandSpec{
		Sub:      "profile rm",
		Summary:  "remove a profile; if it was the default there is no default afterwards",
		Usage:    "profile rm <name> [--force]",
		Examples: []string{"profile rm work", "profile rm work --force"},
		Flags:    fs,
		MinArgs:  1,
		MaxArgs:  1,
	}
	rest, code, done := spec.Parse(a.Ctx, a.cmdID(), args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	name := rest[0]
	store := a.profileStore()
	file, warns, err := store.Load()
	for _, w := range warns {
		fmt.Fprintf(a.Stderr, "%s profile rm: %s\n", a.name(a.cmdID()), matcher.Sanitize(w))
	}
	if err != nil {
		return a.profileFailure("rm", err)
	}
	if _, ok := file.find(name); !ok {
		return a.profileFailure("rm", a.missingHint(&missingProfile{fmt.Sprintf("rbt profile %s does not exist", matcher.Sanitize(name))}))
	}
	var links []Link
	for _, l := range file.Links {
		if l.Profile == name {
			links = append(links, l)
		}
	}
	if len(links) > 0 {
		return a.removeLinked(store, name, links, force)
	}
	if _, err := store.Remove(name); err != nil {
		return a.profileFailure("rm", a.missingHint(err))
	}
	fmt.Fprintf(a.Stderr, "removed rbt profile %s\n", name)
	if file.Default == name {
		if err := store.ClearDefault(); err != nil {
			return a.profileFailure("rm", err)
		}
		fmt.Fprintf(a.Stderr, "rbt profile %s was the default; there is no default now\n", name)
	}
	a.warnStaleTerminal(name)
	return 0
}

// warnStaleTerminal tells the user when this terminal's switch names a profile
// that was just removed.
func (a *App) warnStaleTerminal(name string) {
	if a.Getenv(envTerminal) == name {
		fmt.Fprintf(a.Stderr, "this terminal still uses rbt profile %s; run %s profile use --auto\n", matcher.Sanitize(name), a.name("review"))
	}
}

// removeLinked is `profile rm` for a profile some links name: without --force it
// lists them and changes nothing (exit 1); with it the old rbt.yaml is copied into
// <state>/backups/<UTC stamp>/rbt/ before the profile, its links and the default go.
func (a *App) removeLinked(store *ProfileStore, name string, links []Link, force bool) int {
	keys := make([]string, len(links))
	for i, l := range links {
		keys[i] = l.Repo
	}
	review := a.name(a.cmdID())
	if !force {
		fmt.Fprintf(a.Stderr, "%s profile rm: rbt profile %s is linked from: %s; unlink them or pass --force\n",
			review, matcher.Sanitize(name), matcher.Sanitize(strings.Join(keys, ", ")))
		return 1
	}
	if a.StateDir == "" {
		fmt.Fprintf(a.Stderr, "%s profile rm: no state directory to keep a backup in (MW_STATE_DIR is unset); nothing was changed\n", review)
		return 1
	}
	sess := backup.New(a.StateDir, time.Now())
	if _, err := sess.Save(a.Ctx.AddonConfig, "rbt/rbt.yaml"); err != nil {
		fmt.Fprintf(a.Stderr, "%s profile rm: %s; nothing was changed\n", review, matcher.Sanitize(err.Error()))
		return 1
	}
	fmt.Fprintf(a.Stderr, "backed up rbt.yaml to %s\n", sess.AddonDir("rbt"))
	removed, wasDefault, err := store.RemoveWithLinks(name)
	if err != nil {
		return a.profileFailure("rm", a.missingHint(err))
	}
	fmt.Fprintf(a.Stderr, "removed rbt profile %s\n", name)
	noun := "links"
	if len(removed) == 1 {
		noun = "link"
	}
	fmt.Fprintf(a.Stderr, "removed %d %s: %s\n", len(removed), noun, matcher.Sanitize(strings.Join(keys, ", ")))
	if wasDefault {
		fmt.Fprintf(a.Stderr, "rbt profile %s was the default; there is no default now\n", name)
	}
	a.warnStaleTerminal(name)
	return 0
}
