package portable

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"sort"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"my-workspace/internal/bundle"
	"my-workspace/internal/fsutil"
	"my-workspace/internal/matcher"
	"my-workspace/internal/secrets"
	"my-workspace/pkg/protocol"
)

// InspectOptions are the inputs of Inspect.
type InspectOptions struct {
	// Path is the bundle file; Password opens it (never empty here).
	Path, Password string
	// ShowSecrets prints credentials in plain text; without it every displayed
	// string passes through secrets.Mask first.
	ShowSecrets bool
	// Extract, when set, is a directory the decrypted files are written to. It
	// must not exist or be empty.
	Extract string
	// Stdout receives the report; Stderr the notices.
	Stdout, Stderr io.Writer
}

// Inspect opens a bundle and shows what is inside (D-09): who made it and when,
// the add-ons and their summaries, whether every file matches its checksum, the
// secrets it carries, the config text and each add-on's table. Credentials are
// masked unless ShowSecrets is set. It changes nothing on this machine; only
// Extract writes, and only beneath that directory (created 0700, files 0600,
// confined by os.Root).
//
// A wrong password, a damaged or newer file is an ExitError{1} with nothing on
// stdout. A checksum mismatch is printed in the report and then returned as an
// ExitError{1}; the files are not extracted in that case.
func Inspect(o InspectOptions) error {
	stdout, stderr := o.Stdout, o.Stderr
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}

	f, err := fsutil.OpenResolved(o.Path)
	if err != nil {
		return fail(exitFailure, "read %s: %s", matcher.Sanitize(o.Path), matcher.Sanitize(unwrapPathError(err)))
	}
	defer f.Close()

	// Trees are streamed to disk while the bundle is read, never buffered; with
	// --extract they land beneath the extract folder (created on the first tree).
	var tx *treeExtractor
	defer func() { tx.close() }()
	var onTree func(bundle.TreeEntry, io.Reader) error
	if o.Extract != "" {
		tx = &treeExtractor{dir: o.Extract}
		onTree = tx.write
	}
	c, err := bundle.ReadStream(f, o.Password, onTree)
	if err != nil {
		tx.discard()
		var xe *ExitError
		if errors.As(err, &xe) {
			return err
		}
		return fail(exitFailure, "%s", matcher.Sanitize(err.Error()))
	}
	if o.Extract != "" && !tx.started() {
		if err := checkExtractDir(o.Extract); err != nil {
			return err
		}
	}
	if o.ShowSecrets {
		fmt.Fprintln(stderr, "inspect: showing secrets in plain text")
	}

	// show is how every displayed string is made safe: masked unless asked,
	// then stripped of terminal controls. Multi-line text goes line by line.
	show := func(s string) string {
		if !o.ShowSecrets {
			s = secrets.Mask(s)
		}
		return matcher.Sanitize(s)
	}
	showText := func(s string) string {
		if !o.ShowSecrets {
			s = secrets.Mask(s)
		}
		lines := strings.Split(s, "\n")
		for i, l := range lines {
			lines[i] = matcher.Sanitize(l)
		}
		return strings.Join(lines, "\n")
	}

	m := c.Manifest
	out := &strings.Builder{}
	put := func(format string, args ...any) { fmt.Fprintf(out, format+"\n", args...) }

	put("bundle:    %s", show(o.Path))
	put("created:   %s by %s@%s (home %s)", m.Created.UTC().Format(time.RFC3339), show(m.Source.User), show(m.Source.Host), show(m.Source.Home))
	put("tool:      my-workspace %s (protocol %d), format %d", show(m.ToolVersion), m.Protocol, m.Format)

	addons := append([]bundle.Addon(nil), m.Addons...)
	sort.Slice(addons, func(i, j int) bool { return addons[i].Name < addons[j].Name })
	if len(addons) == 0 {
		put("add-ons:   none")
	}
	for i, a := range addons {
		label := "add-ons:   "
		if i > 0 {
			label = strings.Repeat(" ", len(label))
		}
		put("%s%s %s (%s)", label, show(a.Name), show(a.Version), show(a.Summary))
	}

	switch {
	case len(m.Trees) > 0:
		for i, t := range m.Trees {
			label := "trees:     "
			if i > 0 {
				label = strings.Repeat(" ", len(label))
			}
			put("%s%s (%d files, %s) from %s", label, show(t.ID), t.Files, humanSize(t.Bytes), show(t.Addon))
		}
	case m.Format >= bundle.FormatTrees:
		put("trees:     none")
	}

	if len(c.Bad) == 0 {
		put("checksums: OK (%d files)", len(m.Files))
	} else {
		bad := make([]string, len(c.Bad))
		for i, b := range c.Bad {
			bad[i] = show(b)
		}
		put("checksums: FAILED %s", strings.Join(bad, ", "))
	}

	if n := len(m.Secrets.Items); n == 0 && len(m.Secrets.Kinds) == 0 {
		put("secrets:   none")
	} else {
		put("secrets:   %s (%s)", show(kindsLine(m.Secrets)), show(subjectsLine(m.Secrets.Items)))
		// The files of packed trees that look like secrets, one line each: kind and
		// place only, never a value (D-19). The text goes through the same masking
		// as everything else inspect prints.
		for _, it := range m.Secrets.Items {
			if strings.HasPrefix(it.File, "trees/") {
				put("           %s", showText(fmt.Sprintf("%s in %s/%s %s", it.Kind, it.Addon, it.File, it.Where)))
			}
		}
	}

	if len(m.Shells) == 0 {
		put("shells:    none recorded")
	} else {
		shells := make([]string, len(m.Shells))
		for i, s := range m.Shells {
			shells[i] = show(s)
		}
		put("shells:    %s", strings.Join(shells, ", "))
	}

	if cfg, ok := c.Files["core/config.yaml"]; ok {
		put("")
		put("== core/config.yaml ==")
		text := showText(string(cfg))
		out.WriteString(text)
		if text != "" && !strings.HasSuffix(text, "\n") {
			out.WriteString("\n")
		}
	}
	for _, a := range addons {
		put("")
		put("== %s: %s ==", show(a.Name), show(a.Summary))
		if a.View == nil {
			put("(no table; %d files)", len(a.Files))
			continue
		}
		writeView(out, a.View, show)
	}
	if _, err := io.WriteString(stdout, out.String()); err != nil {
		return fail(exitFailure, "write the report: %v", err)
	}

	if len(c.Bad) > 0 {
		tx.discard()
		return fail(exitFailure, "inspect: the bundle does not match its checksums")
	}
	if o.Extract != "" {
		n, err := extract(o.Extract, c)
		if err != nil {
			tx.discard()
			return err
		}
		n += tx.count()
		fmt.Fprintf(stderr, "inspect: extracted %d files to %s\n", n, matcher.Sanitize(o.Extract))
		if len(m.Secrets.Items) > 0 || len(m.Secrets.Kinds) > 0 {
			fmt.Fprintf(stderr, "inspect: the extracted files hold secrets in plain text; delete %s when done\n", matcher.Sanitize(o.Extract))
		}
	}
	return nil
}

// kindsLine is `<n> <kind>[, <n> <kind>]`, kinds in name order.
func kindsLine(s bundle.Secrets) string {
	kinds := make([]string, 0, len(s.Kinds))
	for k := range s.Kinds {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	parts := make([]string, len(kinds))
	for i, k := range kinds {
		parts[i] = fmt.Sprintf("%d %s", s.Kinds[k], k)
	}
	return strings.Join(parts, ", ")
}

// subjectsLine is `<addon>: <subject>, <subject>; <addon>: ...` for items already
// sorted by add-on. A subject that several items in a row share (a tree with many
// secret-looking files) is written once with the count: `solo (3)`.
func subjectsLine(items []bundle.SecretItem) string {
	var groups []string
	for i := 0; i < len(items); {
		j := i
		var subjects []string
		for j < len(items) && items[j].Addon == items[i].Addon {
			k := j
			for k < len(items) && items[k].Addon == items[i].Addon && items[k].Subject == items[j].Subject {
				k++
			}
			if n := k - j; n > 1 {
				subjects = append(subjects, fmt.Sprintf("%s (%d)", items[j].Subject, n))
			} else {
				subjects = append(subjects, items[j].Subject)
			}
			j = k
		}
		groups = append(groups, items[i].Addon+": "+strings.Join(subjects, ", "))
		i = j
	}
	return strings.Join(groups, "; ")
}

// writeView prints an add-on's table as aligned columns separated by two spaces,
// header first. Widths are display widths, so wide characters line up. Every cell
// is made safe by show: the text comes from a file the core did not write.
func writeView(w io.Writer, v *protocol.View, show func(string) string) {
	clean := func(cells []string) []string {
		out := make([]string, len(cells))
		for i, c := range cells {
			out[i] = show(c)
		}
		return out
	}
	rows := [][]string{clean(v.Header)}
	for _, r := range v.Rows {
		rows = append(rows, clean(r))
	}
	var widths []int
	for _, r := range rows {
		for i, c := range r {
			if i >= len(widths) {
				widths = append(widths, 0)
			}
			widths[i] = max(widths[i], lipgloss.Width(c))
		}
	}
	for _, r := range rows {
		var b strings.Builder
		for i, c := range r {
			if i > 0 {
				b.WriteString("  ")
			}
			b.WriteString(c)
			if i < len(r)-1 {
				b.WriteString(strings.Repeat(" ", widths[i]-lipgloss.Width(c)))
			}
		}
		fmt.Fprintln(w, strings.TrimRight(b.String(), " "))
	}
}

// checkExtractDir accepts a directory that does not exist yet or is empty.
func checkExtractDir(dir string) error {
	fi, err := os.Stat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fail(exitFailure, "inspect: %s: %s; nothing extracted", matcher.Sanitize(dir), matcher.Sanitize(unwrapPathError(err)))
	}
	if !fi.IsDir() {
		return fail(exitFailure, "inspect: %s is not a directory; nothing extracted", matcher.Sanitize(dir))
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fail(exitFailure, "inspect: %s: %s; nothing extracted", matcher.Sanitize(dir), matcher.Sanitize(unwrapPathError(err)))
	}
	if len(entries) > 0 {
		return fail(exitFailure, "inspect: %s is not empty; nothing extracted", matcher.Sanitize(dir))
	}
	return nil
}

// extract writes manifest.json and every bundle file beneath dir and returns how
// many. The writes go through os.Root, so no name, however odd, can leave dir.
func extract(dir string, c *bundle.Contents) (int, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return 0, fail(exitFailure, "inspect: create %s: %s", matcher.Sanitize(dir), matcher.Sanitize(unwrapPathError(err)))
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return 0, fail(exitFailure, "inspect: open %s: %s", matcher.Sanitize(dir), matcher.Sanitize(unwrapPathError(err)))
	}
	defer root.Close()

	files := map[string][]byte{"manifest.json": c.ManifestRaw}
	for name, data := range c.Files {
		files[name] = data
	}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if parent := path.Dir(name); parent != "." {
			if err := root.MkdirAll(parent, 0o700); err != nil {
				return 0, fail(exitFailure, "inspect: create %s: %s", matcher.Sanitize(parent), matcher.Sanitize(unwrapPathError(err)))
			}
		}
		if err := root.WriteFile(name, files[name], 0o600); err != nil {
			return 0, fail(exitFailure, "inspect: write %s: %s", matcher.Sanitize(name), matcher.Sanitize(unwrapPathError(err)))
		}
	}
	return len(names), nil
}

// treeExtractor writes each tree entry of a bundle, as it is read, to
// <dir>/trees/NNNN.tar. It creates dir lazily (the first tree), so a bundle without
// trees leaves the folder to extract. Every write goes through os.Root. Its methods
// accept a nil receiver (no --extract).
type treeExtractor struct {
	dir     string
	root    *os.Root
	madeDir bool
	written []string
}

func (t *treeExtractor) started() bool { return t != nil && t.root != nil }

func (t *treeExtractor) count() int {
	if t == nil {
		return 0
	}
	return len(t.written)
}

func (t *treeExtractor) write(te bundle.TreeEntry, r io.Reader) error {
	if t.root == nil {
		if err := checkExtractDir(t.dir); err != nil {
			return err
		}
		_, serr := os.Stat(t.dir)
		t.madeDir = errors.Is(serr, os.ErrNotExist)
		if err := os.MkdirAll(t.dir, 0o700); err != nil {
			return fail(exitFailure, "inspect: create %s: %s", matcher.Sanitize(t.dir), matcher.Sanitize(unwrapPathError(err)))
		}
		root, err := os.OpenRoot(t.dir)
		if err != nil {
			return fail(exitFailure, "inspect: open %s: %s", matcher.Sanitize(t.dir), matcher.Sanitize(unwrapPathError(err)))
		}
		t.root = root
		if err := root.MkdirAll("trees", 0o700); err != nil {
			return fail(exitFailure, "inspect: create trees: %s", matcher.Sanitize(unwrapPathError(err)))
		}
	}
	f, err := t.root.OpenFile(te.Entry, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fail(exitFailure, "inspect: write %s: %s", matcher.Sanitize(te.Entry), matcher.Sanitize(unwrapPathError(err)))
	}
	t.written = append(t.written, te.Entry)
	if _, err := io.Copy(f, r); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return fail(exitFailure, "inspect: write %s: %s", matcher.Sanitize(te.Entry), matcher.Sanitize(unwrapPathError(err)))
	}
	return nil
}

// discard removes what write put down (a bundle that failed its checks must leave
// nothing extracted) and the extract folder when write created it.
func (t *treeExtractor) discard() {
	if !t.started() {
		return
	}
	for _, name := range t.written {
		_ = t.root.Remove(name)
	}
	t.written = nil
	_ = t.root.Remove("trees")
	t.close()
	if t.madeDir {
		_ = os.Remove(t.dir)
	}
}

func (t *treeExtractor) close() {
	if t != nil && t.root != nil {
		_ = t.root.Close()
		t.root = nil
	}
}
