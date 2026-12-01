package kubeaddon

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// fixedNow makes nowFn return t for the test.
func fixedNow(t *testing.T, when time.Time) {
	t.Helper()
	old := nowFn
	nowFn = func() time.Time { return when }
	t.Cleanup(func() { nowFn = old })
}

// testStamp is the instant the backup tests switch at, and its file suffix.
var testStamp = time.Date(2026, 12, 1, 6, 0, 11, 0, time.FixedZone("KST", 9*3600))

const testStampName = "config.mw-backup-20261130T210011Z"

// symHome is a temp HOME with two kubeconfig files under kc/; nothing here
// touches the developer's ~/.kube.
func symHome(t *testing.T) (home, a, b string) {
	t.Helper()
	home = t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "kc"), 0o700); err != nil {
		t.Fatal(err)
	}
	a, b = filepath.Join(home, "kc", "a.yaml"), filepath.Join(home, "kc", "b.yaml")
	for _, p := range []string{a, b} {
		if err := os.WriteFile(p, []byte(kubeconfigBody(filepath.Base(p), filepath.Base(p))), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return home, a, b
}

// wantLink fails unless ~/.kube/config is a symlink whose text is target.
func wantLink(t *testing.T, home, target string) {
	t.Helper()
	cfg := filepath.Join(home, ".kube", "config")
	fi, err := os.Lstat(cfg)
	if err != nil {
		t.Fatalf("lstat ~/.kube/config: %v", err)
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("~/.kube/config is %v, want a symlink", fi.Mode())
	}
	if got, _ := os.Readlink(cfg); got != target {
		t.Fatalf("~/.kube/config -> %q, want %q", got, target)
	}
}

// kubeDirNames lists ~/.kube, sorted.
func kubeDirNames(t *testing.T, home string) []string {
	t.Helper()
	ents, err := os.ReadDir(filepath.Join(home, ".kube"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	slices.Sort(out)
	return out
}

func writeRealConfig(t *testing.T, home, body string, mode os.FileMode) string {
	t.Helper()
	cfg := filepath.Join(home, ".kube", "config")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(cfg, mode); err != nil {
		t.Fatal(err)
	}
	return cfg
}

// TestSymlinkCreatesKubeDir: with no ~/.kube the switch creates it 0700 and
// points config at the target; nothing is backed up or replaced.
func TestSymlinkCreatesKubeDir(t *testing.T) {
	home, a, _ := symHome(t)
	backup, previous, err := switchGlobal(home, a)
	if err != nil {
		t.Fatalf("switchGlobal: %v", err)
	}
	if backup != "" || previous != "" {
		t.Errorf("backup %q previous %q, want both empty", backup, previous)
	}
	fi, err := os.Stat(filepath.Join(home, ".kube"))
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got != 0o700 {
		t.Errorf("~/.kube mode = %o, want 700", got)
	}
	wantLink(t, home, a)
	if got := kubeDirNames(t, home); !slices.Equal(got, []string{"config"}) {
		t.Errorf("~/.kube holds %q, want only config", got)
	}
}

// TestSymlinkBacksUpRealFile: a real file is hard-linked to a stamped backup
// (same inode, same bytes) before config becomes the symlink; a later switch
// replaces the symlink and makes no new backup.
func TestSymlinkBacksUpRealFile(t *testing.T) {
	fixedNow(t, testStamp)
	home, a, b := symHome(t)
	body := "apiVersion: v1\nkind: Config\n# the user's own file\n"
	cfg := writeRealConfig(t, home, body, 0o600)
	orig, err := os.Stat(cfg)
	if err != nil {
		t.Fatal(err)
	}
	backup, previous, err := switchGlobal(home, a)
	if err != nil {
		t.Fatalf("switchGlobal: %v", err)
	}
	want := filepath.Join(home, ".kube", testStampName)
	if backup != want {
		t.Fatalf("backup = %q, want %q", backup, want)
	}
	if previous != "" {
		t.Errorf("previous = %q, want empty for a real file", previous)
	}
	bfi, err := os.Lstat(backup)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(orig, bfi) {
		t.Errorf("the backup is not the original inode")
	}
	if got, _ := os.ReadFile(backup); string(got) != body {
		t.Errorf("backup bytes = %q, want %q", got, body)
	}
	wantLink(t, home, a)

	backup, previous, err = switchGlobal(home, b)
	if err != nil {
		t.Fatalf("second switchGlobal: %v", err)
	}
	if backup != "" {
		t.Errorf("second switch backed up %q, want nothing", backup)
	}
	if previous != a {
		t.Errorf("second switch previous = %q, want %q", previous, a)
	}
	wantLink(t, home, b)
	if got := kubeDirNames(t, home); !slices.Equal(got, []string{"config", testStampName}) {
		t.Errorf("~/.kube holds %q, want config and one backup", got)
	}
	if got, _ := os.ReadFile(a); !strings.Contains(string(got), "a.yaml") {
		t.Errorf("the replaced link's target changed: %q", got)
	}
}

// TestSymlinkStampCollision: a backup name already taken is never overwritten;
// the next free suffix is used.
func TestSymlinkStampCollision(t *testing.T) {
	fixedNow(t, testStamp)
	home, a, _ := symHome(t)
	writeRealConfig(t, home, "new\n", 0o600)
	taken := filepath.Join(home, ".kube", testStampName)
	if err := os.WriteFile(taken, []byte("older backup\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	backup, _, err := switchGlobal(home, a)
	if err != nil {
		t.Fatalf("switchGlobal: %v", err)
	}
	if want := taken + "-2"; backup != want {
		t.Fatalf("backup = %q, want %q", backup, want)
	}
	if got, _ := os.ReadFile(taken); string(got) != "older backup\n" {
		t.Errorf("the older backup was overwritten: %q", got)
	}
	if got, _ := os.ReadFile(backup); string(got) != "new\n" {
		t.Errorf("backup bytes = %q", got)
	}
	wantLink(t, home, a)
}

// TestSymlinkRefusesDirectory: a directory at ~/.kube/config is refused and
// left exactly as it was; no backup, no temp link.
func TestSymlinkRefusesDirectory(t *testing.T) {
	home, a, _ := symHome(t)
	cfg := filepath.Join(home, ".kube", "config")
	if err := os.MkdirAll(cfg, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg, "inside"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err := switchGlobal(home, a)
	if err == nil || !strings.Contains(err.Error(), "~/.kube/config is a directory; nothing changed") {
		t.Fatalf("err = %v, want the directory refusal", err)
	}
	if fi, err := os.Lstat(cfg); err != nil || !fi.IsDir() {
		t.Fatalf("config is no longer the directory: %v %v", fi, err)
	}
	if got, _ := os.ReadFile(filepath.Join(cfg, "inside")); string(got) != "x" {
		t.Errorf("the directory's content changed")
	}
	if got := kubeDirNames(t, home); !slices.Equal(got, []string{"config"}) {
		t.Errorf("~/.kube holds %q, want only config", got)
	}
}

// TestSymlinkReplacesForeignLink: a symlink the registry does not know is the
// user's own: it is replaced, its target file is untouched, and the old link
// text is returned so the caller can print it.
func TestSymlinkReplacesForeignLink(t *testing.T) {
	home, a, _ := symHome(t)
	own := filepath.Join(home, "elsewhere.yaml")
	if err := os.WriteFile(own, []byte("mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".kube"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(own, filepath.Join(home, ".kube", "config")); err != nil {
		t.Fatal(err)
	}
	backup, previous, err := switchGlobal(home, a)
	if err != nil {
		t.Fatalf("switchGlobal: %v", err)
	}
	if backup != "" || previous != own {
		t.Errorf("backup %q previous %q, want \"\" and %q", backup, previous, own)
	}
	if got, _ := os.ReadFile(own); string(got) != "mine\n" {
		t.Errorf("the old link's target changed: %q", got)
	}
	wantLink(t, home, a)
}

// TestSymlinkSameTargetNoop: a link already on the target is left alone.
func TestSymlinkSameTargetNoop(t *testing.T) {
	home, a, _ := symHome(t)
	if _, _, err := switchGlobal(home, a); err != nil {
		t.Fatal(err)
	}
	before, _ := os.Lstat(filepath.Join(home, ".kube", "config"))
	backup, previous, err := switchGlobal(home, a)
	if err != nil || backup != "" || previous != "" {
		t.Fatalf("switch to the same target: backup %q previous %q err %v", backup, previous, err)
	}
	after, _ := os.Lstat(filepath.Join(home, ".kube", "config"))
	if !os.SameFile(before, after) {
		t.Errorf("the link was replaced although it already pointed at the target")
	}
}

// TestSymlinkLoopRefused: a cluster whose kubeconfig is ~/.kube/config itself
// would become a link to itself. When config is a real file that is the same
// file, nothing needs to change; when config is a link elsewhere, the switch
// refuses.
func TestSymlinkLoopRefused(t *testing.T) {
	home, a, _ := symHome(t)
	cfg := writeRealConfig(t, home, "own\n", 0o600)
	backup, previous, err := switchGlobal(home, cfg)
	if err != nil || backup != "" || previous != "" {
		t.Fatalf("switch to the real config itself: backup %q previous %q err %v", backup, previous, err)
	}
	if fi, _ := os.Lstat(cfg); !fi.Mode().IsRegular() {
		t.Fatalf("the real config is no longer a regular file")
	}
	if err := os.Remove(cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(a, cfg); err != nil {
		t.Fatal(err)
	}
	if _, _, err := switchGlobal(home, cfg); err == nil {
		t.Fatalf("switching to ~/.kube/config while it links elsewhere succeeded")
	}
	wantLink(t, home, a)
}

// TestSymlinkCopyFallback: when a hard link is impossible (EXDEV) the backup
// is an exclusive copy with the same bytes and at most 0600 permission bits.
func TestSymlinkCopyFallback(t *testing.T) {
	fixedNow(t, testStamp)
	old := linkFn
	linkFn = func(oldname, newname string) error {
		return &os.LinkError{Op: "link", Old: oldname, New: newname, Err: syscall.EXDEV}
	}
	t.Cleanup(func() { linkFn = old })
	home, a, _ := symHome(t)
	body := "apiVersion: v1\n# copied, not linked\n"
	cfg := writeRealConfig(t, home, body, 0o644)
	orig, _ := os.Stat(cfg)
	backup, _, err := switchGlobal(home, a)
	if err != nil {
		t.Fatalf("switchGlobal: %v", err)
	}
	bfi, err := os.Lstat(backup)
	if err != nil {
		t.Fatal(err)
	}
	if !bfi.Mode().IsRegular() || os.SameFile(orig, bfi) {
		t.Errorf("the fallback backup is not a separate regular file")
	}
	if got := bfi.Mode().Perm(); got != 0o600 {
		t.Errorf("backup mode = %o, want 600", got)
	}
	if got, _ := os.ReadFile(backup); !bytes.Equal(got, []byte(body)) {
		t.Errorf("backup bytes = %q, want %q", got, body)
	}
	wantLink(t, home, a)
}

// TestSymlinkConcurrent: two goroutines switching through the locked path at
// once end with one valid symlink, a recorded name that matches it, and no
// leftover temp link.
func TestSymlinkConcurrent(t *testing.T) {
	home, a, b := symHome(t)
	state := filepath.Join(home, ".local", "state", "my-workspace")
	ca, cb := Cluster{Name: "a", Kubeconfig: a}, Cluster{Name: "b", Kubeconfig: b}
	var wg sync.WaitGroup
	errs := make(chan error, 40)
	for _, c := range []Cluster{ca, cb} {
		wg.Add(1)
		go func(c Cluster) {
			defer wg.Done()
			for range 20 {
				if _, _, err := globalSwitch(state, home, c); err != nil {
					errs <- err
				}
			}
		}(c)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent switch: %v", err)
	}
	cfg := filepath.Join(home, ".kube", "config")
	got, err := os.Readlink(cfg)
	if err != nil || (got != a && got != b) {
		t.Fatalf("~/.kube/config -> %q (%v), want one of the targets", got, err)
	}
	if names := kubeDirNames(t, home); !slices.Equal(names, []string{"config"}) {
		t.Errorf("~/.kube holds %q, want only config", names)
	}
	st, err := LoadState(state)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{a: "a", b: "b"}[got]; st.Global != want {
		t.Errorf("state.json global = %q, want %q (the link's)", st.Global, want)
	}
}

// TestSymlinkConcurrentReader: a reader stat-ing ~/.kube/config while the
// link flips never sees it missing (rename(2), never rm then ln).
func TestSymlinkConcurrentReader(t *testing.T) {
	home, a, b := symHome(t)
	if _, _, err := switchGlobal(home, a); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(home, ".kube", "config")
	stop := make(chan struct{})
	var missing, reads int
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			reads++
			if _, err := os.Stat(cfg); errors.Is(err, os.ErrNotExist) {
				missing++
			}
		}
	}()
	for i := range 200 {
		target := a
		if i%2 == 0 {
			target = b
		}
		if _, _, err := switchGlobal(home, target); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	<-done
	if missing > 0 {
		t.Errorf("a reader saw ~/.kube/config missing %d times in %d reads", missing, reads)
	}
}

// TestSymlinkGlobalFileAndIsGlobal: globalFile reports none, a link and a real
// file; isGlobal compares by inode.
func TestSymlinkGlobalFileAndIsGlobal(t *testing.T) {
	home, a, b := symHome(t)
	if target, isLink, err := globalFile(home); target != "" || isLink || err != nil {
		t.Errorf("no config: %q %v %v", target, isLink, err)
	}
	if isGlobal(home, Cluster{Name: "a", Kubeconfig: a}) {
		t.Errorf("isGlobal with no config")
	}
	if _, _, err := switchGlobal(home, a); err != nil {
		t.Fatal(err)
	}
	if target, isLink, err := globalFile(home); target != a || !isLink || err != nil {
		t.Errorf("link: %q %v %v", target, isLink, err)
	}
	if !isGlobal(home, Cluster{Name: "a", Kubeconfig: a}) || isGlobal(home, Cluster{Name: "b", Kubeconfig: b}) {
		t.Errorf("isGlobal does not follow the link")
	}
	cfg := filepath.Join(home, ".kube", "config")
	_ = os.Remove(cfg)
	writeRealConfig(t, home, "own\n", 0o600)
	if target, isLink, err := globalFile(home); target != cfg || isLink || err != nil {
		t.Errorf("real file: %q %v %v", target, isLink, err)
	}
}

// TestStateRoundTrip: a missing state is empty, updateState records the
// global name with mode 0600, a bad file is replaced, a newer one is kept.
func TestStateRoundTrip(t *testing.T) {
	dir := t.TempDir()
	if s, err := LoadState(dir); err != nil || s.Global != "" || s.Version != 1 {
		t.Fatalf("missing state: %+v %v", s, err)
	}
	if err := updateState(dir, func(s *State) bool { s.Global = "dev-us"; return true }); err != nil {
		t.Fatal(err)
	}
	s, err := LoadState(dir)
	if err != nil || s.Global != "dev-us" {
		t.Fatalf("after update: %+v %v", s, err)
	}
	fi, err := os.Stat(statePath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got != 0o600 {
		t.Errorf("state.json mode = %o, want 600", got)
	}

	if err := os.WriteFile(statePath(dir), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadState(dir); err == nil {
		t.Errorf("a bad state.json loaded without an error")
	}
	if err := updateState(dir, func(s *State) bool { s.Global = "prod-eu"; return true }); err != nil {
		t.Fatalf("update over a bad file: %v", err)
	}
	if s, _ := LoadState(dir); s.Global != "prod-eu" {
		t.Errorf("bad file not replaced: %+v", s)
	}

	newer := []byte(`{"version": 2, "global": "x"}` + "\n")
	if err := os.WriteFile(statePath(dir), newer, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := updateState(dir, func(s *State) bool { s.Global = "y"; return true }); !errors.Is(err, errStateNewer) {
		t.Errorf("update over a newer file: %v, want errStateNewer", err)
	}
	if got, _ := os.ReadFile(statePath(dir)); !bytes.Equal(got, newer) {
		t.Errorf("a newer state.json was rewritten: %q", got)
	}
}

// globalApp is a testApp with a state dir and the clusters dev-us
// (production: false), stage (production: false) and prod-eu.
func globalApp(t *testing.T) *testApp {
	t.Helper()
	ta := newTestApp(t)
	ta.StateDir = filepath.Join(ta.home, ".local", "state", "my-workspace")
	ta.Ctx.StateDir = ta.StateDir
	ta.Ctx.CommandID = "switch"
	ta.seed(t, []string{"dev-us", "stage", "prod-eu"}, "dev-us", "stage")
	return ta
}

// TestSwitchGlobal: kc NAME --global on a non-production cluster points
// ~/.kube/config at its file, records its name in state.json, says so, and
// switches this terminal with the usual three exports.
func TestSwitchGlobal(t *testing.T) {
	ta := globalApp(t)
	rec := stubTypedName(t, false, true)
	if code := ta.switchCluster([]string{"dev-us", "--global"}); code != 0 {
		t.Fatalf("kc dev-us --global = %d\nstderr: %s", code, ta.err.String())
	}
	if rec.calls != 0 {
		t.Errorf("a non-production global switch asked for the name")
	}
	devFile := filepath.Join(ta.home, "kc", "dev-us.yaml")
	wantLink(t, ta.home, devFile)
	want := []string{"export KUBECONFIG=" + devFile, "export MW_KUBE_CLUSTER=dev-us", "export MW_KUBE_PROD=0"}
	if got := ta.exports(t); !slices.Equal(got, want) {
		t.Errorf("exports = %q, want %q", got, want)
	}
	if s, err := LoadState(ta.StateDir); err != nil || s.Global != "dev-us" {
		t.Errorf("state.json = %+v %v, want global dev-us", s, err)
	}
	if !strings.Contains(ta.err.String(), "~/.kube/config now points at it") {
		t.Errorf("stderr lacks the global note: %q", ta.err.String())
	}
	if _, err := os.Stat(filepath.Join(ta.StateDir, "kube", "global.lock")); err != nil {
		t.Errorf("the switch did not take the global lock: %v", err)
	}
	checkWidth(t, ta)
}

// TestSwitchGlobalBackupMessage: replacing a real file tells the user where
// the backup is, on lines that fit 80 columns.
func TestSwitchGlobalBackupMessage(t *testing.T) {
	fixedNow(t, testStamp)
	ta := globalApp(t)
	writeRealConfig(t, ta.home, "own\n", 0o600)
	if code := ta.switchCluster([]string{"stage", "--global"}); code != 0 {
		t.Fatalf("kc stage --global = %d\nstderr: %s", code, ta.err.String())
	}
	for _, want := range []string{"your previous ~/.kube/config is saved as", "~/.kube/" + testStampName} {
		if !strings.Contains(ta.err.String(), want) {
			t.Errorf("stderr lacks %q: %q", want, ta.err.String())
		}
	}
	checkWidth(t, ta)
}

// TestSwitchGlobalForeignLinkMessage: replacing a symlink to an unregistered
// file prints what it pointed at; replacing one to a registered file does not.
func TestSwitchGlobalForeignLinkMessage(t *testing.T) {
	ta := globalApp(t)
	own := filepath.Join(ta.home, "mine.yaml")
	if err := os.WriteFile(own, []byte("mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(ta.home, ".kube"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(own, filepath.Join(ta.home, ".kube", "config")); err != nil {
		t.Fatal(err)
	}
	if code := ta.switchCluster([]string{"dev-us", "--global"}); code != 0 {
		t.Fatalf("kc dev-us --global = %d\nstderr: %s", code, ta.err.String())
	}
	if !strings.Contains(ta.err.String(), "~/mine.yaml") {
		t.Errorf("stderr does not name the replaced link's target: %q", ta.err.String())
	}
	ta.err.Reset()
	if code := ta.switchCluster([]string{"stage", "--global"}); code != 0 {
		t.Fatalf("kc stage --global = %d", code)
	}
	if strings.Contains(ta.err.String(), "no longer points at") {
		t.Errorf("replacing a registered cluster's link printed a note: %q", ta.err.String())
	}
	checkWidth(t, ta)
}

// TestSwitchGlobalProduction: a production target asks for the typed name on
// the terminal with the global wording; the right name switches, anything else
// cancels with 1 and no change, and no terminal refuses with 1.
func TestSwitchGlobalProduction(t *testing.T) {
	ta := globalApp(t)
	if code := ta.switchCluster([]string{"dev-us", "--global"}); code != 0 {
		t.Fatalf("setup switch = %d", code)
	}
	devFile := filepath.Join(ta.home, "kc", "dev-us.yaml")
	prodFile := filepath.Join(ta.home, "kc", "prod-eu.yaml")

	for _, tc := range []struct {
		name    string
		ok, tty bool
		want    string
	}{
		{"cancel", false, true, "cancelled"},
		{"no terminal", false, false, "no terminal to confirm on"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_ = os.Remove(ta.directives)
			ta.err.Reset()
			rec := stubTypedName(t, tc.ok, tc.tty)
			if code := ta.switchCluster([]string{"prod-eu", "--global"}); code != 1 {
				t.Errorf("kc prod-eu --global = %d, want 1", code)
			}
			if rec.calls != 1 || rec.want != "prod-eu" {
				t.Errorf("typedName calls %d want %q", rec.calls, rec.want)
			}
			if !strings.Contains(ta.err.String(), tc.want) {
				t.Errorf("stderr lacks %q: %q", tc.want, ta.err.String())
			}
			wantLink(t, ta.home, devFile)
			if got := ta.exports(t); len(got) != 0 {
				t.Errorf("a refused switch exported %q", got)
			}
			if s, _ := LoadState(ta.StateDir); s.Global != "dev-us" {
				t.Errorf("a refused switch recorded %q", s.Global)
			}
		})
	}

	_ = os.Remove(ta.directives)
	ta.err.Reset()
	ta.env["NO_COLOR"] = "1"
	rec := stubTypedName(t, true, true)
	if code := ta.switchCluster([]string{"prod-eu", "--global"}); code != 0 {
		t.Fatalf("confirmed kc prod-eu --global = %d\nstderr: %s", code, ta.err.String())
	}
	for _, want := range []string{
		"PRODUCTION  prod-eu  (https://api.prod-eu.example.test)",
		"every terminal will use it (~/.kube/config)",
		"Type the cluster name to run it, or press Enter to cancel:",
	} {
		if !strings.Contains(rec.banner, want) {
			t.Errorf("banner lacks %q:\n%s", want, rec.banner)
		}
	}
	wantLink(t, ta.home, prodFile)
	if got := ta.exports(t); !slices.Contains(got, "export MW_KUBE_PROD=1") {
		t.Errorf("exports = %q, want MW_KUBE_PROD=1", got)
	}
	if s, _ := LoadState(ta.StateDir); s.Global != "prod-eu" {
		t.Errorf("state.json global = %q, want prod-eu", s.Global)
	}
}

// TestSwitchGlobalMissingFile: the D-06 refusal applies to --global too; the
// link stays where it was.
func TestSwitchGlobalMissingFile(t *testing.T) {
	ta := globalApp(t)
	if code := ta.switchCluster([]string{"dev-us", "--global"}); code != 0 {
		t.Fatalf("setup switch = %d", code)
	}
	if err := os.Remove(filepath.Join(ta.home, "kc", "stage.yaml")); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(ta.directives)
	ta.err.Reset()
	if code := ta.switchCluster([]string{"stage", "--global"}); code != 1 {
		t.Errorf("kc stage --global with the file gone = %d, want 1", code)
	}
	if !strings.Contains(ta.err.String(), "add stage NEWPATH") {
		t.Errorf("stderr lacks the re-add hint: %q", ta.err.String())
	}
	wantLink(t, ta.home, filepath.Join(ta.home, "kc", "dev-us.yaml"))
}

// TestSwitchGlobalDirectory: a directory at ~/.kube/config refuses with exit 1
// and no exports.
func TestSwitchGlobalDirectory(t *testing.T) {
	ta := globalApp(t)
	if err := os.MkdirAll(filepath.Join(ta.home, ".kube", "config"), 0o700); err != nil {
		t.Fatal(err)
	}
	if code := ta.switchCluster([]string{"dev-us", "--global"}); code != 1 {
		t.Errorf("kc dev-us --global over a directory = %d, want 1", code)
	}
	if !strings.Contains(ta.err.String(), "is a directory; nothing changed") {
		t.Errorf("stderr: %q", ta.err.String())
	}
	if got := ta.exports(t); len(got) != 0 {
		t.Errorf("exports = %q, want none", got)
	}
}

// TestSwitchGlobalUnsetConflict: --global with --unset is a usage error.
func TestSwitchGlobalUnsetConflict(t *testing.T) {
	ta := globalApp(t)
	if code := ta.switchCluster([]string{"--unset", "--global"}); code != 2 {
		t.Errorf("kc --unset --global = %d, want 2", code)
	}
}
