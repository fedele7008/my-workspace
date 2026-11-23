package portable

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"my-workspace/internal/backup"
	"my-workspace/internal/bundle"
	"my-workspace/pkg/protocol"
)

// tent is one entry of a hand-made tree tar.
type tent struct {
	hdr  tar.Header
	data string
}

func dirEnt(name string, mode int64) tent {
	return tent{hdr: tar.Header{Typeflag: tar.TypeDir, Name: name, Mode: mode, ModTime: time.Unix(1_600_000_000, 0)}}
}

func fileEnt(name string, mode int64, data string) tent {
	return tent{hdr: tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: mode, Size: int64(len(data)), ModTime: time.Unix(1_600_000_000, 0)}, data: data}
}

func linkEnt(name, target string) tent {
	return tent{hdr: tar.Header{Typeflag: tar.TypeSymlink, Name: name, Linkname: target, Mode: 0o777}}
}

// tarOf writes the entries as a PAX tar.
func tarOf(t *testing.T, ents ...tent) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range ents {
		h := e.hdr
		h.Format = tar.FormatPAX
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(e.data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// sparseTar is a PAX 1.0 sparse file entry by hand: 512 bytes of archive (an empty
// sparse map) that a tar reader expands to real bytes of zeros.
func sparseTar(t *testing.T, name string, real int64) []byte {
	t.Helper()
	rec := func(k, v string) string {
		body := " " + k + "=" + v + "\n"
		n := len(body)
		for {
			s := fmt.Sprintf("%d%s", n, body)
			if len(s) == n {
				return s
			}
			n = len(s)
		}
	}
	records := rec("GNU.sparse.major", "1") + rec("GNU.sparse.minor", "0") +
		rec("GNU.sparse.realsize", fmt.Sprint(real)) + rec("GNU.sparse.name", name)
	var first bytes.Buffer
	tw := tar.NewWriter(&first)
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "PaxHeaders.0/" + name, Mode: 0o644, Size: int64(len(records)), Format: tar.FormatUSTAR}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte(records)); err != nil {
		t.Fatal(err)
	}
	if err := tw.Flush(); err != nil {
		t.Fatal(err)
	}
	hdr := first.Bytes()[:512]
	hdr[156] = 'x'
	copy(hdr[148:156], "        ")
	var sum int
	for _, b := range hdr {
		sum += int(b)
	}
	copy(hdr[148:156], fmt.Sprintf("%06o\x00 ", sum))

	var second bytes.Buffer
	tw2 := tar.NewWriter(&second)
	if err := tw2.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0o644, Size: 512, Format: tar.FormatUSTAR}); err != nil {
		t.Fatal(err)
	}
	blk := make([]byte, 512)
	copy(blk, "0\n")
	if _, err := tw2.Write(blk); err != nil {
		t.Fatal(err)
	}
	if err := tw2.Close(); err != nil {
		t.Fatal(err)
	}
	return append(first.Bytes(), second.Bytes()...)
}

// leftovers lists the hidden unpacking folders in dir.
func leftovers(t *testing.T, dir string) []string {
	t.Helper()
	des, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, d := range des {
		if strings.HasPrefix(d.Name(), ".mw-tree-") {
			out = append(out, d.Name())
		}
	}
	return out
}

// TestExtractTree (T-03.2-30, T-03.2-31): a hostile tar cannot write outside its
// folder or leave special files behind, and a refusal removes the hidden folder and
// leaves the target absent.
func TestExtractTree(t *testing.T) {
	refused := []struct {
		name string
		ents []tent
		want string
	}{
		{"dot-dot", []tent{fileEnt("../x", 0o644, "evil")}, "not a clean relative path"},
		{"dot-dot-inside", []tent{dirEnt("a", 0o755), fileEnt("a/../../x", 0o644, "evil")}, "not a clean relative path"},
		{"absolute", []tent{fileEnt("/tmp/x", 0o644, "evil")}, "absolute path"},
		{"dot", []tent{dirEnt("./", 0o755)}, "no usable name"},
		{"char-device", []tent{{hdr: tar.Header{Typeflag: tar.TypeChar, Name: "dev", Mode: 0o666, Devmajor: 1, Devminor: 3}}}, "character device"},
		{"fifo", []tent{{hdr: tar.Header{Typeflag: tar.TypeFifo, Name: "pipe", Mode: 0o644}}}, "named pipe"},
		{"hard-link", []tent{fileEnt("a", 0o644, "x"), {hdr: tar.Header{Typeflag: tar.TypeLink, Name: "b", Linkname: "a", Mode: 0o644}}}, "hard link"},
		{"file-twice", []tent{fileEnt("a", 0o644, "1"), fileEnt("a", 0o644, "2")}, "a:"},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			parent := t.TempDir()
			target := filepath.Join(parent, "tree")
			err := extractTree(context.Background(), bytes.NewReader(tarOf(t, tc.ents...)), target)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("extractTree err = %v, want one containing %q", err, tc.want)
			}
			if _, err := os.Lstat(target); err == nil {
				t.Errorf("the target exists after a refusal")
			}
			if l := leftovers(t, parent); len(l) != 0 {
				t.Errorf("hidden folders left behind: %v", l)
			}
			if _, err := os.Lstat(filepath.Join(parent, "x")); err == nil {
				t.Errorf("a file was written next to the target")
			}
		})
	}

	t.Run("sparse-file-expands-from-nothing", func(t *testing.T) {
		parent := t.TempDir()
		target := filepath.Join(parent, "tree")
		err := extractTree(context.Background(), bytes.NewReader(sparseTar(t, "s", 1<<30)), target)
		if err == nil || !strings.Contains(err.Error(), "sparse") {
			t.Fatalf("extractTree err = %v, want a refusal of the sparse file", err)
		}
		if _, err := os.Lstat(target); err == nil {
			t.Errorf("the target exists after a refusal")
		}
		if l := leftovers(t, parent); len(l) != 0 {
			t.Errorf("hidden folders left behind: %v", l)
		}
	})

	t.Run("symlink-then-file-through-it", func(t *testing.T) {
		parent := t.TempDir()
		outside := t.TempDir()
		target := filepath.Join(parent, "tree")
		ents := []tent{linkEnt("link", outside), fileEnt("link/passwd", 0o644, "evil")}
		err := extractTree(context.Background(), bytes.NewReader(tarOf(t, ents...)), target)
		if err == nil {
			t.Fatalf("a file written through a symlink to %s was accepted", outside)
		}
		if _, err := os.Lstat(filepath.Join(outside, "passwd")); err == nil {
			t.Fatalf("the file escaped to %s", outside)
		}
		if _, err := os.Lstat(target); err == nil {
			t.Errorf("the target exists after a refusal")
		}
		if l := leftovers(t, parent); len(l) != 0 {
			t.Errorf("hidden folders left behind: %v", l)
		}
	})

	t.Run("directory-through-symlink-and-symlink-chain", func(t *testing.T) {
		parent := t.TempDir()
		outside := t.TempDir()
		target := filepath.Join(parent, "tree")
		ents := []tent{linkEnt("l1", outside), dirEnt("l1/sub", 0o755)}
		if err := extractTree(context.Background(), bytes.NewReader(tarOf(t, ents...)), target); err == nil {
			t.Fatalf("a folder made through a symlink was accepted")
		}
		if des, _ := os.ReadDir(outside); len(des) != 0 {
			t.Fatalf("something was created in %s", outside)
		}
	})

	t.Run("keeps-modes-text-and-times", func(t *testing.T) {
		parent := t.TempDir()
		target := filepath.Join(parent, "deep", "tree") // the parent does not exist yet
		mt := time.Unix(1_500_000_000, 0)
		ents := []tent{
			dirEnt("src/", 0o750),
			fileEnt("src/run.sh", 0o4755, "#!/bin/sh\n"), // setuid must be dropped
			fileEnt("src/sticky", 0o1644, "s"),
			fileEnt("src/setgid", 0o2755, "g"),
			fileEnt("plain.txt", 0o600, "plain"),
			linkEnt("rel", "plain.txt"),
			linkEnt("dangling", "/nonexistent/elsewhere"),
			dirEnt("ro/", 0o555),
			fileEnt("ro/file", 0o444, "locked"),
		}
		for i := range ents {
			ents[i].hdr.ModTime = mt
		}
		if err := extractTree(context.Background(), bytes.NewReader(tarOf(t, ents...)), target); err != nil {
			t.Fatalf("extractTree: %v", err)
		}
		mode := func(rel string) fs.FileMode {
			fi, err := os.Lstat(filepath.Join(target, rel))
			if err != nil {
				t.Fatal(err)
			}
			return fi.Mode()
		}
		for rel, want := range map[string]fs.FileMode{
			"src/run.sh": 0o755, "src/sticky": 0o644, "src/setgid": 0o755, "plain.txt": 0o600, "ro/file": 0o444,
		} {
			if got := mode(rel); got != want {
				t.Errorf("%s mode = %v, want %v (special bits dropped)", rel, got, want)
			}
		}
		if got := mode("src"); got != fs.ModeDir|0o750 {
			t.Errorf("src mode = %v, want drwxr-x---", got)
		}
		if got := mode("ro"); got != fs.ModeDir|0o555 {
			t.Errorf("ro mode = %v, want dr-xr-xr-x", got)
		}
		for rel, want := range map[string]string{"rel": "plain.txt", "dangling": "/nonexistent/elsewhere"} {
			got, err := os.Readlink(filepath.Join(target, rel))
			if err != nil || got != want {
				t.Errorf("link %s = %q, %v, want %q verbatim", rel, got, err, want)
			}
		}
		for _, rel := range []string{"src", "src/run.sh", "plain.txt", "ro", "ro/file"} {
			fi, _ := os.Lstat(filepath.Join(target, rel))
			if !fi.ModTime().Equal(mt) {
				t.Errorf("%s mtime = %v, want %v", rel, fi.ModTime(), mt)
			}
		}
		if b, _ := os.ReadFile(filepath.Join(target, "plain.txt")); string(b) != "plain" {
			t.Errorf("plain.txt = %q", b)
		}
		if l := leftovers(t, filepath.Dir(target)); len(l) != 0 {
			t.Errorf("hidden folders left behind: %v", l)
		}
		// A folder with a read-only mode inside is still removable by the cleanup.
		forceRemove(target)
		if _, err := os.Lstat(target); err == nil {
			t.Errorf("forceRemove left the folder")
		}
	})

	t.Run("implicit-parents-and-order", func(t *testing.T) {
		parent := t.TempDir()
		target := filepath.Join(parent, "tree")
		// A file whose folder entry never comes, then a folder entry for a parent of it.
		ents := []tent{fileEnt("a/b/c.txt", 0o644, "c"), dirEnt("a/", 0o700)}
		if err := extractTree(context.Background(), bytes.NewReader(tarOf(t, ents...)), target); err != nil {
			t.Fatalf("extractTree: %v", err)
		}
		if b, _ := os.ReadFile(filepath.Join(target, "a/b/c.txt")); string(b) != "c" {
			t.Errorf("a/b/c.txt = %q", b)
		}
		if fi, _ := os.Lstat(filepath.Join(target, "a")); fi.Mode().Perm() != 0o700 {
			t.Errorf("a mode = %v, want 0700 from its entry", fi.Mode().Perm())
		}
	})

	t.Run("cancelled", func(t *testing.T) {
		parent := t.TempDir()
		target := filepath.Join(parent, "tree")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := extractTree(ctx, bytes.NewReader(tarOf(t, fileEnt("a", 0o644, "x"))), target); err == nil {
			t.Fatalf("extractTree ignored a cancelled context")
		}
		if _, err := os.Lstat(target); err == nil {
			t.Errorf("the target exists")
		}
		if l := leftovers(t, parent); len(l) != 0 {
			t.Errorf("hidden folders left behind: %v", l)
		}
	})

	t.Run("target-appears", func(t *testing.T) {
		parent := t.TempDir()
		target := filepath.Join(parent, "tree")
		tmp, err := extractToTemp(context.Background(), bytes.NewReader(tarOf(t, fileEnt("a", 0o644, "x"))), target)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte("mine"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := placeTree(tmp, target); err != errAppeared {
			t.Fatalf("placeTree err = %v, want %v", err, errAppeared)
		}
		if b, _ := os.ReadFile(target); string(b) != "mine" {
			t.Errorf("the file that appeared was changed: %q", b)
		}
		if l := leftovers(t, parent); len(l) != 0 {
			t.Errorf("hidden folders left behind: %v", l)
		}
	})
}

// treeBundle writes a bundle with the given trees (id -> tar bytes, in order) and a
// config.yaml, and returns its path and its parsed contents.
func treeBundle(t *testing.T, ids []string, tars map[string][]byte) (string, *bundle.Contents) {
	t.Helper()
	var srcs []bundle.TreeSource
	for i, id := range ids {
		data := tars[id]
		sum := sha256.Sum256(data)
		te := bundle.TreeEntry{
			ID: id, Addon: "repo", Label: id, Entry: fmt.Sprintf("trees/%04d.tar", i+1),
			Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:]), Files: 1, Bytes: 1,
		}
		srcs = append(srcs, bundle.TreeSource{Tree: te, Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(data)), nil }})
	}
	m := bundle.Manifest{Created: importNow, Source: bundle.Source{User: "alice", Host: "old", Home: "/home/alice"},
		Addons: []bundle.Addon{{Name: "repo", Version: "0.0.1", PayloadSchema: 1, Files: []string{"data.txt"}}}}
	var buf bytes.Buffer
	entries := []bundle.Entry{
		{Path: "core/config.yaml", Data: []byte("schema: 1\naddons:\n  repo:\n    enabled: true\n")},
		{Path: "addons/repo/data.txt", Data: []byte("data of repo")},
	}
	if err := bundle.WriteStream(&buf, importPassword, m, entries, srcs); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "trees.mwbundle")
	if err := os.WriteFile(file, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := bundle.ReadStream(bytes.NewReader(buf.Bytes()), importPassword, nil)
	if err != nil || len(c.Bad) != 0 {
		t.Fatalf("ReadStream: %v %v", err, c)
	}
	return file, c
}

func restoreOpts(path, home string) ImportOptions {
	return ImportOptions{Path: path, Password: importPassword, Getenv: func(k string) string {
		if k == "HOME" {
			return home
		}
		return ""
	}}
}

// dirText is every file under dir as `rel=content` lines, for an equality check.
func dirText(t *testing.T, dir string) string {
	t.Helper()
	var lines []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		if d.Type().IsRegular() {
			b, _ := os.ReadFile(p)
			lines = append(lines, rel+"="+string(b))
		} else {
			lines = append(lines, rel+"/")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(lines, "\n")
}

// TestRestoreTrees (D-21): an absent target is restored; an existing folder or
// file is left byte-identical and reported; a dry run writes nothing; a hostile
// tree fails alone and the next tree still arrives; a cancelled context leaves
// nothing and ends with exit 130.
func TestRestoreTrees(t *testing.T) {
	good := tarOf(t, dirEnt("src/", 0o755), fileEnt("src/a.txt", 0o644, "from the bundle"), fileEnt("README", 0o644, "hi"))
	say := func(out *[]string) func(string, ...any) {
		return func(f string, a ...any) {
			*out = append(*out, strings.TrimSpace(strings.ReplaceAll(fmt.Sprintf(f, a...), "\n", " ")))
		}
	}

	t.Run("restores-absent-and-skips-existing", func(t *testing.T) {
		home := t.TempDir()
		path, c := treeBundle(t, []string{"new", "dir", "file"}, map[string][]byte{"new": good, "dir": good, "file": good})
		targets := map[string]protocol.TreeTarget{
			"new":  {ID: "new", Path: filepath.Join(home, "work", "new")},
			"dir":  {ID: "dir", Path: filepath.Join(home, "work", "dir")},
			"file": {ID: "file", Path: filepath.Join(home, "work", "file")},
		}
		if err := os.MkdirAll(targets["dir"].Path, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(targets["dir"].Path, "mine.txt"), []byte("mine"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(targets["file"].Path, []byte("a file stands here"), 0o600); err != nil {
			t.Fatal(err)
		}
		before := dirText(t, targets["dir"].Path)
		var lines []string
		got, err := restoreTrees(context.Background(), restoreOpts(path, home), c, targets, nil, say(&lines))
		if err != nil {
			t.Fatalf("restoreTrees: %v", err)
		}
		want := []treeOutcome{
			{ID: "new", Target: targets["new"].Path, Action: "restored"},
			{ID: "dir", Target: targets["dir"].Path, Action: "skipped", Note: noteFolderExists},
			{ID: "file", Target: targets["file"].Path, Action: "skipped", Note: noteFolderExists},
		}
		if len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
			t.Fatalf("outcomes = %+v, want %+v", got, want)
		}
		if b, _ := os.ReadFile(filepath.Join(targets["new"].Path, "src", "a.txt")); string(b) != "from the bundle" {
			t.Errorf("restored file = %q", b)
		}
		if dirText(t, targets["dir"].Path) != before {
			t.Errorf("an existing folder was changed")
		}
		if b, _ := os.ReadFile(targets["file"].Path); string(b) != "a file stands here" {
			t.Errorf("an existing file was changed: %q", b)
		}
		joined := strings.Join(lines, "\n")
		for _, w := range []string{
			"tree new: restored to ~/work/new",
			"tree dir: ~/work/dir: folder exists — tree not restored",
			"tree file: ~/work/file: folder exists — tree not restored",
		} {
			if !strings.Contains(joined, w) {
				t.Errorf("output lacks %q:\n%s", w, joined)
			}
		}
		if l := leftovers(t, filepath.Join(home, "work")); len(l) != 0 {
			t.Errorf("hidden folders left behind: %v", l)
		}
	})

	t.Run("dry-run-writes-nothing", func(t *testing.T) {
		home := t.TempDir()
		path, c := treeBundle(t, []string{"new"}, map[string][]byte{"new": good})
		targets := map[string]protocol.TreeTarget{"new": {ID: "new", Path: filepath.Join(home, "work", "new")}}
		var lines []string
		o := restoreOpts(path, home)
		o.DryRun = true
		got, err := restoreTrees(context.Background(), o, c, targets, nil, say(&lines))
		if err != nil || len(got) != 1 || got[0].Action != "would-restore" {
			t.Fatalf("restoreTrees = %+v, %v", got, err)
		}
		if !strings.Contains(strings.Join(lines, "\n"), "tree new: would restore to ") {
			t.Errorf("output = %v", lines)
		}
		if _, err := os.Lstat(filepath.Join(home, "work")); err == nil {
			t.Errorf("a dry run created the work folder")
		}
	})

	t.Run("no-target-for-a-tree", func(t *testing.T) {
		home := t.TempDir()
		path, c := treeBundle(t, []string{"new"}, map[string][]byte{"new": good})
		var lines []string
		got, err := restoreTrees(context.Background(), restoreOpts(path, home), c, nil, nil, say(&lines))
		if err != nil || len(got) != 1 || got[0].Action != "skipped" || !strings.Contains(strings.Join(lines, ""), "tree new: not restored: add-on repo named no folder for it") {
			t.Fatalf("restoreTrees = %+v, %v, %v", got, err, lines)
		}
	})

	t.Run("hostile-tree-fails-alone", func(t *testing.T) {
		home := t.TempDir()
		evil := tarOf(t, fileEnt("../escaped", 0o644, "evil"))
		path, c := treeBundle(t, []string{"evil", "fine"}, map[string][]byte{"evil": evil, "fine": good})
		targets := map[string]protocol.TreeTarget{
			"evil": {ID: "evil", Path: filepath.Join(home, "work", "evil")},
			"fine": {ID: "fine", Path: filepath.Join(home, "work", "fine")},
		}
		var lines []string
		got, err := restoreTrees(context.Background(), restoreOpts(path, home), c, targets, nil, say(&lines))
		if err != nil {
			t.Fatalf("restoreTrees: %v", err)
		}
		if got[0].Action != "failed" || got[1].Action != "restored" {
			t.Fatalf("outcomes = %+v, want failed then restored", got)
		}
		if _, err := os.Lstat(targets["evil"].Path); err == nil {
			t.Errorf("the hostile tree was restored")
		}
		if _, err := os.Lstat(filepath.Join(home, "work", "escaped")); err == nil {
			t.Errorf("an entry escaped its folder")
		}
		if l := leftovers(t, filepath.Join(home, "work")); len(l) != 0 {
			t.Errorf("hidden folders left behind: %v", l)
		}
	})

	t.Run("cancelled-exits-130", func(t *testing.T) {
		home := t.TempDir()
		path, c := treeBundle(t, []string{"new"}, map[string][]byte{"new": good})
		targets := map[string]protocol.TreeTarget{"new": {ID: "new", Path: filepath.Join(home, "work", "new")}}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := restoreTrees(ctx, restoreOpts(path, home), c, targets, nil, func(string, ...any) {})
		if exitCode(err) != 130 {
			t.Fatalf("restoreTrees err = %v, want exit 130", err)
		}
		if _, err := os.Lstat(targets["new"].Path); err == nil {
			t.Errorf("a tree was restored after the cancel")
		}
		if l := leftovers(t, filepath.Join(home, "work")); len(l) != 0 {
			t.Errorf("hidden folders left behind: %v", l)
		}
	})
}

// TestSlimBundle (T-03.2-33): the kept-for-later copy has no trees, is format 1,
// opens with the same password, and carries the same add-on files and manifest.
func TestSlimBundle(t *testing.T) {
	big := tarOf(t, fileEnt("big", 0o644, strings.Repeat("x", 1<<16)))
	_, c := treeBundle(t, []string{"solo"}, map[string][]byte{"solo": big})
	if len(c.Manifest.Trees) != 1 || c.Manifest.Format != bundle.FormatTrees {
		t.Fatalf("fixture manifest: format %d, %d trees", c.Manifest.Format, len(c.Manifest.Trees))
	}
	raw, err := slimBundle(c, importPassword)
	if err != nil {
		t.Fatalf("slimBundle: %v", err)
	}
	got, err := bundle.Read(bytes.NewReader(raw), importPassword)
	if err != nil || len(got.Bad) != 0 {
		t.Fatalf("Read(slim) = %v, bad %v", err, got)
	}
	if got.Manifest.Format != 1 || got.Manifest.MinReader != 1 || len(got.Manifest.Trees) != 0 {
		t.Errorf("slim manifest: format %d min_reader %d trees %d, want format 1 without trees",
			got.Manifest.Format, got.Manifest.MinReader, len(got.Manifest.Trees))
	}
	if string(got.Files["addons/repo/data.txt"]) != "data of repo" || string(got.Files["core/config.yaml"]) != string(c.Files["core/config.yaml"]) {
		t.Errorf("slim files = %v", got.Files)
	}
	if len(got.Manifest.Addons) != 1 || got.Manifest.Addons[0].Name != "repo" || got.Manifest.Source.User != "alice" {
		t.Errorf("slim manifest lost its add-ons or source: %+v", got.Manifest)
	}
	if len(raw) > 8192 {
		t.Errorf("slim copy is %d bytes", len(raw))
	}
	if _, err := bundle.Read(bytes.NewReader(raw), "another password"); err == nil {
		t.Errorf("the slim copy opens with another password")
	}
}

// askOpts is restoreOpts with an AskTree seam that answers with choice and counts
// its calls.
func askOpts(path, home string, choice TreeChoice, haveTTY bool, calls *[]string) ImportOptions {
	o := restoreOpts(path, home)
	o.AskTree = func(id, target string) (TreeChoice, bool) {
		*calls = append(*calls, id+" "+target)
		return choice, haveTTY
	}
	return o
}

func lineSink(out *[]string) func(string, ...any) {
	return func(f string, a ...any) {
		*out = append(*out, strings.TrimSpace(strings.ReplaceAll(fmt.Sprintf(f, a...), "\n", " ")))
	}
}

// existingFolder makes <home>/work/<name> with one file of the user's own and
// returns its path.
func existingFolder(t *testing.T, home, name string) string {
	t.Helper()
	dir := filepath.Join(home, "work", name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "mine.txt"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestRestoreTreesAsk (D-21): the terminal question for a tree whose folder
// exists. beside restores as <dir>.imported (.imported.2 to .9 when taken, else a
// skip) and never touches the folder; skip, no terminal and an absent target
// behave as before; --yes and --dry-run never ask.
func TestRestoreTreesAsk(t *testing.T) {
	good := tarOf(t, dirEnt("src/", 0o755), fileEnt("src/a.txt", 0o644, "from the bundle"))

	t.Run("beside", func(t *testing.T) {
		home := t.TempDir()
		path, c := treeBundle(t, []string{"solo"}, map[string][]byte{"solo": good})
		dir := existingFolder(t, home, "solo")
		before := dirText(t, dir)
		var calls, lines []string
		o := askOpts(path, home, TreeBeside, true, &calls)
		got, err := restoreTrees(context.Background(), o, c, map[string]protocol.TreeTarget{"solo": {ID: "solo", Path: dir}}, nil, lineSink(&lines))
		if err != nil {
			t.Fatal(err)
		}
		want := treeOutcome{ID: "solo", Target: dir + ".imported", Action: "restored", Via: viaBeside}
		if len(got) != 1 || got[0] != want {
			t.Fatalf("outcomes = %+v, want %+v", got, want)
		}
		if len(calls) != 1 || calls[0] != "solo "+dir {
			t.Errorf("AskTree calls = %v", calls)
		}
		if dirText(t, dir) != before {
			t.Errorf("the existing folder changed")
		}
		if b, _ := os.ReadFile(filepath.Join(dir+".imported", "src", "a.txt")); string(b) != "from the bundle" {
			t.Errorf("restored file = %q", b)
		}
		if got := strings.Join(lines, "\n"); !strings.Contains(got, "tree solo: restored next to it as ~/work/solo.imported") {
			t.Errorf("output = %q", got)
		}
		if l := leftovers(t, filepath.Join(home, "work")); len(l) != 0 {
			t.Errorf("hidden folders left behind: %v", l)
		}
	})

	t.Run("beside-never-replaces-a-taken-name", func(t *testing.T) {
		home := t.TempDir()
		path, c := treeBundle(t, []string{"solo"}, map[string][]byte{"solo": good})
		dir := existingFolder(t, home, "solo")
		if err := os.MkdirAll(dir+".imported", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dir+".imported.2", []byte("a file"), 0o600); err != nil { // a taken name of any kind
			t.Fatal(err)
		}
		var calls, lines []string
		got, err := restoreTrees(context.Background(), askOpts(path, home, TreeBeside, true, &calls), c,
			map[string]protocol.TreeTarget{"solo": {ID: "solo", Path: dir}}, nil, lineSink(&lines))
		if err != nil || len(got) != 1 || got[0].Target != dir+".imported.3" || got[0].Action != "restored" {
			t.Fatalf("restoreTrees = %+v, %v", got, err)
		}
		if _, err := os.Lstat(filepath.Join(dir+".imported", "src")); err == nil {
			t.Errorf("the tree went into the taken .imported folder")
		}
		if b, _ := os.ReadFile(dir + ".imported.2"); string(b) != "a file" {
			t.Errorf("the taken .imported.2 changed")
		}
	})

	t.Run("beside-no-free-name-skips", func(t *testing.T) {
		home := t.TempDir()
		path, c := treeBundle(t, []string{"solo"}, map[string][]byte{"solo": good})
		dir := existingFolder(t, home, "solo")
		for _, suf := range []string{".imported", ".imported.2", ".imported.3", ".imported.4", ".imported.5", ".imported.6", ".imported.7", ".imported.8", ".imported.9"} {
			if err := os.MkdirAll(dir+suf, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		before := dirText(t, filepath.Join(home, "work"))
		var calls, lines []string
		got, err := restoreTrees(context.Background(), askOpts(path, home, TreeBeside, true, &calls), c,
			map[string]protocol.TreeTarget{"solo": {ID: "solo", Path: dir}}, nil, lineSink(&lines))
		if err != nil || len(got) != 1 || got[0].Action != "skipped" {
			t.Fatalf("restoreTrees = %+v, %v", got, err)
		}
		if got := strings.Join(lines, "\n"); !strings.Contains(got, "tree solo: not restored: no free name next to ~/work/solo") {
			t.Errorf("output = %q", got)
		}
		if dirText(t, filepath.Join(home, "work")) != before {
			t.Errorf("something was written")
		}
	})

	t.Run("skip-and-no-terminal-leave-the-folder", func(t *testing.T) {
		for name, ask := range map[string]struct {
			choice  TreeChoice
			haveTTY bool
		}{"skip": {TreeSkip, true}, "no-terminal": {TreeBeside, false}} {
			t.Run(name, func(t *testing.T) {
				home := t.TempDir()
				path, c := treeBundle(t, []string{"solo"}, map[string][]byte{"solo": good})
				dir := existingFolder(t, home, "solo")
				before := dirText(t, filepath.Join(home, "work"))
				var calls, lines []string
				got, err := restoreTrees(context.Background(), askOpts(path, home, ask.choice, ask.haveTTY, &calls), c,
					map[string]protocol.TreeTarget{"solo": {ID: "solo", Path: dir}}, nil, lineSink(&lines))
				if err != nil || len(got) != 1 || got[0].Action != "skipped" || got[0].Note != noteFolderExists {
					t.Fatalf("restoreTrees = %+v, %v", got, err)
				}
				if dirText(t, filepath.Join(home, "work")) != before {
					t.Errorf("something was written")
				}
			})
		}
	})

	t.Run("yes-and-dry-run-never-ask", func(t *testing.T) {
		for name, set := range map[string]func(*ImportOptions){
			"yes":     func(o *ImportOptions) { o.Yes = true },
			"dry-run": func(o *ImportOptions) { o.DryRun = true },
		} {
			t.Run(name, func(t *testing.T) {
				home := t.TempDir()
				path, c := treeBundle(t, []string{"solo"}, map[string][]byte{"solo": good})
				dir := existingFolder(t, home, "solo")
				before := dirText(t, filepath.Join(home, "work"))
				var calls, lines []string
				o := askOpts(path, home, TreeOverwrite, true, &calls)
				set(&o)
				got, err := restoreTrees(context.Background(), o, c, map[string]protocol.TreeTarget{"solo": {ID: "solo", Path: dir}}, nil, lineSink(&lines))
				if err != nil || len(got) != 1 || got[0].Note != noteFolderExists {
					t.Fatalf("restoreTrees = %+v, %v", got, err)
				}
				if len(calls) != 0 {
					t.Errorf("AskTree was called: %v", calls)
				}
				if dirText(t, filepath.Join(home, "work")) != before {
					t.Errorf("something was written")
				}
			})
		}
	})

	t.Run("absent-target-is-not-asked", func(t *testing.T) {
		home := t.TempDir()
		path, c := treeBundle(t, []string{"solo"}, map[string][]byte{"solo": good})
		var calls, lines []string
		got, err := restoreTrees(context.Background(), askOpts(path, home, TreeSkip, true, &calls), c,
			map[string]protocol.TreeTarget{"solo": {ID: "solo", Path: filepath.Join(home, "work", "solo")}}, nil, lineSink(&lines))
		if err != nil || len(got) != 1 || got[0].Action != "restored" || len(calls) != 0 {
			t.Fatalf("restoreTrees = %+v, %v, calls %v", got, err, calls)
		}
	})
}

// fakeBackup is a treeBackup that records its calls and fails with err, or moves
// for real through a backup session when err is nil.
type fakeBackup struct {
	real  *backup.Session
	err   error
	calls []string
}

func (f *fakeBackup) MoveIn(src, rel string) (string, error) {
	f.calls = append(f.calls, src+" -> "+rel)
	if f.err != nil {
		return "", f.err
	}
	return f.real.MoveIn(src, rel)
}

// TestRestoreTreesOverwrite (D-21, T-03.2-49): overwrite moves the old folder into
// the import's backup first and then restores the tree; nothing is deleted. A move
// that cannot happen, a hostile tree and a missing backup leave the old folder where
// it was.
func TestRestoreTreesOverwrite(t *testing.T) {
	good := tarOf(t, dirEnt("src/", 0o755), fileEnt("src/a.txt", 0o644, "from the bundle"))

	t.Run("moves-the-old-folder-into-the-backup", func(t *testing.T) {
		home := t.TempDir()
		path, c := treeBundle(t, []string{"solo"}, map[string][]byte{"solo": good})
		dir := existingFolder(t, home, "solo")
		old := dirText(t, dir)
		sess := backup.New(filepath.Join(home, "state"), importNow)
		var calls, lines []string
		got, err := restoreTrees(context.Background(), askOpts(path, home, TreeOverwrite, true, &calls), c,
			map[string]protocol.TreeTarget{"solo": {ID: "solo", Path: dir}}, sess, lineSink(&lines))
		if err != nil {
			t.Fatal(err)
		}
		saved := filepath.Join(sess.Dir(), "trees", "solo")
		want := treeOutcome{ID: "solo", Target: dir, Action: "restored", Via: viaOverwrite, Backup: saved}
		if len(got) != 1 || got[0] != want {
			t.Fatalf("outcomes = %+v, want %+v", got, want)
		}
		if dirText(t, saved) != old {
			t.Errorf("the backup is not byte-identical to the old folder:\n got  %q\n want %q", dirText(t, saved), old)
		}
		if b, _ := os.ReadFile(filepath.Join(dir, "src", "a.txt")); string(b) != "from the bundle" {
			t.Errorf("restored file = %q", b)
		}
		if _, err := os.Lstat(filepath.Join(dir, "mine.txt")); err == nil {
			t.Errorf("the old file is still in the restored folder")
		}
		out := strings.Join(lines, "\n")
		if !strings.Contains(out, "tree solo: restored; the old folder is in ") || !strings.Contains(out, "trees/solo") {
			t.Errorf("output names no backup path: %q", out)
		}
		if l := leftovers(t, filepath.Join(home, "work")); len(l) != 0 {
			t.Errorf("hidden folders left behind: %v", l)
		}
	})

	t.Run("a-file-in-the-way-is-backed-up-too", func(t *testing.T) {
		home := t.TempDir()
		path, c := treeBundle(t, []string{"solo"}, map[string][]byte{"solo": good})
		dir := filepath.Join(home, "work", "solo")
		if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dir, []byte("a file stands here"), 0o600); err != nil {
			t.Fatal(err)
		}
		sess := backup.New(filepath.Join(home, "state"), importNow)
		var calls, lines []string
		got, err := restoreTrees(context.Background(), askOpts(path, home, TreeOverwrite, true, &calls), c,
			map[string]protocol.TreeTarget{"solo": {ID: "solo", Path: dir}}, sess, lineSink(&lines))
		if err != nil || len(got) != 1 || got[0].Action != "restored" {
			t.Fatalf("restoreTrees = %+v, %v", got, err)
		}
		if b, _ := os.ReadFile(filepath.Join(sess.Dir(), "trees", "solo")); string(b) != "a file stands here" {
			t.Errorf("backup = %q", b)
		}
	})

	t.Run("cross-device-skips-and-leaves-the-folder", func(t *testing.T) {
		home := t.TempDir()
		path, c := treeBundle(t, []string{"solo"}, map[string][]byte{"solo": good})
		dir := existingFolder(t, home, "solo")
		before := dirText(t, filepath.Join(home, "work"))
		fb := &fakeBackup{err: fmt.Errorf("move: %w", backup.ErrCrossDevice)}
		var calls, lines []string
		got, err := restoreTrees(context.Background(), askOpts(path, home, TreeOverwrite, true, &calls), c,
			map[string]protocol.TreeTarget{"solo": {ID: "solo", Path: dir}}, fb, lineSink(&lines))
		if err != nil || len(got) != 1 || got[0].Action != "skipped" {
			t.Fatalf("restoreTrees = %+v, %v", got, err)
		}
		if out := strings.Join(lines, "\n"); !strings.Contains(out, "cannot move ~/work/solo into the backup (different file system)") {
			t.Errorf("output = %q", out)
		}
		if dirText(t, filepath.Join(home, "work")) != before {
			t.Errorf("the folder or its neighbourhood changed (hidden unpack folder left?)")
		}
	})

	t.Run("another-move-error-fails-and-leaves-the-folder", func(t *testing.T) {
		home := t.TempDir()
		path, c := treeBundle(t, []string{"solo"}, map[string][]byte{"solo": good})
		dir := existingFolder(t, home, "solo")
		before := dirText(t, filepath.Join(home, "work"))
		fb := &fakeBackup{err: fmt.Errorf("permission denied")}
		var calls, lines []string
		got, err := restoreTrees(context.Background(), askOpts(path, home, TreeOverwrite, true, &calls), c,
			map[string]protocol.TreeTarget{"solo": {ID: "solo", Path: dir}}, fb, lineSink(&lines))
		if err != nil || len(got) != 1 || got[0].Action != "failed" {
			t.Fatalf("restoreTrees = %+v, %v", got, err)
		}
		if dirText(t, filepath.Join(home, "work")) != before {
			t.Errorf("the folder or its neighbourhood changed")
		}
	})

	t.Run("hostile-tree-never-moves-the-old-folder", func(t *testing.T) {
		home := t.TempDir()
		evil := tarOf(t, fileEnt("../escaped", 0o644, "evil"))
		path, c := treeBundle(t, []string{"solo"}, map[string][]byte{"solo": evil})
		dir := existingFolder(t, home, "solo")
		before := dirText(t, filepath.Join(home, "work"))
		fb := &fakeBackup{real: backup.New(filepath.Join(home, "state"), importNow)}
		var calls, lines []string
		got, err := restoreTrees(context.Background(), askOpts(path, home, TreeOverwrite, true, &calls), c,
			map[string]protocol.TreeTarget{"solo": {ID: "solo", Path: dir}}, fb, lineSink(&lines))
		if err != nil || len(got) != 1 || got[0].Action != "failed" {
			t.Fatalf("restoreTrees = %+v, %v", got, err)
		}
		if len(fb.calls) != 0 {
			t.Errorf("the old folder was moved for a tree that did not extract: %v", fb.calls)
		}
		if dirText(t, filepath.Join(home, "work")) != before {
			t.Errorf("the folder or its neighbourhood changed")
		}
	})

	t.Run("no-backup-session-skips", func(t *testing.T) {
		home := t.TempDir()
		path, c := treeBundle(t, []string{"solo"}, map[string][]byte{"solo": good})
		dir := existingFolder(t, home, "solo")
		before := dirText(t, filepath.Join(home, "work"))
		var calls, lines []string
		got, err := restoreTrees(context.Background(), askOpts(path, home, TreeOverwrite, true, &calls), c,
			map[string]protocol.TreeTarget{"solo": {ID: "solo", Path: dir}}, nil, lineSink(&lines))
		if err != nil || len(got) != 1 || got[0].Action != "skipped" {
			t.Fatalf("restoreTrees = %+v, %v", got, err)
		}
		if dirText(t, filepath.Join(home, "work")) != before {
			t.Errorf("something was written")
		}
	})
}
