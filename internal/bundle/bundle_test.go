package bundle

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
)

const testPassword = "correct horse battery"

func TestMain(m *testing.M) {
	WorkFactor = 10 // the shipped binary keeps 18; the suite stays fast
	os.Exit(m.Run())
}

func sampleManifest() Manifest {
	return Manifest{
		Format: 1, MinReader: 1, ToolVersion: "test", Protocol: 1,
		Created: time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC),
		Source:  Source{User: "alice", Host: "h", Home: "/home/alice", OS: "linux", Arch: "amd64"},
		Addons:  []Addon{{Name: "repo", Version: "0.1.0", PayloadSchema: 1, Summary: "1 profiles", Files: []string{"repo.yaml"}}},
	}
}

// sampleEntries are deliberately out of path order.
func sampleEntries() []Entry {
	return []Entry{
		{Path: "addons/repo/repo.yaml", Data: []byte("schema: 1\nprofiles: []\n")},
		{Path: "core/config.yaml", Data: []byte("schema: 1\n")},
	}
}

func writeBytes(t *testing.T, password string, m Manifest, entries []Entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := Write(&buf, password, m, entries); err != nil {
		t.Fatalf("Write: %v", err)
	}
	return buf.Bytes()
}

// rawEntry is one tar entry of a hand-built bundle.
type rawEntry struct {
	name string
	data []byte
	typ  byte // 0 means a regular file
	size int64
}

// rawBundle encrypts hand-built entries the way Write does, but without any of
// Write's checks, so the tests can make files Read must refuse.
func rawBundle(t *testing.T, password string, entries []rawEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	rec, err := age.NewScryptRecipient(password)
	if err != nil {
		t.Fatal(err)
	}
	rec.SetWorkFactor(WorkFactor)
	enc, err := age.Encrypt(&buf, rec)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(enc)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		typ := e.typ
		if typ == 0 {
			typ = tar.TypeReg
		}
		size := int64(len(e.data))
		if e.size != 0 {
			size = e.size
		}
		hdr := &tar.Header{Typeflag: typ, Name: e.name, Mode: 0o600, Size: size, ModTime: time.Unix(0, 0)}
		if typ == tar.TypeXGlobalHeader {
			hdr = &tar.Header{Typeflag: typ, PAXRecords: map[string]string{"comment": "hostile"}}
		} else if typ != tar.TypeReg {
			hdr.Size = 0
			hdr.Linkname = "/etc/passwd"
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if typ == tar.TypeReg {
			if _, err := tw.Write(e.data); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := enc.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func manifestJSON(t *testing.T, m Manifest) []byte {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func listing(entries ...rawEntry) []File {
	var out []File
	for _, e := range entries {
		sum := sha256.Sum256(e.data)
		out = append(out, File{Path: e.name, Size: int64(len(e.data)), SHA256: hex.EncodeToString(sum[:])})
	}
	return out
}

// tarNames decrypts a bundle by hand and lists the tar entries in order.
func tarNames(t *testing.T, raw []byte, password string) []string {
	t.Helper()
	id, err := age.NewScryptIdentity(password)
	if err != nil {
		t.Fatal(err)
	}
	dec, err := age.Decrypt(bytes.NewReader(raw), id)
	if err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(dec)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	var names []string
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return names
		}
		if err != nil {
			t.Fatal(err)
		}
		if hdr.Typeflag != tar.TypeReg || hdr.Mode != 0o600 || !hdr.ModTime.Equal(time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)) {
			t.Errorf("%s: type %c mode %o modtime %v, want a 0600 regular file stamped with Created", hdr.Name, hdr.Typeflag, hdr.Mode, hdr.ModTime)
		}
		names = append(names, hdr.Name)
	}
}

func TestBundleRoundTrip(t *testing.T) {
	raw := writeBytes(t, testPassword, sampleManifest(), sampleEntries())
	if first, _, _ := bytes.Cut(raw, []byte("\n")); string(first) != "age-encryption.org/v1" {
		t.Errorf("first line = %q, want the age header", first)
	}
	c, err := Read(bytes.NewReader(raw), testPassword)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(c.Bad) != 0 {
		t.Errorf("Bad = %v, want none", c.Bad)
	}
	// ManifestRaw is the sealed manifest.json; with no secrets it states so with an
	// empty object rather than leaving the key out.
	if !bytes.Contains(c.ManifestRaw, []byte(`"kinds": {}`)) || !bytes.Contains(c.ManifestRaw, []byte(`"format": 1`)) {
		t.Errorf("ManifestRaw = %q, want the sealed manifest with an empty kinds object", c.ManifestRaw)
	}
	if got, want := c.Manifest.Source, sampleManifest().Source; got != want {
		t.Errorf("source = %+v, want %+v", got, want)
	}
	if c.Manifest.Format != 1 || c.Manifest.MinReader != 1 || !c.Manifest.Created.Equal(sampleManifest().Created) {
		t.Errorf("manifest header = %+v", c.Manifest)
	}
	for _, e := range sampleEntries() {
		if got, ok := c.Files[e.Path]; !ok || !bytes.Equal(got, e.Data) {
			t.Errorf("%s = %q (present %v), want %q", e.Path, got, ok, e.Data)
		}
	}
	if len(c.Files) != 2 {
		t.Errorf("Files holds %d entries, want 2 (manifest.json is not one of them)", len(c.Files))
	}
	sum := sha256.Sum256([]byte("schema: 1\n"))
	want := []File{
		{Path: "addons/repo/repo.yaml", Size: 23, SHA256: hexSum("schema: 1\nprofiles: []\n")},
		{Path: "core/config.yaml", Size: 10, SHA256: hex.EncodeToString(sum[:])},
	}
	if !reflect.DeepEqual(c.Manifest.Files, want) {
		t.Errorf("manifest files = %+v, want %+v", c.Manifest.Files, want)
	}
}

func hexSum(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// TestBundleOrder: manifest.json is the first tar entry, the rest follow in byte
// order of path whatever order Write was given, and two writes of the same state
// differ only in the encryption (same manifest, Created aside).
func TestBundleOrder(t *testing.T) {
	m := sampleManifest()
	entries := append(sampleEntries(), Entry{Path: "addons/repo/Z.txt", Data: []byte("z")}, Entry{Path: "addons/repo/a.txt", Data: []byte("a")})
	raw := writeBytes(t, testPassword, m, entries)
	want := []string{"manifest.json", "addons/repo/Z.txt", "addons/repo/a.txt", "addons/repo/repo.yaml", "core/config.yaml"}
	if got := tarNames(t, raw, testPassword); !reflect.DeepEqual(got, want) {
		t.Errorf("tar order = %v, want %v", got, want)
	}

	m2 := m
	m2.Created = m.Created.Add(time.Hour)
	other := writeBytes(t, testPassword, m2, entries)
	a, err := Read(bytes.NewReader(raw), testPassword)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Read(bytes.NewReader(other), testPassword)
	if err != nil {
		t.Fatal(err)
	}
	if a.Manifest.Created.Equal(b.Manifest.Created) {
		t.Fatal("test setup: Created did not differ")
	}
	a.Manifest.Created, b.Manifest.Created = time.Time{}, time.Time{}
	if !reflect.DeepEqual(a.Manifest, b.Manifest) {
		t.Errorf("manifests differ beyond Created:\n%+v\n%+v", a.Manifest, b.Manifest)
	}
}

func TestBundleWrongPassword(t *testing.T) {
	raw := writeBytes(t, testPassword, sampleManifest(), sampleEntries())
	if _, err := Read(bytes.NewReader(raw), "not the password"); !errors.Is(err, ErrWrongPassword) {
		t.Errorf("wrong password: %v, want ErrWrongPassword", err)
	}
	if _, err := Read(bytes.NewReader(raw), ""); !errors.Is(err, ErrWrongPassword) {
		t.Errorf("empty password: %v, want ErrWrongPassword", err)
	}
}

func TestBundleDamaged(t *testing.T) {
	raw := writeBytes(t, testPassword, sampleManifest(), sampleEntries())
	if _, err := Read(bytes.NewReader(raw[:len(raw)-5]), testPassword); !errors.Is(err, ErrDamaged) {
		t.Errorf("truncated by 5 bytes: %v, want ErrDamaged", err)
	}
	flipped := bytes.Clone(raw)
	flipped[len(flipped)-20] ^= 0x01
	if _, err := Read(bytes.NewReader(flipped), testPassword); !errors.Is(err, ErrDamaged) {
		t.Errorf("one flipped bit in the payload: %v, want ErrDamaged", err)
	}
	if _, err := Read(strings.NewReader("this is not an age file\n"), testPassword); !errors.Is(err, ErrDamaged) {
		t.Errorf("a plain text file: %v, want ErrDamaged", err)
	}
	if _, err := Read(bytes.NewReader(nil), testPassword); !errors.Is(err, ErrDamaged) {
		t.Errorf("an empty file: %v, want ErrDamaged", err)
	}
}

// TestBundleMaxWorkFactor: a bundle sealed with more work than MaxWorkFactor
// allows is refused instead of being worked on.
func TestBundleMaxWorkFactor(t *testing.T) {
	raw := writeBytes(t, testPassword, sampleManifest(), sampleEntries())
	old := MaxWorkFactor
	MaxWorkFactor = WorkFactor - 1
	t.Cleanup(func() { MaxWorkFactor = old })
	if _, err := Read(bytes.NewReader(raw), testPassword); !errors.Is(err, ErrDamaged) {
		t.Errorf("work factor above the maximum: %v, want ErrDamaged", err)
	}
	// Write refuses a factor Read would refuse.
	var buf bytes.Buffer
	if err := Write(&buf, testPassword, sampleManifest(), sampleEntries()); err == nil || buf.Len() != 0 {
		t.Errorf("Write at a work factor above the reader maximum: err %v, %d bytes written", err, buf.Len())
	}
}

func TestBundleBad(t *testing.T) {
	good := rawEntry{name: "core/config.yaml", data: []byte("schema: 1\n")}
	m := sampleManifest()
	m.Files = listing(good)
	m.Files[0].SHA256 = hexSum("something else")
	raw := rawBundle(t, testPassword, []rawEntry{{name: "manifest.json", data: manifestJSON(t, m)}, good})
	c, err := Read(bytes.NewReader(raw), testPassword)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !reflect.DeepEqual(c.Bad, []string{"core/config.yaml"}) {
		t.Errorf("Bad = %v, want [core/config.yaml]", c.Bad)
	}

	m.Files = listing(good)
	m.Files[0].Size++
	raw = rawBundle(t, testPassword, []rawEntry{{name: "manifest.json", data: manifestJSON(t, m)}, good})
	if c, err = Read(bytes.NewReader(raw), testPassword); err != nil || len(c.Bad) != 1 {
		t.Errorf("a wrong size: Bad %v err %v, want one entry", c, err)
	}
}

func TestBundleStructure(t *testing.T) {
	cfg := rawEntry{name: "core/config.yaml", data: []byte("schema: 1\n")}
	other := rawEntry{name: "addons/repo/repo.yaml", data: []byte("x")}
	mj := func(files ...rawEntry) rawEntry {
		m := sampleManifest()
		m.Files = listing(files...)
		return rawEntry{name: "manifest.json", data: manifestJSON(t, m)}
	}
	cases := []struct {
		name    string
		entries []rawEntry
	}{
		{"manifest not first", []rawEntry{cfg, mj(cfg)}},
		{"no manifest", []rawEntry{cfg}},
		{"entry not listed", []rawEntry{mj(cfg), cfg, other}},
		{"listed file missing", []rawEntry{mj(cfg, other), cfg}},
		{"duplicate entry", []rawEntry{mj(cfg), cfg, cfg}},
		{"parent component", []rawEntry{mj(), {name: "addons/repo/../../etc/x", data: []byte("x")}}},
		{"absolute path", []rawEntry{mj(), {name: "/etc/passwd", data: []byte("x")}}},
		{"unknown top-level name", []rawEntry{mj(), {name: "evil/x", data: []byte("x")}}},
		{"symlink entry", []rawEntry{mj(), {name: "addons/repo/link", typ: tar.TypeSymlink}}},
		{"manifest is not JSON", []rawEntry{{name: "manifest.json", data: []byte("{")}}},
		{"manifest without a format", []rawEntry{{name: "manifest.json", data: []byte("{}")}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Read(bytes.NewReader(rawBundle(t, testPassword, tc.entries)), testPassword)
			if !errors.Is(err, ErrDamaged) {
				t.Errorf("err = %v, want ErrDamaged", err)
			}
			if err != nil && strings.ContainsAny(err.Error(), "\x00\x1b") {
				t.Errorf("error text carries control bytes: %q", err)
			}
		})
	}
}

func TestBundleNewerFormat(t *testing.T) {
	m := sampleManifest()
	m.Format, m.MinReader = ReadFormat+1, ReadFormat+1 // format 2 is the tree format and is read now
	raw := rawBundle(t, testPassword, []rawEntry{{name: "manifest.json", data: manifestJSON(t, m)}})
	_, err := Read(bytes.NewReader(raw), testPassword)
	if !errors.Is(err, ErrNewerFormat) || !strings.Contains(err.Error(), fmt.Sprintf("format %d", ReadFormat+1)) {
		t.Errorf("err = %v, want ErrNewerFormat naming format %d", err, ReadFormat+1)
	}

	m.MinReader = 1 // a newer writer that says an older reader still understands it
	raw = rawBundle(t, testPassword, []rawEntry{{name: "manifest.json", data: append(manifestJSON(t, m)[:len(manifestJSON(t, m))-1], []byte(`,"future_field":{"a":1}}`)...)}})
	if _, err := Read(bytes.NewReader(raw), testPassword); err != nil {
		t.Errorf("a newer format with min_reader 1 and an unknown field: %v, want it read", err)
	}
}

func TestBundleWriteRefusals(t *testing.T) {
	var buf bytes.Buffer
	if err := Write(&buf, "", sampleManifest(), sampleEntries()); err == nil || buf.Len() != 0 {
		t.Errorf("empty password: err %v, %d bytes written", err, buf.Len())
	}
	for _, name := range []string{"manifest.json", "../x", "addons/Repo/x", "addons/repo/../x", "notes.txt", "bin/other", "core/config.yaml/"} {
		buf.Reset()
		if err := Write(&buf, testPassword, sampleManifest(), []Entry{{Path: name, Data: []byte("x")}}); err == nil || buf.Len() != 0 {
			t.Errorf("entry %q: err %v, %d bytes written", name, err, buf.Len())
		}
	}
	buf.Reset()
	dup := []Entry{{Path: "core/config.yaml", Data: []byte("a")}, {Path: "core/config.yaml", Data: []byte("b")}}
	if err := Write(&buf, testPassword, sampleManifest(), dup); err == nil || buf.Len() != 0 {
		t.Errorf("duplicate entry: err %v, %d bytes written", err, buf.Len())
	}
}

// TestBundleWriteCaps (I-3): Write refuses, before encrypting anything, a set
// Read would refuse, with `bundle too large: <rule>`.
func TestBundleWriteCaps(t *testing.T) {
	many := make([]Entry, MaxEntries) // MaxEntries entries plus manifest.json is one too many
	for i := range many {
		many[i] = Entry{Path: fmt.Sprintf("addons/repo/f%03d", i), Data: []byte("x")}
	}
	big := []Entry{{Path: "core/config.yaml", Data: make([]byte, MaxDataFileBytes+1)}}
	for name, entries := range map[string][]Entry{"entries": many, "data file": big} {
		var buf bytes.Buffer
		err := Write(&buf, testPassword, sampleManifest(), entries)
		if !errors.Is(err, ErrTooLarge) || !strings.HasPrefix(err.Error(), "bundle too large: ") {
			t.Errorf("%s: err = %v, want bundle too large: <rule>", name, err)
		}
		if buf.Len() != 0 {
			t.Errorf("%s: %d bytes reached the writer before the refusal", name, buf.Len())
		}
	}
	// One entry fewer than the cap, and a file exactly at the cap, are fine.
	var buf bytes.Buffer
	if err := Write(&buf, testPassword, sampleManifest(), many[:MaxEntries-1]); err != nil {
		t.Errorf("%d entries plus the manifest: %v", MaxEntries-1, err)
	}
	if _, err := Read(bytes.NewReader(buf.Bytes()), testPassword); err != nil {
		t.Errorf("Read of the largest entry count Write accepts: %v", err)
	}
	buf.Reset()
	exact := []Entry{{Path: "core/config.yaml", Data: make([]byte, MaxDataFileBytes)}}
	if err := Write(&buf, testPassword, sampleManifest(), exact); err != nil {
		t.Errorf("a data file exactly at the cap: %v", err)
	}
	if _, err := Read(bytes.NewReader(buf.Bytes()), testPassword); err != nil {
		t.Errorf("Read of a data file exactly at the cap: %v", err)
	}
}

// TestBundleCapRules: the program and total caps, checked on the shared rule
// without allocating hundreds of megabytes.
func TestBundleCapRules(t *testing.T) {
	var c caps
	if err := c.add("bin/my-workspace", MaxProgramBytes); err != nil {
		t.Errorf("a program at its cap: %v", err)
	}
	if err := c.add("bin/my-workspace-repo", MaxProgramBytes+1); !errors.Is(err, ErrTooLarge) {
		t.Errorf("a program over its cap: %v", err)
	}
	c = caps{}
	for i := 0; i < 4; i++ {
		if err := c.add(fmt.Sprintf("bin/my-workspace-a%d", i), MaxProgramBytes); err != nil {
			t.Fatalf("program %d: %v", i, err)
		}
	}
	if err := c.add("bin/my-workspace-b", 1); !errors.Is(err, ErrTooLarge) {
		t.Errorf("more than the total cap: %v", err)
	}
	if err := (&caps{}).add("core/config.yaml", -1); !errors.Is(err, ErrTooLarge) {
		t.Errorf("a negative size: %v", err)
	}
}

// TestBundleReadCaps: Read applies the caps to a hostile bundle too.
func TestBundleReadCaps(t *testing.T) {
	entries := []rawEntry{{name: "manifest.json", data: manifestJSON(t, sampleManifest())}}
	for i := 0; i < MaxEntries; i++ {
		entries = append(entries, rawEntry{name: fmt.Sprintf("addons/repo/f%03d", i), data: []byte("x")})
	}
	if _, err := Read(bytes.NewReader(rawBundle(t, testPassword, entries)), testPassword); !errors.Is(err, ErrTooLarge) {
		t.Errorf("257 entries: %v, want ErrTooLarge", err)
	}
	huge := []rawEntry{{name: "manifest.json", data: manifestJSON(t, sampleManifest())},
		{name: "core/config.yaml", data: make([]byte, MaxDataFileBytes+1)}}
	if _, err := Read(bytes.NewReader(rawBundle(t, testPassword, huge)), testPassword); !errors.Is(err, ErrTooLarge) {
		t.Errorf("a data file over its cap: %v, want ErrTooLarge", err)
	}
}

// hostileManifest is the manifest a hand-made bundle lists: the given files.
func hostileManifest(t *testing.T, files ...rawEntry) rawEntry {
	t.Helper()
	m := sampleManifest()
	m.Files = listing(files...)
	return rawEntry{name: "manifest.json", data: manifestJSON(t, m)}
}

// TestBundleHostile (T-03-13): every structure Read must not accept, built by hand
// with the correct password, is refused as damaged: the bytes are authentic and
// still not a bundle.
func TestBundleHostile(t *testing.T) {
	cfg := rawEntry{name: "core/config.yaml", data: []byte("schema: 1\n")}
	repo := rawEntry{name: "addons/repo/repo.yaml", data: []byte("x")}
	mj := func(files ...rawEntry) rawEntry { return hostileManifest(t, files...) }

	many := []rawEntry{}
	var manyFiles []rawEntry
	for i := 0; i < MaxEntries; i++ { // MaxEntries files plus manifest.json: one too many
		manyFiles = append(manyFiles, rawEntry{name: fmt.Sprintf("addons/repo/f%03d", i), data: []byte("x")})
	}
	many = append(append(many, mj(manyFiles...)), manyFiles...)

	cases := []struct {
		name    string
		entries []rawEntry
	}{
		{"symlink entry", []rawEntry{mj(), {name: "addons/repo/link", typ: tar.TypeSymlink}}},
		{"hardlink entry", []rawEntry{mj(), {name: "addons/repo/link", typ: tar.TypeLink}}},
		{"directory entry", []rawEntry{mj(), {name: "addons/repo/dir", typ: tar.TypeDir}}},
		{"pax global header", []rawEntry{mj(), {name: "pax_global_header", typ: tar.TypeXGlobalHeader}}},
		{"parent component", []rawEntry{mj(), {name: "../x", data: []byte("x")}}},
		{"parent component inside", []rawEntry{mj(), {name: "addons/repo/../x", data: []byte("x")}}},
		{"dot component", []rawEntry{mj(), {name: "addons/repo/./x", data: []byte("x")}}},
		{"upper-case add-on name", []rawEntry{mj(), {name: "addons/REPO/x", data: []byte("x")}}},
		{"unknown top-level directory", []rawEntry{mj(), {name: "etc/passwd", data: []byte("x")}}},
		{"absolute name", []rawEntry{mj(), {name: "/etc/passwd", data: []byte("x")}}},
		{"backslash in a name", []rawEntry{mj(), {name: `addons/repo/a\b`, data: []byte("x")}}},
		{"double slash", []rawEntry{mj(), {name: "addons/repo//x", data: []byte("x")}}},
		{"unknown program name", []rawEntry{mj(), {name: "bin/sh", data: []byte("x")}}},
		{"duplicate entry", []rawEntry{mj(cfg), cfg, cfg}},
		{"manifest twice", []rawEntry{mj(cfg), mj(cfg), cfg}},
		{"manifest second", []rawEntry{cfg, mj(cfg)}},
		{"entry not listed in the manifest", []rawEntry{mj(cfg), cfg, repo}},
		{"listed file missing", []rawEntry{mj(cfg, repo), cfg}},
		{"manifest lists a traversal", []rawEntry{{name: "manifest.json", data: manifestJSON(t, func() Manifest {
			m := sampleManifest()
			m.Files = []File{{Path: "../x", Size: 1, SHA256: hexSum("x")}}
			return m
		}())}}},
		{"manifest lists itself", []rawEntry{{name: "manifest.json", data: manifestJSON(t, func() Manifest {
			m := sampleManifest()
			m.Files = []File{{Path: "manifest.json", Size: 1, SHA256: hexSum("x")}}
			return m
		}())}}},
		{"257 entries", many},
		{"one 9 MiB data file", []rawEntry{mj(), {name: "addons/repo/big", data: make([]byte, 9<<20)}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, err := Read(bytes.NewReader(rawBundle(t, testPassword, tc.entries)), testPassword)
			if !errors.Is(err, ErrDamaged) {
				t.Fatalf("err = %v, want ErrDamaged", err)
			}
			if c != nil {
				t.Error("Read returned contents together with an error")
			}
			if errors.Is(err, ErrWrongPassword) {
				t.Errorf("a damaged bundle was called a wrong password: %v", err)
			}
			if strings.ContainsAny(err.Error(), "\x00\x1b\n") {
				t.Errorf("error text carries control bytes: %q", err)
			}
		})
	}
}

// TestBundleErrorClasses: the two failures a user acts on differently are never
// mixed up.
func TestBundleErrorClasses(t *testing.T) {
	raw := writeBytes(t, testPassword, sampleManifest(), sampleEntries())
	_, err := Read(bytes.NewReader(raw), "another password")
	if !errors.Is(err, ErrWrongPassword) || errors.Is(err, ErrDamaged) {
		t.Errorf("a wrong password: %v, want ErrWrongPassword and not ErrDamaged", err)
	}
	_, err = Read(bytes.NewReader(raw[:len(raw)-5]), testPassword)
	if !errors.Is(err, ErrDamaged) || errors.Is(err, ErrWrongPassword) {
		t.Errorf("a 5-byte truncation: %v, want ErrDamaged and not ErrWrongPassword", err)
	}
	// A cap refusal is a refusal of a bundle that cannot be read, and still tells
	// the caller (errors.Is) that it was a size.
	big := []rawEntry{hostileManifest(t), {name: "addons/repo/big", data: make([]byte, MaxDataFileBytes+1)}}
	_, err = Read(bytes.NewReader(rawBundle(t, testPassword, big)), testPassword)
	if !errors.Is(err, ErrTooLarge) || !errors.Is(err, ErrDamaged) {
		t.Errorf("an oversize entry: %v, want ErrTooLarge and ErrDamaged", err)
	}
}

// ageHeaderWithWorkFactor is an age scrypt file written by hand whose stanza asks
// for work factor logN, with a plausible body, a MAC line and junk payload: all
// that age looks at before it runs scrypt.
func ageHeaderWithWorkFactor(logN int) []byte {
	enc := base64.RawStdEncoding.EncodeToString
	var b bytes.Buffer
	b.WriteString("age-encryption.org/v1\n")
	fmt.Fprintf(&b, "-> scrypt %s %d\n", enc(make([]byte, 16)), logN)
	b.WriteString(enc(make([]byte, 32)) + "\n")
	b.WriteString("--- " + enc(make([]byte, 32)) + "\n")
	b.Write(bytes.Repeat([]byte{0xA5}, 64))
	return b.Bytes()
}

// TestBundleWorkFactorCap (T-03-12): a header that asks for more scrypt work than
// MaxWorkFactor is refused before any key derivation, so opening a hostile file
// costs nothing. Work factor 22 would take about 4 GiB of memory and many seconds.
func TestBundleWorkFactorCap(t *testing.T) {
	for _, logN := range []int{MaxWorkFactor + 1, 22, 40, 1 << 30} {
		start := time.Now()
		c, err := Read(bytes.NewReader(ageHeaderWithWorkFactor(logN)), testPassword)
		if took := time.Since(start); took > 2*time.Second {
			t.Errorf("work factor %d: Read took %v, want a refusal in under 2 s", logN, took)
		}
		if c != nil || err == nil || errors.Is(err, ErrWrongPassword) {
			t.Errorf("work factor %d: err = %v, want a refusal that is not ErrWrongPassword", logN, err)
			continue
		}
		if !errors.Is(err, ErrDamaged) || !strings.Contains(err.Error(), "key-derivation cost above the limit") {
			t.Errorf("work factor %d: err = %q, want ErrDamaged naming the key-derivation limit", logN, err)
		}
	}
	// The same header at the allowed maximum is read as far as the password: it
	// is a wrong-password/damage verdict, not the cost refusal.
	if _, err := Read(bytes.NewReader(ageHeaderWithWorkFactor(5)), testPassword); err == nil || strings.Contains(err.Error(), "key-derivation") {
		t.Errorf("work factor 5: err = %v, want an ordinary failure", err)
	}
}

// countingZeros is an endless stream of zero bytes that counts what was read.
type countingZeros struct{ n int64 }

func (z *countingZeros) Read(p []byte) (int, error) {
	clear(p)
	z.n += int64(len(p))
	return len(p), nil
}

// TestBundleStreamCap: the stream limit stops a bomb at the cap, not after it:
// Read of an endless stream consumes at most cap+1 bytes.
func TestBundleStreamCap(t *testing.T) {
	src := &countingZeros{}
	c := &capped{r: src, left: 1000}
	_, err := io.ReadAll(c)
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
	if src.n > 1000+1 {
		t.Errorf("the capped reader consumed %d bytes of the source, want at most cap+1 = 1001", src.n)
	}
	// A stream of exactly the cap ends cleanly.
	data, err := io.ReadAll(&capped{r: io.LimitReader(&countingZeros{}, 1000), left: 1000})
	if err != nil || len(data) != 1000 {
		t.Errorf("a stream of exactly the cap: %d bytes, err %v", len(data), err)
	}
}

// TestBundleDecompressionBomb: a valid small bundle followed by a gzip stream that
// inflates far past the total cap is refused, with bounded memory and time.
func TestBundleDecompressionBomb(t *testing.T) {
	if testing.Short() {
		t.Skip("inflates half a gigabyte of zeros")
	}
	var buf bytes.Buffer
	rec, err := age.NewScryptRecipient(testPassword)
	if err != nil {
		t.Fatal(err)
	}
	rec.SetWorkFactor(WorkFactor)
	enc, err := age.Encrypt(&buf, rec)
	if err != nil {
		t.Fatal(err)
	}
	gz, _ := gzip.NewWriterLevel(enc, gzip.BestSpeed)
	tw := tar.NewWriter(gz)
	cfg := rawEntry{name: "core/config.yaml", data: []byte("schema: 1\n")}
	for _, e := range []rawEntry{hostileManifest(t, cfg), cfg} {
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: e.name, Mode: 0o600, Size: int64(len(e.data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(e.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	// Past the tar end blocks: more zeros than a valid bundle can ever inflate to.
	if _, err := io.CopyN(gz, &countingZeros{}, streamBound+(64<<20)); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := enc.Close(); err != nil {
		t.Fatal(err)
	}
	if buf.Len() > 16<<20 {
		t.Fatalf("the bomb is %d bytes on the wire; the test means a small file that inflates", buf.Len())
	}
	_, err = Read(bytes.NewReader(buf.Bytes()), testPassword)
	if !errors.Is(err, ErrTooLarge) || !errors.Is(err, ErrDamaged) {
		t.Errorf("a decompression bomb: %v, want ErrTooLarge and ErrDamaged", err)
	}
}
