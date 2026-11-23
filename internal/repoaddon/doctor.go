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
// fix texts use the default command name `repo`, because the protocol does not
// tell an add-on the names the user gave its functions.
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
	facts := gatherAll(profiles, home)

	problems := 0
	for i, p := range profiles {
		name := p.Name()
		if Missing(p, home) {
			problems++
			add("warn", fmt.Sprintf("%s: %s is missing", name, CollapseHome(p.Path(home), home)), missingFix(p))
		}
		if HasPassword(p.Remote) {
			problems++
			add("warn", fmt.Sprintf("%s: the remote contains a password (%s)", name, RedactURL(p.Remote)),
				fmt.Sprintf("repo edit %s --remote <an ssh URL>, or use a git credential helper", name))
		}
		if facts[i] != nil {
			for _, c := range driftChecks(p, home, *facts[i]) {
				if c.Status != "ok" {
					problems++
				}
				add(c.Status, c.Message, c.Fix)
			}
		}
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
// .git, in profile order; the other positions stay nil. All of it runs under one
// deadline of doctorDeadline.
func gatherAll(profiles []Profile, home string) []*gitFacts {
	facts := make([]*gitFacts, len(profiles))
	ctx, cancel := context.WithTimeout(context.Background(), doctorDeadline)
	defer cancel()
	for i, p := range profiles {
		dir := p.Path(home)
		if Missing(p, home) {
			continue
		}
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err != nil {
			continue
		}
		f := factsFn(ctx, dir, p)
		facts[i] = &f
	}
	return facts
}

// missingFix is the command that brings a missing checkout back, with the way to
// forget the profile instead. A profile without a remote or a ref, or one that
// stands for a commit (no branch or tag to clone), can only be forgotten.
func missingFix(p Profile) string {
	name := p.Name()
	if p.Remote == "" || p.Ref == "" || p.RefType == "commit" {
		return "repo rm " + name
	}
	return fmt.Sprintf("repo clone %s %s --parent %s --dir %s (or forget it: repo rm %s)",
		RedactURL(p.Remote), p.Ref, p.Parent, p.Dir, name)
}
