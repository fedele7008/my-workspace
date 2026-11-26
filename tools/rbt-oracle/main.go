// Command rbt-oracle turns the real RBTools 0.6 releases into the committed
// oracle files of the rbt add-on. It is a host-side developer tool run by
// make gen-rbt-oracle; nothing in it is shipped.
//
// Three modes, exactly one per run:
//
//	-fetch DIR  download RBTools 0.6, 0.6.1, 0.6.2 and 0.6.3 into DIR and refuse
//	            (exit 1, nothing kept) unless every tarball matches the sha256
//	            pinned below (the published .sha256sum values)
//	-pack DIR   re-verify the tarballs in DIR and write one tar on stdout holding
//	            them plus introspect.py (embedded), the stdin of the container
//	-out ROOT   read the container's one JSON document on stdin, validate it, and
//	            only then write, under ROOT:
//	              internal/rbtaddon/testdata/oracle/optable.json
//	              internal/rbtaddon/testdata/oracle/argparse-corpus.json
//	              internal/rbtaddon/optable_gen.go
//	              test/fixtures/rbt-help.txt
//
// The container (python:2.7-slim, no network, no host mount) is the only place
// third-party Python source runs; this tool only handles bytes and JSON. Go source
// is emitted only from fields that matched a strict character set (T-04-05).
package main

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/format"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

//go:embed introspect.py
var introspectPy []byte

const baseURL = "https://downloads.reviewboard.org/releases/RBTools/0.6/"

// maxTarball bounds one download; the real tarballs are well under 1 MiB.
const maxTarball = 16 << 20

// pin is one release and the sha256 of its tarball, copied from the .sha256sum
// files published next to the downloads (04-RESEARCH "Version verification").
type pin struct {
	Release string
	SHA256  string
}

var pins = []pin{
	{"0.6", "473eea80aee8b2d68411e4ab7785eafbe9c7372307f5d5391e35583193857df8"},
	{"0.6.1", "485c5875f704d39418375802d3def52aa124eca3fce411bf76004cb010687735"},
	{"0.6.2", "86ad4e3fc92abe39d7a3178a34cbc60992c7dac02d621feb574bda18fa1710fd"},
	{"0.6.3", "5f61ce90f73d086f6a6242c0ed30c55a20a18f4174e39124517cfe32a74a556f"},
}

func tarballName(release string) string { return "RBTools-" + release + ".tar.gz" }

// ---- fetch -----------------------------------------------------------------

// fetch downloads every pinned tarball from base into dir. All downloads are held
// in memory and checked before the first byte is written, so a mismatch keeps
// nothing.
func fetch(dir, base string, ps []pin, hc *http.Client) error {
	got := make(map[string][]byte, len(ps))
	for _, p := range ps {
		url := base + tarballName(p.Release)
		resp, err := hc.Get(url)
		if err != nil {
			return fmt.Errorf("download %s: %w", url, err)
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxTarball+1))
		resp.Body.Close()
		if err != nil {
			return fmt.Errorf("download %s: %w", url, err)
		}
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("download %s: HTTP %d", url, resp.StatusCode)
		}
		if len(data) > maxTarball {
			return fmt.Errorf("download %s: larger than %d bytes", url, maxTarball)
		}
		if sum := sha256Hex(data); sum != p.SHA256 {
			return fmt.Errorf("%s: sha256 %s does not match the pinned %s (nothing kept)", tarballName(p.Release), sum, p.SHA256)
		}
		got[p.Release] = data
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, p := range ps {
		if err := os.WriteFile(filepath.Join(dir, tarballName(p.Release)), got[p.Release], 0o644); err != nil {
			return err
		}
	}
	return nil
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// ---- pack ------------------------------------------------------------------

// pack writes the container input: introspect.py and the verified tarballs. The
// checksums are checked again here, so a file swapped after -fetch never reaches
// the container. Entries carry no owner, no timestamps and no extended headers.
func pack(dir string, w io.Writer, ps []pin) error {
	type entry struct {
		name string
		data []byte
	}
	files := make([]entry, 0, len(ps)+1)
	files = append(files, entry{"introspect.py", introspectPy})
	for _, p := range ps {
		data, err := os.ReadFile(filepath.Join(dir, tarballName(p.Release)))
		if err != nil {
			return err
		}
		if sum := sha256Hex(data); sum != p.SHA256 {
			return fmt.Errorf("%s: sha256 %s does not match the pinned %s", tarballName(p.Release), sum, p.SHA256)
		}
		files = append(files, entry{tarballName(p.Release), data})
	}
	tw := tar.NewWriter(w)
	for _, f := range files {
		if err := tw.WriteHeader(&tar.Header{Name: f.name, Mode: 0o644, Size: int64(len(f.data)), Typeflag: tar.TypeReg, Format: tar.FormatUSTAR}); err != nil {
			return err
		}
		if _, err := tw.Write(f.data); err != nil {
			return err
		}
	}
	return tw.Close()
}

// ---- container document ----------------------------------------------------

type rawOption struct {
	Strings []string `json:"strings"`
	Dest    string   `json:"dest"`
	Takes   string   `json:"takes"`
	Choices []string `json:"choices"`
}

type rawCase struct {
	Verb       string   `json:"verb"`
	Args       []string `json:"args"`
	Dests      []string `json:"dests"`
	Rest       []string `json:"rest"`
	Error      string   `json:"error"`
	ErrorIndex int      `json:"error_index"`
	// Values maps a dest to the string argparse kept for it (the last one when
	// the option was repeated); dests that hold no string are absent.
	Values map[string]string `json:"values"`
}

type rawRelease struct {
	Release string                 `json:"release"`
	Verbs   []string               `json:"verbs"`
	Options map[string][]rawOption `json:"options"`
	Help    string                 `json:"help"`
	Version string                 `json:"version"`
	Corpus  []rawCase              `json:"corpus"`
}

type rawDoc struct {
	Releases  []string              `json:"releases"`
	ByRelease map[string]rawRelease `json:"by_release"`
}

const minCorpus = 300

var (
	optionRE  = regexp.MustCompile(`^(--[a-z0-9][a-z0-9-]*|-[A-Za-z0-9])$`)
	destRE    = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	verbRE    = regexp.MustCompile(`^[a-z][a-z-]*$`)
	choiceRE  = regexp.MustCompile(`^[a-z]+$`)
	releaseRE = regexp.MustCompile(`^0\.6(\.[0-9])?$`)

	errorClasses = map[string]bool{
		"": true, "ambiguous": true, "unrecognized": true, "expected-argument": true,
		"invalid-choice": true, "ignored-explicit": true,
	}
	takesKinds = map[string]bool{"none": true, "value": true, "optional": true}
)

func parseDoc(r io.Reader) (*rawDoc, error) {
	var d rawDoc
	dec := json.NewDecoder(io.LimitReader(r, 64<<20))
	if err := dec.Decode(&d); err != nil {
		return nil, fmt.Errorf("container output is not valid JSON: %w", err)
	}
	return &d, nil
}

// validate checks the whole document. It refuses (with the first problem found)
// rather than repairing anything.
func validate(d *rawDoc, ps []pin) error {
	if len(d.Releases) != len(ps) {
		return fmt.Errorf("expected %d releases, document lists %d", len(ps), len(d.Releases))
	}
	var wantVerbs []string
	for i, p := range ps {
		if d.Releases[i] != p.Release {
			return fmt.Errorf("release %d is %q, want %q", i, d.Releases[i], p.Release)
		}
		rel, ok := d.ByRelease[p.Release]
		if !ok {
			return fmt.Errorf("release %s is missing", p.Release)
		}
		if !releaseRE.MatchString(p.Release) || rel.Release != p.Release {
			return fmt.Errorf("release %s: bad release field %q", p.Release, rel.Release)
		}
		if len(rel.Verbs) != 10 {
			return fmt.Errorf("release %s lists %d verbs, want 10", p.Release, len(rel.Verbs))
		}
		verbs := append([]string(nil), rel.Verbs...)
		sort.Strings(verbs)
		if wantVerbs == nil {
			wantVerbs = verbs
		} else if strings.Join(verbs, " ") != strings.Join(wantVerbs, " ") {
			return fmt.Errorf("release %s lists verbs %v, release %s listed %v", p.Release, verbs, ps[0].Release, wantVerbs)
		}
		for _, v := range verbs {
			if !verbRE.MatchString(v) {
				return fmt.Errorf("release %s: bad verb %q", p.Release, v)
			}
			opts := rel.Options[v]
			if len(opts) == 0 {
				return fmt.Errorf("release %s: verb %s has no options", p.Release, v)
			}
			for _, o := range opts {
				if err := validateOption(o); err != nil {
					return fmt.Errorf("release %s verb %s: %w", p.Release, v, err)
				}
			}
		}
	}
	last := d.ByRelease[ps[len(ps)-1].Release]
	if strings.TrimSpace(last.Help) == "" {
		return errors.New("the rbt help text is empty")
	}
	if !strings.Contains(last.Version, ps[len(ps)-1].Release) {
		return fmt.Errorf("the --version text %q does not name release %s", last.Version, ps[len(ps)-1].Release)
	}
	if len(last.Corpus) < minCorpus {
		return fmt.Errorf("the corpus has %d cases, want at least %d", len(last.Corpus), minCorpus)
	}
	for i, c := range last.Corpus {
		if err := validateCase(c, last); err != nil {
			return fmt.Errorf("corpus case %d: %w", i, err)
		}
	}
	return nil
}

func validateOption(o rawOption) error {
	if len(o.Strings) == 0 {
		return errors.New("an option has no spelling")
	}
	for _, s := range o.Strings {
		if !optionRE.MatchString(s) {
			return fmt.Errorf("option spelling %q is outside the allowed set", s)
		}
	}
	if !destRE.MatchString(o.Dest) {
		return fmt.Errorf("dest %q is outside the allowed set", o.Dest)
	}
	if !takesKinds[o.Takes] {
		return fmt.Errorf("option %v: takes %q is not none, value or optional", o.Strings, o.Takes)
	}
	for _, c := range o.Choices {
		if !choiceRE.MatchString(c) {
			return fmt.Errorf("option %v: choice %q is outside the allowed set", o.Strings, c)
		}
	}
	return nil
}

func validateCase(c rawCase, rel rawRelease) error {
	if _, ok := rel.Options[c.Verb]; !ok {
		return fmt.Errorf("unknown verb %q", c.Verb)
	}
	if !errorClasses[c.Error] {
		return fmt.Errorf("unknown error class %q", c.Error)
	}
	if c.ErrorIndex < -1 || c.ErrorIndex >= len(c.Args) {
		return fmt.Errorf("error_index %d is out of range for %d tokens", c.ErrorIndex, len(c.Args))
	}
	if (c.Error == "ambiguous" || c.Error == "unrecognized") && c.ErrorIndex < 0 {
		return fmt.Errorf("%s case has no error_index", c.Error)
	}
	valid := map[string]bool{}
	for _, o := range rel.Options[c.Verb] {
		valid[o.Dest] = true
	}
	for _, d := range c.Dests {
		if !valid[d] {
			return fmt.Errorf("dest %q is not an option of %s", d, c.Verb)
		}
	}
	for d := range c.Values {
		if !slices.Contains(c.Dests, d) {
			return fmt.Errorf("values has dest %q that argparse did not assign", d)
		}
	}
	return nil
}

// ---- rendering -------------------------------------------------------------

type tableOption struct {
	Longs   []string `json:"longs"`
	Shorts  []string `json:"shorts"`
	Dest    string   `json:"dest"`
	Takes   string   `json:"takes"`
	Choices []string `json:"choices,omitempty"`
	Since   string   `json:"since"`
}

type tableVerb struct {
	Name    string        `json:"name"`
	Options []tableOption `json:"options"`
}

type table struct {
	Schema   int         `json:"schema"`
	Releases []string    `json:"releases"`
	Verbs    []tableVerb `json:"verbs"`
}

type corpusCase struct {
	Verb       string   `json:"verb"`
	Args       []string `json:"args"`
	Dests      []string `json:"dests"`
	Rest       []string `json:"rest"`
	Error      string   `json:"error"`
	ErrorIndex int      `json:"error_index"`
	// Values is left out when empty, so a case without a string option reads as before.
	Values map[string]string `json:"values,omitempty"`
}

// buildTable merges the four releases: the options are those of the last release,
// each marked with the first release that has them, and a spelling that changes
// dest, arity or choices between releases is an error.
func buildTable(d *rawDoc, ps []pin) (*table, error) {
	last := d.ByRelease[ps[len(ps)-1].Release]
	t := &table{Schema: 1, Releases: d.Releases}
	verbs := append([]string(nil), last.Verbs...)
	sort.Strings(verbs)
	for _, v := range verbs {
		since := map[string]string{}
		for _, p := range ps {
			for _, o := range d.ByRelease[p.Release].Options[v] {
				key := strings.Join(o.Strings, "/")
				if _, ok := since[key]; !ok {
					since[key] = p.Release
				}
			}
		}
		tv := tableVerb{Name: v}
		keys := map[string]rawOption{}
		for _, o := range last.Options[v] {
			keys[strings.Join(o.Strings, "/")] = o
		}
		for _, p := range ps[:len(ps)-1] {
			for _, o := range d.ByRelease[p.Release].Options[v] {
				l, ok := keys[strings.Join(o.Strings, "/")]
				if !ok {
					return nil, fmt.Errorf("verb %s: option %v of release %s is gone in %s", v, o.Strings, p.Release, ps[len(ps)-1].Release)
				}
				if l.Dest != o.Dest || l.Takes != o.Takes || strings.Join(l.Choices, ",") != strings.Join(o.Choices, ",") {
					return nil, fmt.Errorf("verb %s: option %v changed between %s and %s", v, o.Strings, p.Release, ps[len(ps)-1].Release)
				}
			}
		}
		for _, o := range last.Options[v] {
			to := tableOption{Dest: o.Dest, Takes: o.Takes, Choices: o.Choices, Since: since[strings.Join(o.Strings, "/")]}
			for _, s := range o.Strings {
				if strings.HasPrefix(s, "--") {
					to.Longs = append(to.Longs, s)
				} else {
					to.Shorts = append(to.Shorts, s)
				}
			}
			if to.Longs == nil {
				to.Longs = []string{}
			}
			if to.Shorts == nil {
				to.Shorts = []string{}
			}
			tv.Options = append(tv.Options, to)
		}
		sort.SliceStable(tv.Options, func(i, j int) bool { return firstSpelling(tv.Options[i]) < firstSpelling(tv.Options[j]) })
		t.Verbs = append(t.Verbs, tv)
	}
	return t, nil
}

func firstSpelling(o tableOption) string {
	if len(o.Longs) > 0 {
		return o.Longs[0]
	}
	return o.Shorts[0]
}

func emptyIfNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func renderJSON(v interface{}) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// renderCorpus writes one case per line so a regenerated corpus diffs readably.
func renderCorpus(release string, cases []rawCase) ([]byte, error) {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "{\n  \"schema\": 1,\n  \"release\": %q,\n  \"cases\": [\n", release)
	for i, c := range cases {
		cc := corpusCase{Verb: c.Verb, Args: emptyIfNil(c.Args), Dests: emptyIfNil(c.Dests), Rest: emptyIfNil(c.Rest), Error: c.Error, ErrorIndex: c.ErrorIndex, Values: c.Values}
		var line bytes.Buffer
		enc := json.NewEncoder(&line)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(cc); err != nil {
			return nil, err
		}
		buf.WriteString("    ")
		buf.Write(bytes.TrimRight(line.Bytes(), "\n"))
		if i < len(cases)-1 {
			buf.WriteString(",")
		}
		buf.WriteString("\n")
	}
	buf.WriteString("  ]\n}\n")
	return buf.Bytes(), nil
}

var takesConst = map[string]string{"none": "takesNone", "value": "takesValue", "optional": "takesOptional"}

func strSlice(s []string) string {
	if len(s) == 0 {
		return "nil"
	}
	q := make([]string, len(s))
	for i, x := range s {
		q[i] = strconv.Quote(x)
	}
	return "[]string{" + strings.Join(q, ", ") + "}"
}

// renderGo emits optable_gen.go from the validated table.
func renderGo(t *table) ([]byte, error) {
	var b bytes.Buffer
	b.WriteString("// Code generated by tools/rbt-oracle; DO NOT EDIT.\n")
	b.WriteString("// Source: RBTools " + strings.Join(t.Releases, ", ") + " (make gen-rbt-oracle).\n\n")
	b.WriteString("package rbtaddon\n\n")
	b.WriteString("// valueKind says whether an rbt option takes a value.\n")
	b.WriteString("type valueKind int\n\nconst (\n")
	b.WriteString("\t// takesNone is a flag.\n\ttakesNone valueKind = iota\n")
	b.WriteString("\t// takesValue needs a value (attached or the next token).\n\ttakesValue\n")
	b.WriteString("\t// takesOptional may take a value (the next token only when it fits).\n\ttakesOptional\n)\n\n")
	b.WriteString("// optSpec is one option of one rbt verb, as argparse in RBTools 0.6 defines it.\n")
	b.WriteString("type optSpec struct {\n")
	b.WriteString("\tLongs, Shorts []string\n\tDest          string\n\tTakes         valueKind\n")
	b.WriteString("\t// Since is the first RBTools 0.6.x release that has the option.\n\tSince string\n")
	b.WriteString("\t// Choices constrains the value when not empty.\n\tChoices []string\n}\n\n")
	b.WriteString("// rbtVerbs are the verbs of rbt 0.6, sorted.\nvar rbtVerbs = []string{")
	for i, v := range t.Verbs {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(strconv.Quote(v.Name))
	}
	b.WriteString("}\n\n")
	b.WriteString("// verbOptions lists every option of each verb.\nvar verbOptions = map[string][]optSpec{\n")
	for _, v := range t.Verbs {
		b.WriteString("\t" + strconv.Quote(v.Name) + ": {\n")
		for _, o := range v.Options {
			fields := []string{"Longs: " + strSlice(o.Longs)}
			if len(o.Shorts) > 0 {
				fields = append(fields, "Shorts: "+strSlice(o.Shorts))
			}
			fields = append(fields, "Dest: "+strconv.Quote(o.Dest), "Takes: "+takesConst[o.Takes], "Since: "+strconv.Quote(o.Since))
			if len(o.Choices) > 0 {
				fields = append(fields, "Choices: "+strSlice(o.Choices))
			}
			b.WriteString("\t\t{" + strings.Join(fields, ", ") + "},\n")
		}
		b.WriteString("\t},\n")
	}
	b.WriteString("}\n")
	out, err := format.Source(b.Bytes())
	if err != nil {
		return nil, fmt.Errorf("generated Go does not parse: %w", err)
	}
	return out, nil
}

// render validates and renders every output file, keyed by path relative to the
// repository root. Nothing touches the disk here.
func render(d *rawDoc, ps []pin) (map[string][]byte, error) {
	if err := validate(d, ps); err != nil {
		return nil, err
	}
	t, err := buildTable(d, ps)
	if err != nil {
		return nil, err
	}
	last := d.ByRelease[ps[len(ps)-1].Release]
	tj, err := renderJSON(t)
	if err != nil {
		return nil, err
	}
	cj, err := renderCorpus(last.Release, last.Corpus)
	if err != nil {
		return nil, err
	}
	gs, err := renderGo(t)
	if err != nil {
		return nil, err
	}
	return map[string][]byte{
		"internal/rbtaddon/testdata/oracle/optable.json":         tj,
		"internal/rbtaddon/testdata/oracle/argparse-corpus.json": cj,
		"internal/rbtaddon/optable_gen.go":                       gs,
		"test/fixtures/rbt-help.txt":                             []byte(last.Help),
	}, nil
}

// ---- writing ---------------------------------------------------------------

// writeAll stores every file under root. Each one is written to a temp file next
// to its target first; the renames start only after all four are on disk, so an
// error while writing leaves every target as it was.
func writeAll(root string, files map[string][]byte) error {
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	temps := make(map[string]string, len(names))
	cleanup := func() {
		for _, t := range temps {
			os.Remove(t)
		}
	}
	for _, n := range names {
		dst := filepath.Join(root, filepath.FromSlash(n))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			cleanup()
			return err
		}
		tmp, err := os.CreateTemp(filepath.Dir(dst), "."+filepath.Base(dst)+".tmp-")
		if err != nil {
			cleanup()
			return err
		}
		temps[n] = tmp.Name()
		_, werr := tmp.Write(files[n])
		cerr := tmp.Close()
		if werr != nil || cerr != nil {
			cleanup()
			return errors.Join(werr, cerr)
		}
		if err := os.Chmod(tmp.Name(), 0o644); err != nil {
			cleanup()
			return err
		}
	}
	for _, n := range names {
		if err := os.Rename(temps[n], filepath.Join(root, filepath.FromSlash(n))); err != nil {
			cleanup()
			return err
		}
		delete(temps, n)
	}
	return nil
}

func runOut(in io.Reader, root string) error {
	d, err := parseDoc(in)
	if err != nil {
		return err
	}
	files, err := render(d, pins)
	if err != nil {
		return err
	}
	return writeAll(root, files)
}

func main() {
	fetchDir := flag.String("fetch", "", "download the pinned RBTools tarballs into `DIR`")
	packDir := flag.String("pack", "", "write the container input tar for the tarballs in `DIR` to stdout")
	outRoot := flag.String("out", "", "read the container JSON on stdin and write the oracle files under `ROOT`")
	flag.Parse()
	modes := 0
	for _, s := range []string{*fetchDir, *packDir, *outRoot} {
		if s != "" {
			modes++
		}
	}
	if modes != 1 || flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "rbt-oracle: give exactly one of -fetch DIR, -pack DIR, -out ROOT")
		os.Exit(2)
	}
	var err error
	switch {
	case *fetchDir != "":
		err = fetch(*fetchDir, baseURL, pins, &http.Client{Timeout: 30 * time.Second})
	case *packDir != "":
		err = pack(*packDir, os.Stdout, pins)
	default:
		err = runOut(os.Stdin, *outRoot)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "rbt-oracle:", err)
		os.Exit(1)
	}
}
