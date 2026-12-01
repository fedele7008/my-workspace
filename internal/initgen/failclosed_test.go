package initgen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"my-workspace/internal/config"
	"my-workspace/internal/diag"
	"my-workspace/internal/dialect"
	"my-workspace/internal/fsutil"
	"my-workspace/internal/paths"
	"my-workspace/pkg/protocol"
)

// kubeLike is a loaded add-on with one fail-closed wrap (kubectl) and one plain
// command, the shape of the kube add-on.
func kubeLike() loadedAddon {
	return loadedAddon{Name: "kube", Exe: "/x/my-workspace-kube", Manifest: protocol.Manifest{
		Protocol: 1, Name: "kube", Version: "0.1.0",
		Commands: []protocol.Command{
			{ID: "kc", DefaultName: "kc"},
			{ID: "kubectl", DefaultName: "kubectl"},
		},
		Wraps: []protocol.Wrap{{Command: "kubectl", FailClosed: true}},
	}}
}

// plainRbt is a loaded add-on whose wrap does not fail closed.
func plainRbt() loadedAddon {
	return loadedAddon{Name: "rbt", Exe: "/x/my-workspace-rbt", Manifest: protocol.Manifest{
		Protocol: 1, Name: "rbt", Version: "0.1.0",
		Commands: []protocol.Command{{ID: "rbt", DefaultName: "rbt"}},
		Wraps:    []protocol.Wrap{{Command: "rbt"}},
	}}
}

// failClosedFixture is a fixture whose state dir is its own, with kube and rbt
// enabled (or as given) in config.yaml.
func failClosedFixture(t *testing.T, cfg string) (*fixture, map[string]string, string) {
	t.Helper()
	f := newFixture(t)
	state := filepath.Join(f.home, "state")
	f.writeConfig(cfg)
	return f, map[string]string{"MW_STATE_DIR": state}, filepath.Join(state, failClosedFile)
}

const kubeRbtEnabled = "schema: 1\naddons:\n  kube:\n    enabled: true\n  rbt:\n    enabled: true\n"

func loaded(as ...loadedAddon) loaderFn {
	return func(config.Config, paths.Dirs, Options) ([]loadedAddon, []diag.Warning) { return as, nil }
}

func failedLoad(names ...string) loaderFn {
	return func(config.Config, paths.Dirs, Options) ([]loadedAddon, []diag.Warning) {
		var ws []diag.Warning
		for _, n := range names {
			ws = append(ws, diag.Warning{Source: "addons." + n, Msg: "add-on " + n + " not found; add-on skipped"})
		}
		return nil, ws
	}
}

// TestFailClosedRecord (D-25, T-05-12): a generation with a loaded add-on that
// declares a fail-closed wrap writes <state>/failclosed-wraps.json 0600 naming
// that wrap only; a wrap that does not fail closed (rbt) never appears; an
// identical second generation does not rewrite the file; an add-on that stops
// declaring it loses its entry; with no fail-closed wrap at all, no file is
// created.
func TestFailClosedRecord(t *testing.T) {
	t.Run("written once", func(t *testing.T) {
		f, extra, rec := failClosedFixture(t, kubeRbtEnabled)
		withLoader(t, loaded(kubeLike(), plainRbt()))
		if _, stderr := f.generate(extra); stderr != "" {
			t.Fatalf("good generation warned: %q", stderr)
		}
		fi, err := os.Stat(rec)
		if err != nil {
			t.Fatalf("no record: %v", err)
		}
		if perm := fi.Mode().Perm(); perm != 0o600 {
			t.Errorf("record mode = %o, want 600", perm)
		}
		data := readFile(t, rec)
		for _, want := range []string{`"schema":1`, `"kube"`, `"kubectl"`, `"fail_closed":true`} {
			if !strings.Contains(data, want) {
				t.Errorf("record lacks %s:\n%s", want, data)
			}
		}
		for _, bad := range []string{`"rbt"`, `"kc"`} {
			if strings.Contains(data, bad) {
				t.Errorf("record holds %s, it keeps only fail-closed wraps and their wrappers:\n%s", bad, data)
			}
		}

		old := time.Now().Add(-time.Hour).Truncate(time.Second)
		if err := os.Chtimes(rec, old, old); err != nil {
			t.Fatal(err)
		}
		f.generate(extra)
		if fi, _ := os.Stat(rec); !fi.ModTime().Equal(old) {
			t.Errorf("an identical generation rewrote the record (mtime %v, want %v)", fi.ModTime(), old)
		}
	})

	t.Run("entry dropped when no longer declared", func(t *testing.T) {
		f, extra, rec := failClosedFixture(t, kubeRbtEnabled)
		withLoader(t, loaded(kubeLike()))
		f.generate(extra)
		plain := kubeLike()
		plain.Manifest.Wraps[0].FailClosed = false
		withLoader(t, loaded(plain))
		f.generate(extra)
		if data := readFile(t, rec); strings.Contains(data, `"kube"`) {
			t.Errorf("kube no longer fails closed but keeps its entry:\n%s", data)
		}
	})

	t.Run("nothing to record, no file", func(t *testing.T) {
		f, extra, rec := failClosedFixture(t, kubeRbtEnabled)
		withLoader(t, loaded(plainRbt()))
		f.generate(extra)
		if exists(rec) {
			t.Errorf("a record holding nothing was created: %s", readFile(t, rec))
		}
	})

	t.Run("failed add-on keeps its entry", func(t *testing.T) {
		f, extra, rec := failClosedFixture(t, kubeRbtEnabled)
		withLoader(t, loaded(kubeLike(), plainRbt()))
		f.generate(extra)
		before := readFile(t, rec)
		withLoader(t, loaded(plainRbt()))
		_, _ = f.generate(map[string]string{"MW_STATE_DIR": extra["MW_STATE_DIR"]})
		if after := readFile(t, rec); after != before {
			t.Errorf("a shell start with kube failing changed the record:\nbefore %s\nafter  %s", before, after)
		}
	})
}

// TestFailClosedCheckReadOnly: Check (doctor's read-only generation) never
// writes the record, not even to heal a corrupt one, but still reads it, so the
// report shows the refusing stub init would define.
func TestFailClosedCheckReadOnly(t *testing.T) {
	t.Run("never created", func(t *testing.T) {
		f, extra, rec := failClosedFixture(t, kubeRbtEnabled)
		withLoader(t, loaded(kubeLike()))
		f.check(extra)
		if exists(rec) {
			t.Errorf("Check created the record")
		}
	})
	t.Run("corrupt kept", func(t *testing.T) {
		f, extra, rec := failClosedFixture(t, kubeRbtEnabled)
		if err := os.MkdirAll(filepath.Dir(rec), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(rec, []byte("not json"), 0o600); err != nil {
			t.Fatal(err)
		}
		withLoader(t, loaded(kubeLike(), plainRbt()))
		f.check(extra)
		if got := readFile(t, rec); got != "not json" {
			t.Errorf("Check healed the record: %q", got)
		}
		// Generate, which may write, heals it from the loaded manifests once
		// every enabled add-on loaded (C-WR-01).
		f.generate(extra)
		if got := readFile(t, rec); !strings.Contains(got, `"kubectl"`) {
			t.Errorf("a good generation did not heal the corrupt record: %q", got)
		}
	})
	t.Run("stub reported", func(t *testing.T) {
		f, extra, _ := failClosedFixture(t, kubeRbtEnabled)
		withLoader(t, loaded(kubeLike()))
		f.generate(extra)
		withLoader(t, failedLoad("kube"))
		r, _ := f.check(extra)
		var kinds []dialect.FuncKind
		for _, s := range r.Specs {
			if s.Addon == "kube" {
				kinds = append(kinds, s.Kind)
			}
		}
		if len(kinds) != 2 || kinds[0] != dialect.KindRefuse || kinds[1] != dialect.KindOriginal {
			t.Errorf("Check specs of kube = %v, want [refuse original] (kubectl, kubectl-ordinary)", kinds)
		}
		for _, a := range r.Addons {
			if a.Name == "kube" {
				t.Errorf("Check lists the stub as a loaded add-on")
			}
		}
	})
}

// TestFailClosedStubs (D-25, T-05-11, T-05-13): an enabled add-on that failed to
// load and has a record entry gets a refusing stub under the wrapper's name, its
// escape hatch, no completer and one warning; a disabled one gets nothing, an
// add-on without an entry gets nothing, and an unusable record costs a warning
// and no stub.
func TestFailClosedStubs(t *testing.T) {
	t.Run("enabled with entry", func(t *testing.T) {
		f, extra, _ := failClosedFixture(t, kubeRbtEnabled)
		withLoader(t, loaded(kubeLike(), plainRbt()))
		f.generate(extra)
		withFailure := func(c config.Config, d paths.Dirs, o Options) ([]loadedAddon, []diag.Warning) {
			as, _ := loaded(plainRbt())(c, d, o)
			return as, []diag.Warning{{Source: "addons.kube", Msg: "add-on kube not found; add-on skipped"}}
		}
		withLoader(t, withFailure)
		script, stderr := f.generate(extra)
		for _, want := range []string{
			"function kubectl {",
			"add-on ''kube'' did not load at shell start;",
			"see: my-workspace doctor",
			"the original stays reachable as ''kubectl-ordinary'",
			"function kubectl-ordinary {",
			"function rbt {", // the add-on that loaded is untouched
		} {
			if !strings.Contains(script, want) {
				t.Errorf("script lacks %q:\n%s", want, script)
			}
		}
		for _, bad := range []string{"complete -F __mw_c_kubectl ", "--fail-closed 'kube'", "'kc'"} {
			if strings.Contains(script, bad) {
				t.Errorf("script holds %q: the stub has no completer, never calls the core, and only the wrap is stubbed:\n%s", bad, script)
			}
		}
		if n := strings.Count(stderr, "kubectl refuses until it loads"); n != 1 {
			t.Errorf("stub warning appears %d times, want 1:\n%s", n, stderr)
		}
	})

	t.Run("disabled", func(t *testing.T) {
		f, extra, rec := failClosedFixture(t, kubeRbtEnabled)
		withLoader(t, loaded(kubeLike()))
		f.generate(extra)
		f.writeConfig("schema: 1\naddons:\n  kube:\n    enabled: false\n")
		withLoader(t, loaded())
		script, stderr := f.generate(extra)
		if strings.Contains(script, "kubectl") || strings.Contains(stderr, "refuses") {
			t.Errorf("a disabled add-on got a stub:\n%s\nstderr: %s", script, stderr)
		}
		// The record follows config.yaml: an add-on turned off loses its
		// entry, so a later broken config never stubs it (C-CR-03).
		if data := readFile(t, rec); strings.Contains(data, `"kube"`) {
			t.Errorf("a disabled add-on kept its record entry:\n%s", data)
		}
	})

	t.Run("failed without entry", func(t *testing.T) {
		f, extra, _ := failClosedFixture(t, "schema: 1\naddons:\n  kube:\n    enabled: true\n  other:\n    enabled: true\n")
		withLoader(t, loaded(kubeLike()))
		f.generate(extra)
		// kube still loads; only other fails, and the record never named it.
		withLoader(t, func(c config.Config, d paths.Dirs, o Options) ([]loadedAddon, []diag.Warning) {
			_, ws := failedLoad("other")(c, d, o)
			return []loadedAddon{kubeLike()}, ws
		})
		script, stderr := f.generate(extra)
		if strings.Contains(script, "did not load") || strings.Contains(stderr, "refuses") {
			t.Errorf("an add-on with no record entry got a stub:\n%s\nstderr: %s", script, stderr)
		}
	})

	t.Run("corrupt record", func(t *testing.T) {
		f, extra, rec := failClosedFixture(t, kubeRbtEnabled)
		if err := os.MkdirAll(filepath.Dir(rec), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(rec, []byte(`{"schema":1,"addons":`), 0o600); err != nil {
			t.Fatal(err)
		}
		withLoader(t, failedLoad("kube"))
		script, stderr := f.generate(extra)
		if strings.Contains(script, "did not load") {
			t.Errorf("a corrupt record produced a stub:\n%s", script)
		}
		if !strings.Contains(stderr, failClosedFile) || !strings.Contains(stderr, "stubs only from config.yaml") {
			t.Errorf("no warning about the corrupt record:\n%s", stderr)
		}
	})

	t.Run("symlinked record", func(t *testing.T) {
		// A record that is not a regular file is unusable even when its target
		// holds a valid entry: the read never follows a link (T-05-12).
		f, extra, rec := failClosedFixture(t, kubeRbtEnabled)
		withLoader(t, loaded(kubeLike()))
		f.generate(extra)
		target := rec + ".real"
		if err := os.Rename(rec, target); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, rec); err != nil {
			t.Fatal(err)
		}
		withLoader(t, failedLoad("kube"))
		script, stderr := f.generate(extra)
		if strings.Contains(script, "did not load") {
			t.Errorf("a symlinked record produced a stub:\n%s", script)
		}
		if !strings.Contains(stderr, "stubs only from config.yaml") {
			t.Errorf("no warning about the symlinked record:\n%s", stderr)
		}
	})

	t.Run("hostile names refused", func(t *testing.T) {
		// A tampered record cannot splice code: names pass the same tiers and the
		// quoter as a manifest's (T-05-12).
		f, extra, rec := failClosedFixture(t, kubeRbtEnabled)
		if err := os.MkdirAll(filepath.Dir(rec), 0o700); err != nil {
			t.Fatal(err)
		}
		body := `{"schema":1,"addons":{"kube":{"commands":[{"id":"x;rm -rf ~","default_name":"x;rm -rf ~"}],"wraps":[{"command":"x;rm -rf ~","fail_closed":true}]}}}`
		if err := os.WriteFile(rec, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		withLoader(t, failedLoad("kube"))
		script, _ := f.generate(extra)
		if strings.Contains(script, "rm -rf") {
			t.Errorf("a hostile record name reached the script:\n%s", script)
		}
	})
}

// TestFailClosedPromptStub (D-25 with KUBE-09): the record keeps the prompt a
// fail-closed add-on declared, so a shell start where it cannot load still
// defines mw_<name>_prompt, as the stub that prints [k8s:?] without reading
// the index: a PS1 that calls it never hits "command not found". A record
// written before the field existed has no prompt and gets no stub prompt.
func TestFailClosedPromptStub(t *testing.T) {
	kubePrompt := func() loadedAddon {
		a := kubeLike()
		a.Manifest.Prompt = &protocol.PromptSpec{Kind: protocol.PromptKubeconfig, Index: "kube/prompt.tsv"}
		return a
	}
	t.Run("recorded prompt", func(t *testing.T) {
		f, extra, rec := failClosedFixture(t, kubeRbtEnabled)
		withLoader(t, loaded(kubePrompt(), plainRbt()))
		f.generate(extra)
		data, err := os.ReadFile(rec)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), `"prompt":{"kind":"kubeconfig","index":"kube/prompt.tsv"}`) {
			t.Errorf("the record does not keep the prompt:\n%s", data)
		}
		withLoader(t, failedLoad("kube"))
		script, stderr := f.generate(extra)
		if n := strings.Count(stderr, "my-workspace:"); n != 3 {
			t.Errorf("init printed %d lines, want the add-on's line and the stub's two (no line of its own for the prompt):\n%s", n, stderr)
		}
		if !strings.Contains(script, "function mw_kube_prompt {") || !strings.Contains(script, "'[k8s:?]'") {
			t.Errorf("no stub prompt for the add-on that did not load:\n%s", script)
		}
		if strings.Contains(script, "prompt.tsv") {
			t.Errorf("the stub prompt reads the index:\n%s", script)
		}
	})
	t.Run("old record", func(t *testing.T) {
		f, extra, rec := failClosedFixture(t, kubeRbtEnabled)
		if err := os.MkdirAll(filepath.Dir(rec), 0o700); err != nil {
			t.Fatal(err)
		}
		body := `{"schema":1,"addons":{"kube":{"commands":[{"id":"kubectl","default_name":"kubectl"}],"wraps":[{"command":"kubectl","fail_closed":true}]}}}`
		if err := os.WriteFile(rec, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		withLoader(t, failedLoad("kube"))
		script, _ := f.generate(extra)
		if !strings.Contains(script, "function kubectl {") {
			t.Fatalf("the old record no longer stubs kubectl:\n%s", script)
		}
		if strings.Contains(script, "mw_kube_prompt") {
			t.Errorf("a record without a prompt got a stub prompt:\n%s", script)
		}
	})
	t.Run("loaded add-on keeps the real prompt", func(t *testing.T) {
		f, extra, _ := failClosedFixture(t, kubeRbtEnabled)
		withLoader(t, loaded(kubePrompt()))
		script, _ := f.generate(extra)
		if !strings.Contains(script, "prompt.tsv") || strings.Contains(script, "did not load at shell start, so no cluster") {
			t.Errorf("a loaded add-on lost its real prompt:\n%s", script)
		}
	})
}

// TestFailClosedUnusableRecordKept (C-WR-01): a record that cannot be used is
// never replaced by one that lacks the entries it may hold. While an enabled
// add-on fails to load it stays as it is, so every such start warns again;
// it is rebuilt only by a start in which every enabled add-on loaded. A
// record of a newer schema (written by a newer core) is never rewritten.
func TestFailClosedUnusableRecordKept(t *testing.T) {
	put := func(t *testing.T, rec, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(rec), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(rec, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("an add-on failed", func(t *testing.T) {
		f, extra, rec := failClosedFixture(t, kubeRbtEnabled)
		put(t, rec, `{"schema":1,"addons":`)
		withLoader(t, func(c config.Config, d paths.Dirs, o Options) ([]loadedAddon, []diag.Warning) {
			_, ws := failedLoad("kube")(c, d, o)
			return []loadedAddon{plainRbt()}, ws
		})
		for i := 0; i < 2; i++ {
			_, stderr := f.generate(extra)
			if got := readFile(t, rec); got != `{"schema":1,"addons":` {
				t.Fatalf("start %d rewrote the unusable record: %q", i+1, got)
			}
			if !strings.Contains(stderr, failClosedFile) {
				t.Errorf("start %d did not warn about the record:\n%s", i+1, stderr)
			}
		}
	})
	t.Run("newer schema", func(t *testing.T) {
		f, extra, rec := failClosedFixture(t, kubeRbtEnabled)
		const newer = `{"schema":2,"addons":{"kube":{"future":true}}}`
		put(t, rec, newer)
		withLoader(t, loaded(kubeLike(), plainRbt()))
		f.generate(extra)
		if got := readFile(t, rec); got != newer {
			t.Errorf("a record of a newer schema was rewritten: %q", got)
		}
	})
}

// TestFailClosedRecordLocked (C-WR-02): the record's read-modify-write runs
// under <state>/failclosed-wraps.lock. A shell start that changes the record
// reads it again under the lock, so an entry another shell wrote meanwhile is
// kept (no lost update). A lock another process holds is waited for only
// briefly: the start then skips the update and never blocks.
func TestFailClosedRecordLocked(t *testing.T) {
	const cfg = "schema: 1\naddons:\n  kube:\n    enabled: true\n  other:\n    enabled: true\n"
	t.Run("no lost update", func(t *testing.T) {
		f, extra, rec := failClosedFixture(t, cfg)
		other := `{"schema":1,"addons":{"other":{"commands":[{"id":"oc","default_name":"oc"}],"wraps":[{"command":"oc","fail_closed":true}]}}}` + "\n"
		old := failClosedRaceHook
		failClosedRaceHook = func() {
			// Another shell writes its entry between this start's first read
			// and its write.
			if err := os.MkdirAll(filepath.Dir(rec), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(rec, []byte(other), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		t.Cleanup(func() { failClosedRaceHook = old })
		withLoader(t, func(c config.Config, d paths.Dirs, o Options) ([]loadedAddon, []diag.Warning) {
			_, ws := failedLoad("other")(c, d, o)
			return []loadedAddon{kubeLike()}, ws
		})
		f.generate(extra)
		data := readFile(t, rec)
		for _, want := range []string{`"kube"`, `"other"`} {
			if !strings.Contains(data, want) {
				t.Errorf("the record lost %s:\n%s", want, data)
			}
		}
	})
	t.Run("held lock", func(t *testing.T) {
		f, extra, rec := failClosedFixture(t, cfg)
		withLoader(t, loaded(kubeLike()))
		lock := filepath.Join(filepath.Dir(rec), "failclosed-wraps.lock")
		start := time.Now()
		err := fsutil.WithLock(lock, func() error {
			f.generate(extra)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("the shell start waited %v for the lock", d)
		}
		if exists(rec) {
			t.Errorf("the record was written without the lock: %s", readFile(t, rec))
		}
		f.generate(extra)
		if !exists(rec) {
			t.Errorf("the next start did not write the record")
		}
	})
}
