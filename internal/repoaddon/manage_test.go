package repoaddon

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// stubPick answers the core picker with answer and records every request it got.
func stubPick(t *testing.T, answer func(protocol.PickRequest) (string, error)) *[]protocol.PickRequest {
	t.Helper()
	var reqs []protocol.PickRequest
	old := pickFn
	pickFn = func(_ *App, req protocol.PickRequest) (string, error) {
		reqs = append(reqs, req)
		return answer(req)
	}
	t.Cleanup(func() { pickFn = old })
	return &reqs
}

// pickNoTTY makes the core picker answer "no terminal", as it does in a script.
func pickNoTTY(t *testing.T) *[]protocol.PickRequest {
	t.Helper()
	return stubPick(t, func(protocol.PickRequest) (string, error) { return "", addonsdk.ErrNoTTY })
}

// itemIDs are the IDs of a pick request's items, in order.
func itemIDs(req protocol.PickRequest) []string {
	ids := make([]string, len(req.Items))
	for i, it := range req.Items {
		ids[i] = it.ID
	}
	return ids
}

// ttyOK makes openTTY succeed (with a file that is not a terminal: confirmRm is
// stubbed too, so nothing reads it).
func ttyOK(t *testing.T) {
	t.Helper()
	old := openTTY
	openTTY = func() (*os.File, error) { return os.Open(os.DevNull) }
	t.Cleanup(func() { openTTY = old })
}

// stubConfirm answers confirmRm with ok and err and records every prompt.
func stubConfirm(t *testing.T, ok bool, err error) *[]string {
	t.Helper()
	var prompts []string
	old := confirmRm
	confirmRm = func(prompt string) (bool, error) {
		prompts = append(prompts, prompt)
		return ok, err
	}
	t.Cleanup(func() { confirmRm = old })
	return &prompts
}

// TestRmConfirm (D-08, T-04.4-10): on a terminal `repo rm` asks y/N before it
// forgets a profile, typed or picked; only a yes removes. Without a terminal an
// exact target is removed without asking, as before.
func TestRmConfirm(t *testing.T) {
	const prompt = "remove q72 (~/work/prod-7.2)? the folder is not touched [y/N]"
	t.Run("yes removes", func(t *testing.T) {
		a, _, errb, file := manageApp(t, manageYAML, "work/prod-7.2", "work/other")
		ttyOK(t)
		prompts := stubConfirm(t, true, nil)
		if code := runRm(a, []string{"q72"}); code != 0 {
			t.Fatalf("rm rc = %d, stderr %q", code, errb.String())
		}
		if len(*prompts) != 1 || (*prompts)[0] != prompt {
			t.Errorf("prompts = %q, want [%q]", *prompts, prompt)
		}
		if strings.Contains(fileText(t, file), "q72") {
			t.Error("q72 is still registered")
		}
	})
	t.Run("no keeps everything", func(t *testing.T) {
		a, _, errb, file := manageApp(t, manageYAML, "work/prod-7.2", "work/other")
		dir := filepath.Join(a.Home, "work", "prod-7.2")
		if err := Touch(a.Ctx.StateDir, dir, time.Now()); err != nil {
			t.Fatal(err)
		}
		before := fileText(t, file)
		ttyOK(t)
		prompts := stubConfirm(t, false, nil)
		if code := runRm(a, []string{"q72"}); code != 0 {
			t.Errorf("rm rc = %d, want 0 (stderr %q)", code, errb.String())
		}
		if len(*prompts) != 1 {
			t.Errorf("asked %d times, want 1", len(*prompts))
		}
		if !strings.Contains(errb.String(), "nothing removed") || strings.Contains(errb.String(), "removed q72") {
			t.Errorf("stderr = %q, want only nothing removed", errb.String())
		}
		if fileText(t, file) != before {
			t.Error("repo.yaml changed")
		}
		if rec, err := LoadRecent(a.Ctx.StateDir); err != nil || rec.LastUsed[dir].IsZero() {
			t.Errorf("the recent entry was dropped: %+v, %v", rec, err)
		}
	})
	t.Run("a confirm error is never a yes", func(t *testing.T) {
		a, _, errb, file := manageApp(t, manageYAML, "work/prod-7.2", "work/other")
		before := fileText(t, file)
		ttyOK(t)
		stubConfirm(t, true, errors.New("read /dev/tty: input/output error"))
		if code := runRm(a, []string{"q72"}); code != 1 {
			t.Errorf("rm rc = %d, want 1", code)
		}
		if !strings.Contains(errb.String(), "nothing removed") {
			t.Errorf("stderr = %q, want nothing removed", errb.String())
		}
		if fileText(t, file) != before {
			t.Error("repo.yaml changed")
		}
	})
	t.Run("no terminal removes an exact target without asking", func(t *testing.T) {
		a, _, errb, file := manageApp(t, manageYAML, "work/prod-7.2", "work/other")
		noTTY(t)
		prompts := stubConfirm(t, false, nil)
		if code := runRm(a, []string{"q72"}); code != 0 {
			t.Fatalf("rm rc = %d, stderr %q", code, errb.String())
		}
		if len(*prompts) != 0 {
			t.Errorf("asked without a terminal: %q", *prompts)
		}
		if strings.Contains(fileText(t, file), "q72") {
			t.Error("q72 is still registered")
		}
	})
	t.Run("a picked target always asks", func(t *testing.T) {
		a, _, errb, file := manageApp(t, manageYAML, "work/prod-7.2", "work/other")
		before := fileText(t, file)
		noTTY(t) // even if the terminal check failed after the pick
		stubPick(t, func(protocol.PickRequest) (string, error) { return filepath.Join(a.Home, "work", "prod-7.2"), nil })
		prompts := stubConfirm(t, false, nil)
		if code := runRm(a, nil); code != 0 {
			t.Errorf("rm rc = %d, stderr %q", code, errb.String())
		}
		if len(*prompts) != 1 || (*prompts)[0] != prompt {
			t.Errorf("prompts = %q, want [%q]", *prompts, prompt)
		}
		if fileText(t, file) != before {
			t.Error("a picked target was removed without a yes")
		}
	})
	t.Run("values in the prompt are sanitised", func(t *testing.T) {
		a, _, errb, _ := manageApp(t, "schema: 1\nprofiles:\n  - alias: evil\n    parent: \"~/w\\e[31mork\"\n    dir: d\n    project: p\n    remote: r\n    ref: main\n")
		ttyOK(t)
		prompts := stubConfirm(t, false, nil)
		if code := runRm(a, []string{"evil"}); code != 0 {
			t.Fatalf("rm rc = %d, stderr %q", code, errb.String())
		}
		if len(*prompts) != 1 || strings.ContainsRune((*prompts)[0], 0x1b) {
			t.Errorf("prompts = %q, want one without ESC", *prompts)
		}
	})
}

// TestAskRmTTY: the real confirmRm reads one line from the terminal; only y or
// yes, in any case, is a yes, and without a terminal it is an error.
func TestAskRmTTY(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want bool
	}{{"y\n", true}, {"YES\n", true}, {"Yes \n", true}, {"n\n", false}, {"\n", false}, {"yep\n", false}} {
		master := fakeTTY(t)
		if _, err := master.WriteString(tc.in); err != nil {
			t.Fatal(err)
		}
		if got, err := askRm("remove? [y/N]"); err != nil || got != tc.want {
			t.Errorf("answer %q = %v, %v; want %v", tc.in, got, err, tc.want)
		}
	}
	noTTY(t)
	if ok, err := askRm("remove? [y/N]"); err == nil || ok {
		t.Errorf("no terminal = %v, %v; want an error and no yes", ok, err)
	}
}

// TestResolveOnePick (D-05, D-04, D-09): a verb that changes one profile asks the
// core picker when the target is missing, matches nothing, matches several or only
// matches approximately, and uses the profile whose ID comes back. An exact target
// never asks; a subpath is still refused.
func TestResolveOnePick(t *testing.T) {
	answer := func(id string) func(protocol.PickRequest) (string, error) {
		return func(protocol.PickRequest) (string, error) { return id, nil }
	}
	t.Run("no target asks over every profile", func(t *testing.T) {
		a, _, _, _ := manageApp(t, manageYAML, "work/prod-7.2", "work/other")
		other := filepath.Join(a.Home, "work", "other")
		reqs := stubPick(t, answer(other))
		p, code := resolveOne(a, "edit", nil)
		if code != 0 || p.Path(a.Home) != other {
			t.Fatalf("resolveOne = %v, %d; want the picked profile other", p.Name(), code)
		}
		if len(*reqs) != 1 {
			t.Fatalf("picker asked %d times, want 1", len(*reqs))
		}
		req := (*reqs)[0]
		if req.Query != "" || len(req.Items) != 2 {
			t.Errorf("request Query %q items %v; want an empty query over both profiles", req.Query, itemIDs(req))
		}
		if !strings.Contains(req.Title, "edit: which profile?") {
			t.Errorf("Title = %q, want the verb and the question", req.Title)
		}
		if strings.Join(req.Header, " ") != strings.Join(Header, " ") {
			t.Errorf("Header = %v, want the jump picker's columns %v", req.Header, Header)
		}
	})
	t.Run("no match says so and asks over every profile", func(t *testing.T) {
		a, _, errb, _ := manageApp(t, manageYAML, "work/prod-7.2", "work/other")
		q72 := filepath.Join(a.Home, "work", "prod-7.2")
		reqs := stubPick(t, answer(q72))
		p, code := resolveOne(a, "rm", []string{"nomatch"})
		if code != 0 || p.Alias != "q72" {
			t.Fatalf("resolveOne = %v, %d; want q72", p.Name(), code)
		}
		if !strings.Contains(errb.String(), `no profile matches "nomatch"`) {
			t.Errorf("stderr = %q, want the no-match line first", errb.String())
		}
		if len(*reqs) != 1 || (*reqs)[0].Query != "nomatch" || len((*reqs)[0].Items) != 2 {
			t.Errorf("requests = %+v, want one over both profiles with the typed query", *reqs)
		}
	})
	t.Run("several matches ask over those only", func(t *testing.T) {
		a, _, errb, _ := manageApp(t, adjacentYAML, "work/prod", "work2/prod")
		second := filepath.Join(a.Home, "work2", "prod")
		reqs := stubPick(t, answer(second))
		p, code := resolveOne(a, "rm", []string{"prod"})
		if code != 0 || p.Version != "2" {
			t.Fatalf("resolveOne = %+v, %d; want the second prod", p, code)
		}
		if len(*reqs) != 1 || (*reqs)[0].Query != "prod" || len((*reqs)[0].Items) != 2 {
			t.Fatalf("requests = %+v, want one over the two candidates with Query prod", *reqs)
		}
		if strings.Contains(errb.String(), "matches several") {
			t.Errorf("the add-on printed its own table:\n%s", errb.String())
		}
	})
	t.Run("a fuzzy-only hit asks with that hit", func(t *testing.T) {
		a, _, _, _ := manageApp(t, manageYAML, "work/prod-7.2", "work/other")
		q72 := filepath.Join(a.Home, "work", "prod-7.2")
		reqs := stubPick(t, answer(q72))
		p, code := resolveOne(a, "edit", []string{"pr72"})
		if code != 0 || p.Alias != "q72" {
			t.Fatalf("resolveOne = %v, %d; want q72", p.Name(), code)
		}
		if len(*reqs) != 1 || (*reqs)[0].Query != "pr72" || strings.Join(itemIDs((*reqs)[0]), " ") != q72 {
			t.Errorf("requests = %+v, want one over q72 with Query pr72", *reqs)
		}
	})
	t.Run("an unknown answer exits 1", func(t *testing.T) {
		a, _, errb, _ := manageApp(t, manageYAML, "work/prod-7.2", "work/other")
		stubPick(t, answer("/not/offered"))
		if _, code := resolveOne(a, "edit", nil); code != 1 {
			t.Errorf("rc = %d, want 1", code)
		}
		if !strings.Contains(errb.String(), "the picker returned an unknown choice") {
			t.Errorf("stderr = %q", errb.String())
		}
	})
	t.Run("no terminal exits 75 and changes nothing", func(t *testing.T) {
		a, _, _, file := manageApp(t, adjacentYAML, "work/prod", "work2/prod")
		before := fileText(t, file)
		reqs := pickNoTTY(t)
		if code := runRm(a, []string{"prod"}); code != protocol.PickExitNoTTY {
			t.Errorf("rm rc = %d, want %d", code, protocol.PickExitNoTTY)
		}
		if len(*reqs) != 1 {
			t.Errorf("picker asked %d times, want 1", len(*reqs))
		}
		if fileText(t, file) != before {
			t.Error("repo.yaml changed")
		}
	})
	t.Run("a cancelled picker exits 130", func(t *testing.T) {
		a, _, _, _ := manageApp(t, manageYAML, "work/prod-7.2", "work/other")
		stubPick(t, func(protocol.PickRequest) (string, error) { return "", addonsdk.ErrCancelled })
		if _, code := resolveOne(a, "edit", nil); code != protocol.PickExitCancelled {
			t.Errorf("rc = %d, want %d", code, protocol.PickExitCancelled)
		}
	})
	t.Run("another picker error exits 1", func(t *testing.T) {
		a, _, errb, _ := manageApp(t, manageYAML, "work/prod-7.2", "work/other")
		stubPick(t, func(protocol.PickRequest) (string, error) { return "", errors.New("boom") })
		if _, code := resolveOne(a, "edit", nil); code != 1 || !strings.Contains(errb.String(), "boom") {
			t.Errorf("rc = %d, stderr %q; want 1 and the error", code, errb.String())
		}
	})
	t.Run("an exact alias never asks", func(t *testing.T) {
		a, _, _, _ := manageApp(t, manageYAML, "work/prod-7.2", "work/other")
		reqs := pickNoTTY(t)
		if p, code := resolveOne(a, "rm", []string{"q72"}); code != 0 || p.Alias != "q72" {
			t.Errorf("resolveOne = %v, %d; want q72", p.Name(), code)
		}
		if len(*reqs) != 0 {
			t.Errorf("an exact alias asked the picker: %+v", *reqs)
		}
	})
	t.Run("a subpath is still refused", func(t *testing.T) {
		a, _, errb, _ := manageApp(t, manageYAML, "work/prod-7.2", "work/other")
		reqs := pickNoTTY(t)
		if _, code := resolveOne(a, "edit", []string{"q72/src"}); code != 2 || !strings.Contains(errb.String(), "not a directory inside it") {
			t.Errorf("rc = %d, stderr %q; want 2 and the subpath refusal", code, errb.String())
		}
		if len(*reqs) != 0 {
			t.Errorf("a subpath asked the picker: %+v", *reqs)
		}
	})
	t.Run("nothing registered never asks", func(t *testing.T) {
		a, _, errb, _ := manageApp(t, "")
		reqs := pickNoTTY(t)
		if _, code := resolveOne(a, "rm", []string{"q72"}); code != 1 || !strings.Contains(errb.String(), "no profile matches") {
			t.Errorf("rc = %d, stderr %q; want 1 and the no-match line", code, errb.String())
		}
		if _, code := resolveOne(a, "rm", nil); code != 1 {
			t.Errorf("no target on an empty store rc = %d, want 1", code)
		}
		if len(*reqs) != 0 {
			t.Errorf("an empty store asked the picker: %+v", *reqs)
		}
	})
}

const manageYAML = `# head
schema: 1
profiles:
  - alias: q72 # line comment
    parent: ~/work
    dir: prod-7.2
    project: prod
    version: 7.10
    remote: git@example.com:team/prod.git
    ref: release/7.10
    notes: keep me
  - alias: other
    parent: ~/work
    dir: other
    project: other
    remote: git@example.com:team/other.git
    ref: main
`

// manageApp builds an App over a temp home with the given repo.yaml (none when
// yaml is empty). dirs are paths under the home that are created as git clones.
func manageApp(t *testing.T, yaml string, dirs ...string) (a *App, out, errb *bytes.Buffer, file string) {
	t.Helper()
	home := t.TempDir()
	file = filepath.Join(home, ".config", "my-workspace", "repo.yaml")
	if yaml != "" {
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(yaml), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(home, d, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// No terminal unless a test asks for one (fakeTTY, ttyOK): a host run must
	// never read the developer's terminal (repo rm asks y/N on one).
	noTTY(t)
	out, errb = &bytes.Buffer{}, &bytes.Buffer{}
	a = &App{
		Ctx:    addonsdk.Context{StateDir: filepath.Join(home, ".state")},
		Stdout: out,
		Stderr: errb,
		Home:   home,
		Store:  &Store{Path: file, Home: home},
	}
	return a, out, errb, file
}

func addProfiles(t *testing.T, a *App, ps ...Profile) {
	t.Helper()
	if _, err := a.Store.Add(ps, AddOptions{}); err != nil {
		t.Fatal(err)
	}
}

func TestLsColumns(t *testing.T) {
	a, out, errb, _ := manageApp(t, "", "work/b1", "work/a9") // work/a10 is missing
	addProfiles(t, a,
		Profile{Alias: "p1", Parent: "~/work", Dir: "b1", Project: "beta", Version: "1", Remote: "https://u:hunter2@h/b.git", Ref: "main"},
		Profile{Alias: "p2", Parent: "~/work", Dir: "a9", Project: "alpha", Version: "9", Remote: "git@h:t/a.git", Ref: "release/9"},
		Profile{Alias: "p3", Parent: "~/work", Dir: "a10", Project: "alpha", Version: "10", Remote: "git@h:t/a.git", Ref: "release/10"},
	)

	if code := runLs(a, nil); code != 0 {
		t.Fatalf("ls rc = %d, stderr %q", code, errb.String())
	}
	lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	if len(lines) != 4 {
		t.Fatalf("got %d lines, want header plus 3 rows:\n%s", len(lines), out.String())
	}
	if got := strings.Join(strings.Fields(lines[0]), " "); got != "alias project version ref path remote" {
		t.Errorf("header = %q", got)
	}
	// D-12 without history: project ascending, version natural-descending.
	for i, want := range []string{"p3", "p2", "p1"} {
		if f := strings.Fields(strings.TrimPrefix(lines[i+1], "✗")); len(f) == 0 || f[0] != want {
			t.Errorf("row %d = %q, want alias %s first", i, lines[i+1], want)
		}
	}
	// Only the missing directory carries the mark.
	if !strings.HasPrefix(lines[1], "✗") || strings.HasPrefix(lines[2], "✗") || strings.HasPrefix(lines[3], "✗") {
		t.Errorf("marks wrong:\n%s", out.String())
	}
	// Aligned: every row has its project cell at the header's project column.
	col := len([]rune(lines[0][:strings.Index(lines[0], "project")]))
	for i, ln := range lines[1:] {
		r := []rune(ln)
		if len(r) <= col || r[col-1] != ' ' || r[col] == ' ' {
			t.Errorf("row %d does not start its project cell at column %d: %q", i, col, ln)
		}
	}
	if !strings.Contains(out.String(), "git@h:t/a.git") {
		t.Errorf("the remote column is missing:\n%s", out.String())
	}
	if strings.Contains(out.String(), "hunter2") || !strings.Contains(out.String(), "u:***@h") {
		t.Errorf("a remote password must be masked:\n%s", out.String())
	}
	if errb.Len() != 0 {
		t.Errorf("stderr = %q, want empty", errb.String())
	}

	// A recent jump moves the profile to the top (the same order as the picker).
	if err := Touch(a.Ctx.StateDir, a.Home+"/work/b1", time.Now()); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	runLs(a, nil)
	lines = strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	if f := strings.Fields(lines[1]); f[0] != "p1" {
		t.Errorf("recently used profile is not first:\n%s", out.String())
	}
}

func TestLsEmpty(t *testing.T) {
	a, out, errb, _ := manageApp(t, "")
	if code := runLs(a, nil); code != 0 {
		t.Fatalf("rc = %d, want 0", code)
	}
	if out.Len() != 0 {
		t.Errorf("stdout = %q, want empty", out.String())
	}
	if want := "repo: no repo profiles yet; add one with: repo add, repo clone or repo scan\n"; errb.String() != want {
		t.Errorf("stderr = %q, want %q", errb.String(), want)
	}
}

func TestRmUnregistersOnly(t *testing.T) {
	a, _, errb, file := manageApp(t, manageYAML, "work/prod-7.2", "work/other")
	dir := filepath.Join(a.Home, "work", "prod-7.2")
	inner := filepath.Join(dir, "file.txt")
	if err := os.WriteFile(inner, []byte("precious"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	for _, p := range []string{inner, dir} { // dir last: writing inner already happened
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := Touch(a.Ctx.StateDir, dir, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := Touch(a.Ctx.StateDir, filepath.Join(a.Home, "work", "other"), time.Now()); err != nil {
		t.Fatal(err)
	}

	if code := runRm(a, []string{"q72"}); code != 0 {
		t.Fatalf("rm rc = %d, stderr %q", code, errb.String())
	}
	if want := "removed q72 (~/work/prod-7.2); the directory was not touched"; !strings.Contains(errb.String(), want) {
		t.Errorf("stderr = %q, want %q", errb.String(), want)
	}
	yaml := fileText(t, file)
	if strings.Contains(yaml, "q72") || strings.Contains(yaml, "prod-7.2") {
		t.Errorf("profile still in repo.yaml:\n%s", yaml)
	}
	if !strings.Contains(yaml, "alias: other") || !strings.Contains(yaml, "# head") {
		t.Errorf("rm changed more than the one entry:\n%s", yaml)
	}
	rec, err := LoadRecent(a.Ctx.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := rec.LastUsed[dir]; ok {
		t.Error("the removed profile's recent entry is still there")
	}
	if _, ok := rec.LastUsed[filepath.Join(a.Home, "work", "other")]; !ok {
		t.Error("another profile's recent entry was dropped")
	}
	// D-04: the checkout is untouched.
	if b, err := os.ReadFile(inner); err != nil || string(b) != "precious" {
		t.Errorf("file inside the clone = %q, %v", b, err)
	}
	for _, p := range []string{inner, dir} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if !fi.ModTime().Equal(old) {
			t.Errorf("%s mtime changed to %v", p, fi.ModTime())
		}
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		t.Errorf(".git is gone: %v", err)
	}
}

func TestRmTwice(t *testing.T) {
	a, _, errb, _ := manageApp(t, manageYAML, "work/prod-7.2")
	if code := runRm(a, []string{"q72"}); code != 0 {
		t.Fatalf("first rm rc = %d, stderr %q", code, errb.String())
	}
	errb.Reset()
	// D-05: the profile that is left is offered; without a terminal that is exit 75.
	pickNoTTY(t)
	if code := runRm(a, []string{"q72"}); code != protocol.PickExitNoTTY {
		t.Errorf("second rm rc = %d, want %d", code, protocol.PickExitNoTTY)
	}
	if !strings.Contains(errb.String(), `no profile matches "q72"`) {
		t.Errorf("stderr = %q, want a no-match message", errb.String())
	}
	// With nothing registered at all the answer is the same.
	a, _, errb, _ = manageApp(t, "")
	if code := runRm(a, []string{"q72"}); code != 1 || !strings.Contains(errb.String(), "no profile matches") {
		t.Errorf("rm on an empty store: rc %d, stderr %q", code, errb.String())
	}
}

const adjacentYAML = `schema: 1
profiles:
  - parent: ~/work
    dir: prod
    project: prod
    version: "1"
    remote: r
    ref: main
  - parent: ~/work2
    dir: prod
    project: prod
    version: "2"
    remote: r
    ref: main
`

func TestEditAmbiguous(t *testing.T) {
	a, out, errb, file := manageApp(t, adjacentYAML, "work/prod", "work2/prod")
	before := fileText(t, file)
	reqs := pickNoTTY(t)

	// Both are listed by ls.
	if code := runLs(a, nil); code != 0 || !strings.Contains(out.String(), "~/work/prod") || !strings.Contains(out.String(), "~/work2/prod") {
		t.Fatalf("ls rc %d, want both profiles:\n%s", code, out.String())
	}

	for _, tc := range []struct {
		verb string
		run  func(*App, []string) int
		args []string
	}{
		{"edit", runEdit, []string{"prod", "--alias", "x"}},
		{"rm", runRm, []string{"prod"}},
	} {
		errb.Reset()
		*reqs = nil
		// D-05: both candidates go to the core picker, which lists them itself when
		// there is no terminal (exit 75).
		if code := tc.run(a, tc.args); code != protocol.PickExitNoTTY {
			t.Errorf("%s rc = %d, want %d", tc.verb, code, protocol.PickExitNoTTY)
		}
		if len(*reqs) != 1 || len((*reqs)[0].Items) != 2 || (*reqs)[0].Query != "prod" {
			t.Errorf("%s requests = %+v, want one over both candidates", tc.verb, *reqs)
		} else {
			cells := fmt.Sprint((*reqs)[0].Items[0].Cells, (*reqs)[0].Items[1].Cells)
			for _, want := range []string{"~/work/prod", "~/work2/prod"} {
				if !strings.Contains(cells, want) {
					t.Errorf("%s candidates lack %q: %s", tc.verb, want, cells)
				}
			}
		}
		if after := fileText(t, file); after != before {
			t.Errorf("%s changed repo.yaml:\n%s", tc.verb, after)
		}
	}
}

// TestEditFlagsBeforePick (C-WR-04): every check that does not depend on the
// target runs before the profile is resolved, so a bad flag never makes the user
// pick first, and without a terminal the real usage error (exit 2) is reported
// instead of the picker's 75 and a candidate listing.
func TestEditFlagsBeforePick(t *testing.T) {
	a, _, errb, file := manageApp(t, adjacentYAML, "work/prod", "work2/prod")
	before := fileText(t, file)
	reqs := stubPick(t, func(protocol.PickRequest) (string, error) {
		t.Error("the picker opened before the flags were checked")
		return "", addonsdk.ErrNoTTY
	})
	for _, c := range []struct {
		name string
		args []string
		rc   int
		want string
	}{
		{"empty project, no target", []string{"--project", ""}, 2, "--project must not be empty"},
		{"empty ref, ambiguous target", []string{"prod", "--ref", ""}, 2, "--ref must not be empty"},
		{"empty path, no-match target", []string{"zzz", "--path", ""}, 2, "--path must not be empty"},
		{"editor with a field flag", []string{"--editor", "--ref", "x"}, 2, "--editor cannot be combined with field flags"},
		{"path that is no directory", []string{"--path", filepath.Join(a.Home, "nothere")}, 1, "not a directory"},
	} {
		errb.Reset()
		if code := runEdit(a, c.args); code != c.rc {
			t.Errorf("%s: rc = %d, want %d; stderr %q", c.name, code, c.rc, errb.String())
		}
		if !strings.Contains(errb.String(), c.want) {
			t.Errorf("%s: stderr = %q, want %q", c.name, errb.String(), c.want)
		}
		if fileText(t, file) != before {
			t.Errorf("%s: repo.yaml changed", c.name)
		}
	}
	if len(*reqs) != 0 {
		t.Errorf("pick requests = %d, want none", len(*reqs))
	}
}

func TestEditIdentical(t *testing.T) {
	a, _, errb, file := manageApp(t, manageYAML, "work/prod-7.2", "work/other")
	before := fileText(t, file)
	code := runEdit(a, []string{"q72", "--alias", "q72", "--project", "prod", "--version", "7.10",
		"--remote", "git@example.com:team/prod.git", "--ref", "release/7.10", "--path", filepath.Join(a.Home, "work", "prod-7.2")})
	if code != 0 {
		t.Fatalf("rc = %d, stderr %q", code, errb.String())
	}
	if after := fileText(t, file); after != before {
		t.Errorf("an edit to identical values changed repo.yaml:\n%s", after)
	}
}

func TestEditFields(t *testing.T) {
	a, _, errb, file := manageApp(t, manageYAML, "work/prod-7.2", "work/other")
	if code := runEdit(a, []string{"--version", "7.11", "q72", "--ref-type", "tag"}); code != 0 { // flags may come first
		t.Fatalf("rc = %d, stderr %q", code, errb.String())
	}
	ps, _, err := a.Store.Load()
	if err != nil {
		t.Fatal(err)
	}
	p := ps[0]
	if p.Version != "7.11" || p.RefType != "tag" || p.Alias != "q72" || p.Ref != "release/7.10" || p.Project != "prod" {
		t.Errorf("after edit: %+v; only version and ref_type may change", p)
	}
	yaml := fileText(t, file)
	for _, want := range []string{"alias: q72 # line comment", "notes: keep me", "# head"} {
		if !strings.Contains(yaml, want) {
			t.Errorf("repo.yaml lacks %q:\n%s", want, yaml)
		}
	}

	// An empty --alias and --version clear the fields: the keys stay, empty, and
	// nothing else changes.
	errb.Reset()
	if code := runEdit(a, []string{"q72", "--alias", "", "--version", ""}); code != 0 {
		t.Fatalf("clearing rc = %d, stderr %q", code, errb.String())
	}
	yaml = fileText(t, file)
	if strings.Contains(yaml, "q72") || !strings.Contains(yaml, `alias: ""`) || !strings.Contains(yaml, `version: ""`) {
		t.Errorf("alias and version were not cleared to empty strings:\n%s", yaml)
	}
	ps, _, _ = a.Store.Load()
	if ps[0].Alias != "" || ps[0].Version != "" || ps[0].Dir != "prod-7.2" || ps[0].RefType != "tag" {
		t.Errorf("after clearing: %+v", ps[0])
	}
	if !strings.Contains(yaml, "notes: keep me") {
		t.Errorf("clearing removed an unknown key:\n%s", yaml)
	}
}

func TestEditNoFlags(t *testing.T) {
	a, _, errb, file := manageApp(t, manageYAML, "work/prod-7.2")
	before := fileText(t, file)
	// No terminal: openTTY fails, so there is no form to open.
	defer func(old func() (*os.File, error)) { openTTY = old }(openTTY)
	openTTY = func() (*os.File, error) { return nil, os.ErrNotExist }
	code := runEdit(a, []string{"q72"})
	if code != 2 {
		t.Errorf("rc = %d, want 2", code)
	}
	if !strings.Contains(errb.String(), "--alias, --project, --version, --remote, --ref, --ref-type or --path") {
		t.Errorf("stderr = %q", errb.String())
	}
	if fileText(t, file) != before {
		t.Error("edit with no flags changed repo.yaml")
	}
	// No target: the picker is asked (D-05); without a terminal that is exit 75.
	pickNoTTY(t)
	errb.Reset()
	if code := runEdit(a, []string{"--alias", "x"}); code != protocol.PickExitNoTTY {
		t.Errorf("edit without a target rc = %d, want %d; stderr %q", code, protocol.PickExitNoTTY, errb.String())
	}
	errb.Reset()
	if code := runRm(a, nil); code != protocol.PickExitNoTTY {
		t.Errorf("rm without a target rc = %d, want %d; stderr %q", code, protocol.PickExitNoTTY, errb.String())
	}
	if fileText(t, file) != before {
		t.Error("edit or rm without a target changed repo.yaml")
	}
}

func TestEditRules(t *testing.T) {
	a, _, errb, file := manageApp(t, manageYAML, "work/prod-7.2", "work/other", "work/moved")
	if err := os.MkdirAll(filepath.Join(a.Home, "work", "plain"), 0o755); err != nil { // not a clone
		t.Fatal(err)
	}
	before := fileText(t, file)
	reject := func(name string, want string, args ...string) {
		t.Helper()
		errb.Reset()
		if code := runEdit(a, append([]string{"q72"}, args...)); code == 0 {
			t.Errorf("%s: accepted", name)
		}
		if !strings.Contains(errb.String(), want) {
			t.Errorf("%s: stderr = %q, want %q", name, errb.String(), want)
		}
		if fileText(t, file) != before {
			t.Errorf("%s: repo.yaml changed", name)
		}
	}
	reject("reserved alias", "reserved", "--alias", "ls")
	reject("taken alias", `alias "other" is already used`, "--alias", "other")
	reject("alias with slash", "invalid alias", "--alias", "a/b")
	reject("bad ref type", "invalid ref_type", "--ref-type", "nope")
	reject("empty project", "--project must not be empty", "--project", "")
	reject("not a clone", "not a git clone", "--path", filepath.Join(a.Home, "work", "plain"))
	reject("not a directory", "not a directory", "--path", filepath.Join(a.Home, "work", "nothere"))
	reject("another profile's path", "already registered", "--path", filepath.Join(a.Home, "work", "other"))

	// A valid --path re-points the profile and moves its recent-use entry.
	oldPath := filepath.Join(a.Home, "work", "prod-7.2")
	newPath := filepath.Join(a.Home, "work", "moved")
	when := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	if err := Touch(a.Ctx.StateDir, oldPath, when); err != nil {
		t.Fatal(err)
	}
	errb.Reset()
	if code := runEdit(a, []string{"q72", "--path", newPath}); code != 0 {
		t.Fatalf("valid --path rc = %d, stderr %q", code, errb.String())
	}
	yaml := fileText(t, file)
	if !strings.Contains(yaml, "dir: moved") || strings.Contains(yaml, "dir: prod-7.2") || !strings.Contains(yaml, "parent: ~/work") {
		t.Errorf("--path did not re-point the profile:\n%s", yaml)
	}
	rec, err := LoadRecent(a.Ctx.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := rec.LastUsed[oldPath]; ok {
		t.Error("the old recent entry is still there")
	}
	if got, ok := rec.LastUsed[newPath]; !ok || !got.Equal(when) {
		t.Errorf("recent[%s] = %v, %v; want %v", newPath, got, ok, when)
	}
}

// answerForm replaces runProfileForm with a fake that applies set to the profile
// and the extra Folder value, as a user's answers would, and openTTY with a file
// that is only there to be closed. Both are restored at cleanup.
func answerForm(t *testing.T, set func(p *Profile, folder *string)) {
	t.Helper()
	oldForm, oldTTY := runProfileForm, openTTY
	t.Cleanup(func() { runProfileForm, openTTY = oldForm, oldTTY })
	openTTY = func() (*os.File, error) { return os.Open(os.DevNull) }
	runProfileForm = func(_ *os.File, _ string, p *Profile, _ []string, extra ...fieldSpec) error {
		if len(extra) != 1 || extra[0].Name != fieldFolder || extra[0].Title != "Folder" {
			t.Errorf("extra specs = %+v, want the one Folder field", extra)
			return nil
		}
		set(p, extra[0].Value)
		return nil
	}
}

// TestEditFormFolder: the edit form's Folder field repoints the profile to an
// existing clone (parent and dir in ~ form, recent-use entry moved, comments and
// unknown keys kept); left as it is it never touches parent or dir, even when the
// old folder is gone.
func TestEditFormFolder(t *testing.T) {
	t.Run("a changed folder repoints the profile", func(t *testing.T) {
		a, _, errb, file := manageApp(t, manageYAML, "work/prod-renamed")
		oldPath := filepath.Join(a.Home, "work", "prod-7.2") // missing
		newPath := filepath.Join(a.Home, "work", "prod-renamed")
		when := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
		if err := Touch(a.Ctx.StateDir, oldPath, when); err != nil {
			t.Fatal(err)
		}
		var prefilled string
		answerForm(t, func(p *Profile, folder *string) {
			prefilled = *folder
			*folder = "~/work/prod-renamed"
		})
		if code := runEdit(a, []string{"q72"}); code != 0 {
			t.Fatalf("rc = %d, stderr %q", code, errb.String())
		}
		if prefilled != "~/work/prod-7.2" {
			t.Errorf("Folder was prefilled with %q, want ~/work/prod-7.2", prefilled)
		}
		yaml := fileText(t, file)
		for _, want := range []string{"parent: ~/work # folder that holds the checkout\n", "dir: prod-renamed # checkout folder name\n", "alias: q72 # line comment", "notes: keep me", "version: 7.10", "# head"} {
			if !strings.Contains(yaml, want) {
				t.Errorf("repo.yaml lacks %q:\n%s", want, yaml)
			}
		}
		if strings.Contains(yaml, "prod-7.2") {
			t.Errorf("the old folder name is still in repo.yaml:\n%s", yaml)
		}
		if got := errb.String(); !strings.Contains(got, "updated q72") {
			t.Errorf("stderr = %q, want updated q72", got)
		}
		rec, err := LoadRecent(a.Ctx.StateDir)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := rec.LastUsed[oldPath]; ok {
			t.Error("the old recent entry is still there")
		}
		if got, ok := rec.LastUsed[newPath]; !ok || !got.Equal(when) {
			t.Errorf("recent[%s] = %v, %v; want %v", newPath, got, ok, when)
		}
	})

	t.Run("an untouched folder keeps parent and dir even when the old folder is gone", func(t *testing.T) {
		a, _, errb, file := manageApp(t, manageYAML) // work/prod-7.2 is missing
		answerForm(t, func(p *Profile, folder *string) { p.Version = "7.11" })
		if code := runEdit(a, []string{"q72"}); code != 0 {
			t.Fatalf("rc = %d, stderr %q", code, errb.String())
		}
		yaml := fileText(t, file)
		for _, want := range []string{"parent: ~/work # folder that holds the checkout\n", "dir: prod-7.2 # checkout folder name\n", `version: "7.11" # project version`, "notes: keep me", "alias: q72 # line comment"} {
			if !strings.Contains(yaml, want) {
				t.Errorf("repo.yaml lacks %q:\n%s", want, yaml)
			}
		}
	})

	t.Run("nothing changed writes nothing", func(t *testing.T) {
		a, _, errb, file := manageApp(t, manageYAML)
		before := fileText(t, file)
		answerForm(t, func(*Profile, *string) {})
		if code := runEdit(a, []string{"q72"}); code != 0 {
			t.Fatalf("rc = %d, stderr %q", code, errb.String())
		}
		if !strings.Contains(errb.String(), "no changes") || fileText(t, file) != before {
			t.Errorf("stderr %q, file changed: %v", errb.String(), fileText(t, file) != before)
		}
	})
}

func TestEditRefusesGuesses(t *testing.T) {
	a, _, errb, file := manageApp(t, manageYAML, "work/prod-7.2", "work/other")
	before := fileText(t, file)
	pickNoTTY(t)
	for _, tc := range []struct {
		args []string
		code int
	}{
		{[]string{"edit", "pr72", "--alias", "x"}, protocol.PickExitNoTTY}, // fuzzy only: offered, never used
		{[]string{"rm", "pr72"}, protocol.PickExitNoTTY},
		{[]string{"edit", "q72/src", "--alias", "x"}, 2}, // a subpath is not a profile
		{[]string{"rm", "q72/src"}, 2},
	} {
		args := tc.args
		errb.Reset()
		run := runEdit
		if args[0] == "rm" {
			run = runRm
		}
		if code := run(a, args[1:]); code != tc.code {
			t.Errorf("%v: rc = %d, want %d; stderr %q", args, code, tc.code, errb.String())
		}
		if fileText(t, file) != before {
			t.Errorf("%v: repo.yaml changed", args)
		}
	}
}

// TestEditHelpAndUsageErrors pins D-01 and D-02 for edit, in the default names
// and in a renamed context (D-04).
func TestEditHelpAndUsageErrors(t *testing.T) {
	for _, tc := range []struct{ name, cmd string }{{"default", "repo"}, {"renamed", "rp"}} {
		t.Run(tc.name, func(t *testing.T) {
			a, out, errb, file := manageApp(t, manageYAML, "work/prod-7.2")
			if tc.cmd == "rp" {
				renameCtx(t, a)
			}
			before := fileText(t, file)
			for _, arg := range []string{"-h", "--help", "help"} {
				out.Reset()
				errb.Reset()
				if code := runEdit(a, []string{arg}); code != 0 {
					t.Fatalf("edit %s rc = %d, want 0", arg, code)
				}
				for _, want := range []string{"usage: " + tc.cmd + " edit [<target>]", "--ref-type", "examples:", tc.cmd + " edit p72 --editor"} {
					if !strings.Contains(out.String(), want) {
						t.Errorf("edit %s: stdout lacks %q:\n%s", arg, want, out.String())
					}
				}
				if errb.Len() != 0 {
					t.Errorf("edit %s wrote stderr: %q", arg, errb.String())
				}
			}

			out.Reset()
			errb.Reset()
			if code := runEdit(a, []string{"q72", "--nope"}); code != 2 || !strings.HasPrefix(errb.String(), tc.cmd+" edit: unknown flag: --nope\n") {
				t.Errorf("edit --nope rc = %d, stderr %q", code, errb.String())
			}
			errb.Reset()
			// D-05: no target is not a usage error any more; it asks the picker.
			pickNoTTY(t)
			if code := runEdit(a, []string{"--alias", "x"}); code != protocol.PickExitNoTTY || strings.Contains(errb.String(), "missing <target>") {
				t.Errorf("edit without a target rc = %d, stderr %q", code, errb.String())
			}
			errb.Reset()
			if code := runEdit(a, []string{"q72", "other"}); code != 2 || !strings.Contains(errb.String(), tc.cmd+" edit: takes at most 1 argument, received 2") {
				t.Errorf("edit with two targets rc = %d, stderr %q", code, errb.String())
			}
			if out.Len() != 0 {
				t.Errorf("a usage error wrote stdout: %q", out.String())
			}
			if fileText(t, file) != before {
				t.Error("help or a usage error changed repo.yaml")
			}
		})
	}
}

// TestEditMessagesUseNames pins D-04 for edit: refusals, warnings and the
// no-terminal message name the user's commands.
func TestEditMessagesUseNames(t *testing.T) {
	a, _, errb, _ := manageApp(t, manageYAML, "work/prod-7.2")
	renameCtx(t, a)
	defer func(old func() (*os.File, error)) { openTTY = old }(openTTY)
	openTTY = func() (*os.File, error) { return nil, os.ErrNotExist }
	if code := runEdit(a, []string{"q72"}); code != 2 || !strings.Contains(errb.String(), "rp edit: no flags given and no terminal") {
		t.Errorf("no flags rc = %d, stderr %q", code, errb.String())
	}
	errb.Reset()
	pickNoTTY(t)
	if code := runEdit(a, []string{"nosuch", "--alias", "z"}); code != protocol.PickExitNoTTY || !strings.Contains(errb.String(), "rp: no profile matches") {
		t.Errorf("no match rc = %d, stderr %q", code, errb.String())
	}
	errb.Reset()
	if code := runEdit(a, []string{"q72", "--project", ""}); code != 2 || !strings.Contains(errb.String(), "rp edit: --project must not be empty") {
		t.Errorf("empty project rc = %d, stderr %q", code, errb.String())
	}
	errb.Reset()
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", "")
	if code := runEdit(a, []string{"q72", "--editor"}); code != 2 || !strings.Contains(errb.String(), "rp edit: --editor: ") {
		t.Errorf("no editor rc = %d, stderr %q", code, errb.String())
	}
	if strings.Contains(errb.String(), "repo edit") || strings.Contains(errb.String(), "repo:") {
		t.Errorf("a message names the default command: %q", errb.String())
	}
}

// TestLsRmHelpAndUsageErrors pins D-01 and D-02 for ls and rm, in the default
// names and in a renamed context (D-04): -h, --help and help print the help on
// stdout (exit 0, nothing on stderr); a mistake prints three lines on stderr
// (exit 2, nothing on stdout) and changes nothing.
func TestLsRmHelpAndUsageErrors(t *testing.T) {
	type tc struct {
		name, sub, usage, example string
		run                       func(a *App, args []string) int
		bad                       []string
		wantErr                   string
	}
	for _, c := range []tc{
		{"ls", "ls", "usage: %s ls", "%s ls", runLs, []string{"extra"}, "takes at most 0 arguments, received 1"},
		{"rm", "rm", "usage: %s rm [<target>]", "%s rm p72", runRm, []string{"--nope"}, "unknown flag: --nope"},
	} {
		for _, names := range []struct{ name, cmd string }{{"default", "repo"}, {"renamed", "rp"}} {
			t.Run(c.name+"/"+names.name, func(t *testing.T) {
				a, out, errb, file := manageApp(t, manageYAML, "work/prod-7.2")
				if names.cmd == "rp" {
					renameCtx(t, a)
				}
				before := fileText(t, file)
				for _, arg := range []string{"-h", "--help", "help"} {
					out.Reset()
					errb.Reset()
					if code := c.run(a, []string{arg}); code != 0 {
						t.Fatalf("%s %s rc = %d, want 0", c.name, arg, code)
					}
					for _, want := range []string{fmt.Sprintf(c.usage, names.cmd), "examples:", fmt.Sprintf(c.example, names.cmd)} {
						if !strings.Contains(out.String(), want) {
							t.Errorf("%s %s: stdout lacks %q:\n%s", c.name, arg, want, out.String())
						}
					}
					if errb.Len() != 0 {
						t.Errorf("%s %s wrote stderr: %q", c.name, arg, errb.String())
					}
				}
				out.Reset()
				errb.Reset()
				if code := c.run(a, c.bad); code != 2 {
					t.Errorf("%s %v rc = %d, want 2 (stderr %q)", c.name, c.bad, code, errb.String())
				}
				lines := strings.Split(strings.TrimRight(errb.String(), "\n"), "\n")
				if len(lines) != 3 || !strings.HasPrefix(lines[0], names.cmd+" "+c.sub+": "+c.wantErr) ||
					!strings.HasPrefix(lines[1], "usage: "+names.cmd+" "+c.sub) ||
					lines[2] != "run '"+names.cmd+" "+c.sub+" -h' for help" {
					t.Errorf("%s usage error is not the three D-02 lines:\n%s", c.name, errb.String())
				}
				if out.Len() != 0 {
					t.Errorf("a usage error wrote stdout: %q", out.String())
				}
				errb.Reset()
				if code := runRm(a, []string{"a", "b"}); code != 2 || !strings.Contains(errb.String(), names.cmd+" rm: takes at most 1 argument, received 2") {
					t.Errorf("rm with two targets rc = %d, stderr %q", code, errb.String())
				}
				if fileText(t, file) != before {
					t.Error("help or a usage error changed repo.yaml")
				}
			})
		}
	}
}

// TestLsRmMessagesUseNames pins D-04 for ls and rm: the empty-store hint and the
// refusals name the user's commands, never the default text.
func TestLsRmMessagesUseNames(t *testing.T) {
	a, _, errb, _ := manageApp(t, "")
	renameCtx(t, a)
	if code := runLs(a, nil); code != 0 || errb.String() != "rp: no repo profiles yet; add one with: rp add, rp clone or rp scan\n" {
		t.Errorf("ls on an empty store: rc %d, stderr %q", code, errb.String())
	}
	errb.Reset()
	if code := runRm(a, []string{"nosuch"}); code != 1 || !strings.Contains(errb.String(), `rp: no profile matches "nosuch"`) {
		t.Errorf("rm without a match: rc %d, stderr %q", code, errb.String())
	}
	if strings.Contains(errb.String(), "repo") {
		t.Errorf("a message names the default command: %q", errb.String())
	}

	a, _, errb, _ = manageApp(t, adjacentYAML, "work/prod", "work2/prod")
	renameCtx(t, a)
	reqs := pickNoTTY(t)
	if code := runRm(a, []string{"prod"}); code != protocol.PickExitNoTTY || errb.Len() != 0 {
		t.Errorf("rm with several matches: rc %d, stderr %q", code, errb.String())
	}
	if len(*reqs) != 1 || (*reqs)[0].Title != "rp rm: which profile?" {
		t.Errorf("rm with several matches asked %+v, want the picker titled in rp", *reqs)
	}
}

// recordingCore writes a stand-in for `my-workspace notify` that appends one
// record per call to the returned log: the argv line, the request on stdin, and a
// "--" line. It exits with code. Nothing here touches the developer's
// environment: the script lives in a temp dir.
func recordingCore(t *testing.T, code int) (core, log string) {
	t.Helper()
	dir := t.TempDir()
	core, log = filepath.Join(dir, "core"), filepath.Join(dir, "calls.log")
	script := fmt.Sprintf("#!/bin/sh\n{ printf '%%s\\n' \"$*\"; cat; printf '\\n--\\n'; } >> '%s'\nexit %d\n", log, code)
	if err := os.WriteFile(core, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return core, log
}

// calls reads the records recordingCore wrote: one string per notify call, "<argv>\n<stdin>".
func calls(t *testing.T, log string) []string {
	t.Helper()
	b, err := os.ReadFile(log)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, rec := range strings.Split(string(b), "\n--\n") {
		if rec != "" {
			out = append(out, rec)
		}
	}
	return out
}

const notToldWarning = "warning: other add-ons were not told about the rename"

// TestRenameNotifies (D-17): every way a repo's effective name changes tells the
// listening add-ons once, after the change is stored; a change that leaves the
// name alone tells nobody; and a notify that fails never costs the user the change.
func TestRenameNotifies(t *testing.T) {
	plain := Profile{Parent: "~/work", Dir: "prod-7.2", Project: "prod", Remote: "git@h:t/p.git", Ref: "main"}
	aliased := plain
	aliased.Alias = "p72"

	t.Run("a cleared alias sends the directory name as new", func(t *testing.T) {
		a, _, errb, _ := manageApp(t, "", "work/prod-7.2")
		addProfiles(t, a, aliased)
		var log string
		a.Ctx.Core, log = recordingCore(t, 0)
		if code := runEdit(a, []string{"p72", "--alias", ""}); code != 0 {
			t.Fatalf("rc = %d, stderr %q", code, errb.String())
		}
		got := calls(t, log)
		if len(got) != 1 || got[0] != "notify repo.renamed\n{\"old\":\"p72\",\"new\":\"prod-7.2\"}" {
			t.Errorf("notify calls = %q", got)
		}
		if strings.Contains(errb.String(), notToldWarning) {
			t.Errorf("a notify that worked printed the warning: %q", errb.String())
		}
	})

	t.Run("an edit that leaves the name alone sends nothing", func(t *testing.T) {
		a, _, errb, _ := manageApp(t, "", "work/prod-7.2")
		addProfiles(t, a, aliased)
		var log string
		a.Ctx.Core, log = recordingCore(t, 0)
		if code := runEdit(a, []string{"p72", "--project", "other"}); code != 0 {
			t.Fatalf("rc = %d, stderr %q", code, errb.String())
		}
		if got := calls(t, log); len(got) != 0 {
			t.Errorf("notify calls = %q, want none", got)
		}
	})

	t.Run("repo mv of a profile without an alias sends old and new directory names once", func(t *testing.T) {
		a, _, errb, _ := manageApp(t, "", "work/prod-7.2")
		addProfiles(t, a, plain)
		var log string
		a.Ctx.Core, log = recordingCore(t, 0)
		if code := runMv(a, []string{"prod-7.2", "prod-old"}); code != 0 {
			t.Fatalf("rc = %d, stderr %q", code, errb.String())
		}
		got := calls(t, log)
		if len(got) != 1 || got[0] != "notify repo.renamed\n{\"old\":\"prod-7.2\",\"new\":\"prod-old\"}" {
			t.Errorf("notify calls = %q", got)
		}
		if strings.Contains(errb.String(), notToldWarning) {
			t.Errorf("a notify that worked printed the warning: %q", errb.String())
		}
	})

	t.Run("repo mv of an aliased profile sends nothing", func(t *testing.T) {
		a, _, errb, _ := manageApp(t, "", "work/prod-7.2")
		addProfiles(t, a, aliased)
		var log string
		a.Ctx.Core, log = recordingCore(t, 0)
		if code := runMv(a, []string{"p72", "prod-old"}); code != 0 {
			t.Fatalf("rc = %d, stderr %q", code, errb.String())
		}
		if got := calls(t, log); len(got) != 0 {
			t.Errorf("notify calls = %q, want none (the alias is still the name)", got)
		}
	})

	t.Run("a failing or missing core never costs the change", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			core func(t *testing.T) string
		}{
			{"core exits 1", func(t *testing.T) string { c, _ := recordingCore(t, 1); return c }},
			{"no core", func(t *testing.T) string { return "" }},
		} {
			t.Run(tc.name+", edit", func(t *testing.T) {
				a, _, errb, file := manageApp(t, "", "work/prod-7.2")
				addProfiles(t, a, aliased)
				a.Ctx.Core = tc.core(t)
				if code := runEdit(a, []string{"p72", "--alias", ""}); code != 0 {
					t.Fatalf("rc = %d, want 0; stderr %q", code, errb.String())
				}
				if n := strings.Count(errb.String(), notToldWarning); n != 1 {
					t.Errorf("the warning appeared %d times, want once: %q", n, errb.String())
				}
				if y := fileText(t, file); strings.Contains(y, "alias: p72") {
					t.Errorf("the edit was not kept:\n%s", y)
				}
			})
			t.Run(tc.name+", mv", func(t *testing.T) {
				a, _, errb, file := manageApp(t, "", "work/prod-7.2")
				addProfiles(t, a, plain)
				a.Ctx.Core = tc.core(t)
				if code := runMv(a, []string{"prod-7.2", "prod-old"}); code != 0 {
					t.Fatalf("rc = %d, want 0; stderr %q", code, errb.String())
				}
				if n := strings.Count(errb.String(), notToldWarning); n != 1 {
					t.Errorf("the warning appeared %d times, want once: %q", n, errb.String())
				}
				if !exists(filepath.Join(a.Home, "work", "prod-old")) || exists(filepath.Join(a.Home, "work", "prod-7.2")) {
					t.Error("the folder was not left moved")
				}
				if y := fileText(t, file); !strings.Contains(y, "dir: prod-old") {
					t.Errorf("the move was not kept:\n%s", y)
				}
			})
		}
	})
}
