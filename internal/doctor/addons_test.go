package doctor

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// doctorAddon writes a POSIX sh add-on named name. lifecycle puts `doctor` in its
// manifest; body is what its __doctor does. Every verb first touches a marker
// file, so a test can tell an add-on that was never run.
func (f *fixture) doctorAddon(name string, lifecycle bool, body string) string {
	f.t.Helper()
	lc := ""
	if lifecycle {
		lc = `,"lifecycle":["doctor"]`
	}
	manifest := fmt.Sprintf(`{"protocol":1,"name":"%s","version":"0.1.0","commands":[{"id":"go","default_name":"%sgo"}]%s}`, name, name, lc)
	marker := filepath.Join(f.home, "ran-"+name)
	script := "#!/bin/sh\n: > '" + marker + "'\ncase \"$1\" in\n" +
		"__manifest) printf '%s\\n' '" + manifest + "' ;;\n" +
		"__doctor)\n" + body + "\n;;\nesac\n"
	f.write(filepath.Join(f.vars["MW_ADDON_DIR"], "my-workspace-"+name), script, 0o755)
	return marker
}

// answer is the __doctor body printing the given JSON answer.
func answer(json string) string { return "printf '%s\\n' '" + json + "'" }

// addonChecks are the checks of one add-on's section, in report order.
func addonChecks(cs []Check, name string) []Check {
	var out []Check
	for _, c := range cs {
		if c.Addon == name && c.Section == name {
			out = append(out, c)
		}
	}
	return out
}

// sectionOrder is the order the sections of the add-ons appear in.
func sectionOrder(cs []Check) []string {
	var out []string
	for _, c := range cs {
		if c.Addon != "" && c.Section == c.Addon && (len(out) == 0 || out[len(out)-1] != c.Section) {
			out = append(out, c.Section)
		}
	}
	return out
}

func fixFor(name string) string { return "run my-workspace addons to check add-on " + name }

// TestAddonSections (DOC-02, D-18, D-21): each enabled add-on that lists doctor
// gets a section of its own filled from its answer; a problem sent without a fix
// gets the fallback fix; a failed call is one line; nothing is merged across
// add-ons and a disabled add-on is never run.
func TestAddonSections(t *testing.T) {
	t.Run("answers become the add-on's section with fixes", func(t *testing.T) {
		f := newFixture(t)
		f.doctorAddon("fine", true, answer(`{"checks":[{"status":"ok","message":"all good"},{"status":"warn","message":"sent without a fix"},{"status":"error","message":"blank fix","fix":"  "},{"status":"warn","message":"has a fix","fix":"do this"}]}`))
		f.config("schema: 1\naddons:\n  fine:\n    enabled: true\n")
		got := addonChecks(f.run(), "fine")
		want := []struct {
			status  Status
			message string
			fix     string
		}{
			{OK, "all good", ""},
			{Warn, "sent without a fix", fixFor("fine")},
			{Error, "blank fix", fixFor("fine")},
			{Warn, "has a fix", "do this"},
		}
		if len(got) != len(want) {
			t.Fatalf("checks = %+v, want %d", got, len(want))
		}
		for i, w := range want {
			c := got[i]
			if c.Status != w.status || c.Message != w.message || c.Fix != w.fix || c.ID != fmt.Sprintf("fine.%d", i) {
				t.Errorf("check %d = %+v, want %v %q fix %q id fine.%d", i, c, w.status, w.message, w.fix, i)
			}
		}
	})

	t.Run("an add-on that sends more than 200 checks gets the fix on the appended line", func(t *testing.T) {
		f := newFixture(t)
		f.doctorAddon("many", true, `i=0; printf '{"checks":['; while [ $i -lt 250 ]; do [ $i -gt 0 ] && printf ','; printf '{"status":"ok","message":"c%d"}' $i; i=$((i+1)); done; printf ']}'`)
		f.config("schema: 1\naddons:\n  many:\n    enabled: true\n")
		got := addonChecks(f.run(), "many")
		if len(got) != 201 {
			t.Fatalf("%d checks, want 201", len(got))
		}
		last := got[200]
		if last.Status != Warn || !strings.Contains(last.Message, "more than 200 checks") || last.Fix != fixFor("many") {
			t.Errorf("last = %+v", last)
		}
	})

	t.Run("two add-ons with identical messages each keep their line", func(t *testing.T) {
		f := newFixture(t)
		same := answer(`{"checks":[{"status":"warn","message":"same words","fix":"same fix"}]}`)
		f.doctorAddon("one", true, same)
		f.doctorAddon("two", true, same)
		f.config("schema: 1\naddons:\n  one:\n    enabled: true\n  two:\n    enabled: true\n")
		cs := f.run()
		for _, n := range []string{"one", "two"} {
			got := addonChecks(cs, n)
			if len(got) != 1 || got[0].Message != "same words" || got[0].Fix != "same fix" {
				t.Errorf("%s: checks = %+v, want exactly its own line", n, got)
			}
		}
	})

	t.Run("sections follow add-on name order whatever order the calls finish in", func(t *testing.T) {
		f := newFixture(t)
		f.doctorAddon("alpha", true, "sleep 0.5\n"+answer(`{"checks":[{"status":"ok","message":"a1"},{"status":"ok","message":"a2"}]}`))
		f.doctorAddon("beta", true, answer(`{"checks":[{"status":"ok","message":"b1"}]}`))
		f.config("schema: 1\naddons:\n  beta:\n    enabled: true\n  alpha:\n    enabled: true\n")
		cs := f.run()
		if got := sectionOrder(cs); strings.Join(got, ",") != "alpha,beta" {
			t.Errorf("section order = %v, want alpha, beta", got)
		}
		a := addonChecks(cs, "alpha")
		if len(a) != 2 || a[0].Message != "a1" || a[1].Message != "a2" {
			t.Errorf("alpha checks = %+v, want a1 then a2 (the add-on's own order)", a)
		}
	})

	t.Run("no checks, no doctor verb, and a failed call", func(t *testing.T) {
		f := newFixture(t)
		f.doctorAddon("empty", true, answer(`{"checks":[]}`))
		f.doctorAddon("plain", false, "exit 7")
		f.doctorAddon("broken", true, "exit 3")
		f.doctorAddon("garbage", true, "echo not json")
		f.config("schema: 1\naddons:\n  empty:\n    enabled: true\n  plain:\n    enabled: true\n  broken:\n    enabled: true\n  garbage:\n    enabled: true\n")
		cs := f.run()
		one := func(name string, status Status, msg, fix string) {
			t.Helper()
			got := addonChecks(cs, name)
			if len(got) != 1 || got[0].Status != status || got[0].Message != msg || got[0].Fix != fix {
				t.Errorf("%s: checks = %+v, want one %v %q fix %q", name, got, status, msg, fix)
			}
		}
		one("empty", OK, "no problems reported", "")
		one("plain", OK, "no doctor checks (this add-on has no __doctor)", "")
		one("broken", Error, "__doctor failed: exit status 3", fixFor("broken"))
		one("garbage", Error, "__doctor failed: answer is not JSON", fixFor("garbage"))
	})

	t.Run("an add-on without the doctor verb is never asked for it", func(t *testing.T) {
		f := newFixture(t)
		// If doctor sent __doctor anyway, this add-on's answer would show up.
		f.doctorAddon("plain", false, answer(`{"checks":[{"status":"error","message":"asked anyway"}]}`))
		f.config("schema: 1\naddons:\n  plain:\n    enabled: true\n")
		for _, c := range addonChecks(f.run(), "plain") {
			if strings.Contains(c.Message, "asked anyway") {
				t.Fatalf("__doctor was sent to an add-on that does not list it: %+v", c)
			}
		}
	})

	t.Run("a disabled add-on is never executed and has no section", func(t *testing.T) {
		f := newFixture(t)
		marker := f.doctorAddon("off", true, answer(`{"checks":[{"status":"error","message":"must not appear"}]}`))
		f.config("schema: 1\naddons:\n  off:\n    enabled: false\n")
		cs := f.run()
		if _, err := os.Stat(marker); err == nil {
			t.Fatal("a disabled add-on was executed")
		}
		if got := addonChecks(cs, "off"); len(got) != 0 {
			t.Errorf("a disabled add-on has a section: %+v", got)
		}
	})

	t.Run("an add-on that did not load gets no section here", func(t *testing.T) {
		f := newFixture(t)
		f.config("schema: 1\naddons:\n  ghost:\n    enabled: true\n")
		cs := f.run()
		if got := addonChecks(cs, "ghost"); len(got) != 0 {
			t.Errorf("section for an add-on that is not installed: %+v", got)
		}
		if _, ok := find(cs, "ghost: "); !ok {
			t.Error("the Add-ons section no longer reports the ghost add-on")
		}
	})

	t.Run("text from an add-on is sanitised and every problem has a fix", func(t *testing.T) {
		f := newFixture(t)
		f.doctorAddon("rude", true, `printf '{"checks":[{"status":"warn","message":"a\\u001b[31mred"},{"status":"bogus","message":"m"}]}'`)
		f.config("schema: 1\naddons:\n  rude:\n    enabled: true\n")
		got := addonChecks(f.run(), "rude")
		if len(got) != 2 {
			t.Fatalf("checks = %+v", got)
		}
		for _, c := range got {
			if strings.ContainsRune(c.Message, '\x1b') {
				t.Errorf("escape byte survived: %q", c.Message)
			}
			if c.Status == OK || c.Fix == "" {
				t.Errorf("a problem without a fix: %+v", c)
			}
		}
		if got[1].Status != Error || !strings.HasPrefix(got[1].Message, "invalid status bogus") {
			t.Errorf("unknown status = %+v", got[1])
		}
	})
}

// TestAddonSectionsParallel (T-03-39, D-21): the calls run at the same time, so
// three add-ons that hang cost about one core.addon_timeout, not three, and each
// leaves exactly one line.
func TestAddonSectionsParallel(t *testing.T) {
	f := newFixture(t)
	for _, n := range []string{"h1", "h2", "h3"} {
		f.doctorAddon(n, true, "exec /bin/sleep 5")
	}
	f.config("schema: 1\ncore:\n  addon_timeout: 1s\naddons:\n  h1:\n    enabled: true\n  h2:\n    enabled: true\n  h3:\n    enabled: true\n")
	start := time.Now()
	cs := f.run()
	elapsed := time.Since(start)
	if elapsed >= 2500*time.Millisecond {
		t.Errorf("three hanging add-ons took %s, want under 2.5s (they must run in parallel)", elapsed)
	}
	for _, n := range []string{"h1", "h2", "h3"} {
		got := addonChecks(cs, n)
		if len(got) != 1 || got[0].Status != Error || got[0].Message != "__doctor failed: timed out after 1s" || got[0].Fix != fixFor(n) {
			t.Errorf("%s: checks = %+v, want one __doctor failed: timed out after 1s", n, got)
		}
	}
}

// echoOnline is the __doctor body that reports its own view of MW_DOCTOR_ONLINE.
const echoOnline = `printf '{"checks":[{"status":"ok","message":"online=%s"}]}\n' "$MW_DOCTOR_ONLINE"`

// TestAddonSectionsOnline (FB-15, D-15, T-03.1-17): `doctor --online` hands every
// add-on MW_DOCTOR_ONLINE=1 and, when core.addon_timeout is shorter, the longer
// online timeout; without the flag nothing is passed, whatever the user's own
// environment holds.
func TestAddonSectionsOnline(t *testing.T) {
	message := func(t *testing.T, cs []Check, name string) string {
		t.Helper()
		got := addonChecks(cs, name)
		if len(got) != 1 {
			t.Fatalf("%s: checks = %+v, want one", name, got)
		}
		return got[0].Message
	}

	t.Run("the flag sets the variable", func(t *testing.T) {
		f := newFixture(t)
		f.doctorAddon("probe", true, echoOnline)
		f.config("schema: 1\naddons:\n  probe:\n    enabled: true\n")
		env := f.env()
		env.Online = true
		if got := message(t, Run(env), "probe"); got != "online=1" {
			t.Errorf("message = %q, want online=1", got)
		}
	})

	t.Run("without the flag the variable is absent", func(t *testing.T) {
		f := newFixture(t)
		f.doctorAddon("probe", true, echoOnline)
		f.config("schema: 1\naddons:\n  probe:\n    enabled: true\n")
		if got := message(t, f.run(), "probe"); got != "online=" {
			t.Errorf("message = %q, want online=", got)
		}
	})

	t.Run("the user's own environment never leaks in", func(t *testing.T) {
		f := newFixture(t)
		f.doctorAddon("probe", true, echoOnline)
		f.config("schema: 1\naddons:\n  probe:\n    enabled: true\n")
		f.vars["MW_DOCTOR_ONLINE"] = "1"
		if got := message(t, f.run(), "probe"); got != "online=" {
			t.Errorf("message = %q, want online= (the variable of the user's shell must not reach the add-on)", got)
		}
	})

	t.Run("every add-on gets the variable", func(t *testing.T) {
		f := newFixture(t)
		f.doctorAddon("one", true, echoOnline)
		f.doctorAddon("two", true, echoOnline)
		f.config("schema: 1\naddons:\n  one:\n    enabled: true\n  two:\n    enabled: true\n")
		env := f.env()
		env.Online = true
		cs := Run(env)
		for _, n := range []string{"one", "two"} {
			if got := message(t, cs, n); got != "online=1" {
				t.Errorf("%s: message = %q, want online=1", n, got)
			}
		}
	})

	slow := "/bin/sleep 0.9\n" + echoOnline
	setTimeout := func(t *testing.T, d time.Duration) {
		t.Helper()
		old := onlineTimeout
		onlineTimeout = d
		t.Cleanup(func() { onlineTimeout = old })
	}

	t.Run("the online timeout outlasts a short core.addon_timeout", func(t *testing.T) {
		setTimeout(t, 4*time.Second)
		f := newFixture(t)
		f.doctorAddon("slow", true, slow)
		f.config("schema: 1\ncore:\n  addon_timeout: 400ms\naddons:\n  slow:\n    enabled: true\n")
		if got := message(t, f.run(), "slow"); !strings.Contains(got, "timed out") {
			t.Errorf("offline message = %q, want a timeout", got)
		}
		env := f.env()
		env.Online = true
		if got := message(t, Run(env), "slow"); got != "online=1" {
			t.Errorf("online message = %q, want online=1", got)
		}
	})

	t.Run("a core.addon_timeout above the online timeout is kept", func(t *testing.T) {
		setTimeout(t, 300*time.Millisecond)
		f := newFixture(t)
		f.doctorAddon("slow", true, slow)
		f.config("schema: 1\ncore:\n  addon_timeout: 4s\naddons:\n  slow:\n    enabled: true\n")
		env := f.env()
		env.Online = true
		if got := message(t, Run(env), "slow"); got != "online=1" {
			t.Errorf("message = %q, want online=1 (the larger core value applies)", got)
		}
	})
}

// TestAddonSectionsNames (FB-14, D-04, T-03.2-44): every __doctor call gets
// MW_COMMAND_NAMES with the names init resolves for the add-on, built from the
// config and the manifest; the user's own shell variable never reaches it.
func TestAddonSectionsNames(t *testing.T) {
	// The add-on writes the variable to a file, so no quoting has to survive JSON.
	seen := func(f *fixture) string { return filepath.Join(f.home, "names-seen") }
	echoNames := func(f *fixture) string {
		return `printf '%s' "$MW_COMMAND_NAMES" > '` + seen(f) + `'` + "\n" + answer(`{"checks":[{"status":"ok","message":"asked"}]}`)
	}
	names := func(t *testing.T, f *fixture) string {
		t.Helper()
		f.run()
		b, err := os.ReadFile(seen(f))
		if err != nil {
			t.Fatalf("the add-on never wrote the variable: %v", err)
		}
		return string(b)
	}

	t.Run("a renamed command is handed over", func(t *testing.T) {
		f := newFixture(t)
		f.doctorAddon("probe", true, echoNames(f))
		f.config("schema: 1\naddons:\n  probe:\n    enabled: true\n    commands:\n      go: rp\n")
		if got := names(t, f); got != `{"go":"rp"}` {
			t.Errorf("names = %q, want the go command named rp", got)
		}
	})

	t.Run("the manifest default is handed over when nothing is renamed", func(t *testing.T) {
		f := newFixture(t)
		f.doctorAddon("probe", true, echoNames(f))
		f.config("schema: 1\naddons:\n  probe:\n    enabled: true\n")
		if got := names(t, f); got != `{"go":"probego"}` {
			t.Errorf("names = %q, want the default name probego", got)
		}
	})

	t.Run("the user's own environment never leaks in", func(t *testing.T) {
		f := newFixture(t)
		f.doctorAddon("probe", true, echoNames(f))
		f.config("schema: 1\naddons:\n  probe:\n    enabled: true\n")
		f.vars["MW_COMMAND_NAMES"] = `{"go":"evil"}`
		if got := names(t, f); strings.Contains(got, "evil") {
			t.Errorf("names = %q: the variable of the user's shell must not reach the add-on", got)
		}
	})
}

// TestStubbedAddon (D-25): an enabled add-on that did not load but has an
// entry in the fail-closed record is reported with what its stubs do: the
// wrapped command refuses until it loads (with the escape hatch that still
// reaches the real one) and its prompt function shows an unknown cluster.
func TestStubbedAddon(t *testing.T) {
	f := newFixture(t)
	f.config("schema: 1\naddons:\n  ghost:\n    enabled: true\n")
	rec := `{"schema":1,"addons":{"ghost":{"commands":[{"id":"kubectl","default_name":"kubectl"}],` +
		`"wraps":[{"command":"kubectl","fail_closed":true}],"prompt":{"kind":"kubeconfig","index":"ghost/prompt.tsv"}}}}`
	if err := os.MkdirAll(filepath.Join(f.home, "state"), 0o700); err != nil {
		t.Fatal(err)
	}
	f.write(filepath.Join(f.home, "state", "failclosed-wraps.json"), rec, 0o600)
	cs := f.run()
	c, ok := find(cs, "ghost did not load: kubectl refuses (fails closed)")
	if !ok {
		t.Fatalf("no check for the stubbed add-on: %+v", cs)
	}
	if c.Status != Warn || !strings.Contains(c.Message, "mw_ghost_prompt shows [k8s:?]") {
		t.Errorf("stub check = %+v", c)
	}
	if !strings.Contains(c.Fix, "the real kubectl stays reachable as kubectl-ordinary") {
		t.Errorf("stub fix = %q", c.Fix)
	}

	// Without a record entry there is no stub and no such check.
	g := newFixture(t)
	g.config("schema: 1\naddons:\n  ghost:\n    enabled: true\n")
	if c, ok := find(g.run(), "did not load: "); ok {
		t.Errorf("a stub check without a record: %+v", c)
	}
}

// guardManifest is a loaded add-on shaped like kube: a kubectl wrapper whose
// wrap fails closed.
const guardManifest = `{"protocol":1,"name":"guard","version":"0.1.0","commands":[{"id":"kubectl","default_name":"kubectl"}],"wraps":[{"command":"kubectl","fail_closed":true}]}`

// TestFailClosedMark (C-CR-03): a loaded add-on whose wrap fails closed but
// that config.yaml does not mark fail_closed is reported, with the command
// that adds the mark: without it a new machine, or a wiped state dir, would
// not refuse kubectl before the add-on first loads. With the mark there is no
// such check.
func TestFailClosedMark(t *testing.T) {
	f := newFixture(t)
	f.addon("guard", guardManifest)
	f.config("schema: 1\naddons:\n  guard:\n    enabled: true\n")
	c, ok := find(f.run(), "kubectl is not marked fail_closed in config.yaml")
	if !ok {
		t.Fatalf("no check for the missing mark")
	}
	if c.Status != Warn || c.Addon != "guard" || !strings.Contains(c.Fix, "my-workspace addons enable guard") {
		t.Errorf("mark check = %+v", c)
	}
	if len("  ! "+c.Message) > 80 || len("    fix: "+c.Fix) > 80 {
		t.Errorf("a line is over 80 columns: %q / %q", c.Message, c.Fix)
	}

	g := newFixture(t)
	g.addon("guard", guardManifest)
	g.config("schema: 1\naddons:\n  guard:\n    enabled: true\n    wraps:\n      kubectl:\n        fail_closed: true\n")
	if c, ok := find(g.run(), "not marked fail_closed"); ok {
		t.Errorf("a marked wrap was reported: %+v", c)
	}
}
