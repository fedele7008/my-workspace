package repoaddon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"my-workspace/internal/matcher"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// Doctor is the add-on's `__doctor` handler: the health checks `my-workspace
// doctor` shows under the repo heading (DOC-02, D-21). It reads repo.yaml and
// recent.json and looks at each profile's directory; it never changes, clones or
// deletes anything: a problem only names the command that fixes it (D-22). The
// fix texts use the name the user gave the repo command (ctx.CommandName), so a
// hint can be copied and run as printed (D-04).
//
// A repo.yaml that cannot be read or does not parse is one error and nothing
// more is checked. Otherwise: each load warning, then per profile a missing
// directory and a remote that carries a password (shown redacted), then an
// unreadable recent.json. When no profile has a problem the answer says so.
func Doctor(ctx addonsdk.Context) ([]protocol.DoctorCheck, error) {
	if ctx.AddonConfig == "" {
		return nil, errors.New("MW_ADDON_CONFIG is unset: run the add-on through my-workspace")
	}
	home := os.Getenv("HOME")
	store := &Store{Path: ctx.AddonConfig, Home: home}
	cmd := ctx.CommandName("repo") // the word every fix hint tells the user to type (D-04)
	var out []protocol.DoctorCheck
	add := func(status, msg, fix string) {
		out = append(out, protocol.DoctorCheck{Status: status, Message: matcher.Sanitize(msg), Fix: matcher.Sanitize(fix)})
	}

	if home == "" || !filepath.IsAbs(home) {
		add("error", "HOME is not set to an absolute path, so ~ in repo.yaml cannot be resolved", "set HOME to your home directory")
		return out, nil
	}

	profiles, warns, err := store.Load()
	if err != nil {
		msg := err.Error()
		if !strings.HasPrefix(msg, "repo.yaml") {
			msg = "repo.yaml: " + msg
		}
		add("error", msg, "edit "+store.Path)
		return out, nil
	}
	for _, w := range warns {
		add("warn", w, "edit "+store.Path)
	}

	// Local drift needs a checkout: only profiles whose directory is present and
	// holds a .git (a worktree's .git is a file) are looked at (FB-15). The
	// facts are addressable by profile position, so a later check that visits
	// every profile (doctor --online) can use the same loop.
	facts, unfinished := gatherAll(profiles, home)

	// doctor --online asks the remote of every eligible profile, whether or not its
	// folder exists (D-15 per repo). Plain doctor schedules no online work.
	online := make([]*onlineFacts, len(profiles))
	var onlineUnfinished []Profile
	if ctx.DoctorOnline {
		online, onlineUnfinished = onlineAll(profiles)
	}

	problems := 0
	for i, p := range profiles {
		name := p.Name()
		if Missing(p, home) {
			problems++
			add("warn", fmt.Sprintf("%s: %s is missing", name, CollapseHome(p.Path(home), home)), missingFix(p, cmd))
		}
		if HasPassword(p.Remote) {
			problems++
			add("warn", fmt.Sprintf("%s: the remote contains a password (%s)", name, RedactURL(p.Remote)),
				fmt.Sprintf("%s edit %s --remote <an ssh URL>, or use a git credential helper", cmd, name))
		}
		var checks []protocol.DoctorCheck
		if facts[i] != nil {
			f := *facts[i]
			f.Online = online[i]
			checks = driftChecks(p, home, f, cmd)
		} else {
			// No checkout to look at (or no answer in time): the remote's own
			// answer still stands.
			checks = onlineChecks(p, online[i], cmd)
		}
		for _, c := range checks {
			if c.Status != "ok" {
				problems++
			}
			add(c.Status, c.Message, c.Fix)
		}
	}
	if len(unfinished) > 0 {
		problems++
		msg, fix := unfinishedCheck(unfinished)
		add("warn", msg, fix)
	}
	if len(onlineUnfinished) > 0 {
		problems++
		add("warn", fmt.Sprintf("online checks did not finish in time for %d profiles: %s", len(onlineUnfinished), nameList(onlineUnfinished)),
			"run my-workspace doctor --online again")
	}
	switch {
	case len(profiles) == 0:
		add("ok", "no repo profiles", "")
	case problems == 0:
		add("ok", fmt.Sprintf("%d profiles, all directories present", len(profiles)), "")
	}

	if _, err := LoadRecent(ctx.StateDir); err != nil {
		add("warn", "recent.json: "+err.Error(), fmt.Sprintf("remove %s; it only holds the jump order", recentPath(ctx.StateDir)))
	}
	return out, nil
}

// gatherAll gathers the git facts of every profile that has a checkout with a
// .git, in a pool of doctorWorkers goroutines under one deadline of
// doctorDeadline (T-03.1-16). The result is addressed by profile position (nil
// for a profile that has no checkout or no answer); unfinished names the profiles
// whose answer did not arrive in time, in profile order. The collector never
// waits on a goroutine that ignores the context: it stops at the deadline, and an
// answer that arrives after it is dropped.
func gatherAll(profiles []Profile, home string) (facts []*gitFacts, unfinished []Profile) {
	facts = make([]*gitFacts, len(profiles))
	var todo []int
	for i, p := range profiles {
		if Missing(p, home) {
			continue
		}
		if _, err := os.Lstat(filepath.Join(p.Path(home), ".git")); err != nil {
			continue
		}
		todo = append(todo, i)
	}
	if len(todo) == 0 {
		return facts, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), doctorDeadline)
	defer cancel()
	type result struct {
		i int
		f gitFacts
	}
	gather := factsFn // read once: a worker that outlives the deadline must not read the variable later
	jobs := make(chan int, len(todo))
	for _, i := range todo {
		jobs <- i
	}
	close(jobs)
	results := make(chan result, len(todo)) // never blocks a worker, even after the collector left
	for w := 0; w < min(doctorWorkers, len(todo)); w++ {
		go func() {
			for i := range jobs {
				if ctx.Err() != nil {
					return
				}
				f := gather(ctx, profiles[i].Path(home), profiles[i])
				if ctx.Err() != nil {
					return // too late to trust
				}
				results <- result{i, f}
			}
		}()
	}

	got := 0
collect:
	for got < len(todo) {
		select {
		case r := <-results:
			facts[r.i] = &r.f
			got++
		case <-ctx.Done():
			break collect
		}
	}
	// Answers that were already in when the deadline hit still count.
	for {
		select {
		case r := <-results:
			facts[r.i] = &r.f
			continue
		default:
		}
		break
	}
	for _, i := range todo {
		if facts[i] == nil {
			unfinished = append(unfinished, profiles[i])
		}
	}
	return facts, unfinished
}

// unfinishedCheck is the one warning for the profiles whose checkout was not
// looked at in time.
func unfinishedCheck(unfinished []Profile) (msg, fix string) {
	return fmt.Sprintf("git checks did not finish in time for %d profiles: %s", len(unfinished), nameList(unfinished)),
		"run my-workspace doctor again; if it keeps happening, check those folders with: git -C <path> status"
}

// nameList is the first five profile names, then an ellipsis.
func nameList(ps []Profile) string {
	names := make([]string, 0, 6)
	for i, p := range ps {
		if i == 5 {
			names = append(names, "…")
			break
		}
		names = append(names, p.Name())
	}
	return strings.Join(names, ", ")
}

// onlineAll asks the remote of every profile onlineEligible accepts (whatever its
// folder state: the question needs no checkout), in a pool of doctorWorkers
// goroutines under one deadline of onlineDeadline (T-03.1-22). The result is
// addressed by profile position (nil for a profile not asked or not answered);
// unfinished names the eligible profiles whose answer did not arrive in time. Like
// gatherAll it stops at the deadline and drops late answers.
func onlineAll(profiles []Profile) (answers []*onlineFacts, unfinished []Profile) {
	answers = make([]*onlineFacts, len(profiles))
	var todo []int
	for i, p := range profiles {
		if onlineEligible(p) {
			todo = append(todo, i)
		}
	}
	if len(todo) == 0 {
		return answers, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), onlineDeadline)
	defer cancel()
	type result struct {
		i int
		o onlineFacts
	}
	ask := onlineFn // read once: a worker that outlives the deadline must not read the variable later
	jobs := make(chan int, len(todo))
	for _, i := range todo {
		jobs <- i
	}
	close(jobs)
	results := make(chan result, len(todo))
	for w := 0; w < min(doctorWorkers, len(todo)); w++ {
		go func() {
			for i := range jobs {
				if ctx.Err() != nil {
					return
				}
				typ, err := ask(ctx, profiles[i].Remote, profiles[i].Ref)
				if ctx.Err() != nil {
					return // too late to trust
				}
				results <- result{i, onlineFacts{Type: typ, Err: err}}
			}
		}()
	}

	got := 0
collect:
	for got < len(todo) {
		select {
		case r := <-results:
			answers[r.i] = &r.o
			got++
		case <-ctx.Done():
			break collect
		}
	}
	for {
		select {
		case r := <-results:
			answers[r.i] = &r.o
			continue
		default:
		}
		break
	}
	for _, i := range todo {
		if answers[i] == nil {
			unfinished = append(unfinished, profiles[i])
		}
	}
	return answers, unfinished
}

// missingFix is the command that brings a missing checkout back, with the way to
// forget the profile instead. A profile with no ref, or one that stands for a
// commit (no branch or tag to clone), can only be forgotten; with no remote the
// only way back is the old copy of the folder (D-03).
func missingFix(p Profile, cmd string) string {
	name := p.Name()
	if p.Remote == "" {
		return "copy the folder back from your old machine, or forget it: " + cmd + " rm " + name
	}
	if p.Ref == "" || p.RefType == "commit" {
		return cmd + " rm " + name
	}
	return fmt.Sprintf("%s clone %s %s --parent %s --dir %s (or forget it: %s rm %s)",
		cmd, RedactURL(p.Remote), p.Ref, p.Parent, p.Dir, cmd, name)
}
