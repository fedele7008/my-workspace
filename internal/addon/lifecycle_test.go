//go:build unix

package addon

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"my-workspace/internal/paths"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// The test binary is itself an add-on built from the SDK: started with
// MW_TEST_LIFECYCLE_ADDON=1 it answers the protocol verbs instead of running
// tests, so the lifecycle round trip exercises the real SDK against the real
// core calls. This is the only TestMain of the package.
const (
	envTestAddon  = "MW_TEST_LIFECYCLE_ADDON"
	envTestRecord = "MW_TEST_RECORD"
)

func TestMain(m *testing.M) {
	if os.Getenv(envTestAddon) == "1" {
		os.Exit(addonsdk.MainFull(lifecycleManifest, lifecycleHandlers()))
	}
	os.Exit(m.Run())
}

var lifecycleManifest = protocol.Manifest{
	Protocol:  1,
	Name:      "x",
	Version:   "1",
	Commands:  []protocol.Command{{ID: "a", DefaultName: "xa"}},
	Lifecycle: []string{protocol.LifecycleExport, protocol.LifecycleImport, protocol.LifecycleDoctor},
}

// recordEnv writes the add-on's whole environment to <record>/env-<verb>.
func recordEnv(verb string) {
	if dir := os.Getenv(envTestRecord); dir != "" {
		_ = os.WriteFile(filepath.Join(dir, "env-"+verb), []byte(strings.Join(os.Environ(), "\n")), 0o600)
	}
}

func lifecycleHandlers() addonsdk.Handlers {
	return addonsdk.Handlers{
		Run: func(addonsdk.Context, string, []string) int { return 0 },
		Export: func(_ addonsdk.Context, req protocol.ExportRequest) (protocol.ExportResult, error) {
			recordEnv("export")
			return protocol.ExportResult{
				Schema:        1,
				PayloadSchema: 1,
				Summary:       "1 file",
				Files:         []protocol.PayloadFile{{Path: "state.txt", Mode: 0o600, Data: []byte("token=abc\n" + req.Home + "\n")}},
				Secrets:       []protocol.SecretRef{{File: "state.txt", Where: "line 1", Kind: "token", Subject: "x"}},
				View:          &protocol.View{Header: []string{"item", "state"}, Rows: [][]string{{"state.txt", "ready"}}},
			}, nil
		},
		Import: func(_ addonsdk.Context, req protocol.ImportRequest) (protocol.ImportResult, error) {
			recordEnv("import")
			if dir := os.Getenv(envTestRecord); dir != "" {
				b, _ := json.Marshal(req)
				_ = os.WriteFile(filepath.Join(dir, "request.json"), b, 0o600)
			}
			copied, err := addonsdk.BackupFile(req.BackupDir, filepath.Join(req.Target.Home, "state.txt"), "state.txt")
			if err != nil {
				return protocol.ImportResult{}, err
			}
			res := protocol.ImportResult{Changes: []protocol.Change{{Action: "add", Kind: "item", Subject: "state.txt"}}}
			if copied {
				res.BackedUp = []string{"state.txt"}
			}
			return res, nil
		},
		Doctor: func(addonsdk.Context) ([]protocol.DoctorCheck, error) {
			recordEnv("doctor")
			return []protocol.DoctorCheck{{Status: "warn", Message: "something to look at", Fix: "look at it"}}, nil
		},
	}
}

// lifecycleAddon returns the path of this test binary and the environment to run
// it as an add-on: LifecycleEnv as the core builds it, plus the re-exec switch and
// the record directory the handlers write to.
func lifecycleAddon(t *testing.T) (exe string, env []string, record string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	record = t.TempDir()
	dirs := paths.Dirs{Config: t.TempDir(), State: t.TempDir(), Cache: t.TempDir()}
	env = LifecycleEnv("x", dirs, "/core/my-workspace", "test", nil, os.Getenv)
	return exe, append(env, envTestAddon+"=1", envTestRecord+"="+record), record
}

// runImportCall is the test stand-in for the pass-through runner: start, hand
// the descriptors over, wait, collect.
func runImportCall(t *testing.T, c *ImportCall) (protocol.ImportResult, error) {
	t.Helper()
	if err := c.Cmd.Start(); err != nil {
		c.Close()
		t.Fatal(err)
	}
	c.AfterStart()
	if err := c.Cmd.Wait(); err != nil {
		c.Close()
		t.Fatalf("import add-on: %v", err)
	}
	return c.Result()
}

func envOf(t *testing.T, file string) []string {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(string(b), "\n")
}

func hasEnv(env []string, name string) bool {
	for _, e := range env {
		if strings.HasPrefix(e, name+"=") {
			return true
		}
	}
	return false
}

// TestLifecycleRoundTrip: an add-on built from the SDK answers __export and
// __doctor under the hardened runner and takes its __import request on fd 3 and
// returns the result on fd 4, backing up a file into the backup folder it was
// given, and the user's bundle password never reaches it.
func TestLifecycleRoundTrip(t *testing.T) {
	t.Setenv(protocol.EnvBundlePassword, "correct horse battery staple")
	exe, env, record := lifecycleAddon(t)
	if !HasLifecycle(lifecycleManifest, protocol.LifecycleExport) {
		t.Fatal("HasLifecycle(export) = false for a manifest that lists it")
	}

	exp, err := RunExport(exe, env, protocol.ExportRequest{Schema: 1, Home: "/home/alice"}, ExportTimeout)
	if err != nil {
		t.Fatalf("RunExport: %v", err)
	}
	if len(exp.Files) != 1 || exp.Files[0].Path != "state.txt" || string(exp.Files[0].Data) != "token=abc\n/home/alice\n" {
		t.Fatalf("export files = %+v", exp.Files)
	}
	if exp.Summary != "1 file" || len(exp.Secrets) != 1 || exp.Secrets[0].File != "state.txt" ||
		exp.View == nil || len(exp.View.Header) != 2 || len(exp.View.Rows) != 1 {
		t.Fatalf("export answer = %+v", exp)
	}

	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "state.txt"), []byte("old state\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(t.TempDir(), "backup")
	req := protocol.ImportRequest{
		Schema:        1,
		PayloadSchema: exp.PayloadSchema,
		Source:        protocol.Party{Home: "/home/alice", User: "alice", Host: "old"},
		Target:        protocol.Party{Home: home, User: "bob", Host: "new"},
		Yes:           true,
		Interactive:   true,
		BackupDir:     backup,
		Files:         exp.Files,
	}
	call, err := PrepareImport(exe, env, req)
	if err != nil {
		t.Fatal(err)
	}
	if call.Cmd.SysProcAttr != nil {
		t.Errorf("PrepareImport set SysProcAttr: the runner owns process attributes")
	}
	res, err := runImportCall(t, call)
	if err != nil {
		t.Fatalf("import result: %v", err)
	}
	if len(res.Changes) != 1 || res.Changes[0] != (protocol.Change{Action: "add", Kind: "item", Subject: "state.txt"}) ||
		!reflect.DeepEqual(res.BackedUp, []string{"state.txt"}) {
		t.Fatalf("import result = %+v", res)
	}

	// The add-on saw exactly the request that was sent.
	var got protocol.ImportRequest
	b, err := os.ReadFile(filepath.Join(record, "request.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, req) {
		t.Errorf("request on fd 3 = %+v, want %+v", got, req)
	}

	// The backup is a byte-identical 0600 copy in 0700 directories.
	copyPath := filepath.Join(backup, "state.txt")
	if b, err := os.ReadFile(copyPath); err != nil || string(b) != "old state\n" {
		t.Fatalf("backup copy = %q, %v", b, err)
	}
	if fi, err := os.Stat(copyPath); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("backup copy mode = %v, %v, want 0600", fi, err)
	}
	if fi, err := os.Stat(backup); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("backup dir mode = %v, %v, want 0700", fi, err)
	}

	// __doctor goes through the same hardened runner.
	out, err := runHardenedIn(exe, []string{protocol.VerbDoctor}, env, nil, 5*time.Second, protocol.DoctorAnswerLimit)
	if err != nil {
		t.Fatalf("__doctor: %v", err)
	}
	var doc protocol.DoctorResult
	if err := json.Unmarshal(out, &doc); err != nil || len(doc.Checks) != 1 || doc.Checks[0].Status != "warn" {
		t.Fatalf("doctor answer = %q (%v)", out, err)
	}

	// MW_BUNDLE_PASSWORD (and everything outside the allow-list) never reached
	// the add-on, in any of the three calls.
	for _, verb := range []string{"export", "import", "doctor"} {
		e := envOf(t, filepath.Join(record, "env-"+verb))
		if hasEnv(e, protocol.EnvBundlePassword) {
			t.Errorf("%s: the add-on's environment holds %s", verb, protocol.EnvBundlePassword)
		}
		if !hasEnv(e, "GIT_ALLOW_PROTOCOL") {
			t.Errorf("%s: the add-on's environment lacks GIT_ALLOW_PROTOCOL", verb)
		}
	}
	imp := envOf(t, filepath.Join(record, "env-import"))
	if !hasEnv(imp, protocol.EnvRequestFD) || !hasEnv(imp, protocol.EnvResultFD) {
		t.Errorf("import environment lacks the descriptor names: %v", imp)
	}
}

// answerAddon is a shell add-on whose __export answer is v, marshalled by the
// test (a payload of megabytes is not something to build in sh).
func answerAddon(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "answer.json")
	if err := os.WriteFile(f, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return script(t, "cat '"+f+"'")
}

func exportOf(files ...protocol.PayloadFile) protocol.ExportResult {
	return protocol.ExportResult{Schema: 1, PayloadSchema: 1, Summary: "s", Files: files}
}

func fileOf(path string, size int) protocol.PayloadFile {
	return protocol.PayloadFile{Path: path, Data: make([]byte, size)}
}

func TestRunExport(t *testing.T) {
	const to = 10 * time.Second
	req := protocol.ExportRequest{Schema: 1, Home: "/home/alice"}

	t.Run("the timeout of one export is 30 s whatever core.addon_timeout says", func(t *testing.T) {
		if ExportTimeout != 30*time.Second {
			t.Fatalf("ExportTimeout = %s, want 30s (D-27)", ExportTimeout)
		}
	})

	t.Run("the request reaches the add-on on stdin", func(t *testing.T) {
		exe := script(t, `[ "$1" = __export ] || exit 9`+"\n"+`read -r line; printf '{"schema":1,"payload_schema":1,"summary":%s,"files":[]}\n' "$(printf '%s' "$line" | sed 's/"/\\"/g; s/^/"/; s/$/"/')"`)
		res, err := RunExport(exe, baseEnv, req, to)
		if err != nil || res.Summary != `{"schema":1,"home":"/home/alice"}` {
			t.Fatalf("res = %+v, err = %v", res, err)
		}
	})

	t.Run("limits are inclusive", func(t *testing.T) {
		cases := map[string]protocol.ExportResult{
			"64 files":                 exportOf(manyFiles(protocol.ExportMaxFiles)...),
			"two 8 MiB files (16 MiB)": exportOf(fileOf("a", protocol.ExportMaxFileBytes), fileOf("b", protocol.ExportMaxFileBytes)),
			"a deep path":              exportOf(fileOf("a/b-c/d_e/f.g.txt", 1)),
			"a dotfile":                exportOf(fileOf(".hidden", 1), fileOf("..two", 1), fileOf("a/.b", 1)),
			"a 16-column view":         {Schema: 1, Files: []protocol.PayloadFile{}, View: &protocol.View{Header: make([]string, 16), Rows: [][]string{make([]string, 16)}}},
			"a 10000-row view":         {Schema: 1, Files: []protocol.PayloadFile{}, View: &protocol.View{Header: []string{"a"}, Rows: make([][]string, 10000)}},
			"no files and no view":     {Schema: 1, Files: []protocol.PayloadFile{}},
		}
		for name, ans := range cases {
			res, err := RunExport(answerAddon(t, ans), baseEnv, req, to)
			if err != nil {
				t.Errorf("%s: err = %v, want the answer accepted", name, err)
				continue
			}
			if len(res.Files) != len(ans.Files) {
				t.Errorf("%s: %d files, want %d", name, len(res.Files), len(ans.Files))
			}
		}
	})

	t.Run("an answer that breaks the contract is refused, naming the rule", func(t *testing.T) {
		cases := []struct {
			name string
			ans  protocol.ExportResult
			want string
		}{
			{"parent component", exportOf(fileOf("../x", 1)), ". or .. component"},
			{"parent in the middle", exportOf(fileOf("a/../b", 1)), ". or .. component"},
			{"dot component", exportOf(fileOf("a/./b", 1)), ". or .. component"},
			{"lone dot", exportOf(fileOf(".", 1)), ". or .. component"},
			{"absolute", exportOf(fileOf("/etc/passwd", 1)), "allowed characters"},
			{"empty", exportOf(fileOf("", 1)), "allowed characters"},
			{"a space", exportOf(fileOf("a b", 1)), "allowed characters"},
			{"a double slash", exportOf(fileOf("a//b", 1)), "allowed characters"},
			{"a trailing slash", exportOf(fileOf("a/", 1)), "allowed characters"},
			{"a backslash", exportOf(fileOf(`a\b`, 1)), "allowed characters"},
			{"a newline", exportOf(fileOf("a\nb", 1)), "allowed characters"},
			{"a duplicate", exportOf(fileOf("a", 1), fileOf("b", 1), fileOf("a", 2)), "repeats file 1"},
			{"65 files", exportOf(manyFiles(protocol.ExportMaxFiles + 1)...), "more than 64 files"},
			{"a file over 8 MiB", exportOf(fileOf("big", protocol.ExportMaxFileBytes+1)), "file 1: larger than 8 MiB"},
			{"three 6 MiB files", exportOf(fileOf("a", 6<<20), fileOf("b", 6<<20), fileOf("c", 6<<20)), "together hold more than 16 MiB"},
			{"a 17-column header", protocol.ExportResult{Schema: 1, View: &protocol.View{Header: make([]string, 17)}}, "more than 16 columns"},
			{"a 17-column row", protocol.ExportResult{Schema: 1, View: &protocol.View{Header: []string{"a"}, Rows: [][]string{make([]string, 17)}}}, "more than 16 columns"},
			{"10001 rows", protocol.ExportResult{Schema: 1, View: &protocol.View{Header: []string{"a"}, Rows: make([][]string, 10001)}}, "more than 10000 rows"},
		}
		for _, tc := range cases {
			res, err := RunExport(answerAddon(t, tc.ans), baseEnv, req, to)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s: err = %v, want %q", tc.name, err, tc.want)
			}
			if len(res.Files) != 0 || res.View != nil {
				t.Errorf("%s: a refused answer still returned content", tc.name)
			}
		}
	})

	t.Run("an error never echoes the add-on's text", func(t *testing.T) {
		const marker = "EVIL-MARKER-\x1b[31mred"
		for _, ans := range []protocol.ExportResult{
			exportOf(fileOf("../"+marker, 1)),
			exportOf(fileOf(marker, 1)),
			exportOf(fileOf("dup", 1), fileOf("dup", 1)),
		} {
			ans.Summary = marker
			_, err := RunExport(answerAddon(t, ans), baseEnv, req, to)
			if err == nil || strings.Contains(err.Error(), "EVIL") || strings.Contains(err.Error(), "\x1b") {
				t.Errorf("err = %q, want an error without the add-on's text", err)
			}
		}
	})

	t.Run("not JSON, two values, trailing bytes", func(t *testing.T) {
		for name, body := range map[string]string{
			"text":     "echo not json",
			"empty":    "true",
			"two":      `echo '{"schema":1,"files":[]}{"schema":1,"files":[]}'`,
			"trailing": `echo '{"schema":1,"files":[]} x'`,
			"array":    `echo '[1,2]'`,
		} {
			if _, err := RunExport(script(t, body), baseEnv, req, to); err == nil || !strings.Contains(err.Error(), "JSON") {
				t.Errorf("%s: err = %v, want a not-JSON error", name, err)
			}
		}
	})

	t.Run("timeout", func(t *testing.T) {
		start := time.Now()
		_, err := RunExport(script(t, "sleep 5"), baseEnv, req, 300*time.Millisecond)
		if err == nil || !strings.Contains(err.Error(), "timed out after") {
			t.Fatalf("err = %v, want timed out after", err)
		}
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("took %s", d)
		}
	})

	t.Run("exit status", func(t *testing.T) {
		_, err := RunExport(script(t, `echo 'secret diagnostics' >&2; exit 3`), baseEnv, req, to)
		if err == nil || !strings.Contains(err.Error(), "exit status 3") || strings.Contains(err.Error(), "secret") {
			t.Fatalf("err = %v, want exit status 3 without the add-on's stderr", err)
		}
	})

	t.Run("an answer over 32 MiB", func(t *testing.T) {
		_, err := RunExport(script(t, "head -c 34000000 /dev/zero"), baseEnv, req, to)
		if err == nil || !strings.Contains(err.Error(), "answer larger than 32 MiB") {
			t.Fatalf("err = %v, want answer larger than 32 MiB", err)
		}
	})

	t.Run("a missing executable", func(t *testing.T) {
		if _, err := RunExport(filepath.Join(t.TempDir(), "nope"), baseEnv, req, time.Second); err == nil {
			t.Fatal("err = nil")
		}
	})
}

func manyFiles(n int) []protocol.PayloadFile {
	files := make([]protocol.PayloadFile, n)
	for i := range files {
		files[i] = fileOf("f"+strings.Repeat("x", i%7)+string(rune('a'+i%26))+string(rune('a'+i/26)), 1)
	}
	return files
}

func TestCallError(t *testing.T) {
	if err := callError(&overflowError{max: 5}, "64 KiB"); err == nil || err.Error() != "answer larger than 64 KiB" {
		t.Errorf("overflow = %v", err)
	}
	if err := callError(&timeoutError{d: 3 * time.Second}, "x"); err == nil || err.Error() != "timed out after 3s" {
		t.Errorf("timeout = %v", err)
	}
	_, err := runHardenedIn(script(t, "exit 7"), nil, baseEnv, nil, time.Second, 10)
	if got := callError(err, "x"); got == nil || got.Error() != "exit status 7" {
		t.Errorf("exit = %v", got)
	}
	if callError(nil, "x") != nil {
		t.Error("nil became an error")
	}
}

func importReq(files ...protocol.PayloadFile) protocol.ImportRequest {
	return protocol.ImportRequest{
		Schema: 1, PayloadSchema: 1, Yes: true, BackupDir: "/bk",
		Source: protocol.Party{Home: "/a", User: "u", Host: "h"}, Target: protocol.Party{Home: "/b"},
		Files: files,
	}
}

// startImport runs c like the pass-through runner would and returns what Result
// says, plus how long Result alone took.
func startImport(t *testing.T, c *ImportCall) (protocol.ImportResult, error, time.Duration) {
	t.Helper()
	if err := c.Cmd.Start(); err != nil {
		c.Close()
		t.Fatal(err)
	}
	c.AfterStart()
	_ = c.Cmd.Wait()
	start := time.Now()
	res, err := c.Result()
	return res, err, time.Since(start)
}

func TestImportCall(t *testing.T) {
	const okResult = `{"schema":1,"changes":[{"action":"add","kind":"k","subject":"s"}],"backed_up":["f"]}`

	t.Run("request on fd 3, result on fd 4", func(t *testing.T) {
		dir := t.TempDir()
		exe := script(t, `[ "$1" = __import ] || exit 9
echo "$MW_REQUEST_FD $MW_RESULT_FD" > '`+dir+`/fds'
cat <&3 > '`+dir+`/request'
printf '%s\n' '`+okResult+`' >&4`)
		req := importReq(protocol.PayloadFile{Path: "a", Mode: 0o600, Data: []byte("x")})
		c, err := PrepareImport(exe, baseEnv, req)
		if err != nil {
			t.Fatal(err)
		}
		if c.Cmd.SysProcAttr != nil {
			t.Error("SysProcAttr is set; the runner owns it")
		}
		res, err, _ := startImport(t, c)
		if err != nil || len(res.Changes) != 1 || res.Changes[0].Subject != "s" || len(res.BackedUp) != 1 {
			t.Fatalf("res = %+v, err = %v", res, err)
		}
		if b, _ := os.ReadFile(dir + "/fds"); string(b) != "3 4\n" {
			t.Errorf("descriptor names = %q, want 3 4", b)
		}
		want, _ := json.Marshal(req)
		if b, _ := os.ReadFile(dir + "/request"); string(b) != string(want) {
			t.Errorf("request = %q, want %q", b, want)
		}
	})

	t.Run("a request larger than a pipe buffer does not deadlock", func(t *testing.T) {
		dir := t.TempDir()
		exe := script(t, `cat <&3 | wc -c > '`+dir+`/n'
printf '%s\n' '`+okResult+`' >&4`)
		c, err := PrepareImport(exe, baseEnv, importReq(fileOf("big", 3<<20)))
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { _, err, _ := startImport(t, c); done <- err }()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the import did not finish")
		}
	})

	t.Run("a descendant holding fd 4 cannot hold the import open", func(t *testing.T) {
		dir := t.TempDir()
		exe := script(t, `printf '%s\n' '`+okResult+`' >&4
sleep 5 &
echo $! > '`+dir+`/pid'`)
		c, err := PrepareImport(exe, baseEnv, importReq())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if b, err := os.ReadFile(dir + "/pid"); err == nil {
				if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
					_ = syscall.Kill(pid, syscall.SIGKILL)
				}
			}
		})
		start := time.Now()
		res, err, took := startImport(t, c)
		if err != nil || len(res.Changes) != 1 {
			t.Fatalf("res = %+v, err = %v, want the result the add-on wrote before it returned", res, err)
		}
		if took > 700*time.Millisecond || time.Since(start) > time.Second {
			t.Errorf("Result took %s (%s in all), want it back within 200 ms of the add-on's exit", took, time.Since(start))
		}
	})

	t.Run("an add-on that never reads its request ends the call without a result", func(t *testing.T) {
		c, err := PrepareImport(script(t, "exit 0"), baseEnv, importReq(fileOf("big", 3<<20)))
		if err != nil {
			t.Fatal(err)
		}
		_, err, took := startImport(t, c)
		if err == nil || !strings.Contains(err.Error(), "no import result") || took > time.Second {
			t.Fatalf("err = %v after %s", err, took)
		}
	})

	t.Run("bad results", func(t *testing.T) {
		for name, tc := range map[string]struct{ body, want string }{
			"empty":    {`true`, "no import result"},
			"not JSON": {`echo 'nope' >&4`, "not JSON"},
			"two":      {`echo '{"schema":1} {"schema":1}' >&4`, "not JSON"},
			"oversize": {`head -c 2097152 /dev/zero | tr '\0' 'a' >&4`, "larger than 1 MiB"},
		} {
			c, err := PrepareImport(script(t, tc.body), baseEnv, importReq())
			if err != nil {
				t.Fatal(err)
			}
			_, err, _ = startImport(t, c)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s: err = %v, want %q", name, err, tc.want)
			}
		}
	})

	t.Run("a request over 40 MiB is refused before anything runs", func(t *testing.T) {
		c, err := PrepareImport(script(t, "exit 0"), baseEnv, importReq(fileOf("a", 30<<20)))
		if err == nil || c != nil || !strings.Contains(err.Error(), "larger than 40 MiB") {
			t.Fatalf("c = %v, err = %v", c, err)
		}
	})

	t.Run("Result before AfterStart, and Close, are safe", func(t *testing.T) {
		c, err := PrepareImport(script(t, "exit 0"), baseEnv, importReq())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Result(); err == nil || !strings.Contains(err.Error(), "not started") {
			t.Errorf("err = %v, want not started", err)
		}
		c.Close()
		c.Close()
		for name, f := range map[string]*os.File{"reqR": c.reqR, "reqW": c.reqW, "resR": c.resR, "resW": c.resW} {
			if err := f.Close(); !errors.Is(err, os.ErrClosed) {
				t.Errorf("%s still open after Close: %v", name, err)
			}
		}
	})

	t.Run("the environment is the one passed plus the two descriptor names", func(t *testing.T) {
		dir := t.TempDir()
		exe := script(t, `env | sort > '`+dir+`/env'
printf '%s\n' '`+okResult+`' >&4`)
		c, err := PrepareImport(exe, []string{"PATH=/usr/bin:/bin", "ONLY_ME=1"}, importReq())
		if err != nil {
			t.Fatal(err)
		}
		if _, err, _ := startImport(t, c); err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(dir + "/env")
		for _, want := range []string{"ONLY_ME=1", "MW_REQUEST_FD=3", "MW_RESULT_FD=4"} {
			if !strings.Contains(string(b), want+"\n") {
				t.Errorf("env lacks %s:\n%s", want, b)
			}
		}
		if strings.Contains(string(b), "HOME=") {
			t.Errorf("the core's own environment leaked:\n%s", b)
		}
	})
}

func TestLifecycleEnv(t *testing.T) {
	dirs := paths.Dirs{Config: "/c", State: "/s", Cache: "/k", Addon: "/a"}
	host := map[string]string{
		"HOME": "/home/alice", "PATH": "/usr/bin", "USER": "alice", "LANG": "C.UTF-8",
		"TERM": "xterm", "NO_COLOR": "1", "SSH_AUTH_SOCK": "/run/ssh.sock", "GIT_SSH_COMMAND": "ssh -i k",
		"MW_BUNDLE_PASSWORD": "hunter2", "AWS_SECRET_ACCESS_KEY": "s", "GITHUB_TOKEN": "t",
		"GIT_ALLOW_PROTOCOL": "ext", "MW_REQUEST_FD": "9", "LD_PRELOAD": "/evil.so", "EMPTY": "",
		"XDG_CONFIG_HOME": "", "KUBERC": "/home/alice/prefs/kuberc", "KUBECONFIG": "/home/alice/kc/prod.yaml",
	}
	env := LifecycleEnv("x", dirs, "/core", "1.2.3", map[string]any{"k": 1}, func(k string) string { return host[k] })

	have := map[string]string{}
	for _, e := range env {
		k, v, _ := strings.Cut(e, "=")
		if _, dup := have[k]; dup {
			t.Errorf("%s appears twice", k)
		}
		have[k] = v
	}
	// KUBECONFIG is the terminal's own cluster: a lifecycle call (doctor, export)
	// is about the configuration, never about one terminal.
	for _, banned := range []string{protocol.EnvBundlePassword, "AWS_SECRET_ACCESS_KEY", "GITHUB_TOKEN", "LD_PRELOAD", "EMPTY", "XDG_CONFIG_HOME", protocol.EnvRequestFD, "KUBECONFIG"} {
		if _, ok := have[banned]; ok {
			t.Errorf("%s is in the lifecycle environment", banned)
		}
	}
	for k, want := range map[string]string{
		"HOME": "/home/alice", "PATH": "/usr/bin", "USER": "alice", "LANG": "C.UTF-8", "TERM": "xterm", "NO_COLOR": "1",
		"SSH_AUTH_SOCK": "/run/ssh.sock", "GIT_SSH_COMMAND": "ssh -i k",
		"KUBERC":             "/home/alice/prefs/kuberc", // the kube doctor reads the kuberc kubectl reads
		"GIT_ALLOW_PROTOCOL": "file:git:http:https:ssh",  // the host's value never wins
		protocol.EnvAddon:    "x", protocol.EnvCore: "/core", protocol.EnvCoreVersion: "1.2.3",
		protocol.EnvConfigDir: "/c", protocol.EnvAddonSettings: `{"k":1}`, protocol.EnvShell: "",
	} {
		if got, ok := have[k]; !ok || got != want {
			t.Errorf("%s = %q (present %v), want %q", k, got, ok, want)
		}
	}
	if last := env[len(env)-1]; last != "GIT_ALLOW_PROTOCOL=file:git:http:https:ssh" {
		t.Errorf("last entry = %q, want GIT_ALLOW_PROTOCOL", last)
	}

	// Nothing set: only the contract and GIT_ALLOW_PROTOCOL.
	bare := LifecycleEnv("x", dirs, "/core", "1", nil, func(string) string { return "" })
	for _, e := range bare {
		if k, _, _ := strings.Cut(e, "="); !strings.HasPrefix(k, "MW_") && k != "GIT_ALLOW_PROTOCOL" {
			t.Errorf("unexpected %q in an environment built from nothing", e)
		}
	}
}

func TestHasLifecycle(t *testing.T) {
	m := protocol.Manifest{Lifecycle: []string{"export", "bogus", "doctor"}}
	for verb, want := range map[string]bool{
		protocol.LifecycleExport: true, protocol.LifecycleDoctor: true, protocol.LifecycleImport: false,
		"bogus": false, "": false, protocol.VerbExport: false,
	} {
		if got := HasLifecycle(m, verb); got != want {
			t.Errorf("HasLifecycle(%q) = %v, want %v", verb, got, want)
		}
	}
	if HasLifecycle(protocol.Manifest{}, protocol.LifecycleExport) {
		t.Error("a manifest without a lifecycle list matched")
	}
}
