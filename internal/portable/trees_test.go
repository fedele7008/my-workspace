package portable

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"my-workspace/internal/bundle"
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
	spool, te, notes, err := packTree(context.Background(), root, spoolDir, func(done, total int64) { progressed = done })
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
	if spool, _, _, err := packTree(ctx, root, spoolDir, nil); !errors.Is(err, context.Canceled) || spool != "" {
		t.Errorf("cancelled: spool %q err %v, want context.Canceled and no spool", spool, err)
	}
	if got := ls(t, spoolDir); len(got) != 0 {
		t.Errorf("a cancelled pack left %v", got)
	}

	// Cancelled in the middle of the walk.
	ctx, cancel = context.WithCancel(context.Background())
	var n atomic.Int32
	_, _, _, err := packTree(ctx, root, spoolDir, func(int64, int64) {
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
		_, _, _, err := packTree(context.Background(), root, spoolDir, nil)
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
	spool, te, _, err := packTree(context.Background(), root, root, nil)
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

	spool, te, _, err := packTree(context.Background(), root, spoolDir, nil)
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
	if !strings.Contains(out.String(), "format 2") || !strings.Contains(out.String(), "trees:     solo (7 files, 4.0 KiB) from repo") {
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
