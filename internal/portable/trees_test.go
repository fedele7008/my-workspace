package portable

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"my-workspace/internal/bundle"
	"my-workspace/internal/formrun"
	"my-workspace/internal/secrets"
	"my-workspace/pkg/protocol"
)

// tarEntry is one entry of a packed tree with its content.
type tarEntry struct {
	hdr  tar.Header
	data []byte
}

func readSpool(t *testing.T, spool string) []tarEntry {
	t.Helper()
	f, err := os.Open(spool)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	tr := tar.NewReader(f)
	var out []tarEntry
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, tarEntry{hdr: *hdr, data: data})
	}
}

func byName(es []tarEntry) map[string]tarEntry {
	m := map[string]tarEntry{}
	for _, e := range es {
		m[e.hdr.Name] = e
	}
	return m
}

func ls(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	return names
}

// TestPackTree: what goes into the tar and what does not. A symlink stays a
// symlink with its target text, a FIFO is skipped with a note, two hard links are
// two regular files with equal content, mode and modification time are kept, .git
// and untracked-looking files are included, the spool is 0600, and its size and
// hash are what the manifest entry says.
func TestPackTree(t *testing.T) {
	root := filepath.Join(t.TempDir(), "tree")
	spoolDir := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(root, "sub", "deeper"), 0o755))
	must(os.MkdirAll(filepath.Join(root, ".git"), 0o755))
	must(os.WriteFile(filepath.Join(root, "a.txt"), []byte("alpha\n"), 0o640))
	mtime := time.Date(2025, 3, 4, 5, 6, 7, 123456789, time.UTC)
	must(os.Chtimes(filepath.Join(root, "a.txt"), mtime, mtime))
	must(os.WriteFile(filepath.Join(root, "sub", "b.txt"), []byte("beta\n"), 0o600))
	must(os.WriteFile(filepath.Join(root, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644))
	must(os.WriteFile(filepath.Join(root, "ignored.log"), []byte("ignored\n"), 0o644))
	must(os.Symlink("../outside/target text", filepath.Join(root, "sub", "link")))
	must(os.Symlink("/etc/passwd", filepath.Join(root, "abs-link")))
	must(os.Link(filepath.Join(root, "a.txt"), filepath.Join(root, "hard.txt")))
	must(syscall.Mkfifo(filepath.Join(root, "pipe"), 0o644))

	var progressed int64
	spool, te, notes, _, err := packTree(context.Background(), root, spoolDir, func(done, total int64) { progressed = done })
	if err != nil {
		t.Fatalf("packTree: %v", err)
	}
	fi, err := os.Stat(spool)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("spool mode %o, want 600", fi.Mode().Perm())
	}
	if filepath.Dir(spool) != spoolDir || !strings.HasPrefix(filepath.Base(spool), ".mwtree-") {
		t.Errorf("spool %s, want a .mwtree-* file in %s", spool, spoolDir)
	}
	raw, _ := os.ReadFile(spool)
	sum := sha256.Sum256(raw)
	if te.Size != int64(len(raw)) || te.SHA256 != hex.EncodeToString(sum[:]) {
		t.Errorf("entry size %d sha %s, want %d %x", te.Size, te.SHA256, len(raw), sum)
	}
	if got := strings.Join(notes, "|"); got != "skipped pipe: named pipe cannot be archived" {
		t.Errorf("notes = %q", got)
	}

	es := byName(readSpool(t, spool))
	for _, name := range []string{"a.txt", "hard.txt", "sub/", "sub/deeper/", "sub/b.txt", ".git/", ".git/HEAD", "ignored.log", "sub/link", "abs-link"} {
		if _, ok := es[name]; !ok {
			t.Errorf("tar lacks %q", name)
		}
	}
	if _, ok := es["pipe"]; ok {
		t.Error("the FIFO was archived")
	}
	if l := es["sub/link"]; l.hdr.Typeflag != tar.TypeSymlink || l.hdr.Linkname != "../outside/target text" {
		t.Errorf("symlink = type %c target %q, want a symlink with its text verbatim", l.hdr.Typeflag, l.hdr.Linkname)
	}
	if l := es["abs-link"]; l.hdr.Typeflag != tar.TypeSymlink || l.hdr.Linkname != "/etc/passwd" {
		t.Errorf("absolute symlink = type %c target %q", l.hdr.Typeflag, l.hdr.Linkname)
	}
	a, h := es["a.txt"], es["hard.txt"]
	if a.hdr.Typeflag != tar.TypeReg || h.hdr.Typeflag != tar.TypeReg || !bytes.Equal(a.data, h.data) || string(a.data) != "alpha\n" {
		t.Errorf("hard links: %c %q / %c %q, want two regular files with equal content", a.hdr.Typeflag, a.data, h.hdr.Typeflag, h.data)
	}
	if a.hdr.Mode&0o777 != 0o640 {
		t.Errorf("a.txt mode %o, want 640", a.hdr.Mode&0o777)
	}
	if !a.hdr.ModTime.Equal(mtime) {
		t.Errorf("a.txt mtime %v, want %v", a.hdr.ModTime, mtime)
	}
	if es["sub/"].hdr.Typeflag != tar.TypeDir {
		t.Errorf("sub/ is type %c", es["sub/"].hdr.Typeflag)
	}
	// 3 dirs + .git/ => sub/, sub/deeper/, .git/ ; files a, hard, sub/b, HEAD, ignored; links 2
	if te.Files != 10 {
		t.Errorf("Files = %d, want 10", te.Files)
	}
	wantBytes := int64(len("alpha\n")*2 + len("beta\n") + len("ref: refs/heads/main\n") + len("ignored\n"))
	if te.Bytes != wantBytes || progressed != wantBytes {
		t.Errorf("Bytes = %d, progress %d, want %d", te.Bytes, progressed, wantBytes)
	}
	// Nothing else was left in the spool folder.
	if got := ls(t, spoolDir); len(got) != 1 {
		t.Errorf("spool folder holds %v", got)
	}
}

// TestPackTreeCancelAndFailure: a cancelled context, and a file that cannot be
// read, both remove the spool: the plaintext never outlives the call.
func TestPackTreeCancelAndFailure(t *testing.T) {
	root := filepath.Join(t.TempDir(), "tree")
	if err := os.MkdirAll(filepath.Join(root, "d"), 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		if err := os.WriteFile(filepath.Join(root, "d", "f"+string(rune('a'+i))), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	spoolDir := t.TempDir()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if spool, _, _, _, err := packTree(ctx, root, spoolDir, nil); !errors.Is(err, context.Canceled) || spool != "" {
		t.Errorf("cancelled: spool %q err %v, want context.Canceled and no spool", spool, err)
	}
	if got := ls(t, spoolDir); len(got) != 0 {
		t.Errorf("a cancelled pack left %v", got)
	}

	// Cancelled in the middle of the walk.
	ctx, cancel = context.WithCancel(context.Background())
	var n atomic.Int32
	_, _, _, _, err := packTree(ctx, root, spoolDir, func(int64, int64) {
		if n.Add(1) == 3 {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled mid-walk: err %v, want context.Canceled", err)
	}
	if got := ls(t, spoolDir); len(got) != 0 {
		t.Errorf("a cancelled pack left %v", got)
	}

	if os.Geteuid() != 0 {
		bad := filepath.Join(root, "d", "unreadable")
		if err := os.WriteFile(bad, []byte("secret"), 0o000); err != nil {
			t.Fatal(err)
		}
		_, _, _, _, err := packTree(context.Background(), root, spoolDir, nil)
		if err == nil || !strings.Contains(err.Error(), "unreadable") {
			t.Errorf("unreadable file: err %v, want it named", err)
		}
		if got := ls(t, spoolDir); len(got) != 0 {
			t.Errorf("a failed pack left %v", got)
		}
	}
}

// TestPackTreeSpoolInsideTree: the bundle can be written inside the folder being
// packed (the user is in the repo); the spool is not packed into itself.
func TestPackTreeSpoolInsideTree(t *testing.T) {
	root := filepath.Join(t.TempDir(), "tree")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	spool, te, _, _, err := packTree(context.Background(), root, root, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name := range byName(readSpool(t, spool)) {
		if strings.HasPrefix(name, ".mwtree-") {
			t.Errorf("the spool %s was packed into itself", name)
		}
	}
	if te.Files != 1 {
		t.Errorf("Files = %d, want 1", te.Files)
	}
}

func realTemp(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func mkdir(t *testing.T, p string) string {
	t.Helper()
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestValidateDecls: only an absolute, non-symlink folder under HOME or the
// add-on's work root is kept (T-03.2-13); everything else is skipped with a
// warning that says so, and a duplicate id keeps the first.
func TestValidateDecls(t *testing.T) {
	home := realTemp(t)
	other := realTemp(t) // another tree of the filesystem: neither HOME nor a work root
	good := mkdir(t, filepath.Join(home, "work", "good"))
	mkdir(t, filepath.Join(home, "work", "second"))
	outside := mkdir(t, filepath.Join(other, "etc"))
	inOther := mkdir(t, filepath.Join(other, "real", "x"))
	if err := os.Symlink(good, filepath.Join(home, "work", "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(other, "real"), filepath.Join(home, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "work", "file"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	decls := []protocol.TreeDecl{
		{ID: "good", Path: good, Portable: "~/work/good"},
		{ID: "outside", Path: outside},
		{ID: "link", Path: filepath.Join(home, "work", "link")},
		{ID: "escape", Path: filepath.Join(home, "escape", "x")},
		{ID: "home", Path: home},
		{ID: "relative", Path: "work/good"},
		{ID: "missing", Path: filepath.Join(home, "work", "missing")},
		{ID: "file", Path: filepath.Join(home, "work", "file")},
		{ID: "../evil", Path: good},
		{ID: "", Path: good},
		{ID: "-lead", Path: good},
		{ID: "dotdot", Path: filepath.Join(home, "work", "good", "..", "..", "..")},
		{ID: "second", Path: filepath.Join(home, "work", "second")},
		{ID: "good", Path: filepath.Join(home, "work", "second")}, // duplicate id
	}
	seen := map[string]bool{}
	keep, warns := validateDecls("repo", decls, "~/work", home, seen)
	var ids []string
	for _, k := range keep {
		ids = append(ids, k.Decl.ID)
		if k.Addon != "repo" {
			t.Errorf("addon = %q", k.Addon)
		}
	}
	if got := strings.Join(ids, ","); got != "good,second" {
		t.Errorf("kept %s, want good,second\nwarnings:\n%s", got, strings.Join(warns, "\n"))
	}
	joined := strings.Join(warns, "\n")
	for _, want := range []string{
		"tree outside: " + outside + " is outside HOME and the work root; not packed",
		"tree link: " + filepath.Join(home, "work", "link") + " is a symlink",
		"tree escape: " + filepath.Join(home, "escape", "x") + " is outside HOME and the work root; not packed",
		"tree home: " + home + " is outside HOME",
		"tree relative:",
		"tree missing: " + filepath.Join(home, "work", "missing") + " is not a folder",
		"tree file: " + filepath.Join(home, "work", "file") + " is not a folder",
		"not a valid tree id",
		"tree dotdot:",
		"tree good: the id is already used",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("warnings lack %q:\n%s", want, joined)
		}
	}
	if len(warns) != 12 {
		t.Errorf("%d warnings, want 12:\n%s", len(warns), joined)
	}
	_ = inOther

	// A duplicate across add-ons: the seen set is shared, so the later add-on loses.
	keep, warns = validateDecls("other", []protocol.TreeDecl{{ID: "good", Path: good}}, "", home, seen)
	if len(keep) != 0 || len(warns) != 1 {
		t.Errorf("duplicate across add-ons: kept %v, warnings %v", keep, warns)
	}

	// A work root outside HOME is honoured, and a folder under it is kept.
	wr := mkdir(t, filepath.Join(other, "wr", "proj"))
	keep, warns = validateDecls("repo", []protocol.TreeDecl{{ID: "proj", Path: wr}}, filepath.Join(other, "wr"), home, map[string]bool{})
	if len(keep) != 1 || len(warns) != 0 {
		t.Errorf("under an absolute work root: kept %v, warnings %v", keep, warns)
	}
	// Without that work root the same folder is refused.
	keep, _ = validateDecls("repo", []protocol.TreeDecl{{ID: "proj", Path: wr}}, "", home, map[string]bool{})
	if len(keep) != 0 {
		t.Error("a folder outside HOME was kept with no work root")
	}
}

func TestSelectTrees(t *testing.T) {
	mk := func(ids ...string) []declared {
		var d []declared
		for _, id := range ids {
			d = append(d, declared{Addon: "repo", Decl: protocol.TreeDecl{ID: id}})
		}
		return d
	}
	all := mk("zeta", "alpha", "mid")
	got, err := selectTrees(all, TreeSelection{All: true})
	if err != nil || len(got) != 3 {
		t.Fatalf("All: %v, %v", got, err)
	}
	got, err = selectTrees(all, TreeSelection{IDs: []string{"mid", "zeta"}})
	if err != nil || len(got) != 2 || got[0].Decl.ID != "zeta" || got[1].Decl.ID != "mid" {
		t.Errorf("IDs: %v, %v (want declaration order zeta, mid)", got, err)
	}
	_, err = selectTrees(all, TreeSelection{IDs: []string{"alpha", "nosuch"}})
	var xe *ExitError
	if !errors.As(err, &xe) || xe.Code != 2 || !strings.Contains(xe.Msg, `"nosuch"`) || !strings.Contains(xe.Msg, "known trees: alpha, mid, zeta") {
		t.Errorf("unknown id: %v, want exit 2 listing the known ids sorted", err)
	}
	_, err = selectTrees(nil, TreeSelection{IDs: []string{"x"}})
	if !errors.As(err, &xe) || !strings.Contains(xe.Msg, "known trees: none") {
		t.Errorf("no trees declared: %v", err)
	}
}

// TestLargeTree: a tree bigger than the 512 MiB bundle cap (a 700 MiB sparse file)
// goes through pack, write and read as streams: the heap stays far below the size
// of the tree. It writes about 700 MiB of spool, so it is skipped with -short.
func TestLargeTree(t *testing.T) {
	if testing.Short() {
		t.Skip("spools 700 MiB")
	}
	const size = 700 << 20
	root := filepath.Join(t.TempDir(), "tree")
	mkdir(t, root)
	big, err := os.Create(filepath.Join(root, "sparse.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if err := big.Truncate(size); err != nil {
		t.Fatal(err)
	}
	big.Close()
	if err := os.WriteFile(filepath.Join(root, "small.txt"), []byte("small"), 0o644); err != nil {
		t.Fatal(err)
	}
	spoolDir := t.TempDir()
	out := filepath.Join(t.TempDir(), "b.mwbundle")

	runtime.GC()
	var base runtime.MemStats
	runtime.ReadMemStats(&base)
	var peak atomic.Uint64
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		var ms runtime.MemStats
		for {
			runtime.ReadMemStats(&ms)
			if ms.HeapAlloc > peak.Load() {
				peak.Store(ms.HeapAlloc)
			}
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	}()

	spool, te, _, _, err := packTree(context.Background(), root, spoolDir, nil)
	if err != nil {
		close(stop)
		<-done
		t.Fatalf("packTree: %v", err)
	}
	te.ID, te.Addon, te.Entry = "big", "repo", "trees/0001.tar"
	f, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	src := bundle.TreeSource{Tree: te, Open: func() (io.ReadCloser, error) { return os.Open(spool) }}
	m := bundle.Manifest{Created: importNow}
	werr := bundle.WriteStream(f, importPassword, m, []bundle.Entry{{Path: "core/config.yaml", Data: []byte("schema: 1\n")}}, []bundle.TreeSource{src})
	f.Close()
	if werr != nil {
		close(stop)
		<-done
		t.Fatalf("WriteStream: %v", werr)
	}
	_ = os.Remove(spool)

	r, err := os.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	var got int64
	h := sha256.New()
	c, rerr := bundle.ReadStream(r, importPassword, func(tt bundle.TreeEntry, tr io.Reader) error {
		n, err := io.Copy(h, tr)
		got = n
		return err
	})
	close(stop)
	<-done
	if rerr != nil {
		t.Fatalf("ReadStream: %v", rerr)
	}
	if len(c.Bad) != 0 || got != te.Size || hex.EncodeToString(h.Sum(nil)) != te.SHA256 {
		t.Errorf("round trip: %d of %d bytes, bad %v", got, te.Size, c.Bad)
	}
	if te.Size < size {
		t.Errorf("tree entry is %d bytes, want at least %d", te.Size, size)
	}
	grown := int64(peak.Load()) - int64(base.HeapAlloc)
	t.Logf("tree entry %d MiB, heap grew by %d MiB", te.Size>>20, grown>>20)
	if grown > 64<<20 {
		t.Errorf("heap grew by %d MiB, want under 64 MiB", grown>>20)
	}
}

// TestInspectExtractTrees: `inspect --extract` streams each tree's tar to
// <dir>/trees/NNNN.tar (0600), the file's sha256 is the manifest's, the report
// lists the tree, and a refusal (non-empty folder) leaves nothing behind.
func TestInspectExtractTrees(t *testing.T) {
	treeData := bytes.Repeat([]byte("tree tar bytes "), 2000)
	sum := sha256.Sum256(treeData)
	te := bundle.TreeEntry{
		ID: "solo", Addon: "repo", Label: "solo", Portable: "{work_root}/solo", Entry: "trees/0001.tar",
		Size: int64(len(treeData)), SHA256: hex.EncodeToString(sum[:]), Files: 7, Bytes: 4096,
	}
	var buf bytes.Buffer
	m := bundle.Manifest{Created: importNow, Source: bundle.Source{User: "alice", Host: "old", Home: "/home/alice"},
		Addons: []bundle.Addon{{Name: "repo", Version: "0.0.1", PayloadSchema: 1, Files: []string{}}}}
	err := bundle.WriteStream(&buf, importPassword, m, []bundle.Entry{{Path: "core/config.yaml", Data: []byte("schema: 1\n")}},
		[]bundle.TreeSource{{Tree: te, Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(treeData)), nil }}})
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "t.mwbundle")
	if err := os.WriteFile(file, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	dest := filepath.Join(t.TempDir(), "x")
	var out, errOut bytes.Buffer
	if err := Inspect(InspectOptions{Path: file, Password: importPassword, Extract: dest, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if !strings.Contains(out.String(), "format 2") || !strings.Contains(out.String(), "trees:     solo (7 files, 4.1 kB) from repo") {
		t.Errorf("report:\n%s", out.String())
	}
	got, err := os.ReadFile(filepath.Join(dest, "trees", "0001.tar"))
	if err != nil {
		t.Fatal(err)
	}
	gsum := sha256.Sum256(got)
	if hex.EncodeToString(gsum[:]) != te.SHA256 {
		t.Error("extracted tree differs from the manifest's sha256")
	}
	if fi, _ := os.Stat(filepath.Join(dest, "trees", "0001.tar")); fi.Mode().Perm() != 0o600 {
		t.Errorf("extracted tree mode %o, want 600", fi.Mode().Perm())
	}
	for _, name := range []string{"manifest.json", "core/config.yaml"} {
		if _, err := os.Stat(filepath.Join(dest, name)); err != nil {
			t.Errorf("extract lacks %s: %v", name, err)
		}
	}
	if !strings.Contains(errOut.String(), "extracted 3 files") {
		t.Errorf("stderr: %q, want the count to include the tree", errOut.String())
	}

	// Without --extract nothing is written and the report is the same.
	var plain bytes.Buffer
	if err := Inspect(InspectOptions{Path: file, Password: importPassword, Stdout: &plain, Stderr: io.Discard}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plain.String(), "trees:     solo") {
		t.Errorf("plain report:\n%s", plain.String())
	}

	// A folder that is not empty is refused and left as it was.
	busy := mkdir(t, filepath.Join(t.TempDir(), "busy"))
	if err := os.WriteFile(filepath.Join(busy, "keep"), []byte("k"), 0o600); err != nil {
		t.Fatal(err)
	}
	err = Inspect(InspectOptions{Path: file, Password: importPassword, Extract: busy, Stdout: io.Discard, Stderr: io.Discard})
	if exitCode(err) != 1 || !strings.Contains(err.Error(), "not empty") {
		t.Errorf("non-empty folder: %v", err)
	}
	if got := ls(t, busy); len(got) != 1 || got[0] != "keep" {
		t.Errorf("the refused folder now holds %v", got)
	}
}

// TestInspectNoTreesLine: a format 1 bundle prints no trees line at all.
func TestInspectNoTreesLine(t *testing.T) {
	file := goodBundle(t, "schema: 1\n", "repo")
	var out bytes.Buffer
	if err := Inspect(InspectOptions{Path: file, Password: importPassword, Stdout: &out, Stderr: io.Discard}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "trees:") {
		t.Errorf("a format 1 bundle shows a trees line:\n%s", out.String())
	}
}

func TestHumanSize(t *testing.T) {
	for _, c := range []struct {
		n    int64
		want string
	}{
		{0, "0 B"},
		{999, "999 B"},
		{1000, "1.0 kB"},
		{1200, "1.2 kB"},
		{999_949, "999.9 kB"},
		{999_950, "1.0 MB"}, // 999.95 kB must not print as 1000.0 kB
		{1_200_000, "1.2 MB"},
		{3_400_000_000, "3.4 GB"},
		{2_500_000_000_000, "2.5 TB"},
	} {
		if got := humanSize(c.n); got != c.want {
			t.Errorf("humanSize(%d) = %q, want %q", c.n, got, c.want)
		}
	}
}

// TestProgressLine (D-20): on a terminal one line is rewritten in place, at most
// every 100 ms, and ended with a newline; without a terminal there is one plain
// line when packing starts and nothing more.
func TestProgressLine(t *testing.T) {
	t.Run("terminal", func(t *testing.T) {
		var buf bytes.Buffer
		clock := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
		p := &progressLine{w: &buf, tty: true, now: func() time.Time { return clock }}
		p.begin("p72", 3_400_000_000)
		if got, want := buf.String(), "\rpacking p72  0 B / 3.4 GB\x1b[K"; got != want {
			t.Fatalf("begin wrote %q, want %q", got, want)
		}
		buf.Reset()
		clock = clock.Add(50 * time.Millisecond)
		p.update(500_000_000)
		if buf.Len() != 0 {
			t.Errorf("an update after 50 ms wrote %q, want nothing", buf.String())
		}
		clock = clock.Add(60 * time.Millisecond)
		p.update(1_200_000_000)
		if got, want := buf.String(), "\rpacking p72  1.2 GB / 3.4 GB\x1b[K"; got != want {
			t.Errorf("update wrote %q, want %q", got, want)
		}
		buf.Reset()
		p.update(1_300_000_000) // no time has passed since the last rewrite
		if buf.Len() != 0 {
			t.Errorf("a second update in the same instant wrote %q", buf.String())
		}
		p.end(3_400_000_000)
		if got, want := buf.String(), "\rpacking p72  3.4 GB / 3.4 GB\x1b[K\n"; got != want {
			t.Errorf("end wrote %q, want %q", got, want)
		}
		buf.Reset()
		p.end(0) // ending twice writes nothing more
		p.update(1)
		if buf.Len() != 0 {
			t.Errorf("after end: %q", buf.String())
		}
	})
	t.Run("no terminal", func(t *testing.T) {
		var buf bytes.Buffer
		p := &progressLine{w: &buf}
		p.begin("p72", 3_400_000_000)
		p.update(1_000_000_000)
		p.end(3_400_000_000)
		if got, want := buf.String(), "export: packing p72 (3.4 GB)\n"; got != want {
			t.Errorf("wrote %q, want %q", got, want)
		}
	})
}

// TestPackTreesProgress: packTrees names each tree before and after packing on a
// writer that is not a terminal, and the spool is removed once its source has been
// read.
func TestPackTreesProgress(t *testing.T) {
	root := mkdir(t, filepath.Join(t.TempDir(), "p72"))
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	var out bytes.Buffer
	src, _, cleanup, err := packTrees(context.Background(), []declared{{Addon: "repo", Decl: protocol.TreeDecl{ID: "p72", Path: root}}}, []int64{5}, dir, &out)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if got := out.String(); !strings.HasPrefix(got, "export: packing p72 (5 B)\nexport: packed p72 (1 files, 5 B)\n") {
		t.Errorf("output:\n%s", got)
	}
	rc, err := src[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(io.Discard, rc); err != nil {
		t.Fatal(err)
	}
	rc.Close()
	if got := ls(t, dir); len(got) != 0 {
		t.Errorf("the spool outlived its entry: %v", got)
	}
}

// TestCtxSpool: reading a spool stops when the context is cancelled, and closing
// it still removes the file.
func TestCtxSpool(t *testing.T) {
	root := mkdir(t, filepath.Join(t.TempDir(), "t"))
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	src, _, cleanup, err := packTrees(ctx, []declared{{Addon: "repo", Decl: protocol.TreeDecl{ID: "t", Path: root}}}, nil, dir, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	rc, err := src[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if _, err := rc.Read(make([]byte, 16)); !errors.Is(err, context.Canceled) {
		t.Errorf("Read after cancel: %v, want context.Canceled", err)
	}
	rc.Close()
	if got := ls(t, dir); len(got) != 0 {
		t.Errorf("closing left %v", got)
	}
}

// exportRig is a home with an enabled fake add-on that offers one working tree
// per entry of sizes (a sparse file of that many bytes in a folder under HOME),
// and an empty output folder.
type exportRig struct {
	opts ExportOptions
	home string
	out  string // the output folder
	errs *bytes.Buffer
}

func newExportRig(t *testing.T, sizes map[string]int64) *exportRig {
	t.Helper()
	home := t.TempDir()
	if real, err := filepath.EvalSymlinks(home); err == nil {
		home = real
	}
	cfgDir := mkdir(t, filepath.Join(home, ".config", "my-workspace"))
	if err := os.WriteFile(filepath.Join(cfgDir, "config.yaml"), []byte("schema: 1\naddons:\n  fake:\n    enabled: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var decls []protocol.TreeDecl
	for id, size := range sizes {
		folder := mkdir(t, filepath.Join(home, "work", id))
		f, err := os.Create(filepath.Join(folder, "data.bin"))
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(size); err != nil {
			t.Fatal(err)
		}
		f.Close()
		decls = append(decls, protocol.TreeDecl{ID: id, Path: folder})
	}
	sort.Slice(decls, func(i, j int) bool { return decls[i].ID < decls[j].ID })
	answer, err := json.Marshal(protocol.ExportResult{Schema: 1, PayloadSchema: 1, Summary: "fake", Files: []protocol.PayloadFile{}, Trees: decls})
	if err != nil {
		t.Fatal(err)
	}
	bin := mkdir(t, filepath.Join(home, "addons"))
	if err := os.WriteFile(filepath.Join(bin, "export.json"), answer, 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n" +
		"case \"$1\" in\n" +
		"__manifest) echo '{\"protocol\":1,\"name\":\"fake\",\"version\":\"1\",\"commands\":[{\"id\":\"main\",\"default_name\":\"fake\"}],\"lifecycle\":[\"export\"]}' ;;\n" +
		"__export) cat >/dev/null; cat '" + filepath.Join(bin, "export.json") + "' ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(bin, "my-workspace-fake"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		"HOME":           home,
		"PATH":           "/usr/bin:/bin",
		"MW_ADDON_DIR":   bin,
		"XDG_CACHE_HOME": filepath.Join(home, ".cache"),
	}
	out := mkdir(t, filepath.Join(home, "out"))
	errs := &bytes.Buffer{}
	return &exportRig{
		home: home,
		out:  out,
		errs: errs,
		opts: ExportOptions{
			Out:         filepath.Join(out, "ws.mwbundle"),
			Password:    importPassword,
			Getenv:      func(k string) string { return env[k] },
			CoreVersion: "test",
			Trees:       &TreeSelection{All: true},
			Stdout:      io.Discard,
			Stderr:      errs,
		},
	}
}

func setFreeBytes(t *testing.T, f func(string) (uint64, bool)) {
	t.Helper()
	old := freeBytes
	freeBytes = f
	t.Cleanup(func() { freeBytes = old })
}

// TestExportInterrupted (D-20, T-03.2-45): a context cancelled while a tree is
// being packed ends the export with exit 130 and `export: interrupted; nothing
// written`, and nothing is left in the output folder: no bundle, no temporary
// file, no spool.
func TestExportInterrupted(t *testing.T) {
	setFreeBytes(t, func(string) (uint64, bool) { return 1 << 40, true })
	rig := newExportRig(t, map[string]int64{"big": 2 << 30}) // sparse: no disk, a long read
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rig.opts.Ctx = ctx

	// Cancel as soon as the spool exists, that is, while the tree is being packed.
	go func() {
		deadline := time.Now().Add(30 * time.Second)
		for time.Now().Before(deadline) {
			if ents, _ := os.ReadDir(rig.out); len(ents) > 0 {
				cancel()
				return
			}
			time.Sleep(time.Millisecond)
		}
		cancel()
	}()

	_, err := Export(rig.opts)
	var xe *ExitError
	if !errors.As(err, &xe) || xe.Code != 130 || xe.Msg != "export: interrupted; nothing written" {
		t.Fatalf("err = %v, want ExitError{130, interrupted; nothing written}", err)
	}
	if got := ls(t, rig.out); len(got) != 0 {
		t.Errorf("the output folder holds %v after an interrupted export", got)
	}
	if !strings.Contains(rig.errs.String(), "packing big") {
		t.Errorf("the export was stopped before it began packing:\n%s", rig.errs.String())
	}
}

// TestFreeSpace (T-03.2-48): the check is against the SUM of the selected trees
// (every tree is spooled before the bundle is written), refuses below sum plus
// 64 MiB with both sizes named, and warns once below sum plus the largest tree.
func TestFreeSpace(t *testing.T) {
	const margin = 64 << 20
	t.Run("verdicts", func(t *testing.T) {
		sizes := []int64{1_000_000, 3_000_000}
		sum := uint64(4_000_000)
		for _, c := range []struct {
			name string
			free uint64
			want spaceVerdict
		}{
			{"below the floor", sum + margin - 1, spaceShort},
			{"at the floor", sum + margin, spaceTight},
			{"below the worst case", sum + 3_000_000 + margin - 1, spaceTight},
			{"at the worst case", sum + 3_000_000 + margin, spaceOK},
			{"plenty", 1 << 40, spaceOK},
		} {
			if got, _ := checkSpace(c.free, sizes); got != c.want {
				t.Errorf("%s: verdict %d, want %d", c.name, got, c.want)
			}
		}
		// Two trees of 3 MB must count as 6 MB, not as the largest one: a free
		// space that fits the largest tree alone is still short.
		if got, _ := checkSpace(3_000_000+margin+1, []int64{3_000_000, 3_000_000}); got != spaceShort {
			t.Errorf("free space for one of two equal trees is verdict %d, want short", got)
		}
		if got, _ := checkSpace(0, nil); got != spaceShort {
			t.Errorf("no trees and no space: %d, want short (the 64 MiB margin)", got)
		}
	})

	t.Run("refuses before packing", func(t *testing.T) {
		rig := newExportRig(t, map[string]int64{"a": 1_000_000, "b": 3_000_000})
		setFreeBytes(t, func(string) (uint64, bool) { return 1_000_000, true })
		_, err := Export(rig.opts)
		var xe *ExitError
		if !errors.As(err, &xe) || xe.Code != 1 {
			t.Fatalf("err = %v, want ExitError 1", err)
		}
		for _, want := range []string{"not enough free space", "1.0 MB free", "71.1 MB needed", "4.0 MB of trees", "2 repos"} {
			if !strings.Contains(xe.Msg, want) {
				t.Errorf("message lacks %q: %s", want, xe.Msg)
			}
		}
		if got := ls(t, rig.out); len(got) != 0 {
			t.Errorf("a refused export left %v", got)
		}
		if strings.Contains(rig.errs.String(), "packing") {
			t.Errorf("packing began before the refusal:\n%s", rig.errs.String())
		}
	})

	t.Run("warns once and goes on", func(t *testing.T) {
		rig := newExportRig(t, map[string]int64{"a": 1_000_000, "b": 3_000_000})
		setFreeBytes(t, func(string) (uint64, bool) { return 72_000_000, true })
		if _, err := Export(rig.opts); err != nil {
			t.Fatal(err)
		}
		if n := strings.Count(rig.errs.String(), "warning:"); n != 1 {
			t.Errorf("%d warnings, want 1:\n%s", n, rig.errs.String())
		}
		if !strings.Contains(rig.errs.String(), "export: wrote ") {
			t.Errorf("the export did not finish:\n%s", rig.errs.String())
		}
	})

	t.Run("plenty of space says nothing", func(t *testing.T) {
		rig := newExportRig(t, map[string]int64{"a": 1_000_000})
		setFreeBytes(t, func(string) (uint64, bool) { return 1 << 40, true })
		if _, err := Export(rig.opts); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(rig.errs.String(), "warning") {
			t.Errorf("a warning with plenty of space:\n%s", rig.errs.String())
		}
	})

	t.Run("unknown space is not checked", func(t *testing.T) {
		rig := newExportRig(t, map[string]int64{"a": 1_000_000})
		setFreeBytes(t, func(string) (uint64, bool) { return 0, false })
		if _, err := Export(rig.opts); err != nil {
			t.Fatal(err)
		}
	})
}

// TestExportChecklistSeam: with a terminal, a bare selection goes through the
// checklist and only the ticked trees are packed; unticking everything writes a
// bundle without trees (format 1); an id list or no terminal never asks; a
// cancelled checklist exits 1 and writes nothing.
func TestExportChecklistSeam(t *testing.T) {
	setFreeBytes(t, func(string) (uint64, bool) { return 1 << 40, true })
	old := chooseTreesFn
	t.Cleanup(func() { chooseTreesFn = old })
	tty := &os.File{} // never used: the seam stands in for the terminal

	var asked [][]string
	pick := func(keep ...string) func(*os.File, []declared, []int64, string) ([]declared, error) {
		return func(_ *os.File, d []declared, sizes []int64, marker string) ([]declared, error) {
			var ids []string
			for _, x := range d {
				ids = append(ids, x.Decl.ID)
			}
			asked = append(asked, append(ids, fmt.Sprint(sizes), marker))
			var out []declared
			for _, x := range d {
				for _, k := range keep {
					if x.Decl.ID == k {
						out = append(out, x)
					}
				}
			}
			return out, nil
		}
	}

	t.Run("one ticked", func(t *testing.T) {
		rig := newExportRig(t, map[string]int64{"a": 1000, "b": 2000})
		rig.opts.TTY = tty
		chooseTreesFn = pick("b")
		if _, err := Export(rig.opts); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(rig.errs.String(), "export: packed b ") || strings.Contains(rig.errs.String(), "packed a ") {
			t.Errorf("only b should be packed:\n%s", rig.errs.String())
		}
		last := asked[len(asked)-1]
		if fmt.Sprint(last) != "[a b [1000 2000] •]" {
			t.Errorf("the checklist was asked %v, want ids a b, sizes 1000 2000 and the default marker", last)
		}
	})
	t.Run("none ticked", func(t *testing.T) {
		rig := newExportRig(t, map[string]int64{"a": 1000})
		rig.opts.TTY = tty
		chooseTreesFn = pick()
		if _, err := Export(rig.opts); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(rig.errs.String(), "no working trees to pack") || strings.Contains(rig.errs.String(), "packing") {
			t.Errorf("unticking everything should pack nothing:\n%s", rig.errs.String())
		}
	})
	t.Run("ids or no terminal never ask", func(t *testing.T) {
		chooseTreesFn = func(*os.File, []declared, []int64, string) ([]declared, error) {
			t.Error("the checklist was opened")
			return nil, nil
		}
		rig := newExportRig(t, map[string]int64{"a": 1000, "b": 2000})
		rig.opts.TTY = tty
		rig.opts.Trees = &TreeSelection{IDs: []string{"a"}}
		if _, err := Export(rig.opts); err != nil {
			t.Fatal(err)
		}
		rig = newExportRig(t, map[string]int64{"a": 1000})
		if _, err := Export(rig.opts); err != nil { // TTY nil
			t.Fatal(err)
		}
		if !strings.Contains(rig.errs.String(), "export: packed a ") {
			t.Errorf("without a terminal every tree is packed:\n%s", rig.errs.String())
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		rig := newExportRig(t, map[string]int64{"a": 1000})
		rig.opts.TTY = tty
		chooseTreesFn = func(*os.File, []declared, []int64, string) ([]declared, error) {
			return nil, formrun.ErrFormCancelled
		}
		_, err := Export(rig.opts)
		var xe *ExitError
		if !errors.As(err, &xe) || xe.Code != 1 || xe.Msg != "export: cancelled; nothing written" {
			t.Fatalf("err = %v, want ExitError{1, cancelled; nothing written}", err)
		}
		if got := ls(t, rig.out); len(got) != 0 {
			t.Errorf("a cancelled checklist left %v", got)
		}
	})
}

// secretTree writes the files of a tree that looks like it holds secrets: a .env, a
// private key, a harmless file, and a .git/config whose remote has a password on
// line 4.
func secretTree(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{
		".env":           "TOKEN=abc123\n",
		"id_ed25519":     "-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXk=\n-----END OPENSSH PRIVATE KEY-----\n",
		"id_ed25519.pub": "ssh-ed25519 AAAA user@host\n",
		"README.md":      "nothing here\n",
		".git/config":    "[core]\n\tbare = false\n[remote \"origin\"]\n\turl = https://u:p4ssw0rd@host.example/r.git\n",
	}
	for name, data := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		mkdir(t, filepath.Dir(p))
		if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return files
}

// TestPackTreeSecrets (D-19): packTree reports the files that look like secrets and
// packs every one of them byte for byte, nothing stripped.
func TestPackTreeSecrets(t *testing.T) {
	root := mkdir(t, filepath.Join(t.TempDir(), "tree"))
	files := secretTree(t, root)
	spool, _, _, found, err := packTree(context.Background(), root, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range found {
		got = append(got, fmt.Sprintf("%s:%s:%d", f.File, f.Kind, f.Line))
	}
	want := []string{".env:secret-file:0", ".git/config:url-credential:4", "id_ed25519:secret-file:0", "id_ed25519:private-key:1"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("findings %v, want %v", got, want)
	}
	for _, f := range found {
		if f.Start != 0 || f.End != 0 {
			t.Errorf("finding %+v carries a value span", f)
		}
	}
	packed := byName(readSpool(t, spool))
	for name, data := range files {
		e, ok := packed[name]
		if !ok || string(e.data) != data {
			t.Errorf("%s was changed or left out of the tar: %q", name, e.data)
		}
	}

	// The manifest items: subject is the tree id, the file is under trees/<id>/.
	items := treeSecretItems("repo", "solo", found)
	if len(items) != 4 || items[0] != (bundle.SecretItem{Addon: "repo", Subject: "solo", Kind: "secret-file", File: "trees/solo/.env", Where: "file name"}) ||
		items[1].Where != "line 4" || items[1].File != "trees/solo/.git/config" {
		t.Errorf("items %+v", items)
	}
}

// TestTreeSecretItemsCap: a tree full of key files lists the first 100 and counts
// the rest in one item, so the manifest stays small.
func TestTreeSecretItemsCap(t *testing.T) {
	var found []secrets.Finding
	for i := 0; i < 130; i++ {
		found = append(found, secrets.Finding{File: fmt.Sprintf("k%03d.pem", i), Kind: secrets.KindSecretFile})
	}
	items := treeSecretItems("repo", "big", found)
	if len(items) != 101 || items[100].Where != "30 more not listed" || items[100].File != "trees/big/" {
		t.Errorf("%d items, last %+v", len(items), items[len(items)-1])
	}
	if got := treeSecretItems("repo", "x", found[:100]); len(got) != 100 {
		t.Errorf("exactly 100 findings gave %d items", len(got))
	}
}

// TestExportTreeSecrets (D-19, T-03.2-46): the export summary lists the secret-looking
// files of a packed tree with their kind and place and no value, inspect shows them
// the same way, and the tree in the bundle holds the file byte for byte.
func TestExportTreeSecrets(t *testing.T) {
	setFreeBytes(t, func(string) (uint64, bool) { return 1 << 40, true })
	rig := newExportRig(t, map[string]int64{"solo": 10})
	files := secretTree(t, filepath.Join(rig.home, "work", "solo"))
	out, err := Export(rig.opts)
	if err != nil {
		t.Fatal(err)
	}
	report := rig.errs.String()
	for _, want := range []string{
		"export: bundle contains 4 secrets (fake: solo (4))",
		"secret-file in fake/trees/solo/.env file name (solo)",
		"url-credential in fake/trees/solo/.git/config line 4 (solo)",
		"private-key in fake/trees/solo/id_ed25519 line 1 (solo)",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("the export summary lacks %q:\n%s", want, report)
		}
	}
	for _, leak := range []string{"abc123", "p4ssw0rd", "b3BlbnNzaC1rZXk"} {
		if strings.Contains(report, leak) {
			t.Errorf("the export summary shows a value (%q):\n%s", leak, report)
		}
	}

	for _, show := range []bool{false, true} {
		var so bytes.Buffer
		if err := Inspect(InspectOptions{Path: out, Password: importPassword, ShowSecrets: show, Stdout: &so, Stderr: io.Discard}); err != nil {
			t.Fatal(err)
		}
		ins := so.String()
		for _, want := range []string{"secrets:   ", "1 private-key, 2 secret-file, 1 url-credential", "secret-file in fake/trees/solo/.env file name", "url-credential in fake/trees/solo/.git/config line 4"} {
			if !strings.Contains(ins, want) {
				t.Errorf("inspect (show=%v) lacks %q:\n%s", show, want, ins)
			}
		}
		if strings.Contains(ins, "p4ssw0rd") || strings.Contains(ins, "abc123") {
			t.Errorf("inspect (show=%v) shows a value:\n%s", show, ins)
		}
	}

	// The tree in the bundle still holds every file as it was.
	dest := filepath.Join(t.TempDir(), "x")
	if err := Inspect(InspectOptions{Path: out, Password: importPassword, Extract: dest, Stdout: io.Discard, Stderr: io.Discard}); err != nil {
		t.Fatal(err)
	}
	packed := byName(readSpool(t, filepath.Join(dest, "trees", "0001.tar")))
	for name, data := range files {
		if e, ok := packed[name]; !ok || string(e.data) != data {
			t.Errorf("%s in the bundle's tree: %q, want %q", name, e.data, data)
		}
	}
}
