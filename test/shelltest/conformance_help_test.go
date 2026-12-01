package shelltest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"my-workspace/pkg/protocol"
)

// confAddon is one add-on of the help and completion conformance suite (D-10).
// Commands maps a command id to its sub-commands: "" is the command itself, so
// {"repo": {"", "add"}} checks `repo -h` and `repo add -h`. ConfigBody is a valid
// file for the add-on's own config, written before the run (and, when the manifest
// declares files and validate, the file `__validate` is asked to check).
type confAddon struct {
	Name       string
	Commands   map[string][]string
	ConfigBody string
	// PassThrough lists the command ids whose bare command (sub "") hands words it
	// does not know to the program it wraps, so a bad flag is that program's to
	// judge and not a usage error (the rbt wrapper, RBT-05). Its -h, --help and
	// help checks, and every sub-command's bad-flag check, still run.
	PassThrough map[string]bool
	// HelpToWrapped names the wrapped program of the command ids whose bare
	// -h, --help and help go to that program unchanged (the kube guard hands
	// them to kubectl, whose own help is what the user asked for). Those three
	// checks then run with the fake programs first on PATH and require the
	// call to reach the program as typed, exit 0 and say nothing of its own.
	HelpToWrapped map[string]string
}

// confAddons is every add-on that ships in this repository. Phase 6 adds the
// env add-on here (rbt and kube are the rows below): a row is all an add-on
// needs to be proven against the same rules.
var confAddons = []confAddon{
	{
		Name: "example",
		Commands: map[string][]string{
			"go": {"", "go", "forget", "path", "unpath", "emit", "list", "settings", "where"},
		},
		ConfigBody: "schema: 1\nbookmarks:\n  work: ~/work\n",
	},
	{
		Name: "repo",
		Commands: map[string][]string{
			"repo": {"", "add", "clone", "edit", "ls", "mv", "relocate", "rm", "scan"},
			"jump": {""},
		},
		ConfigBody: "schema: 1\nprofiles:\n  - alias: notes\n    parent: ~/work\n    dir: notes\n",
	},
	{
		Name: "rbt",
		Commands: map[string][]string{
			"rbt":    {"", "update", "alias", "bug", "profile", "link", "unlink", "search"},
			"review": {"", "update", "alias", "bug", "profile", "link", "unlink", "search"},
		},
		ConfigBody:  "schema: 1\nprofiles:\n  - name: work\n    server: https://rb.test\n",
		PassThrough: map[string]bool{"rbt": true},
	},
	{
		Name: "kube",
		Commands: map[string][]string{
			"kube":    {"", "add", "import", "ls", "rm", "prod", "status", "color"},
			"switch":  {""},
			"kubectl": {""},
		},
		ConfigBody:    "schema: 1\nclusters:\n  - name: dev-us\n    kubeconfig: ~/kc/dev.yaml\n    context: dev-us\n",
		PassThrough:   map[string]bool{"kubectl": true},
		HelpToWrapped: map[string]string{"kubectl": "kubectl"},
	},
}

// confRun is one direct invocation of an add-on binary.
type confRun struct {
	RC             int
	Stdout, Stderr string
}

// confExec runs the add-on binary with the contract environment of the home h:
// the user's own names for every command id (so a message that names a default
// instead is caught), no terminal and stdin from /dev/null.
func confExec(t *testing.T, h *Home, a confAddon, env []string, stdin string, args ...string) confRun {
	t.Helper()
	exe := filepath.Join("/opt/mw/addons", "my-workspace-"+a.Name)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = h.Dir
	cmd.Env = append(h.Env(), env...)
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	rc := 0
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("%s %v: %v", exe, args, err)
		}
		rc = ee.ExitCode()
	}
	return confRun{RC: rc, Stdout: stdout.String(), Stderr: stderr.String()}
}

// confNames is the user's name for each command id of a: the id with an x in
// front, which no manifest uses as a default.
func confNames(a confAddon) map[string]string {
	names := map[string]string{}
	for id := range a.Commands {
		names[id] = "x" + id
	}
	return names
}

// confHelpToWrapped checks a command whose bare -h, --help and help belong to
// the program it wraps: with the fake programs first on PATH each call exits
// 0, prints nothing of its own and reaches the fake as `prog <ask>`.
func confHelpToWrapped(t *testing.T, h *Home, a confAddon, env []string, id, prog string) {
	t.Helper()
	logPath := h.Path("tmp/fake-" + id + ".log")
	callEnv := append(slices.Clone(env), fakePATH, "MW_FAKE_LOG="+logPath)
	for _, ask := range []string{"-h", "--help", "help"} {
		_ = os.Remove(logPath)
		r := confExec(t, h, a, callEnv, "", protocol.VerbRun, id, "--", ask)
		logged, _ := os.ReadFile(logPath)
		switch want := prog + "\x00" + ask + "\x00\n"; {
		case r.RC != 0:
			t.Errorf("%s/ %s: rc = %d, want 0 (stderr %q)", id, ask, r.RC, r.Stderr)
		case string(logged) != want:
			t.Errorf("%s/ %s: the fake %s saw %q, want %q", id, ask, prog, logged, want)
		case r.Stdout != "" || r.Stderr != "":
			t.Errorf("%s/ %s: the add-on printed stdout %q, stderr %q; want nothing", id, ask, r.Stdout, r.Stderr)
		}
	}
}

// TestAddonConformanceHelp (D-10, T-03.2-58): every in-repo add-on declares help
// and complete, every command and sub-command answers -h, --help and help with
// exit 0 and its usage on stdout under the user's name (a guard whose bare
// command hands them to the program it wraps is checked by confHelpToWrapped
// instead), a bad flag gives the
// three-line usage error and exit 2, __complete answers one JSON object that lists
// the sub-commands, and a declared __validate accepts a valid file.
func TestAddonConformanceHelp(t *testing.T) {
	RequireContainer(t)
	for _, a := range confAddons {
		t.Run(a.Name, func(t *testing.T) {
			h := NewHome(t)
			cfgDir := h.Path(".config/my-workspace")
			addonCfg := filepath.Join(cfgDir, a.Name+".yaml")
			body := strings.ReplaceAll(a.ConfigBody, "~/", h.Dir+"/")
			h.WriteFile(".config/my-workspace/"+a.Name+".yaml", body)
			namesJSON, err := json.Marshal(confNames(a))
			if err != nil {
				t.Fatal(err)
			}
			h.WriteFile("tmp/.keep", "")
			env := []string{
				protocol.EnvProtocol + "=1",
				protocol.EnvAddon + "=" + a.Name,
				protocol.EnvShell + "=bash",
				protocol.EnvAddonConfig + "=" + addonCfg,
				protocol.EnvConfigDir + "=" + cfgDir,
				protocol.EnvStateDir + "=" + h.Path(".local/state/my-workspace"),
				protocol.EnvCacheDir + "=" + h.Path(".cache/my-workspace"),
				protocol.EnvDirectives + "=" + h.Path("tmp/directives"),
				protocol.EnvCommandNames + "=" + string(namesJSON),
			}
			if err := os.WriteFile(h.Path("tmp/directives"), nil, 0o600); err != nil {
				t.Fatal(err)
			}

			// The manifest claims both features.
			r := confExec(t, h, a, env, "", protocol.VerbManifest)
			if r.RC != 0 {
				t.Fatalf("__manifest rc = %d, stderr %q", r.RC, r.Stderr)
			}
			var m protocol.Manifest
			if err := json.Unmarshal([]byte(r.Stdout), &m); err != nil {
				t.Fatalf("__manifest is not JSON: %v\n%s", err, r.Stdout)
			}
			for _, f := range []string{protocol.FeatureHelp, protocol.FeatureComplete} {
				if !slices.Contains(m.Features, f) {
					t.Errorf("manifest features %v lack %q", m.Features, f)
				}
			}

			for id, subs := range a.Commands {
				name := confNames(a)[id]
				for _, sub := range subs {
					display, subArgs := name, []string(nil)
					if sub != "" {
						display, subArgs = name+" "+sub, []string{sub}
					}
					label := id + "/" + sub
					if prog := a.HelpToWrapped[id]; sub == "" && prog != "" {
						confHelpToWrapped(t, h, a, env, id, prog)
						continue
					}
					for _, ask := range []string{"-h", "--help", "help"} {
						args := append([]string{protocol.VerbRun, id, "--"}, append(slices.Clone(subArgs), ask)...)
						r := confExec(t, h, a, env, "", args...)
						switch {
						case r.RC != 0:
							t.Errorf("%s %s: rc = %d, want 0 (stderr %q)", label, ask, r.RC, r.Stderr)
						case !strings.Contains(r.Stdout, "usage:"):
							t.Errorf("%s %s: stdout has no usage line:\n%s", label, ask, r.Stdout)
						case !strings.Contains(r.Stdout, display):
							t.Errorf("%s %s: stdout does not name %q:\n%s", label, ask, display, r.Stdout)
						case r.Stderr != "":
							t.Errorf("%s %s: stderr = %q, want it empty", label, ask, r.Stderr)
						}
					}

					if sub == "" && a.PassThrough[id] {
						continue
					}
					args := append([]string{protocol.VerbRun, id, "--"}, append(slices.Clone(subArgs), "--definitely-not-a-flag")...)
					r := confExec(t, h, a, env, "", args...)
					lines := strings.Split(strings.TrimSuffix(r.Stderr, "\n"), "\n")
					switch {
					case r.RC != 2:
						t.Errorf("%s bad flag: rc = %d, want 2 (stderr %q)", label, r.RC, r.Stderr)
					case r.Stdout != "":
						t.Errorf("%s bad flag: stdout = %q, want it empty", label, r.Stdout)
					case len(lines) != 3:
						t.Errorf("%s bad flag: stderr has %d lines, want 3:\n%s", label, len(lines), r.Stderr)
					case !strings.HasPrefix(lines[1], "usage: "+name):
						t.Errorf("%s bad flag: second line = %q, want it to start with %q", label, lines[1], "usage: "+name)
					case lines[2] != "run '"+display+" -h' for help":
						t.Errorf("%s bad flag: third line = %q, want %q", label, lines[2], "run '"+display+" -h' for help")
					}
				}

				// Tab: one JSON object, listing every sub-command.
				r := confExec(t, h, a, env, "", protocol.VerbComplete, id, "--", "")
				var ans protocol.CompleteAnswer
				if r.RC != 0 {
					t.Errorf("%s __complete: rc = %d, stderr %q", id, r.RC, r.Stderr)
					continue
				}
				dec := json.NewDecoder(strings.NewReader(r.Stdout))
				if err := dec.Decode(&ans); err != nil || dec.More() {
					t.Errorf("%s __complete: want exactly one JSON object, got %q (%v)", id, r.Stdout, err)
					continue
				}
				var got []string
				for _, c := range ans.Candidates {
					got = append(got, c.Value)
				}
				for _, sub := range subs {
					if sub != "" && !slices.Contains(got, sub) {
						t.Errorf("%s __complete \"\": candidates %v lack the sub-command %q", id, got, sub)
					}
				}
			}

			// A declared __validate accepts a valid file (a file the manifest does
			// not declare has nothing to validate).
			if !slices.Contains(m.Features, protocol.FeatureValidate) {
				return
			}
			if len(m.Files) == 0 {
				t.Errorf("manifest declares validate but no files")
			}
			for _, f := range m.Files {
				path := filepath.Join(cfgDir, f.Path)
				req, _ := json.Marshal(protocol.ValidateRequest{Schema: 1, File: f.ID, Path: path})
				r := confExec(t, h, a, env, string(req), protocol.VerbValidate)
				var ans protocol.ValidateAnswer
				if r.RC != 0 || json.Unmarshal([]byte(r.Stdout), &ans) != nil || !ans.OK {
					t.Errorf("__validate %s: rc = %d, answer %q, stderr %q; want ok", f.ID, r.RC, r.Stdout, r.Stderr)
				}
			}
		})
	}
}
