package rbtaddon

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// completeCtx is an add-on context over a config directory that holds two
// profiles (work, other), the links p72 -> work and p7* -> other, two bugs, three
// review request aliases and a core that lists the repos p72, p73 and notes.
func completeCtx(t *testing.T) addonsdk.Context {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	store := &ProfileStore{Path: filepath.Join(dir, "rbt.yaml")}
	for _, name := range []string{"work", "other"} {
		if err := store.Add(named(name)); err != nil {
			t.Fatal(err)
		}
	}
	for key, profile := range map[string]string{"p72": "work", "p7*": "other"} {
		if _, err := store.AddLink(key, profile); err != nil {
			t.Fatal(err)
		}
	}
	rs := &RecordStore{Path: filepath.Join(dir, recordsFile)}
	for _, id := range []string{"JIRA-1", "JIRA-22"} {
		if err := rs.AddBug(Bug{ID: id}); err != nil {
			t.Fatal(err)
		}
	}
	for i, alias := range []string{"p72-fix", "p73-other", "hotfix"} {
		q := Request{Alias: alias, ID: 4567 + i, Server: "https://work.example.com", Bugs: []string{"JIRA-1"}, Created: time.Now().UTC()}
		if err := rs.AddRequest(q); err != nil {
			t.Fatal(err)
		}
	}
	return addonsdk.Context{AddonConfig: store.Path, ConfigDir: dir, Core: fakeCore(t, 0, repoListBody)}
}

// values are the candidate values of an answer, in the order given.
func values(ans protocol.CompleteAnswer) []string {
	out := []string{}
	for _, c := range ans.Candidates {
		out = append(out, c.Value)
	}
	return out
}

// complete runs one Tab and checks the answer is one the core relays whole: sorted
// by value, no control characters, nothing longer than the core's field limit.
func complete(t *testing.T, ctx addonsdk.Context, cmdID string, words ...string) []string {
	t.Helper()
	ans, err := Complete(ctx, cmdID, words)
	if err != nil {
		t.Fatalf("Complete(%s, %q) returned an error: %v", cmdID, words, err)
	}
	got := values(ans)
	if !slices.IsSorted(got) {
		t.Errorf("Complete(%s, %q) is not sorted: %q", cmdID, words, got)
	}
	for _, c := range ans.Candidates {
		for _, s := range []string{c.Value, c.Description} {
			if utf8.RuneCountInString(s) > protocol.CompleteMaxField || strings.IndexFunc(s, unicode.IsControl) >= 0 {
				t.Errorf("Complete(%s, %q): candidate %q is not safe to relay", cmdID, words, s)
			}
		}
		if c.Value == "" {
			t.Errorf("Complete(%s, %q): an empty candidate", cmdID, words)
		}
	}
	return got
}

func mustContain(t *testing.T, got []string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !slices.Contains(got, w) {
			t.Errorf("%q lacks %q", got, w)
		}
	}
}

func mustNotContain(t *testing.T, got []string, unwanted ...string) {
	t.Helper()
	for _, w := range unwanted {
		if slices.Contains(got, w) {
			t.Errorf("%q has %q, which it must not offer", got, w)
		}
	}
}

func mustEqual(t *testing.T, got []string, want ...string) {
	t.Helper()
	if want == nil {
		want = []string{}
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestCompleteRbt: the wrapper completes rbt 0.6's verbs, the wrapper's own verbs
// and flags, each verb's options from the 0.6 table, and the profile names.
func TestCompleteRbt(t *testing.T) {
	ctx := completeCtx(t)
	t.Run("the first word is an rbt verb or a wrapper verb", func(t *testing.T) {
		got := complete(t, ctx, "rbt", "")
		mustContain(t, got, rbtVerbs...)
		mustContain(t, got, "update", "alias", "bug", "profile", "link", "unlink", "search")
		mustNotContain(t, got, "--profile", "--dry-run")
	})
	t.Run("a dash offers the wrapper's own flags", func(t *testing.T) {
		got := complete(t, ctx, "rbt", "-")
		mustContain(t, got, "--profile", "-P", "--no-profile", "--dry-run")
		mustNotContain(t, got, "post")
	})
	t.Run("a prefix narrows to the verbs that start with it", func(t *testing.T) {
		mustEqual(t, complete(t, ctx, "rbt", "po"), "post")
		mustEqual(t, complete(t, ctx, "rbt", "up"), "update")
	})
	t.Run("options of an rbt verb come from the 0.6 table", func(t *testing.T) {
		mustEqual(t, complete(t, ctx, "rbt", "post", "--tar"), "--target-groups", "--target-people")
		got := complete(t, ctx, "rbt", "post", "-")
		mustContain(t, got, "--server", "--summary", "--profile", "--dry-run")
		mustNotContain(t, got, "--definitely-not-an-option")
	})
	t.Run("a free argument of an rbt verb completes nothing", func(t *testing.T) {
		mustEqual(t, complete(t, ctx, "rbt", "post", ""))
	})
	t.Run("the value of --profile is a profile name", func(t *testing.T) {
		mustEqual(t, complete(t, ctx, "rbt", "--profile", ""), "other", "work")
		mustEqual(t, complete(t, ctx, "rbt", "-P", "wo"), "work")
		mustEqual(t, complete(t, ctx, "rbt", "post", "--profile", "o"), "other")
	})
	t.Run("own flags before the verb do not hide it", func(t *testing.T) {
		mustContain(t, complete(t, ctx, "rbt", "--dry-run", ""), "post", "update")
		mustEqual(t, complete(t, ctx, "rbt", "--profile", "work", "po"), "post")
		mustEqual(t, complete(t, ctx, "rbt", "--dry-run", "update", "p7"), "p72-fix", "p73-other")
	})
	t.Run("update completes aliases first and rbt post's options after", func(t *testing.T) {
		mustEqual(t, complete(t, ctx, "rbt", "update", "p7"), "p72-fix", "p73-other")
		got := complete(t, ctx, "rbt", "update", "p72-fix", "--tar")
		mustEqual(t, got, "--target-groups", "--target-people")
	})
	t.Run("a word that is no verb completes nothing", func(t *testing.T) {
		mustEqual(t, complete(t, ctx, "rbt", "frobnicate", ""))
	})
	t.Run("the bug flags are offered after post only (D-17, D-09)", func(t *testing.T) {
		mustEqual(t, complete(t, ctx, "rbt", "-"), "--dry-run", "--no-profile", "--profile", "-P")
		mustNotContain(t, complete(t, ctx, "rbt", "--dry-run", "-"), "--bug", "--no-bugs")
		got := complete(t, ctx, "rbt", "post", "-")
		mustContain(t, got, "--bug", "--no-bugs", "--server", "--profile")
		mustContain(t, complete(t, ctx, "rbt", "post", "--bu"), "--bug", "--bugs-closed")
		mustEqual(t, complete(t, ctx, "rbt", "post", "--no-b"), "--no-bugs")
		for _, verb := range []string{"status", "close", "diff", "publish"} {
			mustNotContain(t, complete(t, ctx, "rbt", verb, "-"), "--bug", "--no-bugs")
			mustNotContain(t, complete(t, ctx, "rbt", verb, "--bu"), "--bug", "--no-bugs")
		}
	})
	t.Run("the value of --bug is a recorded bug id", func(t *testing.T) {
		mustEqual(t, complete(t, ctx, "rbt", "post", "--bug", ""), "JIRA-1", "JIRA-22")
		mustEqual(t, complete(t, ctx, "rbt", "post", "--bug", "JI"), "JIRA-1", "JIRA-22")
		mustEqual(t, complete(t, ctx, "rbt", "post", "--bug", "JIRA-2"), "JIRA-22")
		mustEqual(t, complete(t, ctx, "rbt", "post", "--bug", "zz"))
		mustEqual(t, complete(t, ctx, "rbt", "--dry-run", "post", "--bug", "JIRA-2"), "JIRA-22")
		mustEqual(t, complete(t, ctx, "rbt", "status", "--bug", ""))
	})
	t.Run("update completes aliases and bug ids, each once", func(t *testing.T) {
		got := complete(t, ctx, "rbt", "update", "")
		mustContain(t, got, "p72-fix", "p73-other", "hotfix", "JIRA-1", "JIRA-22")
		mustEqual(t, complete(t, ctx, "rbt", "update", "JI"), "JIRA-1", "JIRA-22")
		mustEqual(t, complete(t, ctx, "rbt", "update", "p7"), "p72-fix", "p73-other")
		mustEqual(t, complete(t, ctx, "rbt", "update", "zz"))
	})
	t.Run("an alias that is also a bug id is offered once", func(t *testing.T) {
		ctx := completeCtx(t)
		rs := &RecordStore{Path: filepath.Join(ctx.ConfigDir, recordsFile)}
		if err := rs.AddRequest(Request{Alias: "JIRA-22", ID: 4600, Server: "https://work.example.com", Created: time.Now().UTC()}); err != nil {
			t.Fatal(err)
		}
		got := complete(t, ctx, "rbt", "update", "JIRA-2")
		mustEqual(t, got, "JIRA-22")
		ans, _ := Complete(ctx, "rbt", []string{"update", "JIRA-2"})
		if len(ans.Candidates) != 1 || !strings.HasPrefix(ans.Candidates[0].Description, "#4600") {
			t.Errorf("candidates = %+v, want the alias's one entry first", ans.Candidates)
		}
	})
	t.Run("update's flags: the bug pair and post's options, not -r and -u", func(t *testing.T) {
		got := complete(t, ctx, "rbt", "update", "p72-fix", "-")
		mustContain(t, got, "--bug", "--no-bugs", "--dry-run", "--server", "--summary")
		mustNotContain(t, got, "-r", "-u", "--review-request-id", "--update")
		mustContain(t, complete(t, ctx, "rbt", "update", "-"), "--bug", "--no-bugs", "--profile")
		mustEqual(t, complete(t, ctx, "rbt", "update", "--no-b"), "--no-bugs")
	})
	t.Run("update's --bug takes a bug id before the target and after it", func(t *testing.T) {
		mustEqual(t, complete(t, ctx, "rbt", "update", "--bug", ""), "JIRA-1", "JIRA-22")
		mustEqual(t, complete(t, ctx, "rbt", "update", "--bug", "JIRA-2"), "JIRA-22")
		mustEqual(t, complete(t, ctx, "rbt", "update", "p72-fix", "--bug", "JIRA-2"), "JIRA-22")
		mustEqual(t, complete(t, ctx, "rbt", "update", "p72-fix", "--bug", ""), "JIRA-1", "JIRA-22")
		// The words --bug and --no-bugs take do not hide the target that follows.
		mustEqual(t, complete(t, ctx, "rbt", "update", "--bug", "JIRA-1", "p7"), "p72-fix", "p73-other")
		mustEqual(t, complete(t, ctx, "rbt", "update", "--bug=JIRA-1", "--no-bugs", "p7"), "p72-fix", "p73-other")
		mustEqual(t, complete(t, ctx, "rbt", "update", "--bug", "JIRA-1", "--profile", ""), "other", "work")
	})
}

// TestCompleteReview: the verbs command completes its verbs and, per verb, the
// sub-verbs, flags and the values a word can be: profiles, aliases, bugs, repos and
// links.
func TestCompleteReview(t *testing.T) {
	ctx := completeCtx(t)
	t.Run("verbs", func(t *testing.T) {
		mustContain(t, complete(t, ctx, "review", ""), "update", "alias", "bug", "profile", "link", "unlink", "search")
		mustEqual(t, complete(t, ctx, "review", "pr"), "profile")
		mustContain(t, complete(t, ctx, "review", "-"), "-h", "--help")
	})
	t.Run("update takes an alias", func(t *testing.T) {
		mustEqual(t, complete(t, ctx, "review", "update", "p7"), "p72-fix", "p73-other")
		mustEqual(t, complete(t, ctx, "review", "update", "zz"))
	})
	t.Run("update also takes a bug id and the bug flags", func(t *testing.T) {
		mustEqual(t, complete(t, ctx, "review", "update", "JI"), "JIRA-1", "JIRA-22")
		mustContain(t, complete(t, ctx, "review", "update", "p72-fix", "-"), "--bug", "--no-bugs")
		mustEqual(t, complete(t, ctx, "review", "update", "p72-fix", "--bug", "JIRA-2"), "JIRA-22")
	})
	t.Run("profile sub-verbs and profile names", func(t *testing.T) {
		mustContain(t, complete(t, ctx, "review", "profile", ""), "add", "ls", "use", "edit", "rm")
		mustEqual(t, complete(t, ctx, "review", "profile", "use", ""), "other", "work")
		mustContain(t, complete(t, ctx, "review", "profile", "use", "-"), "--auto", "--global")
		mustEqual(t, complete(t, ctx, "review", "profile", "edit", "w"), "work")
		mustEqual(t, complete(t, ctx, "review", "profile", "rm", ""), "other", "work")
		mustContain(t, complete(t, ctx, "review", "profile", "add", "work", "--"), "--server", "--target-groups", "--extra")
		mustEqual(t, complete(t, ctx, "review", "profile", "add", ""))
		mustContain(t, complete(t, ctx, "review", "profile", "add", "-"), "--bug-pattern", "--bug-detect", "--api-token")
		mustNotContain(t, complete(t, ctx, "review", "profile", "add", "-"), "--no-bug-patterns")
		mustContain(t, complete(t, ctx, "review", "profile", "edit", "work", "--"), "--bug-pattern", "--no-bug-patterns", "--bug-detect", "--api-token")
		mustEqual(t, complete(t, ctx, "review", "profile", "edit", "work", "--bug-detect", ""), "off", "on")
		mustEqual(t, complete(t, ctx, "review", "profile", "add", "w", "--bug-detect", "o"), "off", "on")
		mustEqual(t, complete(t, ctx, "review", "profile", "add", "w", "--bug-detect", "of"), "off")
	})
	t.Run("alias sub-verbs, aliases and bug ids", func(t *testing.T) {
		mustContain(t, complete(t, ctx, "review", "alias", ""), "add", "ls", "edit", "rm")
		mustEqual(t, complete(t, ctx, "review", "alias", "rm", "p7"), "p72-fix", "p73-other")
		mustEqual(t, complete(t, ctx, "review", "alias", "edit", "h"), "hotfix")
		mustEqual(t, complete(t, ctx, "review", "alias", "edit", "p72-fix", "--drop-bug", ""), "JIRA-1", "JIRA-22")
		mustEqual(t, complete(t, ctx, "review", "alias", "add", "4567", "x", "--bug", "JIRA-2"), "JIRA-22")
	})
	t.Run("bug sub-verbs and bug ids", func(t *testing.T) {
		mustContain(t, complete(t, ctx, "review", "bug", ""), "add", "ls", "show", "edit", "rm")
		mustEqual(t, complete(t, ctx, "review", "bug", "rm", ""), "JIRA-1", "JIRA-22")
		mustEqual(t, complete(t, ctx, "review", "bug", "show", "JIRA-2"), "JIRA-22")
		mustEqual(t, complete(t, ctx, "review", "bug", "edit", ""), "JIRA-1", "JIRA-22")
		mustContain(t, complete(t, ctx, "review", "bug", "add", "X-1", "--"), "--title", "--note")
	})
	t.Run("link offers repos and profiles, then profiles", func(t *testing.T) {
		got := complete(t, ctx, "review", "link", "")
		mustContain(t, got, "p72", "p73", "notes", "work", "other")
		mustEqual(t, complete(t, ctx, "review", "link", "p72", ""), "other", "work")
		mustEqual(t, complete(t, ctx, "review", "link", "p72", "w"), "work")
	})
	t.Run("link still offers profiles when the repo add-on is not there", func(t *testing.T) {
		ctx := ctx
		ctx.Core = ""
		mustEqual(t, complete(t, ctx, "review", "link", ""), "ls", "other", "work")
	})
	t.Run("unlink offers the keys that are linked", func(t *testing.T) {
		mustEqual(t, complete(t, ctx, "review", "unlink", ""), "p7*", "p72")
		mustEqual(t, complete(t, ctx, "review", "unlink", "p72"), "p72")
	})
	t.Run("search completes nothing but its flag", func(t *testing.T) {
		mustEqual(t, complete(t, ctx, "review", "search", ""))
		mustContain(t, complete(t, ctx, "review", "search", "-"), "--action")
	})
}

// TestCompleteLinkLs (D-10): `link ls` is the listing, so ls is offered as the
// first word after link and nothing follows it.
func TestCompleteLinkLs(t *testing.T) {
	ctx := completeCtx(t)
	got := complete(t, ctx, "review", "link", "")
	mustContain(t, got, "ls", "work", "other", "p72")
	mustEqual(t, complete(t, ctx, "review", "link", "l"), "ls")
	mustEqual(t, complete(t, ctx, "review", "link", "ls", ""))
	mustEqual(t, complete(t, ctx, "rbt", "link", "ls", ""))
	mustContain(t, complete(t, ctx, "rbt", "link", ""), "ls")
	// a repo key's second word is still a profile
	mustEqual(t, complete(t, ctx, "review", "link", "p72", ""), "other", "work")
}

// TestCompletePrefixed (D-15): the plain names are always offered; the alias: and
// bug: forms join them once the word typed so far starts with the prefix or is a
// start of it, so an empty word keeps a short list.
func TestCompletePrefixed(t *testing.T) {
	ctx := completeCtx(t)
	t.Run("an empty word gets the plain names only", func(t *testing.T) {
		mustEqual(t, complete(t, ctx, "review", "bug", "show", ""), "JIRA-1", "JIRA-22")
		mustEqual(t, complete(t, ctx, "review", "alias", "rm", ""), "hotfix", "p72-fix", "p73-other")
		got := complete(t, ctx, "review", "update", "")
		mustEqual(t, got, "JIRA-1", "JIRA-22", "hotfix", "p72-fix", "p73-other")
	})
	t.Run("a start of bug: offers the bug: forms", func(t *testing.T) {
		mustEqual(t, complete(t, ctx, "review", "bug", "show", "b"), "bug:JIRA-1", "bug:JIRA-22")
		mustEqual(t, complete(t, ctx, "review", "bug", "rm", "bug"), "bug:JIRA-1", "bug:JIRA-22")
		mustEqual(t, complete(t, ctx, "review", "bug", "edit", "bug:JIRA-2"), "bug:JIRA-22")
		mustEqual(t, complete(t, ctx, "review", "bug", "show", "bug:zz"))
	})
	t.Run("a start of alias: offers the alias: forms", func(t *testing.T) {
		mustEqual(t, complete(t, ctx, "review", "alias", "rm", "alias:p"), "alias:p72-fix", "alias:p73-other")
		mustEqual(t, complete(t, ctx, "review", "alias", "edit", "al"), "alias:hotfix", "alias:p72-fix", "alias:p73-other")
		mustEqual(t, complete(t, ctx, "review", "alias", "rm", "alias:"), "alias:hotfix", "alias:p72-fix", "alias:p73-other")
	})
	t.Run("one kind's commands never offer the other kind's prefix", func(t *testing.T) {
		mustEqual(t, complete(t, ctx, "review", "bug", "show", "alias:"))
		mustEqual(t, complete(t, ctx, "review", "alias", "rm", "bug:"))
		mustEqual(t, complete(t, ctx, "review", "alias", "rm", "a"), "alias:hotfix", "alias:p72-fix", "alias:p73-other")
	})
	t.Run("update offers both kinds by the same rule", func(t *testing.T) {
		mustEqual(t, complete(t, ctx, "review", "update", "bug:"), "bug:JIRA-1", "bug:JIRA-22")
		mustEqual(t, complete(t, ctx, "rbt", "update", "bug:J"), "bug:JIRA-1", "bug:JIRA-22")
		mustEqual(t, complete(t, ctx, "review", "update", "alias:h"), "alias:hotfix")
		// "a" starts alias: only; "b" starts bug: only
		mustEqual(t, complete(t, ctx, "review", "update", "a"), "alias:hotfix", "alias:p72-fix", "alias:p73-other")
		mustEqual(t, complete(t, ctx, "review", "update", "b"), "bug:JIRA-1", "bug:JIRA-22")
		mustEqual(t, complete(t, ctx, "review", "update", "p7"), "p72-fix", "p73-other")
	})
	t.Run("an alias equal to a bug ID is told apart by its prefix", func(t *testing.T) {
		ctx := completeCtx(t)
		rs := &RecordStore{Path: filepath.Join(ctx.ConfigDir, recordsFile)}
		if err := rs.AddRequest(Request{Alias: "JIRA-22", ID: 4600, Server: "https://work.example.com", Created: time.Now().UTC()}); err != nil {
			t.Fatal(err)
		}
		mustEqual(t, complete(t, ctx, "review", "update", "JIRA-2"), "JIRA-22")
		mustContain(t, complete(t, ctx, "review", "update", "alias:J"), "alias:JIRA-22")
		mustContain(t, complete(t, ctx, "review", "update", "bug:JIRA-2"), "bug:JIRA-22")
	})
	t.Run("the alias commands' bug flags take the bug: forms", func(t *testing.T) {
		mustEqual(t, complete(t, ctx, "review", "alias", "add", "4567", "x", "--bug", "bug:JIRA-2"), "bug:JIRA-22")
		mustEqual(t, complete(t, ctx, "review", "alias", "edit", "p72-fix", "--drop-bug", "b"), "bug:JIRA-1", "bug:JIRA-22")
	})
	t.Run("the wrapper's --bug stays plain: rbt never takes a prefixed ID", func(t *testing.T) {
		mustEqual(t, complete(t, ctx, "rbt", "post", "--bug", "b"))
		mustEqual(t, complete(t, ctx, "rbt", "post", "--bug", "bug:"))
		mustEqual(t, complete(t, ctx, "rbt", "update", "--bug", "bug:"))
		mustEqual(t, complete(t, ctx, "rbt", "update", "p72-fix", "--bug", "b"))
		mustEqual(t, complete(t, ctx, "rbt", "post", "--bug", "JIRA-2"), "JIRA-22")
	})
	t.Run("prefixed candidates are sanitised like the plain ones", func(t *testing.T) {
		ctx := completeCtx(t)
		body := "schema: 1\nbugs:\n  - id: \"JIRA-\\u001b[31m9\"\n  - id: JIRA-7\nrequests:\n  - alias: \"bad\\u0007x\"\n    id: 9\n    server: https://work.example.com\n  - alias: good\n    id: 10\n    server: https://work.example.com\n"
		if err := os.WriteFile(filepath.Join(ctx.ConfigDir, recordsFile), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		mustEqual(t, complete(t, ctx, "review", "bug", "rm", "bug:"), "bug:JIRA-7")
		mustEqual(t, complete(t, ctx, "review", "alias", "rm", "alias:"), "alias:good")
	})
}

// TestCompleteBroken: a file that cannot be read or a wrapper started by hand is
// an empty answer, never an error or a message, and verbs still complete.
func TestCompleteBroken(t *testing.T) {
	ctx := completeCtx(t)
	for _, f := range []string{ctx.AddonConfig, filepath.Join(ctx.ConfigDir, recordsFile)} {
		if err := os.WriteFile(f, []byte("{{{ not yaml"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mustEqual(t, complete(t, ctx, "review", "profile", "use", ""))
	mustEqual(t, complete(t, ctx, "rbt", "--profile", ""))
	mustEqual(t, complete(t, ctx, "review", "alias", "rm", ""))
	mustEqual(t, complete(t, ctx, "review", "bug", "rm", ""))
	mustContain(t, complete(t, ctx, "rbt", ""), "post", "update")
	mustContain(t, complete(t, ctx, "review", "profile", ""), "add", "use")

	none := addonsdk.Context{}
	mustContain(t, complete(t, none, "review", ""), "update")
	mustEqual(t, complete(t, none, "review", "profile", "use", ""))
	mustEqual(t, complete(t, ctx, "other", ""))
	ans, err := Complete(ctx, "rbt", nil)
	if err != nil || len(ans.Candidates) != 0 {
		t.Errorf("no words: %v, %v", ans, err)
	}
}

// TestCompleteSanitised: a name edited into a file by hand that holds a control
// character or is far too long is never offered (T-04-35).
func TestCompleteSanitised(t *testing.T) {
	ctx := completeCtx(t)
	body := "schema: 1\nbugs:\n  - id: \"JIRA-\\u001b[31m9\"\n  - id: JIRA-7\nrequests: []\n"
	if err := os.WriteFile(filepath.Join(ctx.ConfigDir, recordsFile), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	got := complete(t, ctx, "review", "bug", "rm", "")
	for _, v := range got {
		if strings.ContainsRune(v, 0x1b) {
			t.Errorf("an escape reached the answer: %q", v)
		}
	}
	mustContain(t, got, "JIRA-7")
}
