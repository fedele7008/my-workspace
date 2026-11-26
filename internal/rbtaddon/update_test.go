package rbtaddon

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// updEnv is one `update` call over rbt profiles and one recorded request, with the
// rbt seams replaced (no rbt is run).
type updEnv struct {
	*wrapEnv
	records string
}

// newUpdEnv writes the profiles (the first is the default) and a records file with
// p72-fix = review request 4567 on recorded, and builds the App.
func newUpdEnv(t *testing.T, recorded string, ps ...Profile) *updEnv {
	t.Helper()
	dir := t.TempDir()
	profiles := &ProfileStore{Path: filepath.Join(dir, "rbt.yaml")}
	for _, p := range ps {
		if err := profiles.Add(p); err != nil {
			t.Fatal(err)
		}
	}
	if len(ps) > 0 {
		if err := profiles.SetDefault(ps[0].Name); err != nil {
			t.Fatal(err)
		}
	}
	e := &updEnv{wrapEnv: newWrapEnv(t, nil, nil, nil), records: filepath.Join(dir, recordsFile)}
	q := Request{Alias: "p72-fix", Server: recorded, ID: 4567, ServerSource: sourceProfile}
	if err := (&RecordStore{Path: e.records}).AddRequest(q); err != nil {
		t.Fatal(err)
	}
	e.a.Ctx = addonsdk.Context{AddonConfig: profiles.Path, ConfigDir: dir, CommandID: "review"}
	// No update test may reach the developer's terminal or open a prompt unasked.
	oldTTY, oldPrompt, oldPick := openTTY, runBugPrompt, pickStub
	t.Cleanup(func() { openTTY, runBugPrompt, pickStub = oldTTY, oldPrompt, oldPick })
	openTTY = func() (*os.File, error) { return nil, errors.New("no controlling terminal") }
	runBugPrompt = func(*os.File, string, []bugChoice) (string, error) {
		t.Error("the bug prompt opened, want it not to")
		return "skip", nil
	}
	pickStub = func(req protocol.PickRequest) (string, error) {
		t.Errorf("the picker opened (%q), want it not to", req.Title)
		return "", addonsdk.ErrCancelled
	}
	return e
}

// seedReq adds a request to the records file.
func (e *updEnv) seedReq(t *testing.T, q Request) {
	t.Helper()
	if q.ServerSource == "" {
		q.ServerSource = sourceProfile
	}
	if err := (&RecordStore{Path: e.records}).AddRequest(q); err != nil {
		t.Fatal(err)
	}
}

// pickAnswers makes the picker answer in turn and returns what it was asked.
func (e *updEnv) pickAnswers(t *testing.T, answers ...pickAnswer) *[]protocol.PickRequest {
	t.Helper()
	var asked []protocol.PickRequest
	pickStub = func(req protocol.PickRequest) (string, error) {
		asked = append(asked, req)
		if len(answers) == 0 {
			t.Errorf("the picker was asked %d times, want fewer", len(asked))
			return "", addonsdk.ErrCancelled
		}
		a := answers[0]
		answers = answers[1:]
		return a.id, a.err
	}
	return &asked
}

func (e *updEnv) recordBytes(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(e.records)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func (e *updEnv) argv(t *testing.T) []string {
	t.Helper()
	if len(e.execs) != 1 {
		t.Fatalf("rbt was started %d times (%+v), want once", len(e.execs), e.execs)
	}
	return e.execs[0].argv
}

func profileOn(name, server string) Profile {
	return Profile{Name: name, Server: server, Repository: "core"}
}

// TestUpdate: update <alias> posts `rbt post -r <id>` with the profile's options
// and never lands on a server other than the one recorded for the alias; an
// unknown server refuses; -r and -u in any spelling refuse; the records file is not
// written (RBT-07, D-26, T-04-23, T-04-24).
func TestUpdate(t *testing.T) {
	t.Run("the argv is post, the profile's options, then -r <id>, and never -u", func(t *testing.T) {
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		if rc := e.a.runUpdate([]string{"p72-fix"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		want := []string{"rbt", "post", "--server=https://rb.a", "--repository=core", "-r", "4567"}
		if got := e.argv(t); !slices.Equal(got, want) {
			t.Errorf("argv = %q, want %q", got, want)
		}
		for _, tok := range e.argv(t) {
			if tok == "-u" || tok == "--update" {
				t.Errorf("update used %s: %q", tok, e.argv(t))
			}
		}
		for _, line := range []string{"→ rbt profile work (default)\n", "→ updating review request 4567 on https://rb.a (p72-fix)\n"} {
			if !strings.Contains(e.stderr.String(), line) {
				t.Errorf("stderr = %q, want the line %q", e.stderr, line)
			}
		}
	})
	t.Run("the user's words follow -r <id> and keep their order", func(t *testing.T) {
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		if rc := e.a.runUpdate([]string{"p72-fix", "--summary", "second round", "HEAD~2..HEAD"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		want := []string{"rbt", "post", "--server=https://rb.a", "--repository=core", "-r", "4567", "--summary", "second round", "HEAD~2..HEAD"}
		if got := e.argv(t); !slices.Equal(got, want) {
			t.Errorf("argv = %q, want %q", got, want)
		}
	})
	t.Run("--bug is sent as one --bugs-closed, typed before or after the alias", func(t *testing.T) {
		want := []string{"rbt", "post", "--server=https://rb.a", "--repository=core", "--bugs-closed=A-1", "-r", "4567"}
		for _, args := range [][]string{
			{"p72-fix", "--bug", "A-1"},
			{"--bug", "A-1", "p72-fix"},
			{"p72-fix", "--no-bugs", "--bug", "A-1"},
			{"--no-bugs", "p72-fix", "--bug=A-1"},
		} {
			e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
			if rc := e.a.runUpdate(args); rc != 0 {
				t.Errorf("%q: rc = %d: %s", args, rc, e.stderr)
				continue
			}
			if got := e.argv(t); !slices.Equal(got, want) {
				t.Errorf("%q: argv = %q, want %q", args, got, want)
			}
		}
	})
	t.Run("--bug merges with the user's --bugs-closed and --no-bugs alone changes nothing", func(t *testing.T) {
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		if rc := e.a.runUpdate([]string{"p72-fix", "--bugs-closed", "X", "--bug", "A-1"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		want := []string{"rbt", "post", "--server=https://rb.a", "--repository=core", "--bugs-closed=X,A-1", "-r", "4567"}
		if got := e.argv(t); !slices.Equal(got, want) {
			t.Errorf("argv = %q, want %q", got, want)
		}
		e = newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		if rc := e.a.runUpdate([]string{"p72-fix", "--no-bugs"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		want = []string{"rbt", "post", "--server=https://rb.a", "--repository=core", "-r", "4567"}
		if got := e.argv(t); !slices.Equal(got, want) {
			t.Errorf("--no-bugs: argv = %q, want %q", got, want)
		}
	})
	t.Run("a recorded server spelled another way is the same server", func(t *testing.T) {
		for _, profile := range []string{"https://rb.a/", "https://RB.a", "https://rb.a:443", "HTTPS://rb.a:443/"} {
			e := newUpdEnv(t, "https://rb.a", profileOn("work", profile))
			if rc := e.a.runUpdate([]string{"p72-fix"}); rc != 0 {
				t.Errorf("profile server %q: rc = %d: %s", profile, rc, e.stderr)
			}
		}
		e := newUpdEnv(t, "https://RB.a:443/", profileOn("work", "https://rb.a"))
		if rc := e.a.runUpdate([]string{"p72-fix"}); rc != 0 {
			t.Errorf("recorded with the default port and a slash: rc = %d: %s", rc, e.stderr)
		}
	})
	t.Run("another profile server is refused naming both servers, the alias and the id", func(t *testing.T) {
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.b"))
		before := e.recordBytes(t)
		if rc := e.a.runUpdate([]string{"p72-fix"}); rc != 2 {
			t.Fatalf("rc = %d, want 2", rc)
		}
		got := e.stderr.String()
		for _, want := range []string{"p72-fix", "https://rb.a", "(review request 4567)", "rbt profile work", "https://rb.b"} {
			if !strings.Contains(got, want) {
				t.Errorf("stderr = %q, want it to name %q", got, want)
			}
		}
		if len(e.execs) != 0 {
			t.Errorf("rbt ran after the refusal: %+v", e.execs)
		}
		if e.recordBytes(t) != before {
			t.Error("a refused update wrote the records")
		}
	})
	t.Run("a --server on the line is the effective server and is not injected again", func(t *testing.T) {
		for _, form := range [][]string{
			{"--server", "https://rb.a"},
			{"--server=https://rb.a"},
			{"--serv=https://rb.a"},
			{"--server", "https://RB.a:443/"},
		} {
			e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.b"))
			if rc := e.a.runUpdate(append([]string{"p72-fix"}, form...)); rc != 0 {
				t.Errorf("%q: rc = %d: %s", form, rc, e.stderr)
				continue
			}
			want := slices.Concat([]string{"rbt", "post", "--repository=core", "-r", "4567"}, form)
			if got := e.argv(t); !slices.Equal(got, want) {
				t.Errorf("%q: argv = %q, want %q", form, got, want)
			}
		}
	})
	t.Run("a --server on the line for another server is refused even when the profile matches", func(t *testing.T) {
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		if rc := e.a.runUpdate([]string{"p72-fix", "--server", "https://rb.b"}); rc != 2 {
			t.Fatalf("rc = %d, want 2", rc)
		}
		if got := e.stderr.String(); !strings.Contains(got, "--server on the line posts to https://rb.b") || !strings.Contains(got, "https://rb.a") {
			t.Errorf("stderr = %q", got)
		}
		if len(e.execs) != 0 {
			t.Errorf("rbt ran: %+v", e.execs)
		}
	})
	t.Run("a --server rbt would not read as an option cannot be trusted", func(t *testing.T) {
		for _, args := range [][]string{
			{"p72-fix", "HEAD", "--server", "https://rb.a"},
			{"p72-fix", "--server"},
		} {
			e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
			if rc := e.a.runUpdate(args); rc != 2 {
				t.Errorf("%q: rc = %d, want 2", args, rc)
			}
			if len(e.execs) != 0 {
				t.Errorf("%q: rbt ran: %+v", args, e.execs)
			}
		}
	})
	t.Run("an unknown effective server refuses with the way out", func(t *testing.T) {
		e := newUpdEnv(t, "https://rb.a", Profile{Name: "blank"})
		if rc := e.a.runUpdate([]string{"p72-fix"}); rc != 2 {
			t.Fatalf("rc = %d, want 2", rc)
		}
		if got := e.stderr.String(); !strings.Contains(got, "cannot check the server for p72-fix: set server in rbt profile blank or pass --server") {
			t.Errorf("stderr = %q, want the set-server hint", got)
		}
		e = newUpdEnv(t, "https://rb.a")
		if rc := e.a.runUpdate([]string{"p72-fix"}); rc != 2 || !strings.Contains(e.stderr.String(), "no rbt profile applies here; pass --server URL") {
			t.Errorf("no profile: rc = %d, stderr = %q", rc, e.stderr)
		}
		e = newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		if rc := e.a.runUpdate([]string{"p72-fix", "--no-profile"}); rc != 2 || len(e.execs) != 0 {
			t.Errorf("--no-profile: rc = %d, execs = %+v, want a refusal", rc, e.execs)
		}
		e = newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.b"))
		if rc := e.a.runUpdate([]string{"p72-fix", "--no-profile", "--server", "https://rb.a"}); rc != 0 {
			t.Errorf("--no-profile with --server: rc = %d: %s", rc, e.stderr)
		}
		if got, want := e.argv(t), []string{"rbt", "post", "-r", "4567", "--server", "https://rb.a"}; !slices.Equal(got, want) {
			t.Errorf("argv = %q, want %q", got, want)
		}
	})
	for _, tc := range []struct {
		name string
		rest []string
	}{
		{"-r 9", []string{"-r", "9"}},
		{"-r9", []string{"-r9"}},
		{"--review-request-id=9", []string{"--review-request-id=9"}},
		{"--review-request-id 9", []string{"--review-request-id", "9"}},
		{"prefix --review-r 9", []string{"--review-r", "9"}},
		{"-u", []string{"-u"}},
		{"--update", []string{"--update"}},
		{"bundle -pu", []string{"-pu"}},
		{"-r after a revision", []string{"HEAD", "-r", "9"}},
	} {
		t.Run("user "+tc.name+" is refused before rbt runs", func(t *testing.T) {
			e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
			if rc := e.a.runUpdate(append([]string{"p72-fix"}, tc.rest...)); rc != 2 {
				t.Fatalf("rc = %d, want 2", rc)
			}
			if !strings.Contains(e.stderr.String(), "update sets -r itself; remove -r/-u from the arguments") {
				t.Errorf("stderr = %q", e.stderr)
			}
			if len(e.execs) != 0 {
				t.Errorf("rbt ran: %+v", e.execs)
			}
		})
	}
	t.Run("an option that only looks like -r is not refused", func(t *testing.T) {
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		if rc := e.a.runUpdate([]string{"p72-fix", "--summary=-r 9", "HEAD"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		if got := e.argv(t); got[len(got)-1] != "HEAD" || !slices.Contains(got, "--summary=-r 9") {
			t.Errorf("argv = %q, want the user's words kept", got)
		}
	})
	t.Run("two updates run rbt with the same words and write nothing", func(t *testing.T) {
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		before := e.recordBytes(t)
		var argvs [][]string
		for range 2 {
			e.execs = nil
			if rc := e.a.runUpdate([]string{"p72-fix", "HEAD"}); rc != 0 {
				t.Fatalf("rc = %d: %s", rc, e.stderr)
			}
			argvs = append(argvs, e.argv(t))
		}
		if !slices.Equal(argvs[0], argvs[1]) {
			t.Errorf("the two runs differ: %q and %q", argvs[0], argvs[1])
		}
		if e.recordBytes(t) != before {
			t.Error("update wrote the records")
		}
	})
	t.Run("no exact match opens the picker pre-filtered, and a usage error is still a usage error", func(t *testing.T) {
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		asked := e.pickAnswers(t, pickAnswer{err: addonsdk.ErrCancelled})
		if rc := e.a.runUpdate([]string{"nosuch"}); rc != 130 {
			t.Errorf("rc = %d, want 130 (the picker was cancelled)", rc)
		}
		if !strings.Contains(e.stderr.String(), "no review request alias or bug nosuch") || len(*asked) != 1 || (*asked)[0].Query != "nosuch" {
			t.Errorf("stderr = %q, asked %+v", e.stderr, *asked)
		}
		// no name at all now picks (TestUpdateNoArg); an option where the name
		// goes is still a usage error
		if rc := e.a.runUpdate([]string{"--summary", "x"}); rc != 2 {
			t.Errorf("an option where the alias goes: rc = %d, want 2", rc)
		}
		if len(e.execs) != 0 {
			t.Errorf("rbt ran: %+v", e.execs)
		}
	})
	t.Run("a whole search result line is the alias", func(t *testing.T) {
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		if rc := e.a.runUpdate([]string{"p72-fix\thttps://rb.a\t4567\tfix the thing"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		if got := e.argv(t); got[len(got)-1] != "4567" {
			t.Errorf("argv = %q", got)
		}
	})
	t.Run("the wrapper's own flags work before the alias and after it", func(t *testing.T) {
		for _, args := range [][]string{
			{"--dry-run", "p72-fix"},
			{"p72-fix", "--dry-run"},
		} {
			e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
			if rc := e.a.runUpdate(args); rc != 0 {
				t.Fatalf("%q: rc = %d: %s", args, rc, e.stderr)
			}
			if len(e.execs) != 0 {
				t.Errorf("%q: a dry run started rbt: %+v", args, e.execs)
			}
			out := e.a.Stdout.(interface{ String() string }).String()
			if want := "rbt post --server=https://rb.a --repository=core -r 4567\n"; out != want {
				t.Errorf("%q: stdout = %q, want %q", args, out, want)
			}
		}
		other := Profile{Name: "other", Server: "https://rb.a"}
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.b"), other)
		if rc := e.a.runUpdate([]string{"p72-fix", "-P", "other"}); rc != 0 {
			t.Errorf("-P other after the alias: rc = %d: %s", rc, e.stderr)
		}
		if got, want := e.argv(t), []string{"rbt", "post", "--server=https://rb.a", "-r", "4567"}; !slices.Equal(got, want) {
			t.Errorf("argv = %q, want %q", got, want)
		}
	})
	t.Run("the server rule refuses a request on another server whichever way it was chosen", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			args    []string
			answers []pickAnswer
		}{
			{"typed alias", []string{"p80-x"}, nil},
			{"alias: prefix", []string{"alias:p80-x"}, nil},
			{"picked with no name", nil, []pickAnswer{{id: "r:p80-x"}}},
			{"picked bug, then its request", nil, []pickAnswer{{id: "b:JIRA-5"}, {id: "r:p80-x"}}},
			{"bug: prefix, then its request", []string{"bug:JIRA-5"}, []pickAnswer{{id: "r:p80-x"}}},
		} {
			e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
			e.seedReq(t, Request{Alias: "p80-x", Server: "https://rb.b", ID: 4600, Bugs: []string{"JIRA-5"}})
			e.seedReq(t, Request{Alias: "p80-y", Server: "https://rb.a", ID: 4601, Bugs: []string{"JIRA-5"}})
			if tc.answers != nil {
				e.pickAnswers(t, tc.answers...)
			}
			if rc := e.a.runUpdate(tc.args); rc != 2 {
				t.Errorf("%s: rc = %d, want 2 (%s)", tc.name, rc, e.stderr)
			}
			if !strings.Contains(e.stderr.String(), "p80-x belongs to https://rb.b (review request 4600)") || len(e.execs) != 0 {
				t.Errorf("%s: stderr = %q, execs %+v", tc.name, e.stderr, e.execs)
			}
		}
	})
	t.Run("help is the update spec's help", func(t *testing.T) {
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		for _, args := range [][]string{{"-h"}, {"--help"}, {"help"}} {
			e.a.Stdout.(interface{ Reset() }).Reset()
			if rc := e.a.runUpdate(args); rc != 0 {
				t.Errorf("%q: rc = %d", args, rc)
			}
			out := e.a.Stdout.(interface{ String() string }).String()
			for _, want := range []string{
				"usage: review update [<alias or bug>] [--bug ID]... [--no-bugs]",
				"update JIRA-1234",
				"update p72-fix --bug JIRA-1240 --dry-run",
				"--bugs-closed",
			} {
				if !strings.Contains(out, want) {
					t.Errorf("%q: stdout lacks %q: %s", args, want, out)
				}
			}
		}
		if len(e.execs) != 0 {
			t.Errorf("rbt ran: %+v", e.execs)
		}
	})
}

// sectionTitles are the titles of a sectioned picker request, in order.
func sectionTitles(req protocol.PickRequest) []string {
	var out []string
	for _, s := range req.Sections {
		out = append(out, s.Title)
	}
	return out
}

// sectionIDs are the item ids of each section of a picker request.
func sectionIDs(req protocol.PickRequest) [][]string {
	var out [][]string
	for _, s := range req.Sections {
		var ids []string
		for _, it := range s.Items {
			ids = append(ids, it.ID)
		}
		out = append(out, ids)
	}
	return out
}

// TestUpdateNoArg (D-04): `update` with no name opens the sectioned picker over
// every saved review request and bug; a picked bug resolves its requests (one
// runs, several open a flat second picker); without a terminal it exits 75 and
// runs nothing.
func TestUpdateNoArg(t *testing.T) {
	// p72-fix (4567, unfiled), p73-ui (4570) under JIRA-1, p73-api (4571) and
	// p74 (4572) under JIRA-2.
	seeded := func(t *testing.T) *updEnv {
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		e.seedReq(t, Request{Alias: "p73-ui", Server: "https://rb.a", ID: 4570, Bugs: []string{"JIRA-1"}})
		e.seedReq(t, Request{Alias: "p73-api", Server: "https://rb.a", ID: 4571, Bugs: []string{"JIRA-2"}})
		e.seedReq(t, Request{Alias: "p74", Server: "https://rb.a", ID: 4572, Bugs: []string{"JIRA-2"}})
		return e
	}
	tail := func(t *testing.T, e *updEnv) []string {
		t.Helper()
		argv := e.argv(t)
		return argv[len(argv)-2:]
	}

	t.Run("the picker shows both sections with an empty query; a request runs", func(t *testing.T) {
		e := seeded(t)
		asked := e.pickAnswers(t, pickAnswer{id: "r:p72-fix"})
		if rc := e.a.runUpdate(nil); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		if len(*asked) != 1 {
			t.Fatalf("the picker was asked %d times, want once", len(*asked))
		}
		req := (*asked)[0]
		if got, want := sectionTitles(req), []string{"review requests", "bugs"}; !slices.Equal(got, want) {
			t.Fatalf("sections = %v, want %v", got, want)
		}
		want := [][]string{{"r:p72-fix", "r:p73-ui", "r:p73-api", "r:p74"}, {"b:JIRA-1", "b:JIRA-2"}}
		if got := sectionIDs(req); !reflect.DeepEqual(got, want) {
			t.Errorf("section rows = %v, want %v", got, want)
		}
		if req.Query != "" || req.Prompt != "> " || len(req.Items) != 0 || req.Header != nil {
			t.Errorf("request = %+v", req)
		}
		if strings.Contains(e.stderr.String(), "no review request alias") {
			t.Errorf("stderr = %q, want no no-match line without a name", e.stderr)
		}
		if got := tail(t, e); !slices.Equal(got, []string{"-r", "4567"}) {
			t.Errorf("argv tail = %q, want -r 4567", got)
		}
	})

	t.Run("a picked bug with one request runs it", func(t *testing.T) {
		e := seeded(t)
		asked := e.pickAnswers(t, pickAnswer{id: "b:JIRA-1"})
		if rc := e.a.runUpdate(nil); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		if len(*asked) != 1 {
			t.Fatalf("the picker was asked %d times, want once", len(*asked))
		}
		if got := tail(t, e); !slices.Equal(got, []string{"-r", "4570"}) {
			t.Errorf("argv tail = %q, want -r 4570", got)
		}
	})

	t.Run("a picked bug with two requests asks a flat second picker over those two", func(t *testing.T) {
		e := seeded(t)
		asked := e.pickAnswers(t, pickAnswer{id: "b:JIRA-2"}, pickAnswer{id: "r:p74"})
		if rc := e.a.runUpdate(nil); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		if len(*asked) != 2 {
			t.Fatalf("the picker was asked %d times, want twice", len(*asked))
		}
		second := (*asked)[1]
		var ids []string
		for _, it := range second.Items {
			ids = append(ids, it.ID)
		}
		if !slices.Equal(ids, []string{"r:p73-api", "r:p74"}) || second.Title != "JIRA-2 requests" ||
			!slices.Equal(second.Header, requestSectionHeader) || len(second.Sections) != 0 || second.Query != "" {
			t.Errorf("second picker = %+v", second)
		}
		if got := tail(t, e); !slices.Equal(got, []string{"-r", "4572"}) {
			t.Errorf("argv tail = %q, want -r 4572", got)
		}
	})

	t.Run("a picked bug with no requests is refused", func(t *testing.T) {
		e := seeded(t)
		if err := (&RecordStore{Path: e.records}).AddBug(Bug{ID: "JIRA-4"}); err != nil {
			t.Fatal(err)
		}
		e.pickAnswers(t, pickAnswer{id: "b:JIRA-4"})
		if rc := e.a.runUpdate(nil); rc != 2 {
			t.Fatalf("rc = %d, want 2", rc)
		}
		if got := e.stderr.String(); !strings.Contains(got, "bug JIRA-4 has no review requests; see review bug show JIRA-4") || len(e.execs) != 0 {
			t.Errorf("stderr = %q, execs %+v", got, e.execs)
		}
	})

	t.Run("without a terminal it exits 75 and runs nothing; a cancel exits 130", func(t *testing.T) {
		for _, tc := range []struct {
			err  error
			want int
		}{{addonsdk.ErrNoTTY, 75}, {addonsdk.ErrCancelled, 130}} {
			e := seeded(t)
			e.pickAnswers(t, pickAnswer{err: tc.err})
			if rc := e.a.runUpdate(nil); rc != tc.want {
				t.Errorf("rc = %d, want %d", rc, tc.want)
			}
			if len(e.execs) != 0 {
				t.Errorf("rbt ran: %+v", e.execs)
			}
		}
	})

	t.Run("--dry-run with no name picks, then prints the dry run", func(t *testing.T) {
		e := seeded(t)
		e.pickAnswers(t, pickAnswer{id: "r:p72-fix"})
		if rc := e.a.runUpdate([]string{"--dry-run"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		out := e.a.Stdout.(interface{ String() string }).String()
		if want := "rbt post --server=https://rb.a --repository=core -r 4567\n"; out != want || len(e.execs) != 0 {
			t.Errorf("stdout = %q (want %q), execs %+v", out, want, e.execs)
		}
	})

	t.Run("an empty store points at alias add without a picker, exit 1", func(t *testing.T) {
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		if err := os.Remove(e.records); err != nil {
			t.Fatal(err)
		}
		if rc := e.a.runUpdate(nil); rc != 1 {
			t.Fatalf("rc = %d, want 1", rc)
		}
		if got := e.stderr.String(); !strings.Contains(got, "review update: no review request aliases yet; see review alias add") {
			t.Errorf("stderr = %q", got)
		}
	})
}

// TestUpdateResolve: `update X` finds the request by alias, then by bug ID, and
// asks the core picker when that does not name exactly one request (D-11).
func TestUpdateResolve(t *testing.T) {
	two := func(t *testing.T) *updEnv {
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		e.seedReq(t, Request{Alias: "p73-ui", Server: "https://rb.a", ID: 4570, Bugs: []string{"JIRA-2"}})
		e.seedReq(t, Request{Alias: "p73-api", Server: "https://rb.a", ID: 4571, Bugs: []string{"JIRA-2"}})
		return e
	}
	idsOfReq := func(req protocol.PickRequest) []string {
		var ids []string
		for _, it := range req.Items {
			ids = append(ids, it.ID)
		}
		return ids
	}

	t.Run("a unique bug updates its request without asking", func(t *testing.T) {
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		e.seedReq(t, Request{Alias: "p73-ui", Server: "https://rb.a", ID: 4570, Bugs: []string{"JIRA-1"}})
		if rc := e.a.runUpdate([]string{"JIRA-1"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		argv := e.argv(t)
		if got := argv[len(argv)-2:]; !slices.Equal(got, []string{"-r", "4570"}) {
			t.Errorf("argv = %q, want -r 4570", argv)
		}
	})

	t.Run("a bug with several requests opens the picker on exactly those", func(t *testing.T) {
		e := two(t)
		asked := e.pickAnswers(t, pickAnswer{id: "r:p73-api"})
		if rc := e.a.runUpdate([]string{"JIRA-2"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		if len(*asked) != 1 {
			t.Fatalf("the picker was asked %d times, want once", len(*asked))
		}
		req := (*asked)[0]
		if got, want := idsOfReq(req), []string{"r:p73-ui", "r:p73-api"}; !slices.Equal(got, want) {
			t.Errorf("rows = %v, want %v", got, want)
		}
		if req.Query != "" || req.Title != "JIRA-2 requests" || req.Prompt != "> " || len(req.Sections) != 0 ||
			!slices.Equal(req.Header, requestSectionHeader) {
			t.Errorf("request = %+v", req)
		}
		argv := e.argv(t)
		if got := argv[len(argv)-2:]; !slices.Equal(got, []string{"-r", "4571"}) {
			t.Errorf("argv = %q, want -r 4571", argv)
		}
	})

	// clash is a name that is both an alias (JIRA-3, request 4580) and a bug
	// (JIRA-3, holding p74 = request 4581).
	clash := func(t *testing.T) *updEnv {
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		e.seedReq(t, Request{Alias: "JIRA-3", Server: "https://rb.a", ID: 4580})
		e.seedReq(t, Request{Alias: "p74", Server: "https://rb.a", ID: 4581, Bugs: []string{"JIRA-3"}})
		return e
	}
	lastTwo := func(t *testing.T, e *updEnv) []string {
		t.Helper()
		argv := e.argv(t)
		return argv[len(argv)-2:]
	}

	t.Run("a name that is an alias and a bug shows two sections: the alias's request and the bug (D-12)", func(t *testing.T) {
		e := clash(t)
		asked := e.pickAnswers(t, pickAnswer{id: "r:JIRA-3"})
		if rc := e.a.runUpdate([]string{"JIRA-3"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		if len(*asked) != 1 {
			t.Fatalf("the picker was asked %d times, want once", len(*asked))
		}
		req := (*asked)[0]
		if got, want := sectionTitles(req), []string{"review requests", "bugs"}; !slices.Equal(got, want) {
			t.Fatalf("sections = %v, want %v", got, want)
		}
		if got, want := sectionIDs(req), [][]string{{"r:JIRA-3"}, {"b:JIRA-3"}}; !reflect.DeepEqual(got, want) {
			t.Errorf("section rows = %v, want %v", got, want)
		}
		if !slices.Equal(req.Sections[0].Header, requestSectionHeader) || !slices.Equal(req.Sections[1].Header, bugSectionHeader) {
			t.Errorf("headers = %q / %q", req.Sections[0].Header, req.Sections[1].Header)
		}
		if req.Query != "" || len(req.Items) != 0 {
			t.Errorf("query %q, flat items %v", req.Query, req.Items)
		}
		if strings.Contains(e.stderr.String(), "no review request alias") {
			t.Errorf("stderr = %q, want no no-match line for a clash", e.stderr)
		}
		if got := lastTwo(t, e); !slices.Equal(got, []string{"-r", "4580"}) {
			t.Errorf("argv tail = %q, want -r 4580", got)
		}
	})

	t.Run("picking the bug in a clash runs its one request", func(t *testing.T) {
		e := clash(t)
		asked := e.pickAnswers(t, pickAnswer{id: "b:JIRA-3"})
		if rc := e.a.runUpdate([]string{"JIRA-3"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		if len(*asked) != 1 {
			t.Fatalf("the picker was asked %d times, want once", len(*asked))
		}
		if got := lastTwo(t, e); !slices.Equal(got, []string{"-r", "4581"}) {
			t.Errorf("argv tail = %q, want -r 4581", got)
		}
	})

	t.Run("picking the bug in a clash with several requests opens a flat second picker", func(t *testing.T) {
		e := clash(t)
		e.seedReq(t, Request{Alias: "p75", Server: "https://rb.a", ID: 4582, Bugs: []string{"JIRA-3"}})
		asked := e.pickAnswers(t, pickAnswer{id: "b:JIRA-3"}, pickAnswer{id: "r:p75"})
		if rc := e.a.runUpdate([]string{"JIRA-3"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		if len(*asked) != 2 {
			t.Fatalf("the picker was asked %d times, want twice", len(*asked))
		}
		second := (*asked)[1]
		if got, want := idsOfReq(second), []string{"r:p74", "r:p75"}; !slices.Equal(got, want) || second.Title != "JIRA-3 requests" || len(second.Sections) != 0 {
			t.Errorf("second picker = %+v", second)
		}
		if got := lastTwo(t, e); !slices.Equal(got, []string{"-r", "4582"}) {
			t.Errorf("argv tail = %q, want -r 4582", got)
		}
	})

	t.Run("alias: uses only the alias, without a picker (D-15)", func(t *testing.T) {
		e := clash(t)
		if rc := e.a.runUpdate([]string{"alias:JIRA-3"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		if got := lastTwo(t, e); !slices.Equal(got, []string{"-r", "4580"}) {
			t.Errorf("argv tail = %q, want -r 4580", got)
		}
	})

	t.Run("bug: uses only the bug (D-15)", func(t *testing.T) {
		e := clash(t)
		if rc := e.a.runUpdate([]string{"bug:JIRA-3"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		if got := lastTwo(t, e); !slices.Equal(got, []string{"-r", "4581"}) {
			t.Errorf("argv tail = %q, want -r 4581", got)
		}
	})

	t.Run("a search line for a bug resolves the bug", func(t *testing.T) {
		e := clash(t)
		if rc := e.a.runUpdate([]string{"bug:JIRA-3\tfix the login crash"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		if got := lastTwo(t, e); !slices.Equal(got, []string{"-r", "4581"}) {
			t.Errorf("argv tail = %q, want -r 4581", got)
		}
	})

	t.Run("alias: or bug: with no such name opens only that section, pre-filtered", func(t *testing.T) {
		for _, tc := range []struct {
			arg, line, title, query string
		}{
			{"alias:nope", "no review request alias nope\n", "review requests", "nope"},
			{"bug:nope", "no bug nope\n", "bugs", "nope"},
			{"alias:JIRA-2", "no review request alias JIRA-2\n", "review requests", "JIRA-2"},
		} {
			e := two(t)
			asked := e.pickAnswers(t, pickAnswer{err: addonsdk.ErrNoTTY})
			if rc := e.a.runUpdate([]string{tc.arg}); rc != 75 {
				t.Errorf("%s: rc = %d, want 75", tc.arg, rc)
			}
			if !strings.Contains(e.stderr.String(), tc.line) {
				t.Errorf("%s: stderr = %q, want %q", tc.arg, e.stderr, tc.line)
			}
			if len(*asked) != 1 {
				t.Errorf("%s: the picker was asked %d times, want once", tc.arg, len(*asked))
				continue
			}
			req := (*asked)[0]
			if got := sectionTitles(req); !slices.Equal(got, []string{tc.title}) || req.Query != tc.query {
				t.Errorf("%s: sections %v query %q, want [%s] %q", tc.arg, got, req.Query, tc.title, tc.query)
			}
			if len(e.execs) != 0 {
				t.Errorf("%s: rbt ran", tc.arg)
			}
		}
	})

	t.Run("an alias that is also the bug of its own request needs no question", func(t *testing.T) {
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		e.seedReq(t, Request{Alias: "JIRA-3", Server: "https://rb.a", ID: 4580, Bugs: []string{"JIRA-3"}})
		if rc := e.a.runUpdate([]string{"JIRA-3"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
	})

	t.Run("no exact match says so and opens the picker over every request with the text as the query", func(t *testing.T) {
		e := two(t)
		asked := e.pickAnswers(t, pickAnswer{id: "r:p72-fix"})
		if rc := e.a.runUpdate([]string{"fix"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		if !strings.Contains(e.stderr.String(), "no review request alias or bug fix\n") {
			t.Errorf("stderr = %q", e.stderr)
		}
		if len(*asked) != 1 {
			t.Fatalf("the picker was asked %d times, want once", len(*asked))
		}
		req := (*asked)[0]
		if got, want := sectionIDs(req), [][]string{{"r:p72-fix", "r:p73-ui", "r:p73-api"}, {"b:JIRA-2"}}; req.Query != "fix" || !reflect.DeepEqual(got, want) {
			t.Errorf("query %q section rows %v, want %v", req.Query, got, want)
		}
		argv := e.argv(t)
		if got := argv[len(argv)-2:]; !slices.Equal(got, []string{"-r", "4567"}) {
			t.Errorf("argv = %q", argv)
		}
	})

	t.Run("no requests at all points at alias add, exit 1 like every other empty pick", func(t *testing.T) {
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		if err := os.Remove(e.records); err != nil {
			t.Fatal(err)
		}
		if rc := e.a.runUpdate([]string{"anything"}); rc != 1 {
			t.Fatalf("rc = %d, want 1", rc)
		}
		if got := e.stderr.String(); !strings.Contains(got, "no review request aliases yet; see review alias add") {
			t.Errorf("stderr = %q", got)
		}
	})

	t.Run("a bug with no requests is refused", func(t *testing.T) {
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		if err := (&RecordStore{Path: e.records}).AddBug(Bug{ID: "JIRA-4"}); err != nil {
			t.Fatal(err)
		}
		if rc := e.a.runUpdate([]string{"JIRA-4"}); rc != 2 {
			t.Fatalf("rc = %d, want 2", rc)
		}
		if got := e.stderr.String(); !strings.Contains(got, "bug JIRA-4 has no review requests; see review bug show JIRA-4") {
			t.Errorf("stderr = %q", got)
		}
		if len(e.execs) != 0 {
			t.Errorf("rbt ran: %+v", e.execs)
		}
	})

	t.Run("without a terminal every picker case exits 75 and rbt does not run; a cancel exits 130", func(t *testing.T) {
		for _, tc := range []struct {
			name, arg string
			err       error
			want      int
		}{
			{"several requests", "JIRA-2", addonsdk.ErrNoTTY, 75},
			{"no match", "zzz", addonsdk.ErrNoTTY, 75},
			{"cancel", "JIRA-2", addonsdk.ErrCancelled, 130},
		} {
			e := two(t)
			e.pickAnswers(t, pickAnswer{err: tc.err})
			if rc := e.a.runUpdate([]string{tc.arg}); rc != tc.want {
				t.Errorf("%s: rc = %d, want %d", tc.name, rc, tc.want)
			}
			if len(e.execs) != 0 {
				t.Errorf("%s: rbt ran: %+v", tc.name, e.execs)
			}
		}
	})

	t.Run("an unknown picker answer is exit 1", func(t *testing.T) {
		e := two(t)
		e.pickAnswers(t, pickAnswer{id: "r:ghost"})
		if rc := e.a.runUpdate([]string{"JIRA-2"}); rc != 1 {
			t.Fatalf("rc = %d, want 1", rc)
		}
		if !strings.Contains(e.stderr.String(), "review update: the picker returned an unknown choice") || len(e.execs) != 0 {
			t.Errorf("stderr = %q, execs %+v", e.stderr, e.execs)
		}
	})

	t.Run("the server rule applies to the chosen request", func(t *testing.T) {
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		e.seedReq(t, Request{Alias: "p80-x", Server: "https://rb.b", ID: 4600, Bugs: []string{"JIRA-5"}})
		e.seedReq(t, Request{Alias: "p80-y", Server: "https://rb.a", ID: 4601, Bugs: []string{"JIRA-5"}})
		e.pickAnswers(t, pickAnswer{id: "r:p80-x"})
		if rc := e.a.runUpdate([]string{"JIRA-5"}); rc != 2 {
			t.Fatalf("rc = %d, want 2", rc)
		}
		got := e.stderr.String()
		for _, want := range []string{"p80-x", "https://rb.b", "(review request 4600)", "https://rb.a"} {
			if !strings.Contains(got, want) {
				t.Errorf("stderr = %q, want %q", got, want)
			}
		}
		if len(e.execs) != 0 {
			t.Errorf("rbt ran: %+v", e.execs)
		}
	})

	t.Run("a unique bug on another server is refused too", func(t *testing.T) {
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		e.seedReq(t, Request{Alias: "p80-x", Server: "https://rb.b", ID: 4600, Bugs: []string{"JIRA-5"}})
		if rc := e.a.runUpdate([]string{"JIRA-5"}); rc != 2 || len(e.execs) != 0 {
			t.Fatalf("rc = %d, execs %+v", rc, e.execs)
		}
	})
}

// fileUnderBugs sets the bugs p72-fix is filed under.
func (e *updEnv) fileUnderBugs(t *testing.T, bugs ...string) {
	t.Helper()
	if _, _, err := (&RecordStore{Path: e.records}).updateRequest("p72-fix", func(r *Request) error {
		r.Bugs = bugs
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// answerPost makes rbt's child answer like a finished post of review request 4567.
func (e *updEnv) answerPost() {
	runChildFn = func(path string, argv, envv []string, tee bool) (int, []byte, error) {
		e.execs = append(e.execs, execCall{path: path, argv: slices.Clone(argv), env: slices.Clone(envv)})
		return 0, post("4567", "https://rb.a"), nil
	}
}

func (e *updEnv) recordBugs(t *testing.T) []string {
	t.Helper()
	recs, _, err := (&RecordStore{Path: e.records}).Load()
	if err != nil {
		t.Fatal(err)
	}
	q, _ := recs.byAlias("p72-fix")
	return q.Bugs
}

// TestUpdateBugs: update sends the record's bugs to rbt (RBTX-01, D-12), merged
// with the user's, skippable with --no-bugs; a plain post -r gets nothing (D-13); a
// new bug on update is handled like any post to a saved request (D-06 to D-08).
func TestUpdateBugs(t *testing.T) {
	base := []string{"rbt", "post", "--server=https://rb.a", "--repository=core"}
	filed := func(t *testing.T, bugs ...string) *updEnv {
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		e.fileUnderBugs(t, bugs...)
		return e
	}

	t.Run("a filed request sends its bugs, and a dry run names the record", func(t *testing.T) {
		e := filed(t, "JIRA-1")
		if rc := e.a.runUpdate([]string{"p72-fix"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		if got, want := e.argv(t), append(slices.Clone(base), "--bugs-closed=JIRA-1", "-r", "4567"); !slices.Equal(got, want) {
			t.Errorf("argv = %q, want %q", got, want)
		}
		e = filed(t, "JIRA-1")
		if rc := e.a.runUpdate([]string{"p72-fix", "--dry-run"}); rc != 0 {
			t.Fatalf("dry run rc = %d: %s", rc, e.stderr)
		}
		if !strings.Contains(e.stderr.String(), "injected: --bugs-closed=JIRA-1 (record p72-fix)\n") {
			t.Errorf("stderr = %q", e.stderr)
		}
		if out := e.a.Stdout.(interface{ String() string }).String(); out != "rbt post --server=https://rb.a --repository=core --bugs-closed=JIRA-1 -r 4567\n" {
			t.Errorf("stdout = %q", out)
		}
	})

	t.Run("an unfiled request gets nothing", func(t *testing.T) {
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		if rc := e.a.runUpdate([]string{"p72-fix"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		if got, want := e.argv(t), append(slices.Clone(base), "-r", "4567"); !slices.Equal(got, want) {
			t.Errorf("argv = %q, want %q", got, want)
		}
	})

	t.Run("the record's bugs merge with the user's --bugs-closed and --bug", func(t *testing.T) {
		e := filed(t, "JIRA-1")
		e.answerPost()
		if rc := e.a.runUpdate([]string{"p72-fix", "--bug", "JIRA-9", "--bugs-closed=JIRA-1", "--dry-run"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		if got := e.stderr.String(); !strings.Contains(got, "injected: --bugs-closed=JIRA-1,JIRA-9 (record p72-fix + --bugs-closed + --bug)\n") {
			t.Errorf("stderr = %q", got)
		}
	})

	t.Run("--no-bugs skips the record's bugs, explicit IDs still go", func(t *testing.T) {
		e := filed(t, "JIRA-1")
		if rc := e.a.runUpdate([]string{"p72-fix", "--no-bugs"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		if got, want := e.argv(t), append(slices.Clone(base), "-r", "4567"); !slices.Equal(got, want) {
			t.Errorf("--no-bugs: argv = %q, want %q", got, want)
		}
		e = filed(t, "JIRA-1")
		if rc := e.a.runUpdate([]string{"p72-fix", "--no-bugs", "--bug", "JIRA-9", "--dry-run"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		if got := e.stderr.String(); !strings.Contains(got, "injected: --bugs-closed=JIRA-9 (--bug)\n") || strings.Contains(got, "JIRA-1") {
			t.Errorf("stderr = %q", got)
		}
	})

	t.Run("an old recorded ID starting with - is still sent and kept, and not reported (WR-02)", func(t *testing.T) {
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		data := strings.Replace(e.recordBytes(t), "    server_source: profile\n", "    server_source: profile\n    bugs:\n      - -x\n", 1)
		if err := os.WriteFile(e.records, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := e.recordBugs(t); !slices.Equal(got, []string{"-x"}) {
			t.Fatalf("seeded record bugs = %q, want [-x]\n%s", got, data)
		}
		e.answerPost()
		if rc := e.a.runUpdate([]string{"p72-fix"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		if got, want := e.argv(t), append(slices.Clone(base), "--bugs-closed=-x", "-r", "4567"); !slices.Equal(got, want) {
			t.Errorf("argv = %q, want %q", got, want)
		}
		if strings.Contains(e.stderr.String(), "not recording") {
			t.Errorf("stderr = %q, want no not-recording line for an ID the record holds", e.stderr)
		}
		if got := e.recordBugs(t); !slices.Equal(got, []string{"-x"}) {
			t.Errorf("record bugs = %q, want [-x] kept", got)
		}
		// review update -x still does not take the ID: it is no alias and comes first
		if rc := e.a.runUpdate([]string{"-x"}); rc != 2 {
			t.Errorf("update -x: rc = %d, want 2", rc)
		}
	})

	t.Run("an ID rbt would split is not sent, and one line says so", func(t *testing.T) {
		e := filed(t, "A B", "JIRA-1", "C,D")
		if rc := e.a.runUpdate([]string{"p72-fix"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		if got, want := e.argv(t), append(slices.Clone(base), "--bugs-closed=JIRA-1", "-r", "4567"); !slices.Equal(got, want) {
			t.Errorf("argv = %q, want %q", got, want)
		}
		for _, want := range []string{
			"not sending bug ID A B from p72-fix: rbt would split it at the space or comma\n",
			"not sending bug ID C,D from p72-fix: rbt would split it at the space or comma\n",
		} {
			if !strings.Contains(e.stderr.String(), want) {
				t.Errorf("stderr = %q, want %q", e.stderr, want)
			}
		}
	})

	t.Run("only split-unsafe IDs: nothing is sent", func(t *testing.T) {
		e := filed(t, "A B")
		if rc := e.a.runUpdate([]string{"p72-fix"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		for _, tok := range e.argv(t) {
			if strings.HasPrefix(tok, "--bugs-closed") {
				t.Errorf("argv = %q, want no --bugs-closed", e.argv(t))
			}
		}
	})

	t.Run("a plain post -r gets no auto-fill", func(t *testing.T) {
		e := filed(t, "JIRA-1")
		e.answerPost()
		if rc := e.a.wrap([]string{"post", "-r", "4567"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		for _, tok := range e.argv(t) {
			if strings.HasPrefix(tok, "--bugs-closed") {
				t.Errorf("argv = %q, want no --bugs-closed (D-13)", e.argv(t))
			}
		}
	})

	t.Run("a profile --bugs-closed extra stays a default next to a filed record", func(t *testing.T) {
		p := profileOn("work", "https://rb.a")
		p.Extra = []string{"--bugs-closed=7"}
		e := newUpdEnv(t, "https://rb.a", p)
		e.fileUnderBugs(t, "JIRA-1")
		if rc := e.a.runUpdate([]string{"p72-fix"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		var tokens []string
		for _, tok := range e.argv(t) {
			if strings.HasPrefix(tok, "--bugs-closed") {
				tokens = append(tokens, tok)
			}
		}
		if !slices.Equal(tokens, []string{"--bugs-closed=JIRA-1"}) {
			t.Errorf("bug tokens = %q, argv %q", tokens, e.argv(t))
		}
	})

	t.Run("a new bug on update without a terminal is appended (D-06)", func(t *testing.T) {
		e := filed(t, "JIRA-1")
		e.answerPost()
		if rc := e.a.runUpdate([]string{"p72-fix", "--bug", "JIRA-9"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		if got, want := e.argv(t), append(slices.Clone(base), "--bugs-closed=JIRA-1,JIRA-9", "-r", "4567"); !slices.Equal(got, want) {
			t.Errorf("argv = %q, want %q", got, want)
		}
		if got := e.recordBugs(t); !slices.Equal(got, []string{"JIRA-1", "JIRA-9"}) {
			t.Errorf("record bugs = %v", got)
		}
		for _, want := range []string{"created bug JIRA-9 (see review bug edit)\n", "p72-fix: filed under JIRA-9\n"} {
			if !strings.Contains(e.stderr.String(), want) {
				t.Errorf("stderr = %q, want %q", e.stderr, want)
			}
		}
	})

	t.Run("a new bug on update asks on a terminal: append, replace, skip (D-06)", func(t *testing.T) {
		for _, tc := range []struct {
			choice string
			args   []string
			want   []string
		}{
			{"append", []string{"p72-fix", "--bug", "JIRA-9"}, []string{"JIRA-1", "OLD-2", "JIRA-9"}},
			{"replace", []string{"p72-fix", "--no-bugs", "--bug", "JIRA-9"}, []string{"JIRA-9"}},
			{"skip", []string{"p72-fix", "--bug", "JIRA-9"}, []string{"JIRA-1", "OLD-2"}},
		} {
			e := filed(t, "JIRA-1", "OLD-2")
			e.answerPost()
			var title string
			openTTY = func() (*os.File, error) { return os.Open(os.DevNull) }
			runBugPrompt = func(_ *os.File, ttl string, _ []bugChoice) (string, error) {
				title = ttl
				return tc.choice, nil
			}
			if rc := e.a.runUpdate(tc.args); rc != 0 {
				t.Fatalf("%s: rc = %d: %s", tc.choice, rc, e.stderr)
			}
			if got := e.recordBugs(t); !slices.Equal(got, tc.want) {
				t.Errorf("%s: record bugs = %v, want %v", tc.choice, got, tc.want)
			}
			if !strings.Contains(title, "4567") || !strings.Contains(title, "p72-fix") {
				t.Errorf("%s: prompt title = %q, want it to name 4567 and p72-fix", tc.choice, title)
			}
		}
	})

	t.Run("nothing new on update stays silent and writes nothing (D-07, D-08)", func(t *testing.T) {
		e := filed(t, "JIRA-1")
		e.answerPost()
		before := e.recordBytes(t)
		if rc := e.a.runUpdate([]string{"p72-fix"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		got := e.stderr.String()
		for _, bad := range []string{"filed under", "created bug", "not sending"} {
			if strings.Contains(got, bad) {
				t.Errorf("stderr = %q, want nothing about bugs (%q)", got, bad)
			}
		}
		if e.recordBytes(t) != before {
			t.Error("the records file changed")
		}
	})
}
