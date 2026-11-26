package main

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var testVerbs = []string{"api-get", "attach", "close", "diff", "list-repo-types", "patch", "post", "publish", "setup-repo", "status"}

// fixtureDoc is a small but complete container document: four releases, ten
// verbs, post gaining --depends-on in 0.6.1, and a 300-case corpus.
func fixtureDoc() *rawDoc {
	d := &rawDoc{Releases: []string{"0.6", "0.6.1", "0.6.2", "0.6.3"}, ByRelease: map[string]rawRelease{}}
	for _, rel := range d.Releases {
		r := rawRelease{Release: rel, Verbs: append([]string(nil), testVerbs...), Options: map[string][]rawOption{}}
		for _, v := range testVerbs {
			r.Options[v] = []rawOption{
				{Strings: []string{"--server"}, Dest: "server", Takes: "value"},
				{Strings: []string{"-d", "--debug"}, Dest: "debug", Takes: "none"},
			}
		}
		if rel != "0.6" {
			r.Options["post"] = append(r.Options["post"], rawOption{Strings: []string{"--depends-on"}, Dest: "depends_on", Takes: "value"})
		}
		if rel == "0.6.3" {
			r.Options["post"] = append(r.Options["post"], rawOption{Strings: []string{"-g", "--guess-fields"}, Dest: "guess_fields", Takes: "optional", Choices: []string{"auto", "yes", "no"}})
			r.Help = "usage: rbt\n\nOther commands:\n  api-get\n"
			r.Version = "RBTools 0.6.3\n"
			for i := 0; i < minCorpus; i++ {
				r.Corpus = append(r.Corpus, rawCase{Verb: "post", Args: []string{"--server", fmt.Sprint("s", i)}, Dests: []string{"server"}, Rest: nil, ErrorIndex: -1})
			}
		}
		d.ByRelease[rel] = r
	}
	return d
}

func mutate(f func(d *rawDoc)) *rawDoc {
	d := fixtureDoc()
	f(d)
	return d
}

func TestValidateAcceptsFixture(t *testing.T) {
	if err := validate(fixtureDoc(), pins); err != nil {
		t.Fatalf("validate(fixture): %v", err)
	}
}

func TestValidateRefusals(t *testing.T) {
	setRel := func(d *rawDoc, rel string, f func(r *rawRelease)) {
		r := d.ByRelease[rel]
		f(&r)
		d.ByRelease[rel] = r
	}
	cases := []struct {
		name string
		doc  *rawDoc
		want string
	}{
		{"missing release", mutate(func(d *rawDoc) { delete(d.ByRelease, "0.6.2") }), "0.6.2 is missing"},
		{"too few releases", mutate(func(d *rawDoc) { d.Releases = d.Releases[:3] }), "expected 4 releases"},
		{"release order", mutate(func(d *rawDoc) { d.Releases[0], d.Releases[1] = d.Releases[1], d.Releases[0] }), "release 0 is"},
		{"nine verbs", mutate(func(d *rawDoc) {
			setRel(d, "0.6", func(r *rawRelease) { r.Verbs = r.Verbs[:9] })
		}), "lists 9 verbs"},
		{"different verbs", mutate(func(d *rawDoc) {
			setRel(d, "0.6.1", func(r *rawRelease) { r.Verbs[0] = "login" })
		}), "lists verbs"},
		{"verb without options", mutate(func(d *rawDoc) {
			setRel(d, "0.6.2", func(r *rawRelease) { r.Options["close"] = nil })
		}), "verb close has no options"},
		{"empty help", mutate(func(d *rawDoc) { setRel(d, "0.6.3", func(r *rawRelease) { r.Help = " \n" }) }), "help text is empty"},
		{"wrong version text", mutate(func(d *rawDoc) { setRel(d, "0.6.3", func(r *rawRelease) { r.Version = "RBTools 0.7.0\n" }) }), "--version"},
		{"short corpus", mutate(func(d *rawDoc) {
			setRel(d, "0.6.3", func(r *rawRelease) { r.Corpus = r.Corpus[:minCorpus-1] })
		}), "corpus has 299 cases"},
		{"unknown error class", mutate(func(d *rawDoc) {
			setRel(d, "0.6.3", func(r *rawRelease) { r.Corpus[3].Error = "boom" })
		}), "unknown error class"},
		{"ambiguous without index", mutate(func(d *rawDoc) {
			setRel(d, "0.6.3", func(r *rawRelease) { r.Corpus[3].Error = "ambiguous" })
		}), "no error_index"},
		{"corpus dest not an option", mutate(func(d *rawDoc) {
			setRel(d, "0.6.3", func(r *rawRelease) { r.Corpus[3].Dests = []string{"nope"} })
		}), "not an option of post"},
		{"value for a dest argparse did not assign", mutate(func(d *rawDoc) {
			setRel(d, "0.6.3", func(r *rawRelease) { r.Corpus[3].Values = map[string]string{"bugs_closed": "x"} })
		}), "did not assign"},
		{"shell metacharacter in a spelling", mutate(func(d *rawDoc) {
			setRel(d, "0.6.3", func(r *rawRelease) { r.Options["post"][0].Strings = []string{"--server\"; os.Exit(0) //"} })
		}), "outside the allowed set"},
		{"uppercase spelling", mutate(func(d *rawDoc) {
			setRel(d, "0.6", func(r *rawRelease) { r.Options["status"][0].Strings = []string{"--Server"} })
		}), "outside the allowed set"},
		{"dest with a quote", mutate(func(d *rawDoc) {
			setRel(d, "0.6.1", func(r *rawRelease) { r.Options["diff"][0].Dest = `a"b` })
		}), "dest"},
		{"unknown arity", mutate(func(d *rawDoc) {
			setRel(d, "0.6.1", func(r *rawRelease) { r.Options["diff"][0].Takes = "many" })
		}), "takes"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validate(tc.doc, pins)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("validate error = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestBuildTableRefusesAChangedOption(t *testing.T) {
	d := mutate(func(d *rawDoc) {
		r := d.ByRelease["0.6"]
		r.Options["post"][0].Takes = "none"
		d.ByRelease["0.6"] = r
	})
	if _, err := buildTable(d, pins); err == nil || !strings.Contains(err.Error(), "changed between") {
		t.Fatalf("buildTable error = %v, want a changed-option refusal", err)
	}
}

func TestBuildTableSince(t *testing.T) {
	tb, err := buildTable(fixtureDoc(), pins)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range tb.Verbs {
		if v.Name != "post" {
			continue
		}
		since := map[string]string{}
		for _, o := range v.Options {
			since[o.Dest] = o.Since
		}
		if since["depends_on"] != "0.6.1" || since["server"] != "0.6" || since["guess_fields"] != "0.6.3" {
			t.Fatalf("since = %v", since)
		}
	}
}

func TestRenderGo(t *testing.T) {
	files, err := render(fixtureDoc(), pins)
	if err != nil {
		t.Fatal(err)
	}
	gen := string(files["internal/rbtaddon/optable_gen.go"])
	for _, want := range []string{
		"// Code generated by tools/rbt-oracle; DO NOT EDIT.",
		"package rbtaddon",
		`"depends_on"`,
		`Since: "0.6.1"`,
		"takesOptional",
		`Choices: []string{"auto", "yes", "no"}`,
	} {
		if !strings.Contains(gen, want) {
			t.Errorf("generated Go lacks %q:\n%s", want, gen)
		}
	}
	if got := string(files["test/fixtures/rbt-help.txt"]); got != "usage: rbt\n\nOther commands:\n  api-get\n" {
		t.Errorf("help file = %q", got)
	}
	var tb table
	if err := json.Unmarshal(files["internal/rbtaddon/testdata/oracle/optable.json"], &tb); err != nil || len(tb.Verbs) != 10 {
		t.Errorf("optable.json: %v, %d verbs", err, len(tb.Verbs))
	}
	var corpus struct {
		Cases []corpusCase `json:"cases"`
	}
	if err := json.Unmarshal(files["internal/rbtaddon/testdata/oracle/argparse-corpus.json"], &corpus); err != nil || len(corpus.Cases) != minCorpus {
		t.Errorf("corpus: %v, %d cases", err, len(corpus.Cases))
	}
	if corpus.Cases[0].Rest == nil {
		t.Errorf("a nil rest must be written as [] not null")
	}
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

func TestRunOutWritesAllFour(t *testing.T) {
	root := t.TempDir()
	raw, err := json.Marshal(fixtureDoc())
	if err != nil {
		t.Fatal(err)
	}
	if err := runOut(bytes.NewReader(raw), root); err != nil {
		t.Fatal(err)
	}
	if got := listTree(t, root); len(got) != 4 {
		t.Fatalf("wrote %d files, want 4: %v", len(got), got)
	}
}

func TestRunOutWritesNothingWhenAnyPartIsMissing(t *testing.T) {
	root := t.TempDir()
	d := fixtureDoc()
	delete(d.ByRelease, "0.6.2")
	raw, _ := json.Marshal(d)
	if err := runOut(bytes.NewReader(raw), root); err == nil {
		t.Fatal("runOut accepted a document without release 0.6.2")
	}
	if got := listTree(t, root); len(got) != 0 {
		t.Fatalf("a refused run left files behind: %v", got)
	}
	if err := runOut(strings.NewReader("{not json"), root); err == nil {
		t.Fatal("runOut accepted invalid JSON")
	}
	if got := listTree(t, root); len(got) != 0 {
		t.Fatalf("a refused run left files behind: %v", got)
	}
}

func TestWriteAllKeepsTargetsWhenAWriteFails(t *testing.T) {
	root := t.TempDir()
	good := filepath.Join(root, "a", "good.txt")
	if err := os.MkdirAll(filepath.Dir(good), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(good, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	// "b" is a regular file, so creating b/x fails after a/good.txt was staged.
	if err := os.WriteFile(filepath.Join(root, "b"), []byte("file"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := writeAll(root, map[string][]byte{"a/good.txt": []byte("new"), "b/x.txt": []byte("new")})
	if err == nil {
		t.Fatal("writeAll succeeded although a directory could not be created")
	}
	if b, _ := os.ReadFile(good); string(b) != "old" {
		t.Fatalf("an earlier target was replaced: %q", b)
	}
	for _, p := range listTree(t, root) {
		if strings.Contains(filepath.Base(p), ".tmp-") {
			t.Errorf("temp file left behind: %s", p)
		}
	}
}

// fakeSite serves four tarballs with the given bodies and returns the base URL.
func fakeSite(t *testing.T, bodies map[string]string) string {
	t.Helper()
	mux := http.NewServeMux()
	for rel, body := range bodies {
		body := body
		mux.HandleFunc("/"+tarballName(rel), func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) })
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL + "/"
}

func testPins(bodies map[string]string) []pin {
	var ps []pin
	for _, rel := range []string{"0.6", "0.6.1", "0.6.2", "0.6.3"} {
		ps = append(ps, pin{rel, sha256Hex([]byte(bodies[rel]))})
	}
	return ps
}

func TestFetchVerifiesChecksums(t *testing.T) {
	bodies := map[string]string{"0.6": "a", "0.6.1": "b", "0.6.2": "c", "0.6.3": "d"}
	base := fakeSite(t, bodies)
	hc := &http.Client{Timeout: 5 * time.Second}

	dir := filepath.Join(t.TempDir(), "dl")
	if err := fetch(dir, base, testPins(bodies), hc); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if got := listTree(t, dir); len(got) != 4 {
		t.Fatalf("fetched %d files, want 4", len(got))
	}

	bad := testPins(bodies)
	bad[2].SHA256 = strings.Repeat("0", 64)
	dir2 := filepath.Join(t.TempDir(), "dl")
	err := fetch(dir2, base, bad, hc)
	if err == nil || !strings.Contains(err.Error(), "does not match the pinned") {
		t.Fatalf("fetch with a wrong pin: %v", err)
	}
	if _, statErr := os.Stat(dir2); statErr == nil {
		t.Fatalf("a refused fetch created %s: %v", dir2, listTree(t, dir2))
	}
}

func TestFetchRefusesAMissingRelease(t *testing.T) {
	bodies := map[string]string{"0.6": "a", "0.6.1": "b", "0.6.2": "c", "0.6.3": "d"}
	base := fakeSite(t, map[string]string{"0.6": "a", "0.6.1": "b", "0.6.2": "c"}) // 0.6.3 answers 404
	dir := filepath.Join(t.TempDir(), "dl")
	err := fetch(dir, base, testPins(bodies), &http.Client{Timeout: 5 * time.Second})
	if err == nil || !strings.Contains(err.Error(), "HTTP 404") {
		t.Fatalf("fetch: %v", err)
	}
	if _, statErr := os.Stat(dir); statErr == nil {
		t.Fatal("a refused fetch created the directory")
	}
}

func TestPackVerifiesAgainAndPacksFiveEntries(t *testing.T) {
	bodies := map[string]string{"0.6": "a", "0.6.1": "b", "0.6.2": "c", "0.6.3": "d"}
	dir := t.TempDir()
	for rel, body := range bodies {
		if err := os.WriteFile(filepath.Join(dir, tarballName(rel)), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var buf bytes.Buffer
	if err := pack(dir, &buf, testPins(bodies)); err != nil {
		t.Fatalf("pack: %v", err)
	}
	var names []string
	tr := tar.NewReader(&buf)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, h.Name)
		if h.Uid != 0 || h.Gid != 0 || !h.ModTime.IsZero() && h.ModTime.Unix() != 0 {
			t.Errorf("%s carries owner or time metadata: %+v", h.Name, h)
		}
	}
	if strings.Join(names, " ") != "introspect.py RBTools-0.6.tar.gz RBTools-0.6.1.tar.gz RBTools-0.6.2.tar.gz RBTools-0.6.3.tar.gz" {
		t.Fatalf("entries = %v", names)
	}

	// a tarball swapped after -fetch is refused
	if err := os.WriteFile(filepath.Join(dir, tarballName("0.6.1")), []byte("evil"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := pack(dir, io.Discard, testPins(bodies)); err == nil || !strings.Contains(err.Error(), "does not match the pinned") {
		t.Fatalf("pack of a swapped tarball: %v", err)
	}
}

func TestPinnedChecksumsAreComplete(t *testing.T) {
	want := []string{"0.6", "0.6.1", "0.6.2", "0.6.3"}
	if len(pins) != len(want) {
		t.Fatalf("%d pins", len(pins))
	}
	for i, p := range pins {
		if p.Release != want[i] || len(p.SHA256) != 64 {
			t.Errorf("pin %d = %+v", i, p)
		}
	}
	if !strings.HasPrefix(pins[0].SHA256, "473eea80") || !strings.HasPrefix(pins[1].SHA256, "485c5875") ||
		!strings.HasPrefix(pins[2].SHA256, "86ad4e3f") || !strings.HasPrefix(pins[3].SHA256, "5f61ce90") {
		t.Errorf("pinned values drifted from 04-RESEARCH: %+v", pins)
	}
}
