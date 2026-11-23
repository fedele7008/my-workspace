package bundle

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
)

// treeSrc is a tree whose bytes are data, declared the way a caller that spooled
// and hashed it would.
func treeSrc(id string, n int, data []byte) TreeSource {
	sum := sha256.Sum256(data)
	return TreeSource{
		Tree: TreeEntry{
			ID: id, Addon: "repo", Label: id + " label", Portable: "~/work/" + id,
			Entry: treeName(n), Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:]),
			Files: 3, Bytes: int64(len(data)),
		},
		Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(data)), nil },
	}
}

func streamBytes(t *testing.T, m Manifest, entries []Entry, trees []TreeSource) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := WriteStream(&buf, testPassword, m, entries, trees); err != nil {
		t.Fatalf("WriteStream: %v", err)
	}
	return buf.Bytes()
}

// TestFormatOne: a bundle without trees is format 1, min_reader 1, and its
// manifest has no "trees" key at all, so a reader that predates trees reads it.
func TestFormatOne(t *testing.T) {
	m := sampleManifest()
	m.Format, m.MinReader = 0, 0 // the writer decides
	raw := streamBytes(t, m, sampleEntries(), nil)
	c, err := Read(bytes.NewReader(raw), testPassword)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	var generic map[string]json.RawMessage
	if err := json.Unmarshal(c.ManifestRaw, &generic); err != nil {
		t.Fatal(err)
	}
	if string(generic["format"]) != "1" || string(generic["min_reader"]) != "1" {
		t.Errorf("format %s min_reader %s, want 1 and 1", generic["format"], generic["min_reader"])
	}
	if _, has := generic["trees"]; has {
		t.Errorf("a bundle without trees has a trees key: %s", generic["trees"])
	}
	for _, f := range c.Manifest.Files {
		if isTree(f.Path) {
			t.Errorf("manifest lists tree entry %s in a bundle without trees", f.Path)
		}
	}
	// Write is WriteStream without trees.
	if !bytes.Equal(tarNamesJoined(t, raw), tarNamesJoined(t, writeBytes(t, testPassword, m, sampleEntries()))) {
		t.Error("Write and WriteStream(nil trees) lay out different entries")
	}
}

func tarNamesJoined(t *testing.T, raw []byte) []byte {
	t.Helper()
	return []byte(strings.Join(tarNames(t, raw, testPassword), "\n"))
}

// TestFormatTwo / TestWriteStream / TestReadStream: two trees round trip, their
// bytes arrive through onTree, and Contents.Files holds none of them.
func TestFormatTwo(t *testing.T) {
	dataA := bytes.Repeat([]byte("alpha tree bytes\n"), 1000)
	dataB := []byte("b")
	trees := []TreeSource{treeSrc("alpha", 1, dataA), treeSrc("beta", 2, dataB)}
	raw := streamBytes(t, sampleManifest(), sampleEntries(), trees)

	got := map[string][]byte{}
	var order []string
	c, err := ReadStream(bytes.NewReader(raw), testPassword, func(te TreeEntry, r io.Reader) error {
		b, err := io.ReadAll(r)
		got[te.ID] = b
		order = append(order, te.ID+"@"+te.Entry)
		return err
	})
	if err != nil {
		t.Fatalf("ReadStream: %v", err)
	}
	if !bytes.Equal(got["alpha"], dataA) || !bytes.Equal(got["beta"], dataB) {
		t.Error("tree bytes differ from what was written")
	}
	if strings.Join(order, ",") != "alpha@trees/0001.tar,beta@trees/0002.tar" {
		t.Errorf("callback order %v", order)
	}
	if c.Manifest.Format != FormatTrees || c.Manifest.MinReader != FormatTrees {
		t.Errorf("format %d min_reader %d, want %d and %d", c.Manifest.Format, c.Manifest.MinReader, FormatTrees, FormatTrees)
	}
	if len(c.Bad) != 0 {
		t.Errorf("Bad = %v, want none", c.Bad)
	}
	for name := range c.Files {
		if isTree(name) {
			t.Errorf("Contents.Files holds tree entry %s", name)
		}
	}
	if len(c.Manifest.Trees) != 2 || c.Manifest.Trees[0].Label != "alpha label" || c.Manifest.Trees[1].Portable != "~/work/beta" {
		t.Errorf("manifest trees = %+v", c.Manifest.Trees)
	}
	// The manifest lists every tree entry with its size and hash, after the others.
	var listed []string
	for _, f := range c.Manifest.Files {
		listed = append(listed, f.Path)
	}
	if got := strings.Join(listed, ","); !strings.HasSuffix(got, "trees/0001.tar,trees/0002.tar") {
		t.Errorf("manifest files = %s", got)
	}

	// A nil callback drains and checks every tree, and Read is ReadStream(nil).
	if _, err := ReadStream(bytes.NewReader(raw), testPassword, nil); err != nil {
		t.Errorf("ReadStream(nil): %v", err)
	}
	if _, err := Read(bytes.NewReader(raw), testPassword); err != nil {
		t.Errorf("Read of a bundle with trees: %v", err)
	}
	// A callback that reads nothing still leaves the stream positioned correctly.
	n := 0
	if _, err := ReadStream(bytes.NewReader(raw), testPassword, func(TreeEntry, io.Reader) error { n++; return nil }); err != nil || n != 2 {
		t.Errorf("callback that reads nothing: %d calls, err %v", n, err)
	}
}

// TestOldReader: a reader whose highest format is 1 refuses format 2 cleanly,
// before it reads any tree.
func TestOldReader(t *testing.T) {
	raw := streamBytes(t, sampleManifest(), sampleEntries(), []TreeSource{treeSrc("a", 1, []byte("x"))})
	old := readFormat
	readFormat = 1
	defer func() { readFormat = old }()
	called := false
	_, err := ReadStream(bytes.NewReader(raw), testPassword, func(TreeEntry, io.Reader) error { called = true; return nil })
	if !errors.Is(err, ErrNewerFormat) || !strings.Contains(err.Error(), "created by a newer my-workspace") {
		t.Errorf("err = %v, want ErrNewerFormat", err)
	}
	if called {
		t.Error("an old reader opened a tree")
	}
	// A bundle without trees is still read by it.
	if _, err := Read(bytes.NewReader(streamBytes(t, sampleManifest(), sampleEntries(), nil)), testPassword); err != nil {
		t.Errorf("old reader, format 1 bundle: %v", err)
	}
}

// treeManifest is a format 2 manifest for hand-built bundles.
func treeManifest(trees []TreeEntry, entries ...rawEntry) Manifest {
	m := sampleManifest()
	m.Format, m.MinReader = FormatTrees, FormatTrees
	m.Trees = trees
	m.Files = listing(entries...)
	for _, t := range trees {
		m.Files = append(m.Files, File{Path: t.Entry, Size: t.Size, SHA256: t.SHA256})
	}
	return m
}

func declare(n int, data []byte) TreeEntry {
	return treeSrc(fmt.Sprintf("t%d", n), n, data).Tree
}

func hand(t *testing.T, m Manifest, entries ...rawEntry) []byte {
	t.Helper()
	all := append([]rawEntry{{name: "manifest.json", data: manifestJSON(t, m)}}, entries...)
	return rawBundle(t, testPassword, all)
}

// TestTreeLimits: hostile structure around trees, and the writer's own refusals.
func TestTreeLimits(t *testing.T) {
	cfg := rawEntry{name: "core/config.yaml", data: []byte("schema: 1\n")}
	data := []byte("tree bytes")

	t.Run("undeclared tree entry", func(t *testing.T) {
		m := treeManifest(nil, cfg)
		raw := hand(t, m, cfg, rawEntry{name: "trees/0001.tar", data: data})
		if _, err := ReadStream(bytes.NewReader(raw), testPassword, nil); !errors.Is(err, ErrDamaged) {
			t.Errorf("err = %v, want ErrDamaged", err)
		}
	})
	t.Run("tree entry in a format 1 manifest", func(t *testing.T) {
		m := sampleManifest()
		m.Files = listing(cfg)
		raw := hand(t, m, cfg, rawEntry{name: "trees/0001.tar", data: data})
		if _, err := Read(bytes.NewReader(raw), testPassword); !errors.Is(err, ErrDamaged) {
			t.Errorf("err = %v, want ErrDamaged", err)
		}
	})
	t.Run("header size differs from the declared size", func(t *testing.T) {
		te := declare(1, data)
		te.Size = int64(len(data)) + 5 // the manifest claims more than the entry holds
		m := treeManifest([]TreeEntry{te}, cfg)
		raw := hand(t, m, cfg, rawEntry{name: "trees/0001.tar", data: data})
		if _, err := ReadStream(bytes.NewReader(raw), testPassword, nil); !errors.Is(err, ErrDamaged) {
			t.Errorf("err = %v, want ErrDamaged", err)
		}
	})
	t.Run("sha256 mismatch lands in Bad", func(t *testing.T) {
		te := declare(1, []byte("other bytes"))
		te.Size = int64(len(data))
		m := treeManifest([]TreeEntry{te}, cfg)
		raw := hand(t, m, cfg, rawEntry{name: "trees/0001.tar", data: data})
		c, err := ReadStream(bytes.NewReader(raw), testPassword, nil)
		if err != nil {
			t.Fatalf("ReadStream: %v", err)
		}
		if len(c.Bad) != 1 || c.Bad[0] != "trees/0001.tar" {
			t.Errorf("Bad = %v, want [trees/0001.tar]", c.Bad)
		}
	})
	t.Run("a declared tree the bundle lacks", func(t *testing.T) {
		m := treeManifest([]TreeEntry{declare(1, data)}, cfg)
		raw := hand(t, m, cfg)
		if _, err := ReadStream(bytes.NewReader(raw), testPassword, nil); !errors.Is(err, ErrDamaged) {
			t.Errorf("err = %v, want ErrDamaged", err)
		}
	})
	t.Run("tree names out of sequence or duplicated ids", func(t *testing.T) {
		a, b := declare(1, data), declare(2, data)
		b.Entry = "trees/0005.tar"
		m := treeManifest([]TreeEntry{a, b}, cfg)
		raw := hand(t, m, cfg, rawEntry{name: "trees/0001.tar", data: data}, rawEntry{name: "trees/0005.tar", data: data})
		if _, err := ReadStream(bytes.NewReader(raw), testPassword, nil); !errors.Is(err, ErrDamaged) {
			t.Errorf("out of sequence: err = %v, want ErrDamaged", err)
		}
		b = declare(2, data)
		b.ID = a.ID
		m = treeManifest([]TreeEntry{a, b}, cfg)
		raw = hand(t, m, cfg, rawEntry{name: "trees/0001.tar", data: data}, rawEntry{name: "trees/0002.tar", data: data})
		if _, err := ReadStream(bytes.NewReader(raw), testPassword, nil); !errors.Is(err, ErrDamaged) {
			t.Errorf("duplicate id: err = %v, want ErrDamaged", err)
		}
	})
	t.Run("a declared size that cannot be true", func(t *testing.T) {
		te := declare(1, data)
		te.Size = maxTreeBytes + 1
		m := treeManifest([]TreeEntry{te}, cfg)
		raw := hand(t, m, cfg, rawEntry{name: "trees/0001.tar", data: data})
		if _, err := ReadStream(bytes.NewReader(raw), testPassword, nil); !errors.Is(err, ErrDamaged) {
			t.Errorf("err = %v, want ErrDamaged", err)
		}
	})
	t.Run("a callback error stops the read and is returned as it is", func(t *testing.T) {
		boom := errors.New("disk full")
		raw := streamBytes(t, sampleManifest(), sampleEntries(), []TreeSource{treeSrc("a", 1, data)})
		_, err := ReadStream(bytes.NewReader(raw), testPassword, func(TreeEntry, io.Reader) error { return boom })
		if !errors.Is(err, boom) {
			t.Errorf("err = %v, want the callback's error", err)
		}
	})

	t.Run("more than MaxTrees", func(t *testing.T) {
		trees := make([]TreeSource, MaxTrees+1)
		for i := range trees {
			trees[i] = treeSrc(fmt.Sprintf("t%d", i), i+1, []byte("x"))
		}
		var buf bytes.Buffer
		err := WriteStream(&buf, testPassword, sampleManifest(), sampleEntries(), trees)
		if !errors.Is(err, ErrTooLarge) {
			t.Errorf("err = %v, want ErrTooLarge", err)
		}
		if buf.Len() != 0 {
			t.Errorf("%d bytes written before the refusal", buf.Len())
		}
	})
	t.Run("MaxTrees itself is accepted", func(t *testing.T) {
		trees := make([]TreeSource, MaxTrees)
		for i := range trees {
			trees[i] = treeSrc(fmt.Sprintf("t%d", i), i+1, []byte("x"))
		}
		raw := streamBytes(t, sampleManifest(), sampleEntries(), trees)
		if _, err := Read(bytes.NewReader(raw), testPassword); err != nil {
			t.Errorf("Read: %v", err)
		}
	})
	t.Run("an Open that yields fewer or more bytes than declared fails the write", func(t *testing.T) {
		for name, body := range map[string][]byte{"fewer": []byte("tree byt"), "more": []byte("tree bytes plus")} {
			src := treeSrc("a", 1, data)
			src.Open = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
			var buf bytes.Buffer
			if err := WriteStream(&buf, testPassword, sampleManifest(), sampleEntries(), []TreeSource{src}); err == nil {
				t.Errorf("%s: write succeeded with a tree of the wrong length", name)
			}
		}
	})
	t.Run("an Open that yields other bytes of the right length fails the write", func(t *testing.T) {
		src := treeSrc("a", 1, data)
		src.Open = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(bytes.ToUpper(data))), nil }
		var buf bytes.Buffer
		if err := WriteStream(&buf, testPassword, sampleManifest(), sampleEntries(), []TreeSource{src}); err == nil {
			t.Error("write succeeded with tree bytes that differ from the declared sha256")
		}
	})
	t.Run("bad declarations are refused before any byte is written", func(t *testing.T) {
		bad := map[string]func(*TreeSource){
			"wrong entry name":  func(s *TreeSource) { s.Tree.Entry = "trees/0009.tar" },
			"no id":             func(s *TreeSource) { s.Tree.ID = "" },
			"no sha256":         func(s *TreeSource) { s.Tree.SHA256 = "" },
			"negative size":     func(s *TreeSource) { s.Tree.Size = -1 },
			"no Open":           func(s *TreeSource) { s.Open = nil },
			"upper-case sha ok": func(s *TreeSource) { s.Tree.SHA256 = strings.ToUpper(s.Tree.SHA256) },
		}
		for name, mutate := range bad {
			src := treeSrc("a", 1, data)
			mutate(&src)
			var buf bytes.Buffer
			err := WriteStream(&buf, testPassword, sampleManifest(), sampleEntries(), []TreeSource{src})
			if name == "upper-case sha ok" {
				if err != nil {
					t.Errorf("%s: %v", name, err)
				}
				continue
			}
			if err == nil || buf.Len() != 0 {
				t.Errorf("%s: err %v, %d bytes written", name, err, buf.Len())
			}
		}
	})
	t.Run("a tree name among the plain entries is refused", func(t *testing.T) {
		var buf bytes.Buffer
		err := WriteStream(&buf, testPassword, sampleManifest(), append(sampleEntries(), Entry{Path: "trees/0001.tar", Data: data}), nil)
		if err == nil {
			t.Error("a trees/ entry was accepted as plain data")
		}
	})
}

// TestFormatOneLayout: format 1 entry names stay valid and a tree name is only
// valid in its own spelling.
func TestFormatOneLayout(t *testing.T) {
	for name, want := range map[string]bool{
		"trees/0001.tar":   true,
		"trees/0200.tar":   true,
		"trees/1.tar":      false,
		"trees/0001.tgz":   false,
		"trees/00001.tar":  false,
		"trees/0001.tar/":  false,
		"trees/../x":       false,
		"core/config.yaml": true,
	} {
		if got := validName(name); got != want {
			t.Errorf("validName(%q) = %v, want %v", name, got, want)
		}
	}
}

// TestWriteStream: the layout WriteStream makes: manifest first, plain entries in
// byte order, trees last in declaration order, every header a 0600 regular file
// stamped with Created (tarNames checks that), and a manifest whose Files holds the
// size and hash of each tree entry.
func TestWriteStream(t *testing.T) {
	data := []byte("tree bytes")
	raw := streamBytes(t, sampleManifest(), sampleEntries(), []TreeSource{treeSrc("a", 1, data), treeSrc("b", 2, data)})
	got := strings.Join(tarNames(t, raw, testPassword), ",")
	want := "manifest.json,addons/repo/repo.yaml,core/config.yaml,trees/0001.tar,trees/0002.tar"
	if got != want {
		t.Errorf("entries = %s\nwant      %s", got, want)
	}
	c, err := Read(bytes.NewReader(raw), testPassword)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	for _, f := range c.Manifest.Files {
		if isTree(f.Path) && (f.Size != int64(len(data)) || f.SHA256 != hex.EncodeToString(sum[:])) {
			t.Errorf("manifest file %+v does not describe the tree", f)
		}
	}
	// Open is called once per tree, and its reader is closed.
	closed := 0
	src := treeSrc("a", 1, data)
	opened := 0
	src.Open = func() (io.ReadCloser, error) {
		opened++
		return &closeCounter{Reader: bytes.NewReader(data), n: &closed}, nil
	}
	streamBytes(t, sampleManifest(), sampleEntries(), []TreeSource{src})
	if opened != 1 || closed != 1 {
		t.Errorf("Open called %d times, Close %d times, want 1 and 1", opened, closed)
	}
}

type closeCounter struct {
	io.Reader
	n *int
}

func (c *closeCounter) Close() error { *c.n++; return nil }

// TestReadStream: a callback that reads only part of a tree still lets the next
// tree and the checks go through, and the bytes it did read are the tree's first
// bytes.
func TestReadStream(t *testing.T) {
	first := bytes.Repeat([]byte("0123456789"), 5000)
	second := []byte("second tree")
	raw := streamBytes(t, sampleManifest(), sampleEntries(), []TreeSource{treeSrc("a", 1, first), treeSrc("b", 2, second)})
	var head []byte
	var tail []byte
	c, err := ReadStream(bytes.NewReader(raw), testPassword, func(te TreeEntry, r io.Reader) error {
		switch te.ID {
		case "a":
			head = make([]byte, 10)
			_, err := io.ReadFull(r, head)
			return err
		default:
			var err error
			tail, err = io.ReadAll(r)
			return err
		}
	})
	if err != nil {
		t.Fatalf("ReadStream: %v", err)
	}
	if string(head) != "0123456789" || !bytes.Equal(tail, second) {
		t.Errorf("head %q tail %q", head, tail)
	}
	if len(c.Bad) != 0 {
		t.Errorf("Bad = %v after a partial read, want none (the rest is drained and hashed)", c.Bad)
	}
	// A flipped byte inside the encrypted stream fails authentication: the tree
	// bytes are never delivered as good ones.
	flipped := append([]byte(nil), raw...)
	flipped[len(flipped)-40] ^= 0xff
	if _, err := ReadStream(bytes.NewReader(flipped), testPassword, func(TreeEntry, io.Reader) error { return nil }); !errors.Is(err, ErrDamaged) {
		t.Errorf("damaged bundle: err = %v, want ErrDamaged", err)
	}
}
