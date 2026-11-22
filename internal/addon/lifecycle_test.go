//go:build unix

package addon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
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
