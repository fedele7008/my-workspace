package kubeaddon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// resolveFiles writes the resolver corpus into a temp dir and returns the dir:
// a.yaml (ctx-a), b.yaml (ctx-b, also defines cl-b), nocur.yaml (no
// current-context), dup1/dup2.yaml (the same context name, different servers)
// and bad.yaml (not YAML). The default kubeconfig is not written.
func resolveFiles(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"a.yaml":     "current-context: ctx-a\ncontexts:\n- name: ctx-a\n  context:\n    cluster: cl-a\nclusters:\n- name: cl-a\n  cluster:\n    server: https://a.example.test\n",
		"b.yaml":     "current-context: ctx-b\ncontexts:\n- name: ctx-b\n  context:\n    cluster: cl-b\nclusters:\n- name: cl-b\n  cluster:\n    server: https://b.example.test\n",
		"nocur.yaml": "contexts:\n- name: ctx-n\n  context:\n    cluster: cl-n\nclusters:\n- name: cl-n\n  cluster:\n    server: https://n.example.test\n",
		"dup1.yaml":  "current-context: dup\ncontexts:\n- name: dup\n  context:\n    cluster: d1\nclusters:\n- name: d1\n  cluster:\n    server: https://d1.example.test\n",
		"dup2.yaml":  "current-context: dup\ncontexts:\n- name: dup\n  context:\n    cluster: d2\nclusters:\n- name: d2\n  cluster:\n    server: https://d2.example.test\n",
		"bad.yaml":   "contexts: [this is: not: yaml\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// homeWith makes a temp HOME whose ~/.kube/config is a copy of src ("" for no
// default kubeconfig).
func homeWith(t *testing.T, src string) string {
	t.Helper()
	home := t.TempDir()
	if src == "" {
		return home
	}
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".kube"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".kube", "config"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	return home
}

// TestResolve (KUBE-04, RESEARCH Pattern 2): the resolver picks the file list,
// the context and the server exactly as kubectl v1.37.3 does for every row of
// the verified precedence table.
func TestResolve(t *testing.T) {
	dir := resolveFiles(t)
	p := func(name string) string { return filepath.Join(dir, name) }
	list := func(names ...string) string {
		parts := make([]string, len(names))
		for i, n := range names {
			parts[i] = n
			if n != "" {
				parts[i] = p(n)
			}
		}
		return strings.Join(parts, string(os.PathListSeparator))
	}
	type want struct {
		file, context, server string
		multi, retarget       bool
		unresolvable, problem bool
	}
	for _, c := range []struct {
		name string
		args []string
		env  map[string]string
		home string // a file to copy to ~/.kube/config; "-" for HOME unset
		want want
	}{
		{name: "default", home: "a.yaml", want: want{file: "~", context: "ctx-a", server: "https://a.example.test"}},
		{name: "KUBECONFIG=a:b", env: map[string]string{"KUBECONFIG": list("a.yaml", "b.yaml")}, want: want{multi: true, context: "ctx-a", server: "https://a.example.test"}},
		{name: "KUBECONFIG=b:a", env: map[string]string{"KUBECONFIG": list("b.yaml", "a.yaml")}, want: want{multi: true, context: "ctx-b", server: "https://b.example.test"}},
		{name: "KUBECONFIG=nocur:b", env: map[string]string{"KUBECONFIG": list("nocur.yaml", "b.yaml")}, want: want{multi: true, context: "ctx-b", server: "https://b.example.test"}},
		{name: "KUBECONFIG=missing:b", env: map[string]string{"KUBECONFIG": list("missing.yaml", "b.yaml")}, want: want{multi: true, context: "ctx-b", server: "https://b.example.test"}},
		{name: "KUBECONFIG=missing", home: "a.yaml", env: map[string]string{"KUBECONFIG": list("missing.yaml")}, want: want{file: "missing.yaml", unresolvable: true}},
		{name: "KUBECONFIG empty", home: "a.yaml", env: map[string]string{"KUBECONFIG": ""}, want: want{file: "~", context: "ctx-a", server: "https://a.example.test"}},
		{name: "KUBECONFIG=:b::", env: map[string]string{"KUBECONFIG": list("", "b.yaml", "", "")}, want: want{file: "b.yaml", context: "ctx-b", server: "https://b.example.test"}},
		// A-IN-06: kubectl de-duplicates the list (exact strings, in order).
		{name: "KUBECONFIG=a:a is one file", env: map[string]string{"KUBECONFIG": list("a.yaml", "a.yaml")}, want: want{file: "a.yaml", context: "ctx-a", server: "https://a.example.test"}},
		{name: "KUBECONFIG=a::b:a is two files", env: map[string]string{"KUBECONFIG": list("a.yaml", "", "b.yaml", "a.yaml")}, want: want{multi: true, context: "ctx-a", server: "https://a.example.test"}},
		{name: "KUBECONFIG only separators", home: "a.yaml", env: map[string]string{"KUBECONFIG": list("", "")}, want: want{unresolvable: true}},
		{name: "KUBECONFIG=a:bad", env: map[string]string{"KUBECONFIG": list("a.yaml", "bad.yaml")}, want: want{multi: true, problem: true, context: "ctx-a", server: "https://a.example.test"}},
		{name: "KUBECONFIG=bad", env: map[string]string{"KUBECONFIG": list("bad.yaml")}, want: want{file: "bad.yaml", problem: true, unresolvable: true}},
		{name: "--kubeconfig wins over KUBECONFIG", args: []string{"--kubeconfig=" + p("b.yaml")}, env: map[string]string{"KUBECONFIG": list("a.yaml")}, want: want{file: "b.yaml", context: "ctx-b", server: "https://b.example.test"}},
		{name: "--kubeconfig is never split", args: []string{"--kubeconfig=" + list("a.yaml", "b.yaml")}, want: want{file: list("a.yaml", "b.yaml"), unresolvable: true}},
		{name: "--kubeconfig missing", args: []string{"--kubeconfig", p("missing.yaml")}, home: "a.yaml", want: want{file: "missing.yaml", unresolvable: true}},
		{name: "--kubeconfig= empty", args: []string{"--kubeconfig="}, home: "a.yaml", want: want{file: "~", context: "ctx-a", server: "https://a.example.test"}},
		{name: "--context over a list", args: []string{"--context=ctx-b"}, env: map[string]string{"KUBECONFIG": list("a.yaml", "b.yaml")}, want: want{multi: true, context: "ctx-b", server: "https://b.example.test"}},
		{name: "--context single file", args: []string{"--context", "ctx-a"}, home: "a.yaml", want: want{file: "~", context: "ctx-a", server: "https://a.example.test"}},
		{name: "--context=nope", args: []string{"--context=nope"}, home: "a.yaml", want: want{file: "~", context: "nope", unresolvable: true}},
		{name: "dup1:dup2", env: map[string]string{"KUBECONFIG": list("dup1.yaml", "dup2.yaml")}, want: want{multi: true, context: "dup", server: "https://d1.example.test"}},
		{name: "dup2:dup1", env: map[string]string{"KUBECONFIG": list("dup2.yaml", "dup1.yaml")}, want: want{multi: true, context: "dup", server: "https://d2.example.test"}},
		{name: "-s", args: []string{"-s", "https://x.example.test"}, home: "a.yaml", want: want{file: "~", context: "ctx-a", retarget: true}},
		{name: "-sURL", args: []string{"-shttps://x.example.test"}, home: "a.yaml", want: want{file: "~", context: "ctx-a", retarget: true}},
		{name: "--server=", args: []string{"--server=https://x.example.test"}, home: "a.yaml", want: want{file: "~", context: "ctx-a", retarget: true}},
		{name: "--cluster", args: []string{"--cluster", "cl-b"}, home: "a.yaml", want: want{file: "~", context: "ctx-a", retarget: true}},
		{name: "--user", args: []string{"--user", "u"}, home: "a.yaml", want: want{file: "~", context: "ctx-a", server: "https://a.example.test"}},
		{name: "--token", args: []string{"--token=fake-token-for-tests"}, home: "a.yaml", want: want{file: "~", context: "ctx-a", server: "https://a.example.test"}},
		{name: "no file at all", want: want{file: "~", unresolvable: true}},
		{name: "HOME unset", home: "-", want: want{unresolvable: true}},
		{name: "ambiguous scan", args: []string{"-l", "--context=ctx-a"}, home: "a.yaml", want: want{file: "~", unresolvable: true}},
		{name: "--context not defined", env: map[string]string{"KUBECONFIG": list("nocur.yaml")}, args: []string{"--context=ctx-a"}, want: want{file: "nocur.yaml", context: "ctx-a", unresolvable: true}},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := ""
			switch c.home {
			case "-":
			case "":
				home = homeWith(t, "")
			default:
				home = homeWith(t, p(c.home))
			}
			getenv := func(k string) string {
				if k == "HOME" {
					return home
				}
				return c.env[k]
			}
			args := append([]string{"delete", "pod", "x"}, c.args...)
			got := Resolve(Scan(args), getenv, home)

			wantFile := c.want.file
			switch {
			case wantFile == "~":
				wantFile = filepath.Join(home, ".kube", "config")
			case wantFile != "" && !strings.ContainsRune(wantFile, os.PathListSeparator):
				wantFile = p(wantFile)
			}
			if got.File != wantFile {
				t.Errorf("File = %q, want %q", got.File, wantFile)
			}
			if got.Context != c.want.context {
				t.Errorf("Context = %q, want %q", got.Context, c.want.context)
			}
			if got.Server != c.want.server {
				t.Errorf("Server = %q, want %q", got.Server, c.want.server)
			}
			if got.Multi != c.want.multi || got.Retarget != c.want.retarget || got.Unresolvable != c.want.unresolvable {
				t.Errorf("Multi, Retarget, Unresolvable = %v, %v, %v; want %v, %v, %v",
					got.Multi, got.Retarget, got.Unresolvable, c.want.multi, c.want.retarget, c.want.unresolvable)
			}
			if (got.Problem != "") != c.want.problem {
				t.Errorf("Problem = %q, want set: %v", got.Problem, c.want.problem)
			}
			if got.Multi && len(got.Files) < 2 {
				t.Errorf("Multi with Files %q", got.Files)
			}
			if got.Why() == "" && (got.Multi || got.Retarget || got.Unresolvable || got.Problem != "") {
				t.Error("an untrusted target has no reason to show")
			}
			if w := got.Why(); len(w) > 60 {
				t.Errorf("reason %q is %d bytes; it must fit an 80-column line behind the name", w, len(w))
			}
		})
	}
}

// TestMatch (KUBE-04, D-17): only a single resolved file that os.SameFile's a
// registered file, with the registered context, matches; a symlink to the same
// file does. A multi-file, retargeted or unresolvable target never matches.
func TestMatch(t *testing.T) {
	dir := resolveFiles(t)
	a := filepath.Join(dir, "a.yaml")
	link := filepath.Join(dir, "a-link.yaml")
	if err := os.Symlink(a, link); err != nil {
		t.Fatal(err)
	}
	reg := Registry{Schema: 1, Clusters: []Cluster{
		{Name: "other-ctx", Kubeconfig: a, Context: "ctx-other"},
		{Name: "dev-a", Kubeconfig: link, Context: "ctx-a"},
	}}
	base := Target{Files: []string{a}, File: a, Context: "ctx-a", Server: "https://a.example.test"}
	if c, ok := reg.Match(base); !ok || c.Name != "dev-a" {
		t.Errorf("Match(a.yaml, ctx-a) = %q, %v; want dev-a through the symlink", c.Name, ok)
	}
	viaLink := base
	viaLink.File, viaLink.Files = link, []string{link}
	if c, ok := (Registry{Clusters: []Cluster{{Name: "dev-a", Kubeconfig: a, Context: "ctx-a"}}}).Match(viaLink); !ok || c.Name != "dev-a" {
		t.Errorf("Match(link, ctx-a) = %q, %v; want dev-a", c.Name, ok)
	}
	other := base
	other.Context = "ctx-b"
	if c, ok := reg.Match(other); ok {
		t.Errorf("Match(a.yaml, ctx-b) = %q; want no match", c.Name)
	}
	for name, mut := range map[string]func(*Target){
		"multi":        func(t *Target) { t.Multi = true; t.Files = []string{a, a} },
		"retarget":     func(t *Target) { t.Retarget = true },
		"unresolvable": func(t *Target) { t.Unresolvable = true },
		"problem":      func(t *Target) { t.Problem = "a kubeconfig does not parse" },
		"no file":      func(t *Target) { t.File = "" },
		"missing file": func(t *Target) { t.File = filepath.Join(dir, "missing.yaml") },
	} {
		tg := base
		mut(&tg)
		if c, ok := reg.Match(tg); ok {
			t.Errorf("%s: Match = %q; want no match", name, c.Name)
		}
	}
}

// TestMatchServer (A-CR-05, A-WR-02, B-CR-01): a non-production entry
// vouches for its pair only while the context still reaches the server kube
// add recorded; a changed server, or none recorded, is an unknown target with
// a reason. A production entry stays production whatever the server (it is
// guarded either way and keeps its own policy). When several entries name the
// same file and context, production wins, in any order.
func TestMatchServer(t *testing.T) {
	dir := resolveFiles(t)
	a := filepath.Join(dir, "a.yaml")
	off := false
	base := Target{Files: []string{a}, File: a, Context: "ctx-a", Server: "https://a.example.test"}
	dev := Cluster{Name: "dev-a", Kubeconfig: a, Context: "ctx-a", Server: "https://a.example.test", Production: &off}
	for _, c := range []struct {
		name     string
		clusters []Cluster
		want     string // the matched name, "" for none
		why      bool   // a reason is given for no match
	}{
		{"same server", []Cluster{dev}, "dev-a", false},
		{"server changed", []Cluster{func() Cluster { c := dev; c.Server = "https://prod.example.test"; return c }()}, "", true},
		{"no server recorded", []Cluster{func() Cluster { c := dev; c.Server = ""; return c }()}, "", true},
		{"production, server changed", []Cluster{{Name: "prod-a", Kubeconfig: a, Context: "ctx-a", Server: "https://old.example.test"}}, "prod-a", false},
		{"production first", []Cluster{{Name: "prod-a", Kubeconfig: a, Context: "ctx-a"}, dev}, "prod-a", false},
		{"production second", []Cluster{dev, {Name: "prod-a", Kubeconfig: a, Context: "ctx-a"}}, "prod-a", false},
		{"two non-production, one drifted", []Cluster{dev, func() Cluster { c := dev; c.Name = "dev-b"; c.Server = "https://x.example.test"; return c }()}, "", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			reg := Registry{Schema: 1, Clusters: c.clusters}
			got, ok, why := reg.MatchReason(base)
			if c.want == "" {
				if ok || (why != "") != c.why {
					t.Errorf("MatchReason = %q, %v, %q; want no match, reason given: %v", got.Name, ok, why, c.why)
				}
				if len(why) > 60 {
					t.Errorf("reason %q is %d bytes, over 60", why, len(why))
				}
				return
			}
			if !ok || got.Name != c.want {
				t.Errorf("MatchReason = %q, %v, %q; want %s", got.Name, ok, why, c.want)
			}
			if m, mok := reg.Match(base); mok != ok || m.Name != got.Name {
				t.Errorf("Match = %q, %v; want it to agree with MatchReason", m.Name, mok)
			}
		})
	}
}
