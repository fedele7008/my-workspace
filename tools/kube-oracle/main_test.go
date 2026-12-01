package main

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"errors"
	"go/format"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// sample is testdata/sample.txt: a short hand-made stream in the introspect.sh
// format with every section, the 45 root verbs and the must-have flags.
func sample(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("testdata/sample.txt")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func listTree(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			out = append(out, p)
		}
		return nil
	})
	return out
}

func flagByLong(fs []flagSpec, long string) (flagSpec, bool) {
	for _, f := range fs {
		if f.Long == long {
			return f, true
		}
	}
	return flagSpec{}, false
}

func TestParseSample(t *testing.T) {
	o, err := parse(strings.NewReader(sample(t)))
	if err != nil {
		t.Fatalf("parse(sample): %v", err)
	}
	if o.Kubectl != "v1.37.3" {
		t.Errorf("kubectl version = %q, want v1.37.3", o.Kubectl)
	}
	for _, c := range []struct {
		long, short string
		value       bool
	}{
		{"--kubeconfig", "", true},
		{"--namespace", "-n", true},
		{"--server", "-s", true},
		{"--v", "-v", true},
		{"--insecure-skip-tls-verify", "", false},
		{"--warnings-as-errors", "", false},
	} {
		f, ok := flagByLong(o.Flags, c.long)
		if !ok {
			t.Errorf("%s missing from the parsed flags", c.long)
			continue
		}
		if f.Short != c.short || f.TakesValue != c.value {
			t.Errorf("%s = %+v, want short %q takes value %v", c.long, f, c.short, c.value)
		}
	}
	if !slices.IsSortedFunc(o.Flags, func(a, b flagSpec) int { return strings.Compare(a.Long, b.Long) }) {
		t.Errorf("flags are not sorted by Long: %v", o.Flags)
	}
	if len(o.Verbs) != 45 || !slices.IsSorted(o.Verbs) {
		t.Errorf("verbs = %d %v, want 45 sorted", len(o.Verbs), o.Verbs)
	}
	for _, w := range []string{"restart", "undo"} {
		if !slices.Contains(o.Groups["rollout"], w) {
			t.Errorf("rollout sub-verbs %v lack %s", o.Groups["rollout"], w)
		}
	}
	if want := []string{"edit-last-applied", "set-last-applied", "view-last-applied"}; !slices.Equal(o.Groups["apply"], want) {
		t.Errorf("apply sub-verbs = %v, want %v (from the help section)", o.Groups["apply"], want)
	}
	if len(o.Groups) != len(groupWords)+1 {
		t.Errorf("groups = %v, want the %d complete groups plus apply", o.Groups, len(groupWords))
	}
	if _, ok := o.Raw["version"]; ok {
		t.Errorf("the raw version section names the engine platform and must not be kept")
	}
	if !strings.Contains(o.Raw["options"], "--kubeconfig=''") {
		t.Errorf("raw options section not kept: %q", o.Raw["options"])
	}
}

func TestRefusals(t *testing.T) {
	cases := []struct {
		name string
		edit func(s string) string
		want string
	}{
		{"missing section", func(s string) string {
			i := strings.Index(s, "@@MW-SECTION complete-top@@")
			j := strings.Index(s, "@@MW-SECTION complete-plugin@@")
			return s[:i] + s[j:]
		}, "complete-top"},
		{"unknown marker", func(s string) string {
			return strings.Replace(s, "@@MW-SECTION complete-set@@", "@@MW-SECTION complete-bogus@@", 1)
		}, "unknown section"},
		{"malformed marker", func(s string) string {
			return strings.Replace(s, "@@MW-SECTION complete-set@@", "@@MW-SECTION complete-set", 1)
		}, "marker"},
		{"duplicate section", func(s string) string {
			return s + "@@MW-SECTION help-apply@@\n"
		}, "twice"},
		{"text before the first section", func(s string) string { return "noise\n" + s }, "before the first section"},
		{"verb outside the allowed set", func(s string) string {
			return strings.Replace(s, "annotate\t", "Annotate\t", 1)
		}, "outside the allowed set"},
		{"verb with a quote", func(s string) string {
			return strings.Replace(s, "undo\t", "undo\"x\t", 1)
		}, "outside the allowed set"},
		{"too long verb", func(s string) string {
			return strings.Replace(s, "annotate\t", strings.Repeat("a", 33)+"\t", 1)
		}, "outside the allowed set"},
		{"flag outside the allowed set", func(s string) string {
			return strings.Replace(s, "    --as='':", "    --as$(id)='':", 1)
		}, "outside the allowed set"},
		{"flag with uppercase", func(s string) string {
			return strings.Replace(s, "    --token='':", "    --Token='':", 1)
		}, "outside the allowed set"},
		{"no directive line", func(s string) string {
			return strings.Replace(s, "pod\tDescription of pod\n:4\n", "pod\tDescription of pod\n", 1)
		}, "directive"},
		{"44 root verbs", func(s string) string {
			return strings.Replace(s, "wait\tDescription of wait\n", "", 1)
		}, "44 root verbs"},
		{"a group that is not a root verb", func(s string) string {
			return strings.Replace(s, "kuberc\tDescription of kuberc\n", "kubercx\tDescription of kubercx\n", 1)
		}, "not a root verb"},
		{"empty group", func(s string) string {
			return strings.Replace(s, "list\tDescription of list\n", "", 1)
		}, "plugin"},
		{"apply help without commands", func(s string) string {
			return strings.Replace(s, "Available Commands:", "Other Commands:", 1)
		}, "apply"},
		{"boolean must-have turned value", func(s string) string {
			return strings.Replace(s, "--warnings-as-errors=false:", "--warnings-as-errors='':", 1)
		}, "--warnings-as-errors"},
		{"value must-have turned boolean", func(s string) string {
			return strings.Replace(s, "--kuberc='':", "--kuberc=false:", 1)
		}, "--kuberc"},
		{"missing must-have short form", func(s string) string {
			return strings.Replace(s, "-n, --namespace='':", "--namespace='':", 1)
		}, "--namespace"},
		{"wrong kubectl version", func(s string) string {
			return strings.Replace(s, `"gitVersion": "v1.37.3"`, `"gitVersion": "v1.36.0"`, 1)
		}, "v1.36.0"},
		{"duplicate flag", func(s string) string {
			return strings.Replace(s, "    --user='':", "    --token='':", 1)
		}, "twice"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			err := runOut(strings.NewReader(tc.edit(sample(t))), root)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("runOut error = %v, want it to contain %q", err, tc.want)
			}
			if got := listTree(t, root); len(got) != 0 {
				t.Fatalf("a refused run left files behind: %v", got)
			}
		})
	}
}

func TestRunOutWritesBoth(t *testing.T) {
	root := t.TempDir()
	if err := runOut(strings.NewReader(sample(t)), root); err != nil {
		t.Fatal(err)
	}
	if got := listTree(t, root); len(got) != 2 {
		t.Fatalf("wrote %d files, want 2: %v", len(got), got)
	}
	gen, err := os.ReadFile(filepath.Join(root, "internal/kubeaddon/optable_gen.go"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.SplitN(string(gen), "\n", 3)
	if lines[0] != "// Code generated by tools/kube-oracle; DO NOT EDIT." || lines[1] != "// Source: kubectl v1.37.3 (make gen-kube-oracle)." {
		t.Errorf("header = %q", lines[:2])
	}
	if fmted, err := format.Source(gen); err != nil || !bytes.Equal(fmted, gen) {
		t.Errorf("generated Go is not gofmt-clean: %v", err)
	}
	for _, want := range []string{
		"package kubeaddon",
		`const kubectlOracleVersion = "v1.37.3"`,
		`{Long: "--insecure-skip-tls-verify"}`,
		`{Long: "--namespace", Short: "-n", TakesValue: true}`,
		`"rollout":`,
		`{"history", "pause", "restart", "resume", "status", "undo"},`,
		`"port-forward"`,
	} {
		if !strings.Contains(string(gen), want) {
			t.Errorf("generated Go lacks %q:\n%s", want, gen)
		}
	}
	raw, err := os.ReadFile(filepath.Join(root, "internal/kubeaddon/testdata/oracle/kubectl-v1.37.3.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc oracle
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Schema != 1 || len(doc.Verbs) != 45 || len(doc.Flags) != 14 || len(doc.Raw) != len(groupWords)+3 {
		t.Errorf("json: schema %d, %d verbs, %d flags, %d raw sections", doc.Schema, len(doc.Verbs), len(doc.Flags), len(doc.Raw))
	}
	// A second run over the same stream gives the same bytes.
	root2 := t.TempDir()
	if err := runOut(strings.NewReader(sample(t)), root2); err != nil {
		t.Fatal(err)
	}
	gen2, _ := os.ReadFile(filepath.Join(root2, "internal/kubeaddon/optable_gen.go"))
	raw2, _ := os.ReadFile(filepath.Join(root2, "internal/kubeaddon/testdata/oracle/kubectl-v1.37.3.json"))
	if !bytes.Equal(gen, gen2) || !bytes.Equal(raw, raw2) {
		t.Error("two runs over the same stream wrote different bytes")
	}
	// kubectl prints the ValidArgs of `__complete completion ""` in random order
	// (a Go map); a reordered capture must still give the same bytes.
	shuffled := strings.Replace(sample(t),
		"bash\tDescription of bash\nfish\tDescription of fish\npowershell\tDescription of powershell\nzsh\tDescription of zsh\n",
		"zsh\tDescription of zsh\nfish\tDescription of fish\nbash\tDescription of bash\npowershell\tDescription of powershell\n", 1)
	if shuffled == sample(t) {
		t.Fatal("the shuffle did not apply to the sample")
	}
	root3 := t.TempDir()
	if err := runOut(strings.NewReader(shuffled), root3); err != nil {
		t.Fatal(err)
	}
	raw3, _ := os.ReadFile(filepath.Join(root3, "internal/kubeaddon/testdata/oracle/kubectl-v1.37.3.json"))
	if !bytes.Equal(raw, raw3) {
		t.Error("a capture with the completion words in another order wrote different JSON")
	}
}

func TestPins(t *testing.T) {
	want := []pin{
		{"amd64", "9a1b55af2795b25dd288dbef62387db9b5530087ab918d28c6ad067f2e3cb07c"},
		{"arm64", "da160b41491cc5c5e575d78bb665810fb900f70fad666d834094b24ec56d304f"},
	}
	if !slices.Equal(pins, want) {
		t.Fatalf("pins = %v, want %v (05-RESEARCH, the dl.k8s.io .sha256 values)", pins, want)
	}
	if baseURL != "https://dl.k8s.io/release/v1.37.3/bin/linux/" {
		t.Errorf("baseURL = %q", baseURL)
	}
	if kubectlVersion != "v1.37.3" {
		t.Errorf("kubectlVersion = %q", kubectlVersion)
	}
}

// fakeSite serves kubectl and kubectl.sha256 per arch; a missing body answers 404.
func fakeSite(t *testing.T, bins, sums map[string]string) string {
	t.Helper()
	mux := http.NewServeMux()
	for arch, body := range bins {
		mux.HandleFunc("/"+arch+"/kubectl", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) })
	}
	for arch, body := range sums {
		mux.HandleFunc("/"+arch+"/kubectl.sha256", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) })
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL + "/"
}

func testPins(bins map[string]string) []pin {
	return []pin{{"amd64", sha256Hex([]byte(bins["amd64"]))}, {"arm64", sha256Hex([]byte(bins["arm64"]))}}
}

func TestFetchVerifiesChecksums(t *testing.T) {
	bins := map[string]string{"amd64": "kubectl-a", "arm64": "kubectl-b"}
	ps := testPins(bins)
	sums := map[string]string{"amd64": ps[0].SHA256, "arm64": ps[1].SHA256 + "\n"}
	hc := &http.Client{Timeout: 5 * time.Second}

	dir := filepath.Join(t.TempDir(), "dl")
	if err := fetch(dir, fakeSite(t, bins, sums), ps, hc); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	for _, arch := range []string{"amd64", "arm64"} {
		if b, err := os.ReadFile(filepath.Join(dir, "kubectl-linux-"+arch)); err != nil || string(b) != bins[arch] {
			t.Errorf("kubectl-linux-%s = %q, %v", arch, b, err)
		}
	}
}

func TestFetchRefusals(t *testing.T) {
	bins := map[string]string{"amd64": "kubectl-a", "arm64": "kubectl-b"}
	ps := testPins(bins)
	goodSums := map[string]string{"amd64": ps[0].SHA256, "arm64": ps[1].SHA256}
	cases := []struct {
		name       string
		bins, sums map[string]string
		pins       []pin
		want       string
	}{
		{"binary with a wrong digest", map[string]string{"amd64": "kubectl-a", "arm64": "tampered"}, goodSums, ps, "does not match the pinned"},
		{"official sha256 file disagrees with the pin", bins, map[string]string{"amd64": ps[0].SHA256, "arm64": strings.Repeat("0", 64)}, ps, "published sha256"},
		{"pin disagrees with both", bins, goodSums, []pin{ps[0], {"arm64", strings.Repeat("1", 64)}}, "arm64"},
		{"missing binary", map[string]string{"amd64": "kubectl-a"}, goodSums, ps, "HTTP 404"},
		{"missing sha256 file", bins, map[string]string{"amd64": ps[0].SHA256}, ps, "HTTP 404"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "dl")
			err := fetch(dir, fakeSite(t, tc.bins, tc.sums), tc.pins, &http.Client{Timeout: 5 * time.Second})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("fetch error = %v, want it to contain %q", err, tc.want)
			}
			if _, statErr := os.Stat(dir); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("a refused fetch created %s: %v", dir, listTree(t, dir))
			}
		})
	}
}

func TestPack(t *testing.T) {
	bins := map[string]string{"amd64": "kubectl-a", "arm64": "kubectl-b"}
	ps := testPins(bins)
	dir := t.TempDir()
	for arch, body := range bins {
		if err := os.WriteFile(filepath.Join(dir, "kubectl-linux-"+arch), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var buf bytes.Buffer
	if err := pack(dir, "arm64", &buf, ps); err != nil {
		t.Fatalf("pack: %v", err)
	}
	tr := tar.NewReader(&buf)
	got := map[string]string{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(tr)
		got[h.Name] = string(data)
		if h.Name == "kubectl" && h.Mode != 0o755 {
			t.Errorf("kubectl mode = %o, want 755", h.Mode)
		}
	}
	if got["kubectl"] != "kubectl-b" || got["introspect.sh"] != string(introspectSh) || len(got) != 2 {
		t.Errorf("tar entries = %v", got)
	}

	if err := pack(dir, "riscv64", io.Discard, ps); err == nil || !strings.Contains(err.Error(), "riscv64") {
		t.Errorf("pack of an unpinned arch: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "kubectl-linux-arm64"), []byte("swapped"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := pack(dir, "arm64", &out, ps); err == nil || !strings.Contains(err.Error(), "does not match the pinned") {
		t.Errorf("pack of a swapped binary: %v", err)
	}
	if out.Len() != 0 {
		t.Errorf("a refused pack wrote %d bytes", out.Len())
	}
}

func TestIntrospectCapturesEverySection(t *testing.T) {
	s := string(introspectSh)
	for _, name := range []string{"section version", "section options", "section complete-root", `section "complete-$g"`, "section help-apply"} {
		if !strings.Contains(s, name) {
			t.Errorf("introspect.sh does not print %s", name)
		}
	}
	if loop := "for g in " + strings.Join(groupWords, " ") + "; do"; !strings.Contains(s, loop) {
		t.Errorf("introspect.sh lacks the group loop %q", loop)
	}
	for _, want := range []string{"KUBECONFIG=/dev/null", "KUBERC=off", "HOME=/tmp"} {
		if !strings.Contains(s, want) {
			t.Errorf("introspect.sh lacks %s", want)
		}
	}
	for _, banned := range []string{"awk", "sed", "grep", "cut "} {
		if strings.Contains(s, banned) {
			t.Errorf("introspect.sh parses text (%s); parsing belongs in Go", banned)
		}
	}
}

// TestFetchClientTimeouts (C-WR-03): the fetch client bounds how long a server
// may take to answer, not how long a 57 MiB body takes to arrive. A body that
// streams for longer than the header timeout still downloads; a server that
// sends no headers in time fails.
func TestFetchClientTimeouts(t *testing.T) {
	const header = 150 * time.Millisecond
	slowBody := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		for i := 0; i < 5; i++ {
			_, _ = w.Write([]byte("chunk"))
			w.(http.Flusher).Flush()
			time.Sleep(80 * time.Millisecond)
		}
	}))
	defer slowBody.Close()
	hc := newFetchClient(header, 10*time.Second)
	data, err := get(hc, slowBody.URL, 1<<10)
	if err != nil || string(data) != strings.Repeat("chunk", 5) {
		t.Errorf("a body slower than the header timeout: %q, %v", data, err)
	}

	slowHeaders := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(600 * time.Millisecond)
	}))
	defer slowHeaders.Close()
	if _, err := get(hc, slowHeaders.URL, 1<<10); err == nil {
		t.Errorf("a server that sends no headers in time did not fail")
	}

	def := newFetchClient(fetchTimeout, transferTimeout)
	if def.Timeout < 5*time.Minute {
		t.Errorf("the whole-transfer bound is %v; a slow VPN needs minutes", def.Timeout)
	}
}
