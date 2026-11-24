//go:build linux

package shelltest

import (
	"os"
	"strings"
	"testing"
)

// gateAddon is a POSIX sh add-on named gate that takes part in export and import.
// Every call appends its first argument to $MW_STATE_DIR/gate-calls, so a test can
// tell whether the core ran it at all, and with which verbs. __import reads its
// request (descriptor 3) to the end and reports one change on descriptor 4.
const gateAddon = `#!/bin/sh
if [ -n "$MW_STATE_DIR" ]; then
  mkdir -p "$MW_STATE_DIR"
  echo "$1" >> "$MW_STATE_DIR/gate-calls"
fi
case "$1" in
  __manifest)
    printf '%s\n' '{"protocol":1,"name":"gate","version":"0.0.1","commands":[{"id":"x","default_name":"gatex"}],"lifecycle":["export","import"]}'
    ;;
  __export)
    printf '%s\n' '{"schema":1,"payload_schema":1,"summary":"1 file","files":[{"path":"g.txt","data":"aGk="}]}'
    ;;
  __import)
    cat <&3 >/dev/null
    printf '%s\n' '{"schema":1,"changes":[{"action":"add","kind":"x","subject":"g1"}]}' >&4
    ;;
esac
`

const (
	gateAsk       = "Install and run these programs from the bundle?"
	gateHoldNo    = "program my-workspace-gate: hold: not installed and not run (you answered no)"
	gateKeepPhase = "add-on gate: its program from the bundle was not installed or run; its data is kept for later: run my-workspace import --resume and answer y, or add --yes"
)

// binariesSetup exports a workspace with its programs (`export --with-binaries`)
// from a first home that has the gate add-on, and returns a second home with an
// empty add-on folder, the bundle's path in it, and the bytes of the bundled gate
// program. The second home's add-on folder is its own, never /opt/mw/addons.
func binariesSetup(t *testing.T) (hB *Home, bundlePath, program string, env []string) {
	t.Helper()
	const password = "correct horse battery"
	hA := NewHome(t)
	hA.WriteConfig("schema: 1\naddons:\n  gate:\n    enabled: true\n")
	hA.WriteFile("addons/my-workspace-gate", gateAddon)
	if err := os.Chmod(hA.Path("addons/my-workspace-gate"), 0o755); err != nil {
		t.Fatal(err)
	}
	envA := []string{"MW_ADDON_DIR=" + hA.Path("addons"), "MW_BUNDLE_PASSWORD=" + password}
	if r := runCore(t, hA, envA, "export", "--with-binaries", hA.Path("out/ws.mwbundle")); r.RC != 0 {
		t.Fatalf("export rc = %d\n%s", r.RC, r.Stderr)
	}
	raw, err := os.ReadFile(hA.Path("out/ws.mwbundle"))
	if err != nil {
		t.Fatal(err)
	}

	hB = NewHome(t)
	hB.WriteFile("in/ws.mwbundle", string(raw))
	if err := os.MkdirAll(hB.Path("addons"), 0o700); err != nil {
		t.Fatal(err)
	}
	envB := []string{"MW_ADDON_DIR=" + hB.Path("addons"), "MW_BUNDLE_PASSWORD=" + password}
	return hB, hB.Path("in/ws.mwbundle"), gateAddon, envB
}

// gateCalls reads the verbs the gate add-on was called with in home h ("" when it
// was never called).
func gateCalls(t *testing.T, h *Home) string {
	t.Helper()
	b, err := os.ReadFile(h.Path(".local/state/my-workspace/gate-calls"))
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func gateExists(h *Home, rel string) bool {
	_, err := os.Lstat(h.Path(rel))
	return err == nil
}

// declineGate runs `import` on the terminal and answers the program question n.
func declineGate(t *testing.T, h *Home, env []string, bundlePath string) {
	t.Helper()
	r := ptyRunFull(t, h, env, []string{"import", bundlePath, "--no-clone"}, []Key{{WaitFor: gateAsk, Send: "n\r"}})
	if r.Code != 0 {
		t.Fatalf("import exit = %d\n%s", r.Code, r.Transcript)
	}
	askAt := strings.Index(r.Transcript, "my-workspace-gate")
	holdAt := strings.Index(r.Transcript, gateHoldNo)
	switch {
	case askAt < 0 || holdAt < 0 || askAt > holdAt:
		t.Fatalf("the program is not named before the hold line:\n%s", r.Transcript)
	case !strings.Contains(r.Transcript, gateKeepPhase):
		t.Fatalf("no keep line:\n%s", r.Transcript)
	case strings.Contains(r.Transcript, "not installed here: my-workspace-gate, my-workspace\r") || strings.Contains(r.Transcript, "not installed here: my-workspace, "):
		t.Fatalf("the question names the core program:\n%s", r.Transcript)
	}
	if gateExists(h, "addons/my-workspace-gate") {
		t.Errorf("a program was written after n")
	}
	if c := gateCalls(t, h); c != "" {
		t.Errorf("the gate add-on ran after n (calls %q)", c)
	}
	pending := readFile(t, h.Path(".local/state/my-workspace/pending/pending.json"))
	if !strings.Contains(pending, `"addon": "gate"`) || !strings.Contains(pending, `"reason": "its program from the bundle was not confirmed"`) {
		t.Errorf("pending.json does not keep gate with the reason:\n%s", pending)
	}
}

// TestImportBundledPrograms (G-03-2, D-24 as amended, D-17, T-03-59): on a real
// terminal the question that gates a bundle's add-on program is read from the
// controlling terminal. n installs and runs nothing and keeps the data; y installs
// the program and runs it; a resume after an n offers it again.
func TestImportBundledPrograms(t *testing.T) {
	RequireContainer(t)

	t.Run("decline", func(t *testing.T) {
		h, bundlePath, _, env := binariesSetup(t)
		declineGate(t, h, env, bundlePath)
	})

	t.Run("accept", func(t *testing.T) {
		h, bundlePath, program, env := binariesSetup(t)
		r := ptyRunFull(t, h, env, []string{"import", bundlePath, "--no-clone"}, []Key{{WaitFor: gateAsk, Send: "y\r"}})
		if r.Code != 0 {
			t.Fatalf("import exit = %d\n%s", r.Code, r.Transcript)
		}
		if got := readFile(t, h.Path("addons/my-workspace-gate")); got != program {
			t.Errorf("the installed program differs from the bundled one:\n%s", got)
		}
		calls := gateCalls(t, h)
		if !strings.Contains(calls, "__manifest") || !strings.Contains(calls, "__import") {
			t.Errorf("gate-calls = %q, want __manifest and __import", calls)
		}
		if !strings.Contains(r.Transcript, "gate: 1 added") {
			t.Errorf("the add-on did not take its data:\n%s", r.Transcript)
		}
		if gateExists(h, ".local/state/my-workspace/pending/pending.json") && strings.Contains(readFile(t, h.Path(".local/state/my-workspace/pending/pending.json")), `"addon": "gate"`) {
			t.Errorf("a pending entry is left for gate")
		}
	})

	t.Run("resume-accept", func(t *testing.T) {
		h, bundlePath, program, env := binariesSetup(t)
		declineGate(t, h, env, bundlePath)
		r := ptyRunFull(t, h, env, []string{"import", "--resume", "--no-clone"}, []Key{{WaitFor: gateAsk, Send: "y\r"}})
		if r.Code != 0 {
			t.Fatalf("import --resume exit = %d\n%s", r.Code, r.Transcript)
		}
		if got := readFile(t, h.Path("addons/my-workspace-gate")); got != program {
			t.Errorf("the installed program differs from the bundled one:\n%s", got)
		}
		if calls := gateCalls(t, h); !strings.Contains(calls, "__import") {
			t.Errorf("gate-calls = %q, want __import", calls)
		}
		if !strings.Contains(r.Transcript, "import --resume: gate: 1 added") {
			t.Errorf("the add-on did not take its data on resume:\n%s", r.Transcript)
		}
		if strings.Contains(readFile(t, h.Path(".local/state/my-workspace/pending/pending.json")), `"addon": "gate"`) {
			t.Errorf("pending.json still names gate")
		}
	})
}
