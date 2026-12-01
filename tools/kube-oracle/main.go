// Command kube-oracle turns the real kubectl v1.37.3 into the committed oracle
// files of the kube add-on. It is a host-side developer tool run by
// make gen-kube-oracle; nothing in it is shipped.
//
// Three modes, exactly one per run:
//
//	-fetch DIR       download kubectl v1.37.3 for linux/amd64 and linux/arm64 into
//	                 DIR as kubectl-linux-<arch> and refuse (exit 1, nothing kept)
//	                 unless the published .sha256 file and the binary both match
//	                 the sha256 pinned below
//	-pack DIR -arch A  re-verify kubectl-linux-A in DIR and write one tar on
//	                 stdout holding it as kubectl (0755) plus introspect.sh
//	                 (embedded), the stdin of the container
//	-out ROOT        read the container's section stream on stdin, parse and
//	                 validate all of it, and only then write, under ROOT:
//	                   internal/kubeaddon/testdata/oracle/kubectl-v1.37.3.json
//	                   internal/kubeaddon/optable_gen.go
//
// The container (alpine:3, no network, read-only root, no capabilities, no host
// mount) is the only place the downloaded binary runs; introspect.sh only runs
// kubectl and prints, every parse happens here in Go. Go source is emitted only
// from flag and verb names that matched a strict character set (T-05-16).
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
	"net"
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

//go:embed introspect.sh
var introspectSh []byte

// kubectlVersion is the pinned release (D-31).
const kubectlVersion = "v1.37.3"

const baseURL = "https://dl.k8s.io/release/" + kubectlVersion + "/bin/linux/"

const (
	// maxBinary bounds one kubectl download; the real binaries are about 60 MiB.
	maxBinary = 128 << 20
	// maxSumFile bounds one .sha256 download (64 hex digits and a newline).
	maxSumFile = 1 << 10
	// maxStream bounds the container output; the real stream is well under 64 KiB.
	maxStream = 8 << 20
	// fetchTimeout bounds connecting and the wait for a response's headers.
	fetchTimeout = 16 * time.Second
	// transferTimeout bounds one whole download, body included: about 57 MiB
	// must arrive over links far slower than 30 Mbit/s (C-WR-03).
	transferTimeout = 10 * time.Minute
	// wantRootVerbs is what `kubectl __complete ""` lists on v1.37.3 (05-RESEARCH).
	wantRootVerbs = 45
)

// pin is one architecture and the sha256 of its kubectl binary, copied from the
// .sha256 files published next to the downloads (05-RESEARCH).
type pin struct {
	Arch   string
	SHA256 string
}

var pins = []pin{
	{"amd64", "9a1b55af2795b25dd288dbef62387db9b5530087ab918d28c6ad067f2e3cb07c"},
	{"arm64", "da160b41491cc5c5e575d78bb665810fb900f70fad666d834094b24ec56d304f"},
}

// groupWords are the group verbs whose sub-verbs come from
// `kubectl __complete <group> ""`, in the order introspect.sh prints them.
// apply is a group too, but its sub-verbs only show in `kubectl apply --help`.
var groupWords = []string{"rollout", "config", "auth", "certificate", "set", "top", "plugin", "kuberc", "completion", "create"}

func binaryName(arch string) string { return "kubectl-linux-" + arch }

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// ---- fetch -----------------------------------------------------------------

func get(hc *http.Client, url string, limit int64) ([]byte, error) {
	resp, err := hc.Get(url)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", url, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", url, err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s: HTTP %d", url, resp.StatusCode)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("download %s: larger than %d bytes", url, limit)
	}
	return data, nil
}

var hexDigestRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// fetch downloads every pinned binary from base into dir. The published .sha256
// file must equal the pin and the binary must hash to it. All downloads are held
// in memory and checked before the first byte is written, so a mismatch keeps
// nothing (T-05-14).
func fetch(dir, base string, ps []pin, hc *http.Client) error {
	got := make(map[string][]byte, len(ps))
	for _, p := range ps {
		url := base + p.Arch + "/kubectl"
		sum, err := get(hc, url+".sha256", maxSumFile)
		if err != nil {
			return err
		}
		fields := strings.Fields(string(sum))
		if len(fields) == 0 || !hexDigestRE.MatchString(fields[0]) {
			return fmt.Errorf("kubectl linux/%s: the published sha256 file is not a digest (nothing kept)", p.Arch)
		}
		if fields[0] != p.SHA256 {
			return fmt.Errorf("kubectl linux/%s: the published sha256 %s does not match the pinned %s (nothing kept)", p.Arch, fields[0], p.SHA256)
		}
		data, err := get(hc, url, maxBinary)
		if err != nil {
			return err
		}
		if s := sha256Hex(data); s != p.SHA256 {
			return fmt.Errorf("kubectl linux/%s: sha256 %s does not match the pinned %s (nothing kept)", p.Arch, s, p.SHA256)
		}
		got[p.Arch] = data
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, p := range ps {
		if err := os.WriteFile(filepath.Join(dir, binaryName(p.Arch)), got[p.Arch], 0o644); err != nil {
			return err
		}
	}
	return nil
}

// ---- pack ------------------------------------------------------------------

// pack writes the container input for one architecture: introspect.sh and the
// verified binary as kubectl. The checksum is checked again before anything is
// written, so a file swapped after -fetch never reaches the container. Entries
// carry no owner, no timestamps and no extended headers.
func pack(dir, arch string, w io.Writer, ps []pin) error {
	i := slices.IndexFunc(ps, func(p pin) bool { return p.Arch == arch })
	if i < 0 {
		return fmt.Errorf("no pinned kubectl for linux/%s", arch)
	}
	data, err := os.ReadFile(filepath.Join(dir, binaryName(arch)))
	if err != nil {
		return err
	}
	if s := sha256Hex(data); s != ps[i].SHA256 {
		return fmt.Errorf("%s: sha256 %s does not match the pinned %s", binaryName(arch), s, ps[i].SHA256)
	}
	tw := tar.NewWriter(w)
	for _, f := range []struct {
		name string
		mode int64
		data []byte
	}{
		{"introspect.sh", 0o644, introspectSh},
		{"kubectl", 0o755, data},
	} {
		if err := tw.WriteHeader(&tar.Header{Name: f.name, Mode: f.mode, Size: int64(len(f.data)), Typeflag: tar.TypeReg, Format: tar.FormatUSTAR}); err != nil {
			return err
		}
		if _, err := tw.Write(f.data); err != nil {
			return err
		}
	}
	return tw.Close()
}

// ---- parsing the container stream ------------------------------------------

// flagSpec is one kubectl global flag as `kubectl options` lists it.
type flagSpec struct {
	Long       string `json:"long"`
	Short      string `json:"short"`
	TakesValue bool   `json:"takes_value"`
}

// oracle is the parsed stream and the committed JSON document.
type oracle struct {
	Schema  int                 `json:"schema"`
	Kubectl string              `json:"kubectl"`
	Flags   []flagSpec          `json:"flags"`
	Verbs   []string            `json:"verbs"`
	Groups  map[string][]string `json:"groups"`
	// Raw keeps every captured section but version, whose JSON names the
	// engine's platform and so would differ between an amd64 and an arm64 run.
	// The __complete sections are kept with their word lines sorted.
	Raw map[string]string `json:"raw"`
}

var (
	markerRE = regexp.MustCompile(`^@@MW-SECTION ([a-z0-9-]+)@@$`)
	verbRE   = regexp.MustCompile(`^[a-z][a-z-]{0,31}$`)
	flagRE   = regexp.MustCompile(`^--?[a-z][a-z0-9-]{0,40}$`)
	digitsRE = regexp.MustCompile(`^:[0-9]+$`)
)

const markerPrefix = "@@MW-SECTION"

func sectionNames() []string {
	names := []string{"version", "options", "complete-root"}
	for _, g := range groupWords {
		names = append(names, "complete-"+g)
	}
	return append(names, "help-apply")
}

// splitSections cuts the stream at its marker lines. Every known section must
// appear exactly once; an unknown or malformed marker, or text before the first
// marker, refuses the whole stream.
func splitSections(r io.Reader) (map[string]string, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxStream+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxStream {
		return nil, fmt.Errorf("the container output is larger than %d bytes", maxStream)
	}
	known := map[string]bool{}
	for _, n := range sectionNames() {
		known[n] = true
	}
	lines := strings.Split(string(data), "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	out := map[string]string{}
	var cur string
	var body []string
	flush := func() {
		if cur != "" {
			out[cur] = strings.Join(body, "\n") + "\n"
		}
	}
	for i, l := range lines {
		if strings.HasPrefix(l, markerPrefix) {
			m := markerRE.FindStringSubmatch(l)
			if m == nil {
				return nil, fmt.Errorf("line %d: malformed section marker %q", i+1, l)
			}
			if !known[m[1]] {
				return nil, fmt.Errorf("line %d: unknown section %q", i+1, m[1])
			}
			if _, dup := out[m[1]]; dup || m[1] == cur {
				return nil, fmt.Errorf("section %s appears twice", m[1])
			}
			flush()
			cur, body = m[1], nil
			continue
		}
		if cur == "" {
			if strings.TrimSpace(l) != "" {
				return nil, fmt.Errorf("line %d: text before the first section marker", i+1)
			}
			continue
		}
		body = append(body, l)
	}
	flush()
	for _, n := range sectionNames() {
		if _, ok := out[n]; !ok {
			return nil, fmt.Errorf("section %s is missing", n)
		}
	}
	return out, nil
}

func parseVersion(text string) (string, error) {
	var v struct {
		ClientVersion struct {
			GitVersion string `json:"gitVersion"`
		} `json:"clientVersion"`
	}
	if err := json.Unmarshal([]byte(text), &v); err != nil {
		return "", fmt.Errorf("section version is not JSON: %w", err)
	}
	if v.ClientVersion.GitVersion != kubectlVersion {
		return "", fmt.Errorf("the container kubectl reports %q, want %s", v.ClientVersion.GitVersion, kubectlVersion)
	}
	return v.ClientVersion.GitVersion, nil
}

// parseOptions reads `kubectl options`: each flag line is
// "    -x, --long=DEFAULT:" or "    --long=DEFAULT:", followed by tab-indented
// description lines. A default of false or true marks a boolean flag.
func parseOptions(text string) ([]flagSpec, error) {
	var flags []flagSpec
	seen := map[string]bool{}
	for _, l := range strings.Split(text, "\n") {
		if !strings.HasPrefix(l, "    -") {
			continue
		}
		spec := strings.TrimPrefix(l, "    ")
		eq := strings.Index(spec, "=")
		if eq < 0 || !strings.HasSuffix(spec, ":") || eq > len(spec)-2 {
			return nil, fmt.Errorf("options line %q is not \"--flag=default:\"", l)
		}
		names, def := spec[:eq], spec[eq+1:len(spec)-1]
		parts := strings.Split(names, ", ")
		if len(parts) > 2 {
			return nil, fmt.Errorf("options line %q has more than two spellings", l)
		}
		for _, p := range parts {
			if !flagRE.MatchString(p) {
				return nil, fmt.Errorf("flag %q is outside the allowed set", p)
			}
		}
		f := flagSpec{Long: parts[len(parts)-1], TakesValue: def != "false" && def != "true"}
		if len(parts) == 2 {
			f.Short = parts[0]
		}
		if !strings.HasPrefix(f.Long, "--") || (f.Short != "" && (strings.HasPrefix(f.Short, "--") || len(f.Short) != 2)) {
			return nil, fmt.Errorf("options line %q does not read as [-x, ]--long", l)
		}
		for _, n := range []string{f.Long, f.Short} {
			if n == "" {
				continue
			}
			if seen[n] {
				return nil, fmt.Errorf("flag %s appears twice", n)
			}
			seen[n] = true
		}
		flags = append(flags, f)
	}
	if len(flags) == 0 {
		return nil, errors.New("section options lists no flags")
	}
	sort.Slice(flags, func(i, j int) bool { return flags[i].Long < flags[j].Long })
	return flags, nil
}

// parseComplete reads one `kubectl __complete` answer: "word<TAB>description"
// lines up to the ":<n>" directive line. The words come back sorted.
func parseComplete(name, text string) ([]string, error) {
	var words []string
	directive := false
	for _, l := range strings.Split(text, "\n") {
		if directive {
			if strings.TrimSpace(l) != "" {
				return nil, fmt.Errorf("section %s: text after the completion directive: %q", name, l)
			}
			continue
		}
		if strings.HasPrefix(l, ":") {
			if !digitsRE.MatchString(l) {
				return nil, fmt.Errorf("section %s: bad completion directive %q", name, l)
			}
			directive = true
			continue
		}
		if l == "" {
			continue
		}
		w, _, _ := strings.Cut(l, "\t")
		if !verbRE.MatchString(w) {
			return nil, fmt.Errorf("section %s: verb %q is outside the allowed set", name, w)
		}
		if slices.Contains(words, w) {
			return nil, fmt.Errorf("section %s: verb %s appears twice", name, w)
		}
		words = append(words, w)
	}
	if !directive {
		return nil, fmt.Errorf("section %s has no completion directive line", name)
	}
	if len(words) == 0 {
		return nil, fmt.Errorf("section %s lists no words", name)
	}
	sort.Strings(words)
	return words, nil
}

// parseApplyHelp reads the "Available Commands:" block of `kubectl apply --help`.
func parseApplyHelp(text string) ([]string, error) {
	lines := strings.Split(text, "\n")
	start := slices.Index(lines, "Available Commands:")
	if start < 0 {
		return nil, errors.New("section help-apply has no \"Available Commands:\" block")
	}
	var words []string
	for _, l := range lines[start+1:] {
		if strings.TrimSpace(l) == "" {
			break
		}
		if !strings.HasPrefix(l, "  ") {
			return nil, fmt.Errorf("section help-apply: unexpected line %q in Available Commands", l)
		}
		w := strings.Fields(l)[0]
		if !verbRE.MatchString(w) {
			return nil, fmt.Errorf("section help-apply: verb %q is outside the allowed set", w)
		}
		if slices.Contains(words, w) {
			return nil, fmt.Errorf("section help-apply: verb %s appears twice", w)
		}
		words = append(words, w)
	}
	sort.Strings(words)
	for _, want := range []string{"edit-last-applied", "set-last-applied", "view-last-applied"} {
		if !slices.Contains(words, want) {
			return nil, fmt.Errorf("section help-apply: apply sub-verbs %v lack %s", words, want)
		}
	}
	return words, nil
}

// mustFlags are the global flags the scanner relies on (KUBE-05); the pinned
// kubectl must report them with exactly this arity and short form.
var mustFlags = []flagSpec{
	{Long: "--cluster", TakesValue: true},
	{Long: "--context", TakesValue: true},
	{Long: "--disable-compression"},
	{Long: "--insecure-skip-tls-verify"},
	{Long: "--kubeconfig", TakesValue: true},
	{Long: "--kuberc", TakesValue: true},
	{Long: "--match-server-version"},
	{Long: "--namespace", Short: "-n", TakesValue: true},
	{Long: "--server", Short: "-s", TakesValue: true},
	{Long: "--v", Short: "-v", TakesValue: true},
	{Long: "--warnings-as-errors"},
}

// parse reads and validates the whole stream. It refuses (with the first problem
// found) rather than repairing anything.
func parse(r io.Reader) (*oracle, error) {
	secs, err := splitSections(r)
	if err != nil {
		return nil, err
	}
	o := &oracle{Schema: 1, Groups: map[string][]string{}, Raw: map[string]string{}}
	if o.Kubectl, err = parseVersion(secs["version"]); err != nil {
		return nil, err
	}
	if o.Flags, err = parseOptions(secs["options"]); err != nil {
		return nil, err
	}
	if o.Verbs, err = parseComplete("complete-root", secs["complete-root"]); err != nil {
		return nil, err
	}
	if len(o.Verbs) != wantRootVerbs {
		return nil, fmt.Errorf("section complete-root lists %d root verbs, want %d", len(o.Verbs), wantRootVerbs)
	}
	for _, g := range groupWords {
		if !slices.Contains(o.Verbs, g) {
			return nil, fmt.Errorf("group %s is not a root verb", g)
		}
		if o.Groups[g], err = parseComplete("complete-"+g, secs["complete-"+g]); err != nil {
			return nil, err
		}
	}
	if !slices.Contains(o.Verbs, "apply") {
		return nil, errors.New("group apply is not a root verb")
	}
	if o.Groups["apply"], err = parseApplyHelp(secs["help-apply"]); err != nil {
		return nil, err
	}
	for _, want := range mustFlags {
		i := slices.IndexFunc(o.Flags, func(f flagSpec) bool { return f.Long == want.Long })
		if i < 0 {
			return nil, fmt.Errorf("flag %s is missing from kubectl options", want.Long)
		}
		if o.Flags[i] != want {
			return nil, fmt.Errorf("flag %s reads as %+v, want %+v", want.Long, o.Flags[i], want)
		}
	}
	for n, text := range secs {
		switch {
		case n == "version":
		case strings.HasPrefix(n, "complete-"):
			o.Raw[n] = canonicalComplete(text)
		default:
			o.Raw[n] = text
		}
	}
	return o, nil
}

// canonicalComplete sorts the word lines of a validated __complete answer and
// keeps its directive line last. kubectl prints some answers (the ValidArgs of
// `completion`) in Go map order, so the raw capture alone is not reproducible.
func canonicalComplete(text string) string {
	var words []string
	var directive string
	for _, l := range strings.Split(text, "\n") {
		switch {
		case l == "":
		case strings.HasPrefix(l, ":"):
			directive = l
		default:
			words = append(words, l)
		}
	}
	sort.Strings(words)
	return strings.Join(append(words, directive), "\n") + "\n"
}

// ---- rendering -------------------------------------------------------------

func renderJSON(o *oracle) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(o); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func quoteList(s []string) string {
	q := make([]string, len(s))
	for i, x := range s {
		q[i] = strconv.Quote(x)
	}
	return strings.Join(q, ", ")
}

// renderGo emits optable_gen.go from the validated oracle.
func renderGo(o *oracle) ([]byte, error) {
	var b bytes.Buffer
	b.WriteString("// Code generated by tools/kube-oracle; DO NOT EDIT.\n")
	b.WriteString("// Source: kubectl " + o.Kubectl + " (make gen-kube-oracle).\n\n")
	b.WriteString("package kubeaddon\n\n")
	b.WriteString("// kubectlOracleVersion is the kubectl release the tables below come from.\n")
	b.WriteString("const kubectlOracleVersion = " + strconv.Quote(o.Kubectl) + "\n\n")
	b.WriteString("// flagSpec is one kubectl global flag as `kubectl options` lists it.\n")
	b.WriteString("type flagSpec struct {\n")
	b.WriteString("\t// Long is the --name spelling, Short the -x one (empty when there is none).\n")
	b.WriteString("\tLong, Short string\n")
	b.WriteString("\t// TakesValue is false only for booleans, which never take the next token.\n")
	b.WriteString("\tTakesValue bool\n}\n\n")
	b.WriteString("// kubectlGlobalFlags are the global flags, sorted by Long.\n")
	b.WriteString("var kubectlGlobalFlags = []flagSpec{\n")
	for _, f := range o.Flags {
		fields := []string{"Long: " + strconv.Quote(f.Long)}
		if f.Short != "" {
			fields = append(fields, "Short: "+strconv.Quote(f.Short))
		}
		if f.TakesValue {
			fields = append(fields, "TakesValue: true")
		}
		b.WriteString("\t{" + strings.Join(fields, ", ") + "},\n")
	}
	b.WriteString("}\n\n")
	b.WriteString("// kubectlVerbs are the top-level verbs (`kubectl __complete \"\"`), sorted.\n")
	b.WriteString("var kubectlVerbs = []string{\n")
	for _, v := range o.Verbs {
		b.WriteString("\t" + strconv.Quote(v) + ",\n")
	}
	b.WriteString("}\n\n")
	b.WriteString("// kubectlGroups maps each group verb to its sub-verbs, sorted\n")
	b.WriteString("// (`kubectl __complete <group> \"\"`; apply from `kubectl apply --help`).\n")
	b.WriteString("var kubectlGroups = map[string][]string{\n")
	keys := make([]string, 0, len(o.Groups))
	for k := range o.Groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		b.WriteString("\t" + strconv.Quote(k) + ": {" + quoteList(o.Groups[k]) + "},\n")
	}
	b.WriteString("}\n")
	out, err := format.Source(b.Bytes())
	if err != nil {
		return nil, fmt.Errorf("generated Go does not parse: %w", err)
	}
	return out, nil
}

// render renders every output file, keyed by path relative to the repository
// root. Nothing touches the disk here.
func render(o *oracle) (map[string][]byte, error) {
	j, err := renderJSON(o)
	if err != nil {
		return nil, err
	}
	g, err := renderGo(o)
	if err != nil {
		return nil, err
	}
	return map[string][]byte{
		"internal/kubeaddon/testdata/oracle/kubectl-" + kubectlVersion + ".json": j,
		"internal/kubeaddon/optable_gen.go":                                      g,
	}, nil
}

// ---- writing ---------------------------------------------------------------

// writeAll stores every file under root. Each one is written to a temp file next
// to its target first; the renames start only after all are on disk, so an error
// while writing leaves every target as it was.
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
	o, err := parse(in)
	if err != nil {
		return err
	}
	files, err := render(o)
	if err != nil {
		return err
	}
	return writeAll(root, files)
}

func main() {
	fetchDir := flag.String("fetch", "", "download the pinned kubectl binaries into `DIR`")
	packDir := flag.String("pack", "", "write the container input tar for the kubectl in `DIR` to stdout")
	arch := flag.String("arch", "", "with -pack: the engine architecture `A` (amd64 or arm64)")
	outRoot := flag.String("out", "", "read the container stream on stdin and write the oracle files under `ROOT`")
	flag.Parse()
	modes := 0
	for _, s := range []string{*fetchDir, *packDir, *outRoot} {
		if s != "" {
			modes++
		}
	}
	if modes != 1 || flag.NArg() != 0 || (*packDir != "") != (*arch != "") {
		fmt.Fprintln(os.Stderr, "kube-oracle: give exactly one of -fetch DIR, -pack DIR -arch A, -out ROOT")
		os.Exit(2)
	}
	var err error
	switch {
	case *fetchDir != "":
		err = fetch(*fetchDir, baseURL, pins, newFetchClient(fetchTimeout, transferTimeout))
	case *packDir != "":
		err = pack(*packDir, *arch, os.Stdout, pins)
	default:
		err = runOut(os.Stdin, *outRoot)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "kube-oracle:", err)
		os.Exit(1)
	}
}

// newFetchClient is the download client (C-WR-03). header bounds connecting,
// the TLS handshake and the wait for the response headers, so a server that
// does not answer fails fast; total bounds the whole exchange including the
// body, generous enough for a 57 MiB binary over a slow VPN or proxy. The
// maxBinary cap and the sha256 pins bound what is accepted. Proxies come from
// the environment, as with the default client.
func newFetchClient(header, total time.Duration) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{Timeout: header, KeepAlive: 30 * time.Second}).DialContext
	tr.TLSHandshakeTimeout = header
	tr.ResponseHeaderTimeout = header
	return &http.Client{Transport: tr, Timeout: total}
}
