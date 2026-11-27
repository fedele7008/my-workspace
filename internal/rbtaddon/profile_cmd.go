package rbtaddon

import (
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/spf13/pflag"

	"my-workspace/internal/backup"
	"my-workspace/internal/formrun"
	"my-workspace/internal/matcher"
	"my-workspace/internal/table"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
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
	return a.groupUsage("profile", args[0])
}

func printProfileOverview(w io.Writer, name string) {
	fmt.Fprintf(w, "usage: %s profile [add|ls|use|edit|rm] [args]\n\n", name)
	fmt.Fprintln(w, "sub-verbs:")
	fmt.Fprintf(w, "  %s profile                                  show the profile in use and why\n", name)
	fmt.Fprintf(w, "  %s profile add <name> [--server URL ...]    create a profile of rbt options\n", name)
	fmt.Fprintf(w, "  %s profile ls                               list the profiles\n", name)
	fmt.Fprintf(w, "  %s profile use [<name>]                     switch this terminal to a profile\n", name)
	fmt.Fprintf(w, "  %s profile use --auto                       this terminal follows links and the default again\n", name)
	fmt.Fprintf(w, "  %s profile use [<name>] --global            make a profile the default\n", name)
	fmt.Fprintf(w, "  %s profile use --auto --global              remove the default\n", name)
	fmt.Fprintf(w, "  %s profile edit [<name>] [--server URL ...] change the options given\n", name)
	fmt.Fprintf(w, "  %s profile rm [<name>]                      remove a profile\n", name)
	fmt.Fprintln(w, "\nwithout a name, or with one that matches no profile, use, edit and rm let you\npick it from the profiles")
}

// addOptions holds the values of `profile add`'s flags.
type addOptions struct {
	server, repository, repositoryType, repositoryURL string
	targetGroups, targetPeople, submitAs, branch      string
	trackingBranch, parent                            string
	bugFromBranch, bugURL                             string
	bugDetect, apiToken                               string
	markdown, publish, open, disableProxy             bool
	extra                                             []string
	// bugPatterns are the --bug-pattern values as typed: `REGEX` or `REGEX =>
	// TEMPLATE` (patterns parses them).
	bugPatterns []string
}

// patterns reads the --bug-pattern values with the form's one-line rule
// (parsePatternLine: split on the last ` => `). An entry that has no regex is
// refused naming it, from 1; whether each compiles is checked on save
// (checkBugFields), with the same numbering.
func (o *addOptions) patterns() ([]BugPattern, error) {
	var ps []BugPattern
	for i, v := range o.bugPatterns {
		bp, err := parsePatternLine(v)
		if err != nil {
			return nil, refuse("bug pattern %d: %v", i+1, err)
		}
		ps = append(ps, bp)
	}
	return ps, nil
}

// token is the --api-token value as it is stored: "" for none, `-` included
// (`-` clears the token on edit, D-29).
func (o *addOptions) token() string {
	if t := strings.TrimSpace(o.apiToken); t != "-" {
		return t
	}
	return ""
}

// profile is the Profile the flags describe, named name.
func (o *addOptions) profile(name string) Profile {
	return Profile{
		Name: name, Server: o.server, Repository: o.repository, RepositoryType: o.repositoryType,
		RepositoryURL: o.repositoryURL, TargetGroups: o.targetGroups, TargetPeople: o.targetPeople,
		SubmitAs: o.submitAs, Branch: o.branch, TrackingBranch: o.trackingBranch, Parent: o.parent,
		Markdown: o.markdown, Publish: o.publish, Open: o.open, DisableProxy: o.disableProxy,
		BugFromBranch: o.bugFromBranch, BugURL: o.bugURL, BugDetect: o.bugDetect,
		APIToken: o.token(),
		Extra:    o.extra,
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
	// The two bug fields belong to the wrapper: they are never given to rbt.
	fs.StringVar(&o.bugFromBranch, "bug-from-branch", "", "regular expression that finds the bug ID in the branch name on a new post, for example '[A-Z]+-[0-9]+' (wrapper only)")
	fs.StringVar(&o.bugURL, "bug-url", "", "link to a bug in your tracker, with {id} where the ID goes, for example https://jira.example/browse/{id} (wrapper only)")
	fs.StringArrayVar(&o.bugPatterns, "bug-pattern", nil, "a pattern that finds bug IDs in the branch name and commit messages on a new post: a regular expression whose first group is the ID, "+
		"or 'REGEX => TEMPLATE' with {1}, {2}... for its groups, for example '[Bb]ug[ _-]?([0-9]+)' or '(JIRA)-?([0-9]+) => {1}-{2}'; repeat for more (wrapper only; supersedes --bug-from-branch)")
	fs.StringVar(&o.bugDetect, "bug-detect", "", "on or off: look for bug IDs on a new post (unset means on; wrapper only)")
	fs.StringVar(&o.apiToken, "api-token", "", "Review Board API token, sent only if the installed rbt accepts --api-token and shown only as ****; "+
		"a value here is visible to other processes while the command runs, so prefer the hidden field of the form (edit with no flag); - clears it on edit")
}

// noteTokenFlag says once, on stderr, that a token given with --api-token sits on
// this command's own command line, and where the hidden field is (D-29). The
// value is never printed.
func (a *App) noteTokenFlag(fs *pflag.FlagSet, o *addOptions, profile string) {
	if !fs.Changed("api-token") || o.token() == "" {
		return
	}
	fmt.Fprintf(a.Stderr, "note: a token given with --api-token is visible to other processes while the command runs; "+
		"to keep it off the command line, type it in the hidden field of: %s profile edit %s\n", a.name(a.cmdID()), profile)
}

// tokenPointerHint completes a refusal that ends with apiTokenPointer (an extra
// --api-token) with the command that sets the token: `<name> profile <verb>
// <profile> --api-token=...` (D-28). Any other error is returned as it is.
func (a *App) tokenPointerHint(err error, verb, profile string) error {
	var r *refusal
	if errors.As(err, &r) && strings.HasSuffix(r.msg, apiTokenPointer) {
		return refuse("%s: %s profile %s %s --api-token=...", r.msg, a.name(a.cmdID()), verb, profile)
	}
	return err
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
		Usage: "profile add <name> [--server URL] [--repository NAME] [--target-groups G] [--target-people P] [--publish] [--bug-url URL] " +
			"[--bug-pattern 'REGEX [=> TEMPLATE]' ...] [--bug-detect on|off] [--api-token=TOKEN] [--extra --option=value ...]",
		Examples: []string{
			"profile add work --server https://rb.example.com --repository core --target-groups core",
			"profile add draft --server https://rb.example.com --extra --depends-on=12",
			"profile add jira --server https://rb.example.com --bug-url https://jira.example/browse/{id} --bug-pattern '[A-Z]+-[0-9]+'",
			"profile add bugs --server https://rb.example.com --bug-pattern '[Bb]ug[ _-]?([0-9]+)' --bug-pattern '(JIRA)-?([0-9]+) => {1}-{2}'",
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
	if spec.Flags.NFlag() == 0 {
		// D-19: no field flag on a terminal opens the form; without one the profile
		// is created empty, as before.
		if tty, err := openTTY(); err == nil {
			defer tty.Close()
			return a.addByForm(tty, rest[0])
		}
	}
	p := o.profile(rest[0])
	ps, err := o.patterns()
	if err != nil {
		return a.profileFailure("add", err)
	}
	p.BugPatterns = ps
	a.noteTokenFlag(spec.Flags, &o, p.Name)
	if err := a.profileStore().Add(p); err != nil {
		return a.profileFailure("add", a.tokenPointerHint(err, "add", p.Name))
	}
	fmt.Fprintf(a.Stderr, "added rbt profile %s\n", p.Name)
	if !p.hasOptions() {
		fmt.Fprintf(a.Stderr, "rbt profile %s injects nothing yet\n", p.Name)
	}
	a.warnSecretExtras(p.Name, p.Extra)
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
	// The token column shows only whether a token is stored, as ****, and only when
	// some profile has one (D-28).
	withToken := slices.ContainsFunc(file.Profiles, func(p Profile) bool { return p.APIToken != "" })
	header := []string{"profile", "server", "default"}
	if withToken {
		header = append(header, "token")
	}
	rows := make([][]string, 0, len(file.Profiles))
	for _, p := range file.Profiles {
		server, def := p.Server, ""
		if server == "" {
			server = "-"
		}
		if p.Name == file.Default {
			def = "yes"
		}
		row := []string{p.Name, server, def}
		if withToken {
			row = append(row, maskToken(p.APIToken))
		}
		rows = append(rows, row)
	}
	table.WriteBare(a.Stdout, header, rows)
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

// profileCand is the picker candidate of one profile, in the cells profile ls
// shows: the name, the server (- when unset) and yes for the default.
func profileCand(p Profile, def string) candidate {
	server, isDef := p.Server, ""
	if server == "" {
		server = "-"
	}
	if p.Name == def {
		isDef = "yes"
	}
	id := "p:" + p.Name
	return candidate{ID: id, Key: p.Name, Row: protocol.PickItem{
		ID:     id,
		Cells:  cleanAll(p.Name, server, isDef),
		Search: cleanAll(p.Name, p.Server),
	}}
}

// profilePick is the picker over every profile of file, for verb (`profile rm`,
// `link`).
func (a *App) profilePick(verb string, file File) pickSpec {
	name := a.name(a.cmdID())
	cands := make([]candidate, 0, len(file.Profiles))
	for _, p := range file.Profiles {
		cands = append(cands, profileCand(p, file.Default))
	}
	return pickSpec{
		Verb:   verb,
		Title:  fmt.Sprintf("%s %s: which profile?", name, verb),
		Noun:   "rbt profile",
		Header: []string{"profile", "server", "default"},
		Cands:  cands,
		Empty:  fmt.Sprintf("no rbt profiles yet; see %s profile add", name),
	}
}

// profileExact finds the profile of exactly this name in file.
func profileExact(file File) func(string) (candidate, bool) {
	return func(s string) (candidate, bool) {
		if p, ok := file.find(s); ok {
			return profileCand(p, file.Default), true
		}
		return candidate{}, false
	}
}

// pickProfile loads rbt.yaml (its warnings said under verb, a `profile` sub-verb)
// and resolves typed, "" when no name was given, to a profile (D-04): an exact
// name at once, else the core picker over the profiles with typed as its query. ok false ends the verb
// with code (75 without a terminal, 130 cancelled, 1 nothing to pick from, the
// profileFailure code for a file that cannot be read).
func (a *App) pickProfile(verb, typed string) (file File, name string, picked bool, code int, ok bool) {
	file, warns, err := a.profileStore().Load()
	for _, w := range warns {
		fmt.Fprintf(a.Stderr, "%s %s: %s\n", a.name(a.cmdID()), verb, matcher.Sanitize(w))
	}
	if err != nil {
		return File{}, "", false, a.profileFailure(strings.TrimPrefix(verb, "profile "), err), false
	}
	c, picked, code, ok := a.resolveName(a.profilePick(verb, file), typed, profileExact(file))
	if !ok {
		return File{}, "", false, code, false
	}
	return file, c.Key, picked, 0, true
}

// warnSecretExtras warns about every extra of profile that looks like a secret,
// without echoing its value, and points to the api_token field (D-28).
func (a *App) warnSecretExtras(profile string, extras []string) {
	for _, x := range extras {
		if secretLooking(x) {
			name, _, _ := strings.Cut(x, "=")
			fmt.Fprintf(a.Stderr, "warning: extra option %s looks like a secret; it is stored in rbt.yaml in plain text and printed by --dry-run; %s: %s profile edit %s --api-token=...\n",
				matcher.Sanitize(name), apiTokenPointer, a.name(a.cmdID()), profile)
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

// useSpec is the one definition of `profile use`, its flags bound to global and
// auto.
func useSpec(global, auto *bool) addonsdk.CommandSpec {
	fs := pflag.NewFlagSet("profile use", pflag.ContinueOnError)
	fs.BoolVar(global, "global", false, "change the default for every terminal, not just this one")
	fs.BoolVar(auto, "auto", false, "follow links and the default again (with --global: remove the default)")
	return addonsdk.CommandSpec{
		Sub: "profile use",
		Summary: "switch this terminal to a profile, or make one the default with --global;\n" +
			"without a name, or with one that is not a profile, pick it",
		Usage: "profile use [<name>] [--global] | profile use --auto [--global]",
		Examples: []string{
			"profile use work",
			"profile use --auto",
			"profile use work --global",
		},
		Flags:   fs,
		MinArgs: 0,
		MaxArgs: 1,
	}
}

// runProfileUse is `profile use`: NAME switches this terminal (an export directive
// the core renders for the user's shell; nothing is written), --auto unsets that
// switch, NAME --global makes the profile the default for every terminal, and
// --auto --global removes the default. A missing NAME, or one that is not a
// profile, is picked (D-04).
func runProfileUse(a *App, args []string) int {
	var global, auto bool
	spec := useSpec(&global, &auto)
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
	}
	typed := ""
	if len(rest) == 1 {
		typed = rest[0]
	}
	_, name, _, code, ok := a.pickProfile("profile use", typed)
	if !ok {
		return code
	}
	if global {
		if err := a.profileStore().SetDefault(name); err != nil {
			return a.profileFailure("use", a.missingHint(err))
		}
		fmt.Fprintf(a.Stderr, "rbt profile %s is now the default\n", name)
		if cur := a.Getenv(envTerminal); cur != "" && cur != name {
			fmt.Fprintf(a.Stderr, "this terminal still uses rbt profile %s (%s profile use --auto)\n", matcher.Sanitize(cur), review)
		}
		return 0
	}
	if err := a.Ctx.Export(envTerminal, name); err != nil {
		fmt.Fprintf(a.Stderr, "%s profile use: %v\n", a.name(a.cmdID()), err)
		return 1
	}
	if a.Ctx.Directives == "" {
		return 1
	}
	fmt.Fprintf(a.Stderr, "this terminal now uses rbt profile %s\n", name)
	return 0
}

// editFlags are the flags only `profile edit` has.
type editFlags struct {
	noExtra, noBugPatterns bool
}

// editSpec is the one definition of `profile edit`: the add flags plus --no-extra
// and --no-bug-patterns.
func editSpec(o *addOptions, ef *editFlags) addonsdk.CommandSpec {
	fs := pflag.NewFlagSet("profile edit", pflag.ContinueOnError)
	fs.SetInterspersed(true)
	bindProfileFlags(fs, o)
	fs.StringArrayVar(&o.extra, "extra", nil, "replace the other rbt options with these, as --option=value; repeat for more")
	fs.BoolVar(&ef.noExtra, "no-extra", false, "remove every other rbt option")
	fs.BoolVar(&ef.noBugPatterns, "no-bug-patterns", false, "remove every bug pattern (and the old bug_from_branch): the built-in pattern applies again")
	return addonsdk.CommandSpec{
		Sub: "profile edit",
		Summary: "change the options given and leave the others (an empty value clears an option);\n" +
			"--bug-pattern replaces the bug patterns; without a name, or with one that is not a profile, pick it",
		Usage: "profile edit [<name>] [--server URL] [--repository NAME] [--target-groups G] [--publish=false] [--bug-url URL] " +
			"[--bug-pattern 'REGEX [=> TEMPLATE]' ... | --no-bug-patterns] [--bug-detect on|off] [--api-token=TOKEN|-] [--extra --option=value ... | --no-extra]",
		Examples: []string{
			"profile edit work --server https://rb2.example.com",
			"profile edit work --publish=false --no-extra",
			`profile edit work --target-groups ""`,
			"profile edit work --bug-pattern '[Bb]ug[ _-]?([0-9]+)' --bug-detect on",
			"profile edit work --api-token=-",
			"profile edit --server https://rb2.example.com",
		},
		Flags:   fs,
		MinArgs: 0,
		MaxArgs: 1,
	}
}

// runProfileEdit is `profile edit <name> [flags]`: only the flags given change
// (pflag's Changed, so an untouched field is never rewritten), through the same
// validation as add. Without a flag on a terminal the form opens (form.go);
// without a terminal it is a usage error. A missing name, or one that is not a
// profile, is picked first (D-04).
func runProfileEdit(a *App, args []string) int {
	var o addOptions
	var ef editFlags
	spec := editSpec(&o, &ef)
	rest, code, done := spec.Parse(a.Ctx, a.cmdID(), args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	fs := spec.Flags
	typed := ""
	if len(rest) == 1 {
		typed = rest[0]
	}
	if fs.NFlag() == 0 {
		// D-19: no field flag on a terminal opens the form, prefilled, after the
		// profile is picked (D-04).
		tty, err := openTTY()
		if err != nil {
			return spec.UsageError(a.Stderr, a.Ctx, a.cmdID(), errors.New("edit needs at least one field flag; on a terminal it opens the form"))
		}
		defer tty.Close()
		file, name, _, code, ok := a.pickProfile("profile edit", typed)
		if !ok {
			return code
		}
		return a.editByForm(tty, file, name)
	}
	if fs.Changed("extra") && ef.noExtra {
		return spec.UsageError(a.Stderr, a.Ctx, a.cmdID(), errors.New("--extra and --no-extra cannot be combined"))
	}
	if fs.Changed("bug-pattern") && ef.noBugPatterns {
		return spec.UsageError(a.Stderr, a.Ctx, a.cmdID(), errors.New("--bug-pattern and --no-bug-patterns cannot be combined"))
	}
	ps, err := o.patterns()
	if err != nil {
		return a.profileFailure("edit", err)
	}
	_, name, _, code, ok := a.pickProfile("profile edit", typed)
	if !ok {
		return code
	}
	a.noteTokenFlag(fs, &o, name)
	given := o.profile("")
	changed := false
	p, err := a.profileStore().Update(name, func(p *Profile) error {
		before := *p
		for _, f := range profileFields {
			// api_token is set below: `-` clears it.
			if f.key == "api_token" || !fs.Changed(strings.TrimPrefix(f.flag, "--")) {
				continue
			}
			if f.boolean {
				*p.boolField(f.key) = *given.boolField(f.key)
			} else {
				*p.strField(f.key) = *given.strField(f.key)
			}
		}
		if fs.Changed("api-token") {
			p.APIToken = o.token()
		}
		switch {
		case ef.noBugPatterns:
			p.BugPatterns, p.BugFromBranch = nil, ""
		case fs.Changed("bug-pattern"):
			// Like the form, saving patterns moves the profile off the old
			// bug_from_branch (D-22), unless this call sets that too.
			p.BugPatterns = ps
			if !fs.Changed("bug-from-branch") {
				p.BugFromBranch = ""
			}
		}
		switch {
		case ef.noExtra:
			p.Extra = nil
		case fs.Changed("extra"):
			p.Extra = o.extra
		}
		changed = !sameProfile(before, *p)
		return nil
	})
	if err != nil {
		return a.profileFailure("edit", a.tokenPointerHint(a.missingHint(err), "edit", name))
	}
	if !changed {
		fmt.Fprintf(a.Stderr, "rbt profile %s is already as given\n", p.Name)
		return 0
	}
	fmt.Fprintf(a.Stderr, "updated rbt profile %s\n", p.Name)
	if fs.Changed("extra") {
		a.warnSecretExtras(p.Name, p.Extra)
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

// profileRmSpec is the one definition of `profile rm`, its flag bound to force.
func profileRmSpec(force *bool) addonsdk.CommandSpec {
	fs := pflag.NewFlagSet("profile rm", pflag.ContinueOnError)
	fs.BoolVar(force, "force", false, "also remove the links that name the profile (rbt.yaml is backed up first)")
	return addonsdk.CommandSpec{
		Sub: "profile rm",
		Summary: "remove a profile; if it was the default there is no default afterwards;\n" +
			"pick it when the name is missing or not a profile; asks first on a terminal",
		Usage:    "profile rm [<name>] [--force]",
		Examples: []string{"profile rm work", "profile rm work --force", "profile rm"},
		Flags:    fs,
		MinArgs:  0,
		MaxArgs:  1,
	}
}

// runProfileRm is `profile rm <name>`: it removes the profile, and clears the
// default when it was the default (it says so). While links name the profile it
// refuses and lists them (D-18); --force first copies rbt.yaml into the backups
// folder and says where, then removes the profile, its links and the default in
// one edit. A profile no link names is removed the same way with or without
// --force, and needs no backup. A missing name, or one that is not a profile, is
// picked; on a terminal it asks y/N first (D-04, D-08).
func runProfileRm(a *App, args []string) int {
	var force bool
	spec := profileRmSpec(&force)
	rest, code, done := spec.Parse(a.Ctx, a.cmdID(), args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	typed := ""
	if len(rest) == 1 {
		typed = rest[0]
	}
	file, name, picked, code, ok := a.pickProfile("profile rm", typed)
	if !ok {
		return code
	}
	// D-08: ask on a terminal, typed or picked, before the link rule below (a
	// linked profile still needs --force after the yes).
	if proceed, code := a.confirmRemove(fmt.Sprintf("remove rbt profile %s? [y/N]", name), picked); !proceed {
		return code
	}
	store := a.profileStore()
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

// formRepos asks the core for the repos the form's linked-repos field offers. When
// there are none to offer it says why in one line (`links not offered: ...`) and
// returns nil, and the form has no such field: the profile is still saved.
func (a *App) formRepos() []protocol.RepoListEntry {
	repos, truncated, err := a.listRepos()
	switch {
	case errors.Is(err, addonsdk.ErrQueryUnavailable):
		fmt.Fprintf(a.Stderr, "links not offered: %s\n", noteRepoOff)
		return nil
	case err != nil:
		fmt.Fprintf(a.Stderr, "links not offered: repo.list failed: %s\n", matcher.Sanitize(err.Error()))
		return nil
	case len(repos) == 0:
		fmt.Fprintln(a.Stderr, "links not offered: no repos are registered")
		return nil
	}
	if truncated {
		fmt.Fprintf(a.Stderr, "only the first %d repos are offered for linking: the list was cut short\n", len(repos))
	}
	return repos
}

// runForm runs the profile form and maps how it ended to the verb's exit: ok is
// true when the profile and picked are to be saved, otherwise code is the exit
// status (130 for a cancellation, with nothing written).
func (a *App) runForm(tty *os.File, verb, title string, p *Profile, repos []protocol.RepoListEntry, linked map[string]bool) (picked map[string]bool, code int, ok bool) {
	interruptName = a.name(a.cmdID())
	picked, err := runProfileForm(tty, title, p, repos, linked)
	switch {
	case errors.Is(err, formrun.ErrFormCancelled):
		fmt.Fprintf(a.Stderr, "%s profile %s: cancelled; nothing written\n", a.name(a.cmdID()), verb)
		return nil, exitCancelled, false
	case err != nil:
		fmt.Fprintf(a.Stderr, "%s profile %s: %s\n", a.name(a.cmdID()), verb, matcher.Sanitize(err.Error()))
		return nil, 1, false
	}
	return picked, 0, true
}

// addByForm is `profile add <name>` with no field flag on a terminal: the form with
// empty fields, then the profile and the links ticked in it. A name that is not
// valid or already exists is refused before the form opens.
func (a *App) addByForm(tty *os.File, name string) int {
	p := Profile{Name: name}
	if err := p.validate(); err != nil {
		return a.profileFailure("add", err)
	}
	store := a.profileStore()
	file, warns, err := store.Load()
	for _, w := range warns {
		fmt.Fprintf(a.Stderr, "%s profile add: %s\n", a.name(a.cmdID()), matcher.Sanitize(w))
	}
	if err != nil {
		return a.profileFailure("add", err)
	}
	if _, exists := file.find(name); exists {
		return a.profileFailure("add", refuse("rbt profile %s already exists", name))
	}
	repos := a.formRepos()
	picked, code, ok := a.runForm(tty, "add", "add rbt profile "+matcher.Sanitize(name), &p, repos, nil)
	if !ok {
		return code
	}
	if err := store.Add(p); err != nil {
		return a.profileFailure("add", err)
	}
	fmt.Fprintf(a.Stderr, "saved rbt profile %s\n", p.Name)
	if !p.hasOptions() {
		fmt.Fprintf(a.Stderr, "rbt profile %s injects nothing yet\n", p.Name)
	}
	a.warnSecretExtras(p.Name, p.Extra)
	_, rc := a.applyLinks(store, name, repos, picked, nil)
	return rc
}

// exactLinksOf is the repos, among those the form lists, that have an exact link to
// the profile called name. Pattern links are never shown in the form and never changed by it,
// and a link to a repo the list does not show cannot be unticked, so it stays.
func exactLinksOf(links []Link, name string, repos []protocol.RepoListEntry) map[string]bool {
	shown := map[string]bool{}
	for _, o := range repoOptions(repos) {
		shown[o.key] = true
	}
	out := map[string]bool{}
	for _, l := range links {
		if l.Profile == name && !isGlob(l.Repo) && shown[l.Repo] {
			out[l.Repo] = true
		}
	}
	return out
}

// editByForm is `profile edit <name>` with no field flag on a terminal, with file
// the rbt.yaml the name was resolved in: the form prefilled with the stored values and with the repos exactly linked to the profile
// ticked. Only what changed is written: the profile through Update (untouched
// fields keep their bytes), and for the repos an AddLink for each newly ticked one
// (moving it, and saying so, when it was linked to another profile) and a
// RemoveLink for each unticked one.
func (a *App) editByForm(tty *os.File, file File, name string) int {
	store := a.profileStore()
	orig, ok := file.find(name)
	if !ok {
		return a.profileFailure("edit", a.missingHint(&missingProfile{fmt.Sprintf("rbt profile %s does not exist", matcher.Sanitize(name))}))
	}
	repos := a.formRepos()
	var current map[string]bool
	if len(repos) > 0 {
		current = exactLinksOf(file.Links, name, repos)
	}
	edited := orig
	edited.Extra = slices.Clone(orig.Extra)
	edited.BugPatterns = slices.Clone(orig.BugPatterns)
	picked, code, ok := a.runForm(tty, "edit", "edit rbt profile "+matcher.Sanitize(name), &edited, repos, current)
	if !ok {
		return code
	}
	changed := !sameProfile(orig, edited)
	if changed {
		_, err := store.Update(name, func(p *Profile) error {
			// The whole edited profile goes back, not a list of fields, so no
			// field the form edits (bug_patterns, B-CR-01) can be left behind.
			// Update keeps the name and writes only the fields that changed.
			*p = edited
			p.Extra = slices.Clone(edited.Extra)
			p.BugPatterns = slices.Clone(edited.BugPatterns)
			return nil
		})
		if err != nil {
			return a.profileFailure("edit", a.missingHint(err))
		}
		a.warnSecretExtras(name, edited.Extra)
	}
	n, rc := a.applyLinks(store, name, repos, picked, current)
	if rc != 0 {
		return rc
	}
	if changed || n > 0 {
		fmt.Fprintf(a.Stderr, "saved rbt profile %s\n", name)
	} else {
		fmt.Fprintf(a.Stderr, "rbt profile %s is already as given\n", name)
	}
	return 0
}

// applyLinks makes the exact links of repos match what was ticked: a repo ticked
// and not linked to this profile gets AddLink (a move from another profile is
// said), a repo linked to it and left unticked gets RemoveLink. It returns how many
// links changed and the exit code (1 on the first store failure; what was done
// before it stays done, and was said).
func (a *App) applyLinks(store *ProfileStore, name string, repos []protocol.RepoListEntry, picked, current map[string]bool) (changes, code int) {
	review := a.name(a.cmdID())
	for _, o := range repoOptions(repos) {
		switch {
		case picked[o.key] && !current[o.key]:
			prev, err := store.AddLink(o.key, name)
			if err != nil {
				fmt.Fprintf(a.Stderr, "%s profile: cannot link %s: %s\n", review, matcher.Sanitize(o.key), matcher.Sanitize(err.Error()))
				return changes, 1
			}
			switch {
			case prev == name:
				continue // linked already (another terminal got there first)
			case prev != "":
				fmt.Fprintf(a.Stderr, "%s was linked to %s; now %s\n", matcher.Sanitize(o.key), matcher.Sanitize(prev), name)
			default:
				fmt.Fprintf(a.Stderr, "linked %s -> %s\n", matcher.Sanitize(o.key), name)
			}
			changes++
		case !picked[o.key] && current[o.key]:
			if err := store.RemoveLink(o.key); err != nil && !errors.Is(err, errNoSuchLink) {
				fmt.Fprintf(a.Stderr, "%s profile: cannot unlink %s: %s\n", review, matcher.Sanitize(o.key), matcher.Sanitize(err.Error()))
				return changes, 1
			}
			fmt.Fprintf(a.Stderr, "unlinked %s\n", matcher.Sanitize(o.key))
			changes++
		}
	}
	return changes, 0
}
